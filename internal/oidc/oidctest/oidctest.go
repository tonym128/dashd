// Package oidctest is a fake OpenID Connect provider for tests: discovery,
// keys, an authorization step that consents as a chosen user, a token
// endpoint that checks PKCE, and userinfo.
package oidctest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// User is who the fake provider signs in.
type User struct {
	Subject  string
	Email    string
	Verified bool
	Name     string
}

// Provider is a running fake provider.
type Provider struct {
	Server       *httptest.Server
	Issuer       string
	ClientID     string
	ClientSecret string

	mu sync.Mutex
	// User consents at Authorize.
	User User
	// EmailInUserinfoOnly leaves the email out of the ID token.
	EmailInUserinfoOnly bool
	// Extra claims override the ID token's (e.g. "aud", "exp", "nonce").
	Extra map[string]any
	alg   string
	kid   string
	key   crypto.Signer
	codes map[string]grant
	// Tokens counts token exchanges.
	Tokens int
}

type grant struct {
	nonce, challenge, redirect string
	user                       User
}

// New starts a provider signing with alg: RS256, PS256, ES256 or EdDSA.
func New(alg string) *Provider {
	p := &Provider{ClientID: "dashd-test", ClientSecret: "s3cret", codes: map[string]grant{},
		User: User{Subject: "sub-1", Email: "alice@example.com", Verified: true, Name: "Alice"}}
	p.SetKey(alg)
	mux := http.NewServeMux()
	p.Server = httptest.NewServer(mux)
	p.Issuer = p.Server.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{
			"issuer":                 p.Issuer,
			"authorization_endpoint": p.Issuer + "/authorize",
			"token_endpoint":         p.Issuer + "/token",
			"userinfo_endpoint":      p.Issuer + "/userinfo",
			"jwks_uri":               p.Issuer + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", p.serveJWKS)
	mux.HandleFunc("/token", p.serveToken)
	mux.HandleFunc("/userinfo", p.serveUserinfo)
	return p
}

// Close stops the provider.
func (p *Provider) Close() { p.Server.Close() }

// SetKey replaces the signing key (a rotation) with a new one for alg.
func (p *Provider) SetKey(alg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.alg = alg
	p.kid = fmt.Sprintf("k%d", time.Now().UnixNano())
	switch alg {
	case "ES256":
		p.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case "EdDSA":
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		p.key = k
	default:
		p.key, _ = rsa.GenerateKey(rand.Reader, 2048)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (p *Provider) serveJWKS(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := map[string]any{"kid": p.kid, "use": "sig", "alg": p.alg}
	switch pub := p.key.Public().(type) {
	case *rsa.PublicKey:
		k["kty"], k["n"], k["e"] = "RSA", b64(pub.N.Bytes()), b64(big.NewInt(int64(pub.E)).Bytes())
	case *ecdsa.PublicKey:
		b, _ := pub.Bytes()
		k["kty"], k["crv"], k["x"], k["y"] = "EC", "P-256", b64(b[1:33]), b64(b[33:])
	case ed25519.PublicKey:
		k["kty"], k["crv"], k["x"] = "OKP", "Ed25519", b64(pub)
	}
	writeJSON(w, map[string]any{"keys": []any{map[string]any{"kty": "oct", "kid": "ignored"}, k}})
}

// Authorize plays the browser at the provider: it checks the request dashd
// built and returns the query the provider redirects back with.
func (p *Provider) Authorize(authURL string) (url.Values, error) {
	u, err := url.Parse(authURL)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	if q.Get("client_id") != p.ClientID || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" ||
		!strings.Contains(q.Get("scope"), "openid") {
		return nil, fmt.Errorf("bad authorization request: %s", u.RawQuery)
	}
	p.mu.Lock()
	code := b64([]byte(fmt.Sprintf("code-%d", time.Now().UnixNano())))
	p.codes[code] = grant{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), user: p.User}
	p.mu.Unlock()
	return url.Values{"code": {code}, "state": {q.Get("state")}}, nil
}

func (p *Provider) serveToken(w http.ResponseWriter, r *http.Request) {
	id, secret, _ := r.BasicAuth()
	id, _ = url.QueryUnescape(id)
	secret, _ = url.QueryUnescape(secret)
	if id != p.ClientID || secret != p.ClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	_ = r.ParseForm()
	p.mu.Lock()
	g, ok := p.codes[r.PostForm.Get("code")]
	delete(p.codes, r.PostForm.Get("code"))
	p.Tokens++
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || b64(sum[:]) != g.challenge || r.PostForm.Get("redirect_uri") != g.redirect {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	claims := map[string]any{
		"iss": p.Issuer, "aud": p.ClientID, "sub": g.user.Subject, "nonce": g.nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(), "name": g.user.Name,
	}
	if !p.EmailInUserinfoOnly {
		claims["email"], claims["email_verified"] = g.user.Email, g.user.Verified
	}
	p.mu.Lock()
	for k, v := range p.Extra {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	p.mu.Unlock()
	writeJSON(w, map[string]any{"id_token": p.Sign(claims), "access_token": "at-" + g.user.Subject, "token_type": "Bearer"})
}

func (p *Provider) serveUserinfo(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	u := p.User
	p.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer at-"+u.Subject {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"sub": u.Subject, "email": u.Email, "email_verified": fmt.Sprint(u.Verified), "name": u.Name})
}

// Sign makes a JWT of claims with the current key.
func (p *Provider) Sign(claims map[string]any) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.signWith(p.alg, p.kid, p.key, claims)
}

// SignAs makes a JWT with a header alg that may not fit the key, for tests
// of refusal.
func (p *Provider) SignAs(alg string, claims map[string]any) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.signWith(alg, p.kid, p.key, claims)
}

func (p *Provider) signWith(alg, kid string, key crypto.Signer, claims map[string]any) string {
	hdr, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	body, _ := json.Marshal(claims)
	signing := b64(hdr) + "." + b64(body)
	var sig []byte
	h := sha256.Sum256([]byte(signing))
	switch k := key.(type) {
	case *rsa.PrivateKey:
		if alg == "PS256" {
			sig, _ = rsa.SignPSS(rand.Reader, k, crypto.SHA256, h[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		} else {
			sig, _ = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, h[:])
		}
	case *ecdsa.PrivateKey:
		r, s, _ := ecdsa.Sign(rand.Reader, k, h[:])
		sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, []byte(signing))
	}
	return signing + "." + b64(sig)
}
