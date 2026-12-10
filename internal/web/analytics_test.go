package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// analyticsServer stores a parent session of three calls, the middle one
// after a compaction and the last near the context window, and a subagent
// session it spawned.
func analyticsServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-time.Hour)
	call := func(uid, key string, n int, ctxTokens int, sub string, compacted bool, tools int, cost float64) model.Call {
		ts := at.Add(time.Duration(n) * time.Minute)
		return model.Call{SessionUID: uid, Agent: model.AgentClaude, Model: "claude-sonnet-4-5", CallKey: key,
			Time: ts, InputTokens: ctxTokens / 2, CacheReadTokens: ctxTokens / 2, OutputTokens: 100,
			CostUSD: cost, Priced: true, Subagent: sub, Compacted: compacted, ToolUses: tools}
	}
	parent := model.SessionWrite{Session: model.Session{UID: "parent", Agent: model.AgentClaude, Project: "/p"},
		Calls: []model.Call{
			call("parent", "a", 0, 100_000, "", false, 2, 0.5),
			call("parent", "b", 2, 40_000, "", true, 0, 0.2),
			call("parent", "c", 4, 170_000, "", false, 1, 1.0),
		},
		ToolCalls: []model.ToolCall{
			{SessionUID: "parent", Tool: "Read", CallKey: "t1", Time: at.Add(time.Minute)},
			{SessionUID: "parent", Tool: "Grep", CallKey: "t2", Time: at.Add(3 * time.Minute)},
		}}
	child := model.SessionWrite{Session: model.Session{UID: "agent-x", Agent: model.AgentClaude, Project: "/p",
		ParentUID: "parent", Subagent: "Explore"},
		Calls: []model.Call{call("agent-x", "s", 1, 20_000, "Explore", false, 0, 0.3)}}
	for _, s := range []model.SessionWrite{parent, child} {
		if err := st.ReplaceSession(s); err != nil {
			t.Fatal(err)
		}
		if err := st.RecomputeSession(s.UID); err != nil {
			t.Fatal(err)
		}
	}
	srv.ContextLimit = func(m string) int {
		if m == "claude-sonnet-4-5" {
			return 200_000
		}
		return 0
	}
	return srv, st
}

func TestAnalyticsAPI(t *testing.T) {
	srv, _ := analyticsServer(t)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics?range=all&session=parent", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	var doc struct {
		Subagents []struct {
			Name  string  `json:"name"`
			Main  bool    `json:"main"`
			Calls int     `json:"calls"`
			Cost  float64 `json:"cost"`
		} `json:"subagents"`
		Tools []struct {
			Tool string  `json:"tool"`
			Avg  float64 `json:"avg_followup"`
			Max  float64 `json:"max_followup"`
		} `json:"tools"`
		Efficiency efficiency `json:"efficiency"`
		Session    struct {
			Context   contextPressure `json:"context"`
			Subagents []struct {
				UID      string `json:"uid"`
				Subagent string `json:"subagent"`
			} `json:"subagents"`
		} `json:"session"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Subagents) != 2 || !doc.Subagents[0].Main || doc.Subagents[0].Calls != 3 ||
		doc.Subagents[1].Name != "Explore" || doc.Subagents[1].Calls != 1 {
		t.Errorf("subagents = %+v", doc.Subagents)
	}
	// Grep's result was read by the $1.00 call, Read's by the $0.20 one, so
	// Grep ranks first.
	if len(doc.Tools) != 2 || doc.Tools[0].Tool != "Grep" || doc.Tools[0].Avg != 1.0 || doc.Tools[1].Max != 0.2 {
		t.Errorf("tools = %+v", doc.Tools)
	}
	if e := doc.Efficiency; e.CacheHitPct < 49 || e.CacheHitPct > 51 || e.CostPerCall <= 0 {
		t.Errorf("efficiency = %+v", e)
	}
	c := doc.Session.Context
	if c.Peak != 170_000 || c.Limit != 200_000 || c.NearLimit != 1 || c.Compactions != 1 || len(c.Points) != 3 {
		t.Errorf("context = %+v", c)
	}
	if len(doc.Session.Subagents) != 1 || doc.Session.Subagents[0].Subagent != "Explore" {
		t.Errorf("session subagents = %+v", doc.Session.Subagents)
	}
}

func TestAnalyticsAPIRejects(t *testing.T) {
	srv, _ := analyticsServer(t)
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{http.MethodPost, "/api/analytics", http.StatusMethodNotAllowed},
		{http.MethodGet, "/api/analytics?session=" + strings.Repeat("x", 300), http.StatusBadRequest},
		{http.MethodGet, "/api/analytics?date_from=nope", http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
	}
	// An unknown session is not an error: the breakdowns still come back.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/analytics?session=nope", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"session":null`) {
		t.Errorf("unknown session: %d %s", rec.Code, rec.Body.String())
	}
}

