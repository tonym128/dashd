package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tonym128/dashd/internal/store"
)

// Role is what an authenticated request is allowed to do.
type Role int

const (
	RoleNone Role = iota
	// RoleIngest may POST /api/ingest and GET /api/models, nothing else. It is
	// what a push agent on a laptop should hold, so a stolen laptop exposes the
	// ability to add data, not to read everyone's.
	RoleIngest
	// RoleRead may read the dashboard, JSON APIs, read-only SQL query and MCP,
	// nothing else. It cannot ingest data or run admin actions, making it safe
	// to hand to LLMs, scripts and external services.
	RoleRead
	// RoleUI may read the dashboard and its JSON APIs, and ingest.
	RoleUI
	// RoleAdmin may additionally run state-changing maintenance: reprice,
	// prune, forget a session, rename a machine.
	RoleAdmin
)

// AuthConfig configures WithAuthConfig.
type AuthConfig struct {
	// UIToken protects the dashboard. Empty leaves the dashboard open.
	UIToken string
	// ReadToken is a read-only token for the dashboard, read APIs, /api/query
	// and /mcp. It cannot ingest or run admin actions.
	ReadToken string
	// IngestToken is a write-only token for /api/ingest and /api/models.
	IngestToken string
	// AdminToken, when set, is required for admin routes. When empty the UI
	// token (if any) also grants admin.
	AdminToken string
	// MachineTokens maps a write-only ingest token to the one machine it may
	// push as. A request authenticated this way has its machine forced to the
	// bound name, so one laptop cannot overwrite another's sessions.
	MachineTokens map[string]string
	// TrustProxy uses the first X-Forwarded-For address as the client IP for
	// rate limiting and logging. Only enable behind a proxy you control.
	TrustProxy bool
	Log        *slog.Logger
	// Tokens, when set, also accepts the tokens `dashd token create` issued
	// into the database, each with a role and optionally a developer and a
	// machine. They are looked up on use, so one issued or revoked while the
	// server runs takes effect without a restart.
	Tokens TokenStore
	// SSO, when set, offers single sign-on with an OpenID Connect provider,
	// and protects the dashboard.
	SSO *SSOConfig
	// DefaultDeveloper is who someone signed in with the server's own tokens
	// (-auth-token, -read-token, -admin-token), or using an unprotected
	// server, is: they see that developer's figures as their own. It never
	// decides who pushed usage belongs to; Server.DefaultDeveloper does that.
	DefaultDeveloper string
}

// TokenStore is where issued tokens are kept; *store.Store is one.
type TokenStore interface {
	LookupToken(ctx context.Context, hash string) (store.Token, bool, error)
	TokenHash(ctx context.Context, id string) (store.Token, string, bool, error)
	TokenCounts(ctx context.Context) (map[string]int, error)
}

func (c AuthConfig) any() bool {
	return c.UIToken != "" || c.ReadToken != "" || c.IngestToken != "" || c.AdminToken != "" || len(c.MachineTokens) > 0
}

// staticUI reports whether a static token protects the dashboard.
func (c AuthConfig) staticUI() bool {
	return c.UIToken != "" || c.ReadToken != "" || c.AdminToken != ""
}

// WithAuth requires a bearer token on every request except /healthz.
//
// It returns next completely untouched when token is empty, which is the
// default. That is the whole contract for the common case: a user on localhost
// should not be able to detect this handler is in the path at all.
func WithAuth(token string, log *slog.Logger, next http.Handler) http.Handler {
	return WithAuthConfig(AuthConfig{UIToken: token, Log: log}, next)
}

// WithSplitAuth requires uiToken on dashboard routes and either ingestToken or
// uiToken on /api/ingest and /api/models. /healthz stays unauthenticated.
func WithSplitAuth(uiToken, ingestToken string, log *slog.Logger, next http.Handler) http.Handler {
	return WithAuthConfig(AuthConfig{UIToken: uiToken, IngestToken: ingestToken, Log: log}, next)
}

