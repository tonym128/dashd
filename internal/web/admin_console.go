package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"

	"github.com/tonym128/dashd/internal/store"
)

// The admin view: tokens, developers, single sign-on users and the server's
// own state, read from GET /api/admin/overview and changed through
// POST /api/admin/tokens, /api/admin/developers and /api/admin/users.
//
// Every change that could take away the last way in as an admin is refused:
// revoking the last admin token, demoting or disabling the last admin user,
// or issuing the first read token (which turns sign-in on) with no admin
// credential to sign in with.

// AuthSummary describes how the server is configured to authenticate, for
// the admin view. cmd/dashd fills it in.
type AuthSummary struct {
	// StaticTokens names the token flags that are set (never their values).
	StaticTokens []string `json:"static_tokens"`
	// StaticAdmin is true when a static token grants admin.
	StaticAdmin bool        `json:"static_admin"`
	SSO         *SSOSummary `json:"sso,omitempty"`
}

// SSOSummary is the single sign-on configuration an admin may see.
type SSOSummary struct {
	Issuer         string   `json:"issuer"`
	Name           string   `json:"name"`
	Admins         []string `json:"admins"`
	AllowedDomains []string `json:"allowed_domains"`
	SessionTTL     string   `json:"session_ttl"`
}

// adminWays counts the ways left to sign in as an admin, without the one a
// change is about to remove. A static admin token or -oidc-admins always
// leaves a way, so they count as many.
func (s *Server) adminWays(ctx context.Context) (int, error) {
	if s.Auth.StaticAdmin || s.Auth.SSO != nil && len(s.Auth.SSO.Admins) > 0 {
		return 1 << 20, nil
	}
	counts, err := s.store.TokenCounts(ctx)
	if err != nil {
		return 0, err
	}
	n := counts[store.TokenRoleAdmin]
	if s.Auth.SSO != nil {
		users, err := s.store.AdminUsers(ctx)
		if err != nil {
			return 0, err
		}
		n += users
	}
	return n, nil
}

const lockoutMessage = "that would leave no way to sign in as an admin: issue another admin token (or add another admin) first"

type meDoc struct {
	Role      string `json:"role"`
	Admin     bool   `json:"admin"`
	Developer string `json:"developer,omitempty"`
	Email     string `json:"email,omitempty"`
	Method    string `json:"method"`
}

// handleMeAPI serves GET /api/me: who this request is signed in as.
func (s *Server) handleMeAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, s.me(r))
}

func (s *Server) me(r *http.Request) meDoc {
	info, ok := r.Context().Value(authCtxKey{}).(authInfo)
	d := meDoc{Developer: info.developer, Email: info.user, Admin: adminAllowed(r)}
	switch {
	case !ok || info.open:
		d.Method, d.Role = "open", "read"
		if d.Admin {
			d.Role = "admin"
		}
		return d
	case info.user != "":
		d.Method = "sso"
	default:
		d.Method = "token"
	}
	d.Role = map[Role]string{RoleIngest: "ingest", RoleRead: "read", RoleUI: "ui", RoleAdmin: "admin"}[info.role]
	return d
}

type adminOverview struct {
	You    meDoc `json:"you"`
	Server struct {
		Version   string `json:"version"`
		Schema    int    `json:"schema"`
		DBBytes   int64  `json:"db_bytes"`
		StartedAt int64  `json:"started_at"`
		Ingest    bool   `json:"ingest"`
	} `json:"server"`
	Auth       AuthSummary       `json:"auth"`
	Tokens     []store.Token     `json:"tokens"`
	Developers []store.Developer `json:"developers"`
	Users      []store.User      `json:"users"`
}

// handleAdminOverview serves GET /api/admin/overview.
func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !adminAllowed(r) {
		http.Error(w, "admin access required", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	var d adminOverview
	d.You = s.me(r)
	d.Auth = s.Auth
	if d.Auth.StaticTokens == nil {
		d.Auth.StaticTokens = []string{}
	}
	d.Server.Version = s.Version
	d.Server.StartedAt = s.startedAt.Unix()
	d.Server.Ingest = s.IngestEnabled
	if s.store.Path != "" {
		if fi, err := os.Stat(s.store.Path); err == nil {
			d.Server.DBBytes = fi.Size()
		}
	}
	var err error
	if d.Server.Schema, err = s.store.SchemaVersion(); err == nil {
		if d.Tokens, err = s.store.Tokens(ctx); err == nil {
			if d.Developers, err = s.store.Developers(ctx); err == nil {
				d.Users, err = s.store.Users(ctx)
			}
		}
	}
	if err != nil {
		s.log.Error("admin overview failed", "error", err)
		http.Error(w, "could not read the database", http.StatusInternalServerError)
		return
	}
	if d.Tokens == nil {
		d.Tokens = []store.Token{}
	}
	if d.Developers == nil {
		d.Developers = []store.Developer{}
	}
	if d.Users == nil {
		d.Users = []store.User{}
	}
	writeJSON(w, d)
}

// adminChange is adminRequest with the reply an admin console wants: the
// server's reason as text on a refusal.
func (s *Server) adminChange(w http.ResponseWriter, r *http.Request, into any) bool {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return false
	}
	if !adminAllowed(r) {
		http.Error(w, "admin access required", http.StatusForbidden)
		return false
	}
	if !isJSON(r.Header.Get("Content-Type")) {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(into); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return false
	}
	return true
}

func (s *Server) actor(r *http.Request) string {
	m := s.me(r)
	if m.Email != "" {
		return m.Email
	}
	return m.Method + " " + clientIP(r, s.TrustProxy)
}

