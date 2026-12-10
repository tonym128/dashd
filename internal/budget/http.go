package budget

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Handler serves the proxy's own budget endpoints, under prefix:
//
//	GET  <prefix>budgets           every budget's spend, limit and state
//	POST <prefix>budgets/override  {"budget": "<name>|*", "for": "2h", "reason": "..."}
//
// Both need the admin token as a bearer token. Without one configured they
// are refused: an override is exactly the thing a budget exists to make
// deliberate.
func Handler(e *Engine, prefix, adminToken string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if adminToken == "" {
			http.Error(w, "budget endpoints are off: start the proxy with -admin-token to use them", http.StatusForbidden)
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(adminToken)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="dashd proxy"`)
			http.Error(w, "an admin token is required", http.StatusUnauthorized)
			return
		}
		switch strings.TrimPrefix(r.URL.Path, prefix) {
		case "budgets":
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"budgets": e.Statuses()})
		case "budgets/override":
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			var req struct {
				Budget string `json:"budget"`
				For    string `json:"for"`
				Reason string `json:"reason"`
			}
			dec := json.NewDecoder(io.LimitReader(r.Body, 4096))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				http.Error(w, "want JSON: {\"budget\": \"<name>|*\", \"for\": \"2h\", \"reason\": \"...\"}", http.StatusBadRequest)
				return
			}
			d, err := time.ParseDuration(req.For)
			if req.For == "0" {
				d, err = 0, nil
			}
			if err != nil || len(req.Reason) > 500 {
				http.Error(w, "\"for\" must be a duration such as 30m or 2h (0 clears), and a reason at most 500 characters", http.StatusBadRequest)
				return
			}
			by := r.RemoteAddr
			if host, _, err := net.SplitHostPort(by); err == nil {
				by = host
			}
			ev, err := e.Override(req.Budget, d, by, req.Reason)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusOK, ev)
		default:
			http.NotFound(w, r)
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}
