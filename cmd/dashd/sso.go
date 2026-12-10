package main

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/tonym128/dashd/internal/oidc"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/web"
)

// ssoConfig builds single sign-on from the -oidc-* flags, or nil when
// -oidc-issuer is not set.
func ssoConfig(o options, st *store.Store) (*web.SSOConfig, error) {
	if o.oidcIssuer == "" {
		if o.oidcClientID != "" || o.oidcAdmins != "" || o.oidcAllowedDomains != "" {
			return nil, fmt.Errorf("-oidc-client-id, -oidc-admins and -oidc-allowed-domains need -oidc-issuer")
		}
		return nil, nil
	}
	if o.publicURL != "" {
		u, err := url.Parse(o.publicURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" {
			return nil, fmt.Errorf("-public-url must be an http(s) URL such as https://dashd.example.com")
		}
	}
	if o.oidcSessionTTL < 5*time.Minute {
		return nil, fmt.Errorf("-oidc-session-ttl must be at least 5m")
	}
	p, err := oidc.New(oidc.Config{Issuer: o.oidcIssuer, ClientID: o.oidcClientID, ClientSecret: o.oidcClientSecret})
	if err != nil {
		return nil, err
	}
	var admins []string
	for _, e := range splitList(o.oidcAdmins) {
		n := store.NormalizeEmail(e)
		if n == "" {
			return nil, fmt.Errorf("-oidc-admins: %q is not an email address", e)
		}
		admins = append(admins, n)
	}
	var domains []string
	for _, d := range splitList(o.oidcAllowedDomains) {
		d = strings.ToLower(strings.TrimPrefix(d, "@"))
		if !strings.Contains(d, ".") || strings.ContainsAny(d, "@/ ") {
			return nil, fmt.Errorf("-oidc-allowed-domains: %q is not a domain", d)
		}
		domains = append(domains, d)
	}
	return &web.SSOConfig{Provider: p, Users: st, Name: o.oidcName, PublicURL: o.publicURL,
		Admins: admins, AllowedDomains: domains, SessionTTL: o.oidcSessionTTL}, nil
}

// authSummary tells the admin view how sign-in is configured, naming the
// token flags in use but never their values.
func authSummary(o options, sso *web.SSOConfig) web.AuthSummary {
	var a web.AuthSummary
	for _, t := range []struct{ val, name string }{
		{o.authToken, "auth"}, {o.readToken, "read"}, {o.ingestToken, "ingest"}, {o.adminToken, "admin"},
	} {
		if t.val != "" {
			a.StaticTokens = append(a.StaticTokens, t.name)
		}
	}
	if o.machineTokensFile != "" {
		a.StaticTokens = append(a.StaticTokens, "machine tokens")
	}
	a.StaticAdmin = o.adminToken != "" || o.authToken != ""
	if sso != nil {
		a.SSO = &web.SSOSummary{Issuer: o.oidcIssuer, Name: sso.Name, Admins: sso.Admins,
			AllowedDomains: sso.AllowedDomains, SessionTTL: sso.SessionTTL.String()}
		if a.SSO.Admins == nil {
			a.SSO.Admins = []string{}
		}
		if a.SSO.AllowedDomains == nil {
			a.SSO.AllowedDomains = []string{}
		}
	}
	return a
}

// runUser manages who may sign in with single sign-on.
func runUser(ctx context.Context, o options, st *store.Store, out io.Writer) error {
	switch o.sub {
	case "list":
		users, err := st.Users(ctx)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			fmt.Fprintln(out, "No single sign-on users. Add one with: dashd user add -email alice@example.com -role admin")
			return nil
		}
		tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "EMAIL\tROLE\tDEVELOPER\tLAST SIGN-IN\tSESSIONS\tSTATE")
		for _, u := range users {
			last, state := "never", "active"
			if u.LastLogin > 0 {
				last = time.Unix(u.LastLogin, 0).Format("2006-01-02 15:04")
			}
			if u.Disabled {
				state = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", u.Email, u.Role, dash(u.Developer), last, u.Sessions, state)
		}
		return tw.Flush()
	case "add":
		email := store.NormalizeEmail(o.email)
		if email == "" {
			return fmt.Errorf("user add needs -email <address>")
		}
		role := store.UserRoleRead
		if o.roleSet {
			role = o.tokenRole
		}
		dev := o.developer
		if dev == "" {
			if u, ok, err := st.User(ctx, email); err == nil && ok {
				dev = u.Developer
			} else {
				dev = store.DeveloperForEmail(email)
			}
		}
		if err := st.SaveUser(store.User{Email: email, Role: role, Developer: dev, Disabled: o.disabled}); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s may sign in as %s", email, role)
		if dev != "" {
			fmt.Fprintf(out, ", developer %s", dev)
		}
		if o.disabled {
			fmt.Fprint(out, " (disabled)")
		}
		fmt.Fprintln(out, ".")
		return nil
	case "remove", "signout":
		email := store.NormalizeEmail(o.email)
		if email == "" {
			return fmt.Errorf("user %s needs -email <address>", o.sub)
		}
		if o.sub == "signout" {
			n, err := st.EndSessions(email)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Signed %s out of %d browser(s).\n", email, n)
			return nil
		}
		ok, err := st.DeleteUser(email)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no user %s", email)
		}
		fmt.Fprintf(out, "Removed %s and signed them out.\n", email)
		return nil
	}
	return fmt.Errorf("user needs one of: list, add, remove, signout")
}