func TestSessionPageShowsContextAndSubagents(t *testing.T) {
	srv, _ := analyticsServer(t)
	get := func(uid string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/session?uid="+uid, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("session %s: %d", uid, rec.Code)
		}
		return rec.Body.String()
	}
	page := get("parent")
	for _, want := range []string{"Context pressure", "peak 170.0k of 200.0k", "1 compaction", "1 near the limit",
		`href="/session?uid=agent-x"`, "Explore"} {
		if !strings.Contains(page, want) {
			t.Errorf("parent page lacks %q", want)
		}
	}
	child := get("agent-x")
	if !strings.Contains(child, `href="/session?uid=parent"`) || !strings.Contains(child, "Explore") {
		t.Error("subagent page does not link its parent")
	}
}

func TestSessionContextWithoutLimits(t *testing.T) {
	cp := sessionContext([]store.CallRow{{InputTokens: 10}, {InputTokens: 30, Compacted: true}}, nil)
	if !cp.OK || cp.Peak != 30 || cp.Limit != 0 || cp.LimitY != "" || len(cp.Marks) != 1 || cp.NearLimit != 0 {
		t.Errorf("context = %+v", cp)
	}
	if one := sessionContext([]store.CallRow{{InputTokens: 10}}, nil); one.OK {
		t.Error("a single call should not draw a line")
	}
	if e := efficiencyOf(store.Totals{}, 0); e != (efficiency{}) {
		t.Errorf("empty efficiency = %+v", e)
	}
}

func TestIngestMapsSubagentParent(t *testing.T) {
	srv, st := newTestServer(t)
	at := srv.Generated().Add(-time.Hour)
	// Another machine already owns the uid "p", so this machine's "p" is
	// namespaced, and its subagent's link must follow.
	if err := st.ReplaceSession(model.SessionWrite{Session: model.Session{UID: "p", Agent: "claude", Machine: "other"},
		Calls: []model.Call{{SessionUID: "p", CallKey: "x", Model: "m", Time: at, InputTokens: 1}}}); err != nil {
		t.Fatal(err)
	}
	body := `{"machine":"box","sessions":[
		{"mode":"replace","session":{"UID":"p","Agent":"claude","Calls":[{"CallKey":"a","Model":"m","Time":"` + at.Format(time.RFC3339) + `","InputTokens":1}]}},
		{"mode":"replace","session":{"UID":"agent-1","Agent":"claude","ParentUID":"p","Subagent":"Explore","Calls":[{"CallKey":"b","Model":"m","Time":"` + at.Format(time.RFC3339) + `","InputTokens":1,"Subagent":"Explore"}]}}]}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest: %d %s", rec.Code, rec.Body.String())
	}
	row, ok, err := st.Session(context.Background(), "agent-1")
	if err != nil || !ok {
		t.Fatalf("subagent not stored: %v", err)
	}
	if row.ParentUID != "box::p" || row.Subagent != "Explore" {
		t.Errorf("parent=%q subagent=%q, want box::p and Explore", row.ParentUID, row.Subagent)
	}
}
