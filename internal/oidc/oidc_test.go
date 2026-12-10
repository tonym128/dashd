package oidc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/oidc/oidctest"
)

const redirect = "https://dashd.example/auth/sso/callback"

func provider(t *testing.T, alg string) (*oidctest.Provider, *Provider) {
	t.Helper()
	fake := oidctest.New(alg)
	t.Cleanup(fake.Close)
	p, err := New(Config{Issuer: fake.Issuer, ClientID: fake.ClientID, ClientSecret: fake.ClientSecret})
	if err != nil {
		t.Fatal(err)
	}
	return fake, p
}

func signIn(t *testing.T, fake *oidctest.Provider, p *Provider) (Claims, error) {
	t.Helper()
	ctx := context.Background()
	l, err := p.Start(ctx, redirect)
	if err != nil {
		t.Fatal(err)
	}
	back, err := fake.Authorize(l.URL)
	if err != nil {
		t.Fatal(err)
	}
	if back.Get("state") != l.State {
		t.Fatal("state not returned")
	}
	return p.Finish(ctx, l, back.Get("code"), redirect)
}

func TestSignInEveryAlgorithm(t *testing.T) {
	for _, alg := range []string{"RS256", "PS256", "ES256", "EdDSA"} {
		t.Run(alg, func(t *testing.T) {
			fake, p := provider(t, alg)
			c, err := signIn(t, fake, p)
			if err != nil {
				t.Fatal(err)
			}
			if c.Subject != "sub-1" || c.Email != "alice@example.com" || !c.EmailVerified || c.Name != "Alice" {
				t.Errorf("claims = %+v", c)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	now := time.Now()
	for name, extra := range map[string]map[string]any{
		"wrong audience": {"aud": "someone-else"},
		"wrong issuer":   {"iss": "https://evil.example"},
		"expired":        {"exp": now.Add(-time.Hour).Unix()},
		"future":         {"iat": now.Add(time.Hour).Unix()},
		"no nonce":       {"nonce": nil},
		"wrong nonce":    {"nonce": "replayed"},
		"no subject":     {"sub": ""},
		"other azp":      {"aud": []string{"dashd-test", "x"}, "azp": "x"},
		"no expiry":      {"exp": nil},
	} {
		t.Run(name, func(t *testing.T) {
			fake, p := provider(t, "RS256")
			fake.Extra = extra
			if c, err := signIn(t, fake, p); err == nil {
				t.Errorf("accepted: %+v", c)
			}
		})
	}
	t.Run("array audience", func(t *testing.T) {
		fake, p := provider(t, "RS256")
		fake.Extra = map[string]any{"aud": []string{"x", "dashd-test"}, "azp": "dashd-test"}
		if _, err := signIn(t, fake, p); err != nil {
			t.Error(err)
		}
	})
}

func TestVerifyRejectsForgedTokens(t *testing.T) {
	fake, p := provider(t, "RS256")
	ctx := context.Background()
	claims := map[string]any{"iss": fake.Issuer, "aud": fake.ClientID, "sub": "s", "nonce": "n",
		"exp": time.Now().Add(time.Hour).Unix()}
	good := fake.Sign(claims)
	if _, err := p.Verify(ctx, good, "n"); err != nil {
		t.Fatalf("good token: %v", err)
	}
	parts := strings.Split(good, ".")
	for name, tok := range map[string]string{
		"none":            fake.SignAs("none", claims),
		"hmac":            fake.SignAs("HS256", claims),
		"es with rsa key": fake.SignAs("ES256", claims),
		"tampered":        parts[0] + "." + strings.TrimSuffix(parts[1], "Q") + "x." + parts[2],
		"no signature":    parts[0] + "." + parts[1] + ".",
		"two parts":       parts[0] + "." + parts[1],
		"bad header":      "!!." + parts[1] + "." + parts[2],
	} {
		if _, err := p.Verify(ctx, tok, "n"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A rotated key is fetched when a token names a kid not yet seen.
	fake.SetKey("ES256")
	time.Sleep(0)
	p.mu.Lock()
	p.keysAt = time.Now().Add(-time.Minute)
	p.mu.Unlock()
	if _, err := p.Verify(ctx, fake.Sign(claims), "n"); err != nil {
		t.Errorf("after rotation: %v", err)
	}
}

func TestUserinfoFallbackAndUnverified(t *testing.T) {
	fake, p := provider(t, "RS256")
	fake.EmailInUserinfoOnly = true
	c, err := signIn(t, fake, p)
	if err != nil || c.Email != "alice@example.com" || !c.EmailVerified {
		t.Fatalf("userinfo: %+v %v", c, err)
	}
	fake.EmailInUserinfoOnly = false
	fake.User.Verified = false
	if c, err := signIn(t, fake, p); err != nil || c.EmailVerified {
		t.Errorf("unverified email: %+v %v", c, err)
	}
}

func TestTokenExchangeFailures(t *testing.T) {
	fake, p := provider(t, "RS256")
	ctx := context.Background()
	l, _ := p.Start(ctx, redirect)
	back, _ := fake.Authorize(l.URL)
	// A wrong verifier (another sign-in's) fails PKCE.
	other, _ := p.Start(ctx, redirect)
	l2 := l
	l2.Verifier = other.Verifier
	if _, err := p.Finish(ctx, l2, back.Get("code"), redirect); err == nil {
		t.Error("PKCE mismatch accepted")
	}
	// The code was spent by that attempt.
	if _, err := p.Finish(ctx, l, back.Get("code"), redirect); err == nil {
		t.Error("code reused")
	}
	bad, _ := New(Config{Issuer: fake.Issuer, ClientID: fake.ClientID, ClientSecret: "wrong"})
	l, _ = bad.Start(ctx, redirect)
	back, _ = fake.Authorize(l.URL)
	if _, err := bad.Finish(ctx, l, back.Get("code"), redirect); err == nil || !strings.Contains(err.Error(), "invalid_client") {
		t.Errorf("bad secret: %v", err)
	}
}

func TestConfigAndDiscovery(t *testing.T) {
	for _, c := range []Config{
		{Issuer: "http://idp.example", ClientID: "x"},
		{Issuer: "not a url", ClientID: "x"},
		{Issuer: "https://idp.example"},
	} {
		if _, err := New(c); err == nil {
			t.Errorf("New(%+v) accepted", c)
		}
	}
	fake := oidctest.New("RS256")
	defer fake.Close()
	// An issuer that differs from what discovery reports is refused.
	p, err := New(Config{Issuer: fake.Issuer + "/", ClientID: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Start(context.Background(), redirect); err == nil {
		t.Error("issuer mismatch accepted")
	}
	if _, err := p.Start(context.Background(), redirect); err == nil || !strings.Contains(err.Error(), "recently") {
		t.Errorf("retry not throttled: %v", err)
	}
	if p.Issuer() != fake.Issuer+"/" {
		t.Error("Issuer()")
	}
	down, _ := New(Config{Issuer: "http://127.0.0.1:1", ClientID: "x"})
	if _, err := down.Start(context.Background(), redirect); err == nil {
		t.Error("unreachable provider accepted")
	}
}
