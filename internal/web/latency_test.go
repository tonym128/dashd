package web

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// pushRaw posts a literal ingest body, so the wire format of other versions is
// pinned rather than whatever today's structs encode to.
func pushRaw(t *testing.T, srv *Server, body string) {
	t.Helper()
	srv.IngestEnabled = true
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/ingest", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", rec.Code, rec.Body)
	}
}

func summaryModels(t *testing.T, srv *Server, query string) map[string]map[string]any {
	t.Helper()
	var doc struct{ Models []map[string]any }
	if err := json.Unmarshal(get(t, srv, "/api/summary"+query).Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, m := range doc.Models {
		out[m["name"].(string)] = m
	}
	return out
}

func proxyCallJSON(key, m, extra string) string {
	return `{"machine":"box","sessions":[{"mode":"append","session":{"UID":"proxy:box:d","Agent":"proxy","Calls":[
		{"SessionUID":"proxy:box:d","Agent":"proxy","Model":"` + m + `","CallKey":"` + key + `","Time":"` + time.Now().Format(time.RFC3339) + `",
		 "InputTokens":10,"OutputTokens":5,"TotalTokens":15,"LLMSeconds":4` + extra + `}]}}]}`
}

// Old proxies send no latency, new ones do, and ones newer still may send
// fields this server has never heard of. All are stored, and only what was
// measured is claimed.
func TestIngestLatencyAcrossVersions(t *testing.T) {
	srv, _ := newTestServer(t)
	pushRaw(t, srv, proxyCallJSON("old", "m", ""))
	pushRaw(t, srv, proxyCallJSON("other", "never-measured", ""))
	pushRaw(t, srv, proxyCallJSON("new", "m", `,"ResponseSeconds":2.5,"FirstTokenSeconds":0.5`))
	pushRaw(t, srv, proxyCallJSON("newer", "m", `,"ResponseSeconds":3.5,"SomethingFromTheFuture":{"a":1}`))

	models := summaryModels(t, srv, "?range=all")
	m := models["m"]
	for k, want := range map[string]float64{"messages": 3, "response_calls": 2, "response_p50": 2.5, "response_p95": 3.5,
		"first_token_calls": 1, "first_token_p50": 0.5, "first_token_p95": 0.5} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
	// Tokens per second goes on using model time, not the proxy's clock.
	if want := 15.0 / 12.0; m["avg_tps"] != want {
		t.Errorf("avg_tps = %v, want %v", m["avg_tps"], want)
	}
	none := models["never-measured"]
	if none["response_calls"] != 0.0 {
		t.Errorf("coverage of an unmeasured model = %v, want 0", none["response_calls"])
	}
	for _, k := range []string{"response_p50", "response_p95", "first_token_p50", "first_token_p95"} {
		if v, ok := none[k]; ok {
			t.Errorf("an unmeasured model claims %s = %v", k, v)
		}
	}
}

// An unmeasured call goes over the wire exactly as before the fields existed.
func TestUnmeasuredCallAddsNothingToTheWire(t *testing.T) {
	raw, err := json.Marshal(model.Call{CallKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); strings.Contains(s, "ResponseSeconds") || strings.Contains(s, "FirstTokenSeconds") {
		t.Errorf("encoded as %s", s)
	}
}

func TestLatencyExports(t *testing.T) {
	srv, st := newTestServer(t)
	r, f := 2.5, 0.5
	for _, c := range []model.Call{
		{CallKey: "1", Model: "timed", ResponseSeconds: &r, FirstTokenSeconds: &f},
		{CallKey: "2", Model: "untimed"},
	} {
		c.SessionUID, c.Agent, c.Time, c.OutputTokens = "s", "proxy", time.Now(), 5
		if err := st.AppendSession(model.SessionWrite{Session: model.Session{UID: "s", Agent: "proxy"}, Calls: []model.Call{c}}); err != nil {
			t.Fatal(err)
		}
	}
	for kind, want := range map[string]map[string][2]string{
		"calls":  {"response_seconds": {"2.500", ""}, "first_token_seconds": {"0.500", ""}},
		"models": {"response_calls": {"1", "0"}, "response_p50_seconds": {"2.5", ""}, "first_token_p95_seconds": {"0.5", ""}},
	} {
		rows, err := csv.NewReader(get(t, srv, "/api/export?kind="+kind).Body).ReadAll()
		if err != nil || len(rows) != 3 {
			t.Fatalf("%s export: %v, %v", kind, rows, err)
		}
		col := map[string]int{}
		for i, h := range rows[0] {
			col[h] = i
		}
		for _, row := range rows[1:] {
			i := 0
			if row[col["model"]] == "untimed" {
				i = 1
			}
			for h, w := range want {
				at, ok := col[h]
				if !ok {
					t.Fatalf("%s export has no %s column: %v", kind, h, rows[0])
				}
				if row[at] != w[i] {
					t.Errorf("%s export: %s of %s = %q, want %q", kind, h, row[col["model"]], row[at], w[i])
				}
			}
		}
	}
	var calls []map[string]any
	if err := json.Unmarshal(get(t, srv, "/api/export?kind=calls&format=json&model=untimed").Body.Bytes(), &calls); err != nil || len(calls) != 1 {
		t.Fatal(calls, err)
	}
	if v, ok := calls[0]["response_seconds"]; !ok || v != nil {
		t.Errorf("unmeasured call in JSON: response_seconds = %v (present %v), want null", v, ok)
	}
}

// The Models table never shows a zero for something nobody measured, and says
// how many calls a figure covers.
func TestModelsTableShowsLatencyCoverage(t *testing.T) {
	row := func(name string, extra map[string]any) map[string]any {
		m := map[string]any{"name": name, "messages": 340, "tokens": 1, "cost": 1, "pct": 50, "avg_tps": 1,
			"response_calls": 0, "first_token_calls": 0}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	data := sentinelPayload()
	data["models"] = []any{
		row("proxied", map[string]any{"response_calls": 12, "response_p50": 1.234, "response_p95": 75,
			"first_token_calls": 8, "first_token_p50": 0.42, "first_token_p95": 12.34}),
		row("scanned", nil),
	}
	var html string
	runDashboardJS(t, jsConfig{Ids: templateIDs(t), Data: data, Activity: sentinelActivity(), Sessions: sentinelSessions()},
		`async function () { renderModels(); return document.getElementById('models-tbody').innerHTML; }`, &html)
	proxied, scanned, ok := strings.Cut(html, "scanned</a>")
	if !ok {
		t.Fatalf("no row for the scanned model: %s", html)
	}
	for _, want := range []string{"420 ms", "12.3 s", "1.23 s", "1m15s", "12 of 340", "first token 8", "measured on 8 of 340 calls"} {
		if !strings.Contains(proxied, want) {
			t.Errorf("proxied row lacks %q", want)
		}
	}
	if !strings.Contains(scanned, "0 of 340") || strings.Count(scanned, "–</td>") != 2 || strings.Contains(scanned, " ms") {
		t.Errorf("scanned row: %s", scanned)
	}
}
