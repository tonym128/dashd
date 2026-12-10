// Package oidc signs people in with an OpenID Connect provider: the
// authorization code flow with PKCE, with the ID token's signature checked
// against the provider's published keys.
//
// It is the standard library only, and deliberately small: one provider,
// the code flow, and the signature algorithms providers actually use (RS*,
// PS*, ES256/384/512 and EdDSA). "none" and the HMAC algorithms are refused,
// so a token cannot be signed with something an attacker knows.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Config is one provider registration.
type Config struct {
	// Issuer is the provider's issuer URL, e.g. https://accounts.google.com.
	Issuer       string
	ClientID     string
	ClientSecret string
	// Scopes default to openid, email and profile.
	Scopes []string
	// HTTPClient defaults to one with a 15-second timeout.
	HTTPClient *http.Client
}

// Claims is what dashd uses from a verified ID token (and the userinfo
// endpoint, when the token leaves the email out).
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
}

// Provider talks to one OpenID Connect provider. Discovery happens on first
// use, so a server starts even while its provider is unreachable.
type Provider struct {
	cfg    Config
	client *http.Client
	now    func() time.Time

	mu       sync.Mutex
	meta     *metadata
	keys     map[string]crypto.PublicKey
	keyList  []crypto.PublicKey
	keysAt   time.Time
	metaFail time.Time
}

type metadata struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

// New returns a provider. It checks the configuration but does not contact
// the provider.
func New(cfg Config) (*Provider, error) {
	u, err := url.Parse(cfg.Issuer)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("oidc issuer %q is not a URL", cfg.Issuer)
	}
	if u.Scheme != "https" && !isLocalhost(u.Hostname()) {
		return nil, fmt.Errorf("oidc issuer must use https")
	}
	if cfg.ClientID == "" {
		return nil, errors.New("oidc client id is required")
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"openid", "email", "profile"}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &Provider{cfg: cfg, client: client, now: time.Now}, nil
}

func isLocalhost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// Issuer is the configured issuer.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

func (p *Provider) metadata(ctx context.Context) (*metadata, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.meta != nil {
		return p.meta, nil
	}
	if time.Since(p.metaFail) < 10*time.Second {
		return nil, errors.New("oidc provider discovery failed recently; try again shortly")
	}
	var m metadata
	if err := p.getJSON(ctx, strings.TrimSuffix(p.cfg.Issuer, "/")+"/.well-known/openid-configuration", &m); err != nil {
		p.metaFail = time.Now()
		return nil, fmt.Errorf("oidc discovery: %w", err)
	}
	// The document must be the issuer's own: a mismatch means a
	// misconfigured issuer or a document served for someone else.
	if m.Issuer != p.cfg.Issuer {
		p.metaFail = time.Now()
		return nil, fmt.Errorf("oidc discovery: issuer %q does not match the configured %q", m.Issuer, p.cfg.Issuer)
	}
	if m.AuthorizationEndpoint == "" || m.TokenEndpoint == "" || m.JWKSURI == "" {
		p.metaFail = time.Now()
		return nil, errors.New("oidc discovery: the provider's document is missing endpoints")
	}
	p.meta = &m
	return p.meta, nil
}

func (p *Provider) getJSON(ctx context.Context, u string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(into)
}

// Login is one sign-in in progress: what to send the browser to, and what
// to keep until the provider sends it back.
type Login struct {
	URL      string
	State    string
	Nonce    string
	Verifier string
}