// WithAuthConfig wraps next with token, cookie and role checks.
func WithAuthConfig(cfg AuthConfig, next http.Handler) http.Handler {
	if !cfg.any() && cfg.Tokens == nil && cfg.SSO == nil {
		return next
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.SSO != nil && cfg.SSO.SessionTTL <= 0 {
		cfg.SSO.SessionTTL = 7 * 24 * time.Hour
	}
	return &authHandler{
		cfg:          cfg,
		next:         next,
		loginLimiter: rateLimiter{rate: 0.2, burst: 10},
		failLog:      throttledLog{every: time.Minute},
	}
}

type authHandler struct {
	cfg          AuthConfig
	next         http.Handler
	loginLimiter rateLimiter
	failLog      throttledLog
	sso          ssoState

	// counts caches how many issued tokens of each role are live, which
	// decides whether a route is protected at all.
	countsMu sync.Mutex
	counts   map[string]int
	countsAt time.Time
}

// tokenCounts is the live issued-token count by role, cached for a few
// seconds: it is read on every request.
func (a *authHandler) tokenCounts(ctx context.Context) map[string]int {
	if a.cfg.Tokens == nil {
		return nil
	}
	a.countsMu.Lock()
	defer a.countsMu.Unlock()
	if a.counts != nil && time.Since(a.countsAt) < 5*time.Second {
		return a.counts
	}
	c, err := a.cfg.Tokens.TokenCounts(ctx)
	if err != nil {
		// Fail closed: an unreadable token table protects every route
		// rather than opening it.
		a.cfg.Log.Warn("could not count issued tokens", "error", err)
		return map[string]int{store.TokenRoleAdmin: 1, store.TokenRoleRead: 1, store.TokenRoleIngest: 1}
	}
	a.counts, a.countsAt = c, time.Now()
	return c
}

// resetCounts forgets the cached counts; tests issue tokens mid-run.
func (a *authHandler) resetCounts() {
	a.countsMu.Lock()
	a.counts = nil
	a.countsMu.Unlock()
}

// routeRole is the minimum role a path needs.
func routeRole(path string) Role {
	switch {
	case path == "/api/ingest" || path == "/api/models":
		return RoleIngest
	case isAdminPath(path):
		return RoleAdmin
	default:
		return RoleRead
	}
}

func isAdminPath(path string) bool {
	return path == "/api/reprice" || strings.HasPrefix(path, "/api/admin/")
}

// roleAllows reports whether a request holding `have` satisfies a route needing
// `need`. RoleIngest and RoleRead are intentionally disjoint: an ingest token
// cannot read dashboard data (except /api/models), and a read token cannot
// ingest data or run admin actions.
func roleAllows(have, need Role, path string) bool {
	switch need {
	case RoleNone:
		return true
	case RoleIngest:
		if path == "/api/models" && have == RoleRead {
			return true
		}
		return have == RoleIngest || have >= RoleUI
	case RoleRead:
		return have >= RoleRead
	case RoleUI:
		return have >= RoleUI
	case RoleAdmin:
		return have >= RoleAdmin
	default:
		return false
	}
}

// required reports the role a route needs given what is configured. A route
// whose protecting token is not configured is open, which keeps the historical
// behaviour: -ingest-token alone protects ingest and leaves the UI open.
func (a *authHandler) required(ctx context.Context, path string) Role {
	need := routeRole(path)
	counts := a.tokenCounts(ctx)
	issuedUI := counts[store.TokenRoleRead]+counts[store.TokenRoleAdmin] > 0 || a.cfg.SSO != nil
	switch need {
	case RoleIngest:
		if !a.cfg.any() && len(counts) == 0 {
			return RoleNone
		}
	case RoleRead, RoleUI:
		if !a.cfg.staticUI() && !issuedUI {
			return RoleNone
		}
	case RoleAdmin:
		if !a.cfg.staticUI() && !issuedUI {
			// No token protects admin routes; the server's loopback rule
			// (see adminAllowed) decides instead.
			return RoleNone
		}
	}
	return need
}

// unprotected reports whether no token of any kind exists, in which case the
// handler steps aside entirely, as WithAuthConfig does for a server
// configured with none.
func (a *authHandler) unprotected(ctx context.Context) bool {
	return !a.cfg.any() && a.cfg.SSO == nil && len(a.tokenCounts(ctx)) == 0
}

func (a *authHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == eventsPath {
		r = a.withStreamCheck(r)
	}
	// /healthz stays open on purpose. A healthcheck is a process supervisor
	// asking whether the thing is up; making it carry a secret means the token
	// ends up in the container healthcheck command, in the compose file and in
	// every uptime monitor's config, which spreads it much further than the one
	// request it protects. It also returns only aggregate counts.
	if a.unprotected(r.Context()) {
		if a.cfg.DefaultDeveloper != "" {
			r = r.WithContext(context.WithValue(r.Context(), authCtxKey{},
				authInfo{open: true, viewAs: a.cfg.DefaultDeveloper}))
		}
		a.next.ServeHTTP(w, r)
		return
	}
	if _, ok := appFiles[r.URL.Path]; ok {
		// The web app manifest and its icons, which a browser fetches without
		// cookies. They are the same bytes for everyone; see appFiles.
		a.next.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/healthz":
		a.next.ServeHTTP(w, r)
		return
	case "/favicon.svg", "/favicon.ico":
		// The icon is public so the sign-in page can show it, without
		// disclosing usage to an unauthenticated caller. A caller that already
		// holds a read credential gets the live usage-coloured icon.
		if a.required(r.Context(), "/") == RoleNone {
			r = a.withAuthContext(r, identity{}, true)
		} else if id, _ := a.authenticate(r); roleAllows(id.role, RoleRead, "/") {
			r = a.withAuthContext(r, id, false)
		} else {
			r = r.WithContext(context.WithValue(r.Context(), authCtxKey{}, authInfo{role: RoleNone}))
		}
		a.next.ServeHTTP(w, r)
		return
	case "/login":
		a.serveLogin(w, r)
		return
	case "/logout":
		a.serveLogout(w, r)
		return
	case ssoLoginPath, ssoCallbackPath:
		if a.cfg.SSO == nil {
			http.NotFound(w, r)
		} else if r.URL.Path == ssoLoginPath {
			a.serveSSOLogin(w, r)
		} else {
			a.serveSSOCallback(w, r)
		}
		return
	}

	need := a.required(r.Context(), r.URL.Path)
	id, viaCookie := a.authenticate(r)
	role := id.role
	if need == RoleNone {
		a.next.ServeHTTP(w, a.withAuthContext(r, id, true))
		return
	}

	if !roleAllows(role, need, r.URL.Path) {
		a.reject(w, r, need)
		return
	}
	// A cookie rides along on every request the browser makes, including
	// ones a hostile page triggers, so a state-changing request authenticated
	// by cookie must also carry a header a cross-site form cannot set.
	if viaCookie && r.Method != http.MethodGet && r.Method != http.MethodHead &&
		r.Header.Get("X-Dashd-Request") == "" {
		http.Error(w, "missing X-Dashd-Request header", http.StatusForbidden)
		return
	}
	a.next.ServeHTTP(w, a.withAuthContext(r, id, false))
}

func (a *authHandler) reject(w http.ResponseWriter, r *http.Request, need Role) {
	ip := clientIP(r, a.cfg.TrustProxy)
	if a.failLog.allow(ip, time.Now()) {
		// Throttled to one line per address per minute: an endpoint on a
		// public interface is a thing bots find, and a line per attempt is a
		// way to fill the disk. Once a minute is enough to see it happening.
		a.cfg.Log.Warn("rejected unauthenticated request",
			"ip", ip, "method", r.Method, "path", r.URL.Path)
	}
	// A browser navigating to the dashboard gets the login form instead of a
	// bare 401, which is the only way a token-protected dashboard is usable
	// without a header-injecting proxy.
	if need >= RoleRead && r.Method == http.MethodGet && acceptsHTML(r) {
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="dashd"`)
	// A fixed body. Anything derived from the presented token — even
	// "token too short", which sounds helpful — turns the endpoint into an
	// oracle that reports how much of the guess was right.
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func acceptsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// identity is who a request proved itself to be.
type identity struct {
	role Role
	// machine pins an ingest token to the one machine it may push as.
	machine string
	// developer is the person an issued token belongs to: the only developer
	// it may push as, and the one whose figures it may always see.
	developer string
	// tokenID is the issued token used, for a cookie minted from it.
	tokenID string
	// user is the email of someone signed in with single sign-on.
	user string
}

// authenticate returns who the request proves to be, and whether the proof
// was a cookie.
func (a *authHandler) authenticate(r *http.Request) (identity, bool) {
	if tok := bearerToken(r); tok != "" {
		if id := a.identityForToken(r.Context(), tok); id.role > RoleNone {
			return id, false
		}
	}
	if c, err := r.Cookie(cookieName); err == nil {
		if id := a.identityForCookie(r.Context(), c.Value); id.role > RoleNone {
			return id, true
		}
	}
	return identity{}, false
}

func (a *authHandler) identityForToken(ctx context.Context, tok string) identity {
	if a.cfg.AdminToken != "" && constantTimeMatch(a.cfg.AdminToken, tok) {
		return identity{role: RoleAdmin}
	}
	if a.cfg.UIToken != "" && constantTimeMatch(a.cfg.UIToken, tok) {
		if a.cfg.AdminToken == "" {
			return identity{role: RoleAdmin}
		}
		return identity{role: RoleUI}
	}
	if a.cfg.ReadToken != "" && constantTimeMatch(a.cfg.ReadToken, tok) {
		return identity{role: RoleRead}
	}
	if a.cfg.IngestToken != "" && constantTimeMatch(a.cfg.IngestToken, tok) {
		return identity{role: RoleIngest}
	}
	// Every machine token is compared, matched or not, so the time taken
	// does not say which entry (if any) was close.
	matched := ""
	for t, m := range a.cfg.MachineTokens {
		if t != "" && constantTimeMatch(t, tok) {
			matched = m
		}
	}
	if matched != "" {
		return identity{role: RoleIngest, machine: matched}
	}
	return a.issuedIdentity(ctx, tok)
}

// issuedIdentity looks a token up among the issued ones. The lookup is by
// hash, an indexed equality on a value an attacker cannot choose to be close
// to a real one, so it leaks nothing a constant-time compare would hide.
func (a *authHandler) issuedIdentity(ctx context.Context, tok string) identity {
	if a.cfg.Tokens == nil || !strings.HasPrefix(tok, "dashd_") || len(tok) > 200 {
		return identity{}
	}
	t, ok, err := a.cfg.Tokens.LookupToken(ctx, store.HashToken(tok))
	if err != nil {
		a.cfg.Log.Warn("could not look up a token", "error", err)
		return identity{}
	}
	if !ok {
		return identity{}
	}
	return issuedRole(t)
}

func issuedRole(t store.Token) identity {
	id := identity{developer: t.Developer, machine: t.Machine, tokenID: t.ID}
	switch t.Role {
	case store.TokenRoleAdmin:
		id.role = RoleAdmin
	case store.TokenRoleRead:
		id.role = RoleRead
	case store.TokenRoleIngest:
		id.role = RoleIngest
	}
	return id
}

// ---------------------------------------------------------------- cookies

const cookieName = "dashd_auth"

// cookieValue is "<role>.<mac>", where the MAC is keyed by the token that
// grants the role. The server keeps no session state: rotating the token
// invalidates every cookie minted from it, which is what rotation should do.
//
// A cookie minted from an issued token is "tok.<id>.<mac>" instead, keyed by
// the token's stored hash, so revoking the token ends its cookies too.
func cookieValue(role Role, key string) string {
	name := "ui"
	switch role {
	case RoleAdmin:
		name = "admin"
	case RoleRead:
		name = "read"
	}
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("dashd-cookie-v1:" + name))
	return name + "." + hex.EncodeToString(m.Sum(nil))
}

func issuedCookieValue(id, hash string) string {
	m := hmac.New(sha256.New, []byte(hash))
	m.Write([]byte("dashd-cookie-v1:tok:" + id))
	return "tok." + id + "." + hex.EncodeToString(m.Sum(nil))
}

func (a *authHandler) identityForCookie(ctx context.Context, v string) identity {
	if secret, ok := strings.CutPrefix(v, ssoCookiePrefix); ok {
		return a.identityForSession(ctx, secret)
	}
	if rest, ok := strings.CutPrefix(v, "tok."); ok {
		id, _, ok := strings.Cut(rest, ".")
		if !ok || a.cfg.Tokens == nil || len(id) > 64 {
			return identity{}
		}
		t, hash, found, err := a.cfg.Tokens.TokenHash(ctx, id)
		if err != nil || !found || !hmac.Equal([]byte(v), []byte(issuedCookieValue(id, hash))) {
			return identity{}
		}
		if t.Role == store.TokenRoleIngest {
			return identity{}
		}
		return issuedRole(t)
	}
	return identity{role: a.roleForCookie(v)}
}

func (a *authHandler) roleForCookie(v string) Role {
	name, _, ok := strings.Cut(v, ".")
	if !ok {
		return RoleNone
	}
	switch name {
	case "admin":
		key := a.cfg.AdminToken
		if key == "" {
			key = a.cfg.UIToken
		}
		if key != "" && hmac.Equal([]byte(v), []byte(cookieValue(RoleAdmin, key))) {
			return RoleAdmin
		}
	case "ui":
		if a.cfg.UIToken != "" && hmac.Equal([]byte(v), []byte(cookieValue(RoleUI, a.cfg.UIToken))) {
			return RoleUI
		}
	case "read":
		if a.cfg.ReadToken != "" && hmac.Equal([]byte(v), []byte(cookieValue(RoleRead, a.cfg.ReadToken))) {
			return RoleRead
		}
	}
	return RoleNone
}

func isSecureRequest(r *http.Request, trustProxy bool) bool {
	if r.TLS != nil {
		return true
	}
	return trustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// loginCSS is the sign-in page's whole stylesheet. Its hash, not
// 'unsafe-inline', is what the page's CSP allows, so it is kept byte for byte
// in one constant that both the page and the hash are made from.
const loginCSS = `:root{color-scheme:light dark;--bg:#0f1115;--card:#171a21;--text:#e6e8ee;--muted:#9aa3b2;--accent:#5b8def;--err:#f87171}
@media (prefers-color-scheme: light){:root{--bg:#f5f6f8;--card:#fff;--text:#14171f;--muted:#5b6475}}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:15px/1.5 system-ui,sans-serif;padding:16px}
form{background:var(--card);padding:28px;border-radius:12px;width:100%;max-width:360px;box-shadow:0 4px 24px rgba(0,0,0,.2)}
h1{font-size:20px;margin:0 0 4px}p{color:var(--muted);margin:0 0 18px;font-size:14px}
label{display:block;font-size:13px;margin-bottom:6px}
input{box-sizing:border-box;width:100%;padding:10px 12px;border-radius:8px;border:1px solid #3a4150;background:transparent;color:inherit;font:inherit}
button{margin-top:16px;width:100%;padding:10px;border:0;border-radius:8px;background:var(--accent);color:#fff;font:inherit;cursor:pointer}
.err{color:var(--err);font-size:14px;margin-bottom:12px}
.sso{display:block;text-align:center;margin:12px 0 4px;padding:10px;border-radius:8px;background:var(--accent);color:#fff;text-decoration:none}
.or{text-align:center;margin:12px 0}
`

// loginStyleHash is loginCSS's CSP source expression.
var loginStyleHash = func() string {
	sum := sha256.Sum256([]byte(loginCSS))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}()

var loginTmpl = template.Must(template.New("login").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Sign in · dashd</title>
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="manifest" href="/manifest.webmanifest" crossorigin="use-credentials">
<link rel="apple-touch-icon" href="/apple-touch-icon.png">
<meta name="theme-color" media="(prefers-color-scheme: light)" content="#f5f6f8">
<meta name="theme-color" content="#0f1115">
<style>` + loginCSS + `</style></head><body>
<form method="post" action="/login">
<h1>dashd</h1>
{{if .Error}}<div class="err" role="alert">{{.Error}}</div>{{end}}
{{if .SSO}}<a class="sso" href="/auth/sso/login?next={{.Next}}">Sign in with {{.SSO}}</a>
<p class="or">or use a token</p>{{else}}<p>Enter the dashboard token to continue.</p>{{end}}
<label for="token">Token</label>
<input id="token" name="token" type="password" autocomplete="current-password" required autofocus>
<input type="hidden" name="next" value="{{.Next}}">
<button type="submit">Sign in</button>
</form></body></html>`))

func (a *authHandler) renderLogin(w http.ResponseWriter, code int, msg, next string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	sso := ""
	if a.cfg.SSO != nil {
		sso = a.cfg.SSO.Name
	}
	_ = loginTmpl.Execute(w, map[string]string{"Error": msg, "Next": next, "SSO": sso})
}

func (a *authHandler) serveLogin(w http.ResponseWriter, r *http.Request) {
	setLoginHeaders(w)
	next := safeNext(r.FormValue("next"))
	render := func(code int, msg string) { a.renderLogin(w, code, msg, next) }
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		render(http.StatusOK, "")
	case http.MethodPost:
		if !sameOrigin(r) {
			http.Error(w, "cross-origin login refused", http.StatusForbidden)
			return
		}
		ip := clientIP(r, a.cfg.TrustProxy)
		if !a.loginLimiter.allow(ip, time.Now()) {
			render(http.StatusTooManyRequests, "Too many attempts. Wait a minute and try again.")
			return
		}
		id := a.identityForToken(r.Context(), strings.TrimSpace(r.PostFormValue("token")))
		role := id.role
		if role < RoleRead {
			if a.failLog.allow("login:"+ip, time.Now()) {
				a.cfg.Log.Warn("failed dashboard login", "ip", ip)
			}
			render(http.StatusUnauthorized, "That token is not valid.")
			return
		}
		value := ""
		if id.tokenID != "" {
			_, hash, found, err := a.cfg.Tokens.TokenHash(r.Context(), id.tokenID)
			if err != nil || !found {
				render(http.StatusUnauthorized, "That token is not valid.")
				return
			}
			value = issuedCookieValue(id.tokenID, hash)
		} else {
			key := a.cfg.UIToken
			switch {
			case role == RoleAdmin && a.cfg.AdminToken != "":
				key = a.cfg.AdminToken
			case role == RoleRead:
				key = a.cfg.ReadToken
			}
			value = cookieValue(role, key)
		}
		http.SetCookie(w, &http.Cookie{
			Name:     cookieName,
			Value:    value,
			Path:     "/",
			MaxAge:   30 * 24 * 3600,
			HttpOnly: true,
			Secure:   isSecureRequest(r, a.cfg.TrustProxy),
			SameSite: http.SameSiteStrictMode,
		})
		http.Redirect(w, r, next, http.StatusSeeOther)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (a *authHandler) serveLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-origin logout refused", http.StatusForbidden)
		return
	}
	if c, err := r.Cookie(cookieName); err == nil && a.cfg.SSO != nil {
		if secret, ok := strings.CutPrefix(c.Value, ssoCookiePrefix); ok {
			if err := a.cfg.SSO.Users.EndSession(secret); err != nil {
				a.cfg.Log.Warn("could not end a session", "error", err)
			}
		}
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isSecureRequest(r, a.cfg.TrustProxy)})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// safeNext keeps the post-login redirect on this origin: a path, never a
// scheme-relative or absolute URL.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") {
		return "/"
	}
	return next
}

// ---------------------------------------------------------------- context

type authCtxKey struct{}

type authInfo struct {
	identity
	// open is true when no token protected the route, so loopback rules apply.
	open bool
	// viewAs is the developer a viewer who names nobody sees as themselves:
	// the server's -default-developer, for its own tokens.
	viewAs string
}

func withAuthContext(r *http.Request, id identity, open bool) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), authCtxKey{}, authInfo{identity: id, open: open}))
}