// handleAdminTokens serves POST /api/admin/tokens:
// {"action":"create","role":"ingest","developer":"alice","machine":"","label":""}
// returns the token once; {"action":"revoke","id":"tok_…"} revokes one.
func (s *Server) handleAdminTokens(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action    string `json:"action"`
		Role      string `json:"role"`
		Developer string `json:"developer"`
		Machine   string `json:"machine"`
		Label     string `json:"label"`
		ID        string `json:"id"`
	}
	if !s.adminChange(w, r, &req) {
		return
	}
	ctx := r.Context()
	switch req.Action {
	case "create":
		if req.Role == store.TokenRoleRead {
			// The first read token turns sign-in on; with no admin
			// credential, nobody could administer the server after.
			if n, err := s.adminWays(ctx); err != nil || n == 0 {
				http.Error(w, "issue an admin token first, and keep it: a read token turns on sign-in for the dashboard", http.StatusConflict)
				return
			}
		}
		if len(req.Label) > 200 {
			http.Error(w, "label too long", http.StatusBadRequest)
			return
		}
		if req.Machine != "" && !validMachine(req.Machine) {
			http.Error(w, "invalid machine name", http.StatusBadRequest)
			return
		}
		tok, secret, err := s.store.CreateToken(req.Role, req.Developer, req.Machine, req.Label)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.log.Info("admin issued a token", "by", s.actor(r), "id", tok.ID, "role", tok.Role, "developer", tok.Developer)
		writeJSON(w, map[string]any{"token": tok, "secret": secret})
	case "revoke":
		toks, err := s.store.Tokens(ctx)
		if err != nil {
			http.Error(w, "could not read tokens", http.StatusInternalServerError)
			return
		}
		for _, t := range toks {
			if t.ID == req.ID && t.RevokedAt == 0 && t.Role == store.TokenRoleAdmin {
				if n, err := s.adminWays(ctx); err != nil || n <= 1 {
					http.Error(w, lockoutMessage, http.StatusConflict)
					return
				}
			}
		}
		ok, err := s.store.RevokeToken(req.ID)
		if err != nil {
			http.Error(w, "could not revoke", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.Error(w, "no live token with that id", http.StatusNotFound)
			return
		}
		s.log.Info("admin revoked a token", "by", s.actor(r), "id", req.ID)
		writeJSON(w, map[string]any{"ok": true})
	default:
		http.Error(w, `action must be "create" or "revoke"`, http.StatusBadRequest)
	}
}

// handleAdminDevelopers serves POST /api/admin/developers
// {"name":"alice","share":true}: an admin setting whether a developer's
// usage is shared with the team.
func (s *Server) handleAdminDevelopers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Share bool   `json:"share"`
	}
	if !s.adminChange(w, r, &req) {
		return
	}
	if !store.ValidDeveloper(req.Name) {
		http.Error(w, "invalid developer name", http.StatusBadRequest)
		return
	}
	if err := s.store.SetSharing(req.Name, req.Share); err != nil {
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.log.Info("admin changed sharing", "by", s.actor(r), "developer", req.Name, "share", req.Share)
	s.bumpGeneration()
	writeJSON(w, map[string]any{"ok": true})
}

// handleAdminUsers serves POST /api/admin/users. Actions: "save" (add, or
// change role, developer and disabled), "delete", "signout" (end every
// session) and "reset" (accept the next provider account for the email).
func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action    string `json:"action"`
		Email     string `json:"email"`
		Role      string `json:"role"`
		Developer string `json:"developer"`
		Disabled  bool   `json:"disabled"`
	}
	if !s.adminChange(w, r, &req) {
		return
	}
	ctx := r.Context()
	email := store.NormalizeEmail(req.Email)
	if email == "" {
		http.Error(w, "a valid email address is required", http.StatusBadRequest)
		return
	}
	existing, found, err := s.store.User(ctx, email)
	if err != nil {
		http.Error(w, "could not read users", http.StatusInternalServerError)
		return
	}
	// Removing an enabled admin is checked against the ways left.
	removesAdmin := found && existing.Role == store.UserRoleAdmin && !existing.Disabled &&
		(req.Action == "delete" || req.Action == "save" && (req.Role != store.UserRoleAdmin || req.Disabled))
	if removesAdmin && s.Auth.SSO != nil {
		if n, err := s.adminWays(ctx); err != nil || n <= 1 {
			http.Error(w, lockoutMessage, http.StatusConflict)
			return
		}
	}
	switch req.Action {
	case "save":
		u := store.User{Email: email, Role: req.Role, Developer: req.Developer, Disabled: req.Disabled}
		if err := s.store.SaveUser(u); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	case "delete":
		if !found {
			http.Error(w, "no such user", http.StatusNotFound)
			return
		}
		if _, err := s.store.DeleteUser(email); err != nil {
			http.Error(w, "could not delete", http.StatusInternalServerError)
			return
		}
	case "signout":
		if _, err := s.store.EndSessions(email); err != nil {
			http.Error(w, "could not sign out", http.StatusInternalServerError)
			return
		}
	case "reset":
		if err := s.store.ResetSubject(email); err != nil {
			http.Error(w, "could not reset", http.StatusInternalServerError)
			return
		}
	default:
		http.Error(w, `action must be "save", "delete", "signout" or "reset"`, http.StatusBadRequest)
		return
	}
	s.log.Info("admin changed a user", "by", s.actor(r), "action", req.Action, "email", email)
	writeJSON(w, map[string]any{"ok": true})
}