// Start begins a sign-in that will return to redirectURI.
func (p *Provider) Start(ctx context.Context, redirectURI string) (Login, error) {
	m, err := p.metadata(ctx)
	if err != nil {
		return Login{}, err
	}
	l := Login{State: random(), Nonce: random(), Verifier: random() + random()}
	sum := sha256.Sum256([]byte(l.Verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {p.cfg.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {strings.Join(p.cfg.Scopes, " ")},
		"state":                 {l.State},
		"nonce":                 {l.Nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(m.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	l.URL = m.AuthorizationEndpoint + sep + q.Encode()
	return l, nil
}

func random() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// Finish exchanges the code the provider returned for a verified identity.
func (p *Provider) Finish(ctx context.Context, l Login, code, redirectURI string) (Claims, error) {
	m, err := p.metadata(ctx)
	if err != nil {
		return Claims{}, err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {l.Verifier},
		"client_id":     {p.cfg.ClientID},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Claims{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if p.cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(p.cfg.ClientID), url.QueryEscape(p.cfg.ClientSecret))
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return Claims{}, fmt.Errorf("oidc token exchange: %w", err)
	}
	defer resp.Body.Close()
	var tok struct {
		IDToken     string `json:"id_token"`
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tok); err != nil {
		return Claims{}, fmt.Errorf("oidc token exchange: %s", resp.Status)
	}
	if resp.StatusCode != http.StatusOK || tok.IDToken == "" {
		msg := tok.Error
		if tok.Description != "" {
			msg += ": " + tok.Description
		}
		if msg == "" {
			msg = resp.Status
		}
		return Claims{}, fmt.Errorf("oidc token exchange: %s", msg)
	}
	c, err := p.Verify(ctx, tok.IDToken, l.Nonce)
	if err != nil {
		return Claims{}, err
	}
	if c.Email == "" && m.UserinfoEndpoint != "" && tok.AccessToken != "" {
		if err := p.userinfo(ctx, m.UserinfoEndpoint, tok.AccessToken, &c); err != nil {
			return Claims{}, err
		}
	}
	return c, nil
}

// userinfo fills the email from the userinfo endpoint, which some providers
// use instead of putting it in the ID token. Its subject must match.
func (p *Provider) userinfo(ctx context.Context, endpoint, access string, c *Claims) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("oidc userinfo: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oidc userinfo: %s", resp.Status)
	}
	var raw map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&raw); err != nil {
		return fmt.Errorf("oidc userinfo: %w", err)
	}
	if sub, _ := raw["sub"].(string); sub != c.Subject {
		return errors.New("oidc userinfo: subject does not match the ID token")
	}
	c.Email, _ = raw["email"].(string)
	c.EmailVerified = truthy(raw["email_verified"])
	if c.Name == "" {
		c.Name, _ = raw["name"].(string)
	}
	return nil
}

// Verify checks an ID token: its signature against the provider's keys, and
// its issuer, audience, expiry and nonce.
func (p *Provider) Verify(ctx context.Context, idToken, nonce string) (Claims, error) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return Claims{}, errors.New("id token: malformed")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &hdr); err != nil {
		return Claims{}, fmt.Errorf("id token header: %w", err)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, errors.New("id token: bad signature encoding")
	}
	signed := []byte(parts[0] + "." + parts[1])
	if err := p.checkSignature(ctx, hdr.Alg, hdr.Kid, signed, sig); err != nil {
		return Claims{}, err
	}

	var raw map[string]any
	if err := decodeSegment(parts[1], &raw); err != nil {
		return Claims{}, fmt.Errorf("id token claims: %w", err)
	}
	now := p.now()
	const skew = 2 * time.Minute
	if iss, _ := raw["iss"].(string); iss != p.cfg.Issuer {
		return Claims{}, fmt.Errorf("id token: issuer %q is not %q", iss, p.cfg.Issuer)
	}
	aud := audiences(raw["aud"])
	if !contains(aud, p.cfg.ClientID) {
		return Claims{}, errors.New("id token: not issued to this client")
	}
	if azp, ok := raw["azp"].(string); (len(aud) > 1 || ok) && azp != "" && azp != p.cfg.ClientID {
		return Claims{}, errors.New("id token: authorized party is another client")
	}
	exp, ok := number(raw["exp"])
	if !ok || now.After(time.Unix(exp, 0).Add(skew)) {
		return Claims{}, errors.New("id token: expired")
	}
	if iat, ok := number(raw["iat"]); ok && time.Unix(iat, 0).After(now.Add(skew)) {
		return Claims{}, errors.New("id token: issued in the future")
	}
	if n, _ := raw["nonce"].(string); nonce == "" || n != nonce {
		return Claims{}, errors.New("id token: nonce does not match this sign-in")
	}
	c := Claims{EmailVerified: truthy(raw["email_verified"])}
	c.Subject, _ = raw["sub"].(string)
	c.Email, _ = raw["email"].(string)
	c.Name, _ = raw["name"].(string)
	if c.Subject == "" {
		return Claims{}, errors.New("id token: no subject")
	}
	return c, nil
}

