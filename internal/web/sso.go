package web

import (
	"context"
	"crypto/subtle"
	"html/template"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/oidc"
	"github.com/tonym128/dashd/internal/store"
)

// Single sign-on with an OpenID Connect provider.
//
// /auth/sso/login sends the browser to the provider with a fresh state,
// nonce and PKCE verifier, kept here (in memory: a restart only means
// signing in again) and tied to the browser by a short-lived cookie. The
// provider returns to /auth/sso/callback, where the code is exchanged, the
// ID token verified, and the person matched to an sso_user row. A signed-in
// browser holds a random session secret whose hash is in web_session, so an
// admin can sign anyone out, or disable them, with immediate effect.

// SSOConfig turns on single sign-on.
type SSOConfig struct {
	Provider *oidc.Provider
	Users    UserStore
	// Name labels the sign-in button ("Sign in with <Name>").
	Name string
	// PublicURL is the dashboard's external address, for the redirect URI
	// registered with the provider. Empty derives it from the request.
	PublicURL string
	// Admins are emails that are always admins (-oidc-admins), created on
	// first sign-in: how the first admin gets in.
	Admins []string
	// AllowedDomains lets anyone with a verified email at one of these
	// domains sign in as a read-only user without being added first.
	AllowedDomains []string
	// SessionTTL is how long a sign-in lasts.
	SessionTTL time.Duration
}

// UserStore is where single sign-on users and sessions are kept;
// *store.Store is one.
type UserStore interface {
	User(ctx context.Context, email string) (store.User, bool, error)
	SaveUser(u store.User) error
	RecordLogin(email, subject, name string) error
	CreateSession(email string, ttl time.Duration) (string, error)
	LookupSession(ctx context.Context, secret string) (store.User, bool, error)
	EndSession(secret string) error
}

const (
	ssoLoginPath    = "/auth/sso/login"
	ssoCallbackPath = "/auth/sso/callback"
	ssoStateCookie  = "dashd_sso_state"
	ssoCookiePrefix = "sso."
)

type pendingLogin struct {
	login    oidc.Login
	next     string
	redirect string
	expires  time.Time
}

type ssoState struct {
	mu      sync.Mutex
	pending map[string]pendingLogin
}

func (s *ssoState) put(p pendingLogin) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		s.pending = map[string]pendingLogin{}
	}
	now := time.Now()
	if len(s.pending) >= 1000 {
		for k, v := range s.pending {
			if now.After(v.expires) {
				delete(s.pending, k)
			}
		}
		if len(s.pending) >= 1000 {
			return false
		}
	}
	s.pending[p.login.State] = p
	return true
}

// take removes and returns a pending login: each state is good once.
func (s *ssoState) take(state string) (pendingLogin, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.pending[state]
	delete(s.pending, state)
	if !ok || time.Now().After(p.expires) {
		return pendingLogin{}, false
	}
	return p, true
}

func (a *authHandler) redirectURI(r *http.Request) string {
	if a.cfg.SSO.PublicURL != "" {
		return strings.TrimSuffix(a.cfg.SSO.PublicURL, "/") + ssoCallbackPath
	}
	scheme := "http"
	if isSecureRequest(r, a.cfg.TrustProxy) {
		scheme = "https"
	}
	return scheme + "://" + r.Host + ssoCallbackPath
}

func (a *authHandler) serveSSOLogin(w http.ResponseWriter, r *http.Request) {
	setLoginHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	next := safeNext(r.FormValue("next"))
	ip := clientIP(r, a.cfg.TrustProxy)
	if !a.loginLimiter.allow(ip, time.Now()) {
		a.renderLogin(w, http.StatusTooManyRequests, "Too many attempts. Wait a minute and try again.", next)
		return
	}
	redirect := a.redirectURI(r)
	l, err := a.cfg.SSO.Provider.Start(r.Context(), redirect)
	if err != nil {
		a.cfg.Log.Warn("single sign-on unavailable", "error", err)
		a.renderLogin(w, http.StatusBadGateway, "Single sign-on is unavailable right now. Try again shortly, or use a token.", next)
		return
	}
	if !a.sso.put(pendingLogin{login: l, next: next, redirect: redirect, expires: time.Now().Add(10 * time.Minute)}) {
		a.renderLogin(w, http.StatusServiceUnavailable, "Too many sign-ins in progress. Try again shortly.", next)
		return
	}
	// Lax, not Strict: the provider's redirect back is a cross-site
	// navigation, and a Strict cookie would not come with it.
	http.SetCookie(w, &http.Cookie{Name: ssoStateCookie, Value: l.State, Path: "/auth/sso/", MaxAge: 600,
		HttpOnly: true, Secure: isSecureRequest(r, a.cfg.TrustProxy), SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, l.URL, http.StatusSeeOther)
}

func (a *authHandler) serveSSOCallback(w http.ResponseWriter, r *http.Request) {
	setLoginHeaders(w)
	http.SetCookie(w, &http.Cookie{Name: ssoStateCookie, Value: "", Path: "/auth/sso/", MaxAge: -1,
		HttpOnly: true, Secure: isSecureRequest(r, a.cfg.TrustProxy), SameSite: http.SameSiteLaxMode})
	q := r.URL.Query()
	state := q.Get("state")
	c, err := r.Cookie(ssoStateCookie)
	// The state must be the one this browser started with, or a hostile
	// page could sign the browser in as the attacker.
	if state == "" || err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		a.renderLogin(w, http.StatusBadRequest, "That sign-in link has expired or came from another browser. Sign in again.", "/")
		return
	}
	p, ok := a.sso.take(state)
	if !ok {
		a.renderLogin(w, http.StatusBadRequest, "That sign-in has expired. Sign in again.", "/")
		return
	}
	if e := q.Get("error"); e != "" {
		a.cfg.Log.Info("single sign-on refused by the provider", "error", e, "description", q.Get("error_description"))
		a.renderLogin(w, http.StatusUnauthorized, "The sign-in was cancelled or refused.", p.next)
		return
	}
	claims, err := a.cfg.SSO.Provider.Finish(r.Context(), p.login, q.Get("code"), p.redirect)
	if err != nil {
		a.cfg.Log.Warn("single sign-on failed", "error", err)
		a.renderLogin(w, http.StatusUnauthorized, "Single sign-on failed. Try again, or ask an admin to check the server log.", p.next)
		return
	}
	user, msg := a.ssoUser(r.Context(), claims)
	if msg != "" {
		a.cfg.Log.Warn("single sign-on refused", "email", claims.Email, "reason", msg)
		a.renderLogin(w, http.StatusForbidden, msg, p.next)
		return
	}
	secret, err := a.cfg.SSO.Users.CreateSession(user.Email, a.cfg.SSO.SessionTTL)
	if err != nil {
		a.cfg.Log.Error("could not create a session", "error", err)
		a.renderLogin(w, http.StatusInternalServerError, "Could not sign you in. Try again.", p.next)
		return
	}
	a.cfg.Log.Info("signed in with single sign-on", "email", user.Email, "role", user.Role)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: ssoCookiePrefix + secret, Path: "/",
		MaxAge: int(a.cfg.SSO.SessionTTL.Seconds()), HttpOnly: true,
		Secure: isSecureRequest(r, a.cfg.TrustProxy), SameSite: http.SameSiteStrictMode})
	// A page rather than a redirect: the browser arrived here from the
	// provider's site, and some browsers would not send the new Strict
	// cookie on a redirect that is part of that cross-site navigation.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = ssoDoneTmpl.Execute(w, p.next)
}