// withAuthContext adds the server's default developer for a viewer signed in
// with one of its own tokens: not an issued token or a single sign-on user,
// who are already someone or deliberately no one.
func (a *authHandler) withAuthContext(r *http.Request, id identity, open bool) *http.Request {
	info := authInfo{identity: id, open: open}
	if id.developer == "" && id.tokenID == "" && id.user == "" && id.role >= RoleRead {
		info.viewAs = a.cfg.DefaultDeveloper
	}
	return r.WithContext(context.WithValue(r.Context(), authCtxKey{}, info))
}

// BoundMachine returns the machine a machine-bound ingest token pins this
// request to, or "".
func BoundMachine(ctx context.Context) string {
	info, _ := ctx.Value(authCtxKey{}).(authInfo)
	return info.machine
}

// issuedToken reports whether the request was authenticated by a token
// `dashd token create` issued.
func issuedToken(ctx context.Context) bool {
	info, _ := ctx.Value(authCtxKey{}).(authInfo)
	return info.tokenID != ""
}

// BoundDeveloper returns the developer the request's issued token belongs
// to, or "".
func BoundDeveloper(ctx context.Context) string {
	info, _ := ctx.Value(authCtxKey{}).(authInfo)
	return info.developer
}

// Viewer is who is looking at usage figures, for the developer privacy
// rules: an admin sees every developer; anyone else sees themselves (when
// their token names them) and the developers who share.
type Viewer struct {
	Developer string
	Admin     bool
}