func decodeSegment(seg string, into any) error {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

func audiences(v any) []string {
	switch a := v.(type) {
	case string:
		return []string{a}
	case []any:
		var out []string
		for _, x := range a {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func number(v any) (int64, bool) {
	f, ok := v.(float64)
	return int64(f), ok
}

// truthy reads email_verified, which some providers send as a string.
func truthy(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(b, "true")
	}
	return false
}

// ---------------------------------------------------------------- keys

func (p *Provider) checkSignature(ctx context.Context, alg, kid string, signed, sig []byte) error {
	for attempt := 0; attempt < 2; attempt++ {
		keys, err := p.signingKeys(ctx, kid, attempt == 1)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if verifySig(alg, k, signed, sig) == nil {
				return nil
			}
		}
	}
	return fmt.Errorf("id token: signature does not verify (alg %s)", alg)
}

// signingKeys returns the key named kid, or every key when the token names
// none. The key set is refreshed when a kid is unknown (providers rotate
// keys) at most every 30 seconds, or when refresh is asked for.
func (p *Provider) signingKeys(ctx context.Context, kid string, refresh bool) ([]crypto.PublicKey, error) {
	m, err := p.metadata(ctx)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	known := p.keys != nil && (kid == "" || p.keys[kid] != nil)
	stale := p.keys == nil || time.Since(p.keysAt) > time.Hour
	if (stale || !known || refresh) && (p.keys == nil || time.Since(p.keysAt) > 30*time.Second) {
		var set struct {
			Keys []json.RawMessage `json:"keys"`
		}
		if err := p.getJSON(ctx, m.JWKSURI, &set); err != nil {
			if p.keys == nil {
				return nil, fmt.Errorf("oidc keys: %w", err)
			}
		} else {
			keys := map[string]crypto.PublicKey{}
			var list []crypto.PublicKey
			for i, raw := range set.Keys {
				id, k, err := parseJWK(raw)
				if err != nil || k == nil {
					continue
				}
				if id == "" {
					id = fmt.Sprintf("#%d", i)
				}
				keys[id] = k
				list = append(list, k)
			}
			p.keys, p.keyList, p.keysAt = keys, list, time.Now()
		}
	}
	if kid != "" {
		if k := p.keys[kid]; k != nil {
			return []crypto.PublicKey{k}, nil
		}
		return nil, nil
	}
	return p.keyList, nil
}

func parseJWK(raw json.RawMessage) (string, crypto.PublicKey, error) {
	var k struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Use string `json:"use"`
		Crv string `json:"crv"`
		N   string `json:"n"`
		E   string `json:"e"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}
	if err := json.Unmarshal(raw, &k); err != nil {
		return "", nil, err
	}
	if k.Use != "" && k.Use != "sig" {
		return "", nil, nil
	}
	b := func(s string) []byte { v, _ := base64.RawURLEncoding.DecodeString(s); return v }
	switch k.Kty {
	case "RSA":
		n, e := new(big.Int).SetBytes(b(k.N)), new(big.Int).SetBytes(b(k.E))
		if n.BitLen() < 2048 || !e.IsInt64() || e.Int64() < 3 || e.Int64() > 1<<31 {
			return "", nil, errors.New("unusable RSA key")
		}
		return k.Kid, &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return "", nil, errors.New("unsupported curve")
		}
		size := (curve.Params().BitSize + 7) / 8
		x, y := b(k.X), b(k.Y)
		if len(x) != size || len(y) != size {
			return "", nil, errors.New("bad EC key")
		}
		pt := append([]byte{4}, append(x, y...)...)
		pub, err := ecdsa.ParseUncompressedPublicKey(curve, pt)
		if err != nil {
			return "", nil, err
		}
		return k.Kid, pub, nil
	case "OKP":
		if k.Crv != "Ed25519" || len(b(k.X)) != ed25519.PublicKeySize {
			return "", nil, errors.New("unsupported OKP key")
		}
		return k.Kid, ed25519.PublicKey(b(k.X)), nil
	}
	return "", nil, nil
}

func verifySig(alg string, key crypto.PublicKey, signed, sig []byte) error {
	hash := func(h crypto.Hash) []byte {
		var w interface {
			Write([]byte) (int, error)
			Sum([]byte) []byte
		}
		switch h {
		case crypto.SHA384:
			w = sha512.New384()
		case crypto.SHA512:
			w = sha512.New()
		default:
			w = sha256.New()
		}
		w.Write(signed)
		return w.Sum(nil)
	}
	algHash := map[string]crypto.Hash{"256": crypto.SHA256, "384": crypto.SHA384, "512": crypto.SHA512}
	switch {
	case alg == "EdDSA":
		k, ok := key.(ed25519.PublicKey)
		if !ok || !ed25519.Verify(k, signed, sig) {
			return errors.New("bad signature")
		}
		return nil
	case strings.HasPrefix(alg, "RS") || strings.HasPrefix(alg, "PS"):
		k, ok := key.(*rsa.PublicKey)
		h, known := algHash[alg[2:]]
		if !ok || !known {
			return errors.New("key does not fit")
		}
		if alg[0] == 'R' {
			return rsa.VerifyPKCS1v15(k, h, hash(h), sig)
		}
		return rsa.VerifyPSS(k, h, hash(h), sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	case strings.HasPrefix(alg, "ES"):
		k, ok := key.(*ecdsa.PublicKey)
		h, known := algHash[alg[2:]]
		if !ok || !known {
			return errors.New("key does not fit")
		}
		bits := k.Curve.Params().BitSize
		if want := map[string]int{"256": 256, "384": 384, "512": 521}[alg[2:]]; bits != want {
			return errors.New("key curve does not match the algorithm")
		}
		size := (bits + 7) / 8
		if len(sig) != 2*size {
			return errors.New("bad signature length")
		}
		r, s := new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])
		if !ecdsa.Verify(k, hash(h), r, s) {
			return errors.New("bad signature")
		}
		return nil
	}
	return fmt.Errorf("unsupported algorithm %q", alg)
}