// ssoUser decides who a verified identity signs in as, or why they may not.
func (a *authHandler) ssoUser(ctx context.Context, c oidc.Claims) (store.User, string) {
	email := store.NormalizeEmail(c.Email)
	if email == "" {
		return store.User{}, "Your account has no email address dashd can use."
	}
	if !c.EmailVerified {
		return store.User{}, "Your email address is not verified with the sign-in provider."
	}
	cfg := a.cfg.SSO
	isAdmin := slices.ContainsFunc(cfg.Admins, func(e string) bool { return strings.EqualFold(e, email) })
	u, found, err := cfg.Users.User(ctx, email)
	if err != nil {
		a.cfg.Log.Error("could not read users", "error", err)
		return store.User{}, "Could not sign you in. Try again."
	}
	if found {
		if u.Disabled {
			return store.User{}, "Your access to this dashboard has been turned off. Ask an admin."
		}
		if u.Subject != "" && u.Subject != c.Subject {
			return store.User{}, "A different account already signed in with " + email + ". Ask an admin to reset it."
		}
		// -oidc-admins is the authority for who is an admin, so the server's
		// operator can always get back in.
		if isAdmin && u.Role != store.UserRoleAdmin {
			u.Role = store.UserRoleAdmin
			if err := cfg.Users.SaveUser(u); err != nil {
				return store.User{}, "Could not sign you in. Try again."
			}
		}
	} else {
		domain := email[strings.LastIndex(email, "@")+1:]
		switch {
		case isAdmin:
			u = store.User{Email: email, Role: store.UserRoleAdmin, Developer: store.DeveloperForEmail(email)}
		case slices.ContainsFunc(cfg.AllowedDomains, func(d string) bool { return strings.EqualFold(d, domain) }):
			u = store.User{Email: email, Role: store.UserRoleRead, Developer: store.DeveloperForEmail(email)}
		default:
			return store.User{}, "You are not set up for this dashboard. Ask an admin to add " + email + "."
		}
		u.Name = c.Name
		if err := cfg.Users.SaveUser(u); err != nil {
			a.cfg.Log.Error("could not add user", "error", err)
			return store.User{}, "Could not sign you in. Try again."
		}
	}
	if err := cfg.Users.RecordLogin(email, c.Subject, c.Name); err != nil {
		a.cfg.Log.Warn("could not record sign-in", "error", err)
	}
	return u, ""
}

func (a *authHandler) identityForSession(ctx context.Context, secret string) identity {
	if a.cfg.SSO == nil {
		return identity{}
	}
	u, ok, err := a.cfg.SSO.Users.LookupSession(ctx, secret)
	if err != nil {
		a.cfg.Log.Warn("could not look up a session", "error", err)
		return identity{}
	}
	if !ok {
		return identity{}
	}
	id := identity{developer: u.Developer, user: u.Email}
	switch u.Role {
	case store.UserRoleAdmin:
		id.role = RoleAdmin
	case store.UserRoleRead:
		id.role = RoleRead
	}
	return id
}

func setLoginHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src "+loginStyleHash+"; img-src 'self'; manifest-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
}

var ssoDoneTmpl = template.Must(template.New("sso-done").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta http-equiv="refresh" content="0;url={{.}}">
<title>Signed in · dashd</title></head>
<body><p>Signed in. <a href="{{.}}">Continue to the dashboard</a>.</p></body></html>`))