// ViewerFrom reads the viewer from a request's context. A request no token
// protected (a single-user server, or the stdio MCP server) is an admin: it
// is the setup that has always seen everything.
func ViewerFrom(ctx context.Context) Viewer {
	info, ok := ctx.Value(authCtxKey{}).(authInfo)
	dev := info.developer
	if dev == "" {
		dev = info.viewAs
	}
	if !ok || info.open {
		return Viewer{Developer: dev, Admin: true}
	}
	return Viewer{Developer: dev, Admin: info.role >= RoleAdmin}
}

// canReadUsage reports whether r may see live dashboard usage (such as the
// usage-coloured favicon). Unprotected servers and authenticated readers may;
// an unauthenticated request to a protected server (such as the sign-in page)
// may not.
func canReadUsage(r *http.Request) bool {
	info, ok := r.Context().Value(authCtxKey{}).(authInfo)
	return !ok || info.open || info.role >= RoleRead
}

// adminAllowed reports whether r may run an admin action. With a token
// configured the auth middleware has already enforced RoleAdmin. Without one,
// only a request from this machine may: an open dashboard on loopback is
// single-user by construction, and that is the only case where "no token"
// can safely mean "allowed to change data".
func adminAllowed(r *http.Request) bool {
	info, ok := r.Context().Value(authCtxKey{}).(authInfo)
	if ok && !info.open {
		return info.role >= RoleAdmin
	}
	return isLoopbackAddr(r.RemoteAddr)
}

func isLoopbackAddr(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ---------------------------------------------------------------- helpers

func constantTimeMatch(expected, presented string) bool {
	want := sha256.Sum256([]byte(expected))
	got := sha256.Sum256([]byte(presented))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

// bearerToken returns the token in an Authorization: Bearer header, or "".
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	// RFC 7235 says the scheme is case-insensitive.
	if len(h) >= len("bearer ") && strings.EqualFold(h[:len("bearer ")], "bearer ") {
		return strings.TrimSpace(h[len("bearer "):])
	}
	return ""
}

// clientIP is the address used for rate limiting and logs.
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			first, _, _ := strings.Cut(xff, ",")
			if ip := strings.TrimSpace(first); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// throttledLog allows one event per key per interval.
type throttledLog struct {
	every time.Duration
	mu    sync.Mutex
	last  map[string]time.Time
}

func (t *throttledLog) allow(key string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		t.last = map[string]time.Time{}
	}
	if len(t.last) > 4096 {
		for k, v := range t.last {
			if now.Sub(v) > t.every {
				delete(t.last, k)
			}
		}
	}
	if prev, ok := t.last[key]; ok && now.Sub(prev) < t.every {
		return false
	}
	t.last[key] = now
	return true
}
