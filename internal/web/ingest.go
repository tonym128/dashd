package web

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/source"
	"github.com/tonym128/dashd/internal/store"
)

const (
	maxIngestBytes    = 32 << 20 // 32 MiB
	maxIngestSessions = 500
	maxIngestCommits  = 5000
	maxBranchName     = 255
	maxPRNumber       = 1e9
	maxIngestReadings = 50
)

// validMachine limits machine names to what a hostname can look like, so a
// client cannot write arbitrary strings into every row and the Machines panel.
func validMachine(m string) bool {
	if m == "" || len(m) > 64 {
		return false
	}
	for _, r := range m {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == ' ':
		default:
			return false
		}
	}
	return true
}

// handleIngest accepts parsed sessions pushed by remote `dashd push` clients.
//
// The server prices every call itself and derives the calendar day from the
// call's timestamp in the server's timezone. Neither figure sent by the client
// is trusted: clients run different price tables and live in different
// timezones, and the dashboard's totals have to be computed one way.
func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// A token issued for pushing is itself the operator asking for ingest.
	if !s.IngestEnabled && !issuedToken(r.Context()) {
		http.Error(w, "ingest is disabled on this server; start it with -accept-ingest or an -ingest-token", http.StatusForbidden)
		return
	}
	bound := BoundMachine(r.Context())
	limitKey := "ip:" + clientIP(r, s.TrustProxy)
	if bound != "" {
		limitKey = "machine:" + bound
	} else if dev := BoundDeveloper(r.Context()); dev != "" {
		limitKey = "developer:" + dev
	}
	if !s.ingestLimiter.allow(limitKey, time.Now()) {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxIngestBytes)
	var body io.Reader = r.Body
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			http.Error(w, "invalid gzip body", http.StatusBadRequest)
			return
		}
		defer gz.Close()
		body = gz
	}

	raw, err := io.ReadAll(io.LimitReader(body, maxIngestBytes+1))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "could not read request body", http.StatusBadRequest)
		return
	}
	if len(raw) > maxIngestBytes {
		http.Error(w, "decompressed body too large", http.StatusRequestEntityTooLarge)
		return
	}

	var req model.IngestRequest
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&req); err != nil {
		http.Error(w, "invalid json body", http.StatusBadRequest)
		return
	}
	if len(req.Sessions) > maxIngestSessions {
		http.Error(w, fmt.Sprintf("too many sessions in one request (max %d)", maxIngestSessions), http.StatusRequestEntityTooLarge)
		return
	}
	// A machine-bound token decides the machine; nothing in the body can
	// override it.
	if bound != "" {
		req.Machine = bound
	}
	if req.Machine != "" && !validMachine(req.Machine) {
		http.Error(w, "invalid machine name (letters, digits, space, . _ -; max 64)", http.StatusBadRequest)
		return
	}
	// Likewise a token issued to a developer decides the developer, so no
	// one can push usage as somebody else. A token that names nobody (the
	// shared -ingest-token, a machine token) takes the agent's -developer,
	// and failing that the server's -default-developer.
	developer := BoundDeveloper(r.Context())
	if developer == "" {
		developer = req.Developer
	}
	if developer == "" {
		developer = s.DefaultDeveloper
	}
	if developer != "" && !store.ValidDeveloper(developer) {
		http.Error(w, "invalid developer name (letters, digits, . _ @ -; max 64)", http.StatusBadRequest)
		return
	}
	if len(req.ProjectRepos) > maxIngestCommits {
		http.Error(w, fmt.Sprintf("too many project repositories in one request (max %d)", maxIngestCommits), http.StatusRequestEntityTooLarge)
		return
	}

	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()

	if len(req.Commits) > maxIngestCommits {
		http.Error(w, fmt.Sprintf("too many commits in one request (max %d)", maxIngestCommits), http.StatusRequestEntityTooLarge)
		return
	}
	for i := range req.Commits {
		c := &req.Commits[i]
		if c.Project == "" || len(c.Project) > 4096 || len(c.Hash) < 7 || len(c.Hash) > 64 || c.TS <= 0 {
			http.Error(w, "invalid commit", http.StatusBadRequest)
			return
		}
		if len(c.Subject) > 400 {
			c.Subject = strings.ToValidUTF8(c.Subject[:400], "")
		}
		c.Branch = cleanBranch(c.Branch)
		if c.Authored <= 0 || c.Authored > c.TS {
			c.Authored = c.TS
		}
		if c.PR < 0 || c.PR > maxPRNumber {
			c.PR = 0
		}
		// Like usage, a commit is the request's developer's.
		c.Developer = developer
	}

	if len(req.ProviderUsage) > maxIngestReadings {
		http.Error(w, fmt.Sprintf("too many provider readings in one request (max %d)", maxIngestReadings), http.StatusRequestEntityTooLarge)
		return
	}
	for _, r := range req.ProviderUsage {
		if !limits.ValidReading(r) {
			http.Error(w, "invalid provider reading", http.StatusBadRequest)
			return
		}
	}

	items := make([]store.IngestItem, 0, len(req.Sessions))
	callsTotal := 0
	for _, item := range req.Sessions {
		sess := item.Session
		if sess.UID == "" {
			http.Error(w, "session uid is required", http.StatusBadRequest)
			return
		}
		if bound != "" || sess.Machine == "" {
			sess.Machine = req.Machine
		}
		if sess.Machine != "" && !validMachine(sess.Machine) {
			http.Error(w, "invalid machine name in session", http.StatusBadRequest)
			return
		}
		var replace bool
		switch item.Mode {
		case "replace":
			replace = true
		case "append":
		default:
			http.Error(w, fmt.Sprintf("unknown mode %q", item.Mode), http.StatusBadRequest)
			return
		}
		// The developer is the request's, never a per-session field.
		sess.Developer = developer
		uid, err := s.store.ResolveIngestOwner(sess.UID, sess.Machine, developer)
		if err != nil {
			s.log.Error("ingest uid lookup failed", "uid", sess.UID, "error", err)
			http.Error(w, "ingest failed", http.StatusInternalServerError)
			return
		}
		// A subagent's parent is mapped the same way as the session itself,
		// so the link lands on the parent this machine pushed.
		if sess.ParentUID != "" {
			if sess.ParentUID, err = s.store.ResolveIngestOwner(sess.ParentUID, sess.Machine, developer); err != nil {
				s.log.Error("ingest uid lookup failed", "uid", sess.ParentUID, "error", err)
				http.Error(w, "ingest failed", http.StatusInternalServerError)
				return
			}
		}
		if len(sess.Subagent) > 64 {
			sess.Subagent = sess.Subagent[:64]
		}
		s.normaliseIngested(&sess, uid)
		items = append(items, store.IngestItem{Replace: replace, Session: sess})
		callsTotal += len(sess.Calls)
	}
	orphaned := make([]string, 0, len(req.Orphaned))
	for _, uid := range req.Orphaned {
		resolved, err := s.store.ResolveIngestOwner(uid, req.Machine, developer)
		if err == nil {
			orphaned = append(orphaned, resolved)
		}
	}

	if err := s.store.ApplyIngest(items, orphaned); err != nil {
		s.log.Error("ingest write failed", "machine", req.Machine, "sessions", len(items), "error", err)
		http.Error(w, "ingest failed", http.StatusInternalServerError)
		return
	}
	if err := s.store.SaveCommits(req.Machine, req.Commits); err != nil {
		s.log.Error("save commits failed", "machine", req.Machine, "error", err)
		http.Error(w, "ingest failed", http.StatusInternalServerError)
		return
	}
	if err := s.store.SaveProjectRepos(req.Machine, req.ProjectRepos); err != nil {
		s.log.Error("save project repositories failed", "machine", req.Machine, "error", err)
		http.Error(w, "ingest failed", http.StatusInternalServerError)
		return
	}
	if err := s.store.SaveProviderReadings(req.Machine, req.ProviderUsage); err != nil {
		s.log.Error("save provider usage failed", "machine", req.Machine, "error", err)
		http.Error(w, "ingest failed", http.StatusInternalServerError)
		return
	}
	s.ingestCalls.Add(int64(callsTotal))
	s.ingestRequests.Add(1)
	if req.Machine != "" {
		if err := s.store.RecordMachineHeartbeat(store.Heartbeat{
			Machine: req.Machine, SessionsPushed: len(items), CallsPushed: callsTotal,
			At: time.Now(), Error: req.LastError, Version: req.Version,
		}); err != nil {
			s.log.Warn("record machine heartbeat failed", "machine", req.Machine, "error", err)
		}
	}
	// An idle machine still sends heartbeats, its commit list and provider
	// readings on a schedule. Those must not refresh every open page.
	if s.readingsChanged(req.Machine, req.ProviderUsage) || len(items) > 0 || len(orphaned) > 0 {
		s.bumpGeneration()
	} else {
		s.dropCachedPayloads()
	}

	resp := model.IngestResponse{OK: true, Ingested: len(items), ServerVersion: s.Version}
	if id, err := s.store.InstanceID(); err == nil {
		resp.InstanceID = id
	}
	resp.ModelsETag = source.ModelsFileETag(s.ModelsPath)
	writeJSON(w, resp)
}

