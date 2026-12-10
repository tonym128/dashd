package oidctest

import (
	"context"
	"testing"

	"github.com/tonym128/dashd/internal/oidc"
)

func TestFakeProviderSignsIn(t *testing.T) {
	for _, alg := range []string{"RS256", "ES256", "EdDSA", "PS256"} {
		fake := New(alg)
		p, err := oidc.New(oidc.Config{Issuer: fake.Issuer, ClientID: fake.ClientID, ClientSecret: fake.ClientSecret})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		l, err := p.Start(ctx, "http://localhost/cb")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fake.Authorize("::bad"); err == nil {
			t.Error("bad URL authorized")
		}
		if _, err := fake.Authorize(fake.Issuer + "/authorize?client_id=other"); err == nil {
			t.Error("bad request authorized")
		}
		fake.EmailInUserinfoOnly = alg == "EdDSA"
		fake.Extra = map[string]any{"extra": "x", "name": nil}
		back, err := fake.Authorize(l.URL)
		if err != nil {
			t.Fatal(err)
		}
		c, err := p.Finish(ctx, l, back.Get("code"), "http://localhost/cb")
		if err != nil || c.Email != fake.User.Email {
			t.Errorf("%s: %+v %v", alg, c, err)
		}
		if fake.Tokens != 1 {
			t.Errorf("tokens = %d", fake.Tokens)
		}
		fake.Close()
	}
}