// cleanBranch bounds a pushed branch name and drops what git would not allow
// in one.
func cleanBranch(b string) string {
	b = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, b)
	if len(b) > maxBranchName {
		b = strings.ToValidUTF8(b[:maxBranchName], "")
	}
	return b
}

// normaliseIngested rewrites a pushed session for storage: its uid (possibly
// namespaced, see store.ResolveIngestUID), and every call's cost and day.
func (s *Server) normaliseIngested(sess *model.SessionWrite, uid string) {
	sess.UID = uid
	for i := range sess.Calls {
		c := &sess.Calls[i]
		c.SessionUID = uid
		c.Branch = cleanBranch(c.Branch)
		if c.Machine == "" || c.Machine != sess.Machine {
			c.Machine = sess.Machine
		}
		if c.Time.IsZero() {
			c.Day = ""
		} else {
			c.Day = c.Time.Local().Format("2006-01-02")
		}
		if s.Pricer != nil {
			var ts int64
			if !c.Time.IsZero() {
				ts = c.Time.Unix()
			}
			c.CostUSD, c.Priced = s.Pricer(c.Model, int64(c.InputTokens), int64(c.OutputTokens+c.ReasoningTokens),
				int64(c.CacheReadTokens), int64(c.CacheWriteTokens), int64(c.CacheWrite1hTokens), ts)
		}
	}
	for i := range sess.ToolCalls {
		sess.ToolCalls[i].SessionUID = uid
		sess.ToolCalls[i].Machine = sess.Machine
	}
}

// handleModels serves the server's current models.json so remote push clients
// can stay in sync with the server's pricing table.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.ModelsPath == "" {
		http.NotFound(w, r)
		return
	}
	etag := source.ModelsFileETag(s.ModelsPath)
	if etag == "" {
		http.NotFound(w, r)
		return
	}
	quoted := `"` + etag + `"`
	w.Header().Set("ETag", quoted)
	w.Header().Set("Cache-Control", "no-cache")
	if inm := strings.TrimSpace(r.Header.Get("If-None-Match")); inm == quoted || inm == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := os.ReadFile(s.ModelsPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func (s *Server) handleReprice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !adminAllowed(r) {
		http.Error(w, "admin access required", http.StatusForbidden)
		return
	}
	if s.RepriceFunc == nil {
		http.Error(w, "repricing not configured", http.StatusNotImplemented)
		return
	}
	n, err := s.RepriceFunc(r.Context())
	if err != nil {
		s.log.Error("manual reprice failed", "error", err)
		http.Error(w, "reprice failed", http.StatusInternalServerError)
		return
	}
	s.bumpGeneration()
	writeJSON(w, map[string]any{
		"ok":       true,
		"repriced": n,
	})
}
