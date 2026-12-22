package proxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/budget"
	"github.com/tonym128/dashd/internal/model"
)

// step is a piece of a response and how long the upstream took to produce it.
type step struct {
	after time.Duration
	data  string
}

// scripted is an upstream on a clock that only moves when it says so, so the
// tests can assert exact figures without sleeping.
type scripted struct {
	now         time.Time
	contentType string
	encoding    string
	conns       int // connections the transport reports using
	steps       []step
}

func (s *scripted) RoundTrip(r *http.Request) (*http.Response, error) {
	if tr := httptrace.ContextClientTrace(r.Context()); tr != nil {
		for i := 0; i < s.conns; i++ {
			tr.GotConn(httptrace.GotConnInfo{})
		}
	}
	h := http.Header{"Content-Type": {s.contentType}}
	if s.encoding != "" {
		h.Set("Content-Encoding", s.encoding)
	}
	return &http.Response{StatusCode: 200, ProtoMajor: 1, ProtoMinor: 1, Header: h,
		Body: &scriptedBody{s: s}, ContentLength: -1, Request: r}, nil
}

type scriptedBody struct {
	s    *scripted
	i    int
	left string
}

func (b *scriptedBody) Read(p []byte) (int, error) {
	if b.left == "" {
		if b.i == len(b.s.steps) {
			// The connection lingers after the last byte, which is not the
			// model's time.
			b.s.now = b.s.now.Add(time.Hour)
			return 0, io.EOF
		}
		b.s.now = b.s.now.Add(b.s.steps[b.i].after)
		b.left = b.s.steps[b.i].data
		b.i++
	}
	n := copy(p, b.left)
	b.left = b.left[n:]
	return n, nil
}

func (b *scriptedBody) Close() error { return nil }

// record sends one request through a proxy in front of s and returns the
// recorded calls.
func (s *scripted) record(t *testing.T, path string, w http.ResponseWriter, hdr map[string]string, mutate ...func(*Config)) []model.Call {
	t.Helper()
	if s.now.IsZero() {
		s.now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	}
	if s.conns == 0 {
		s.conns = 1
	}
	sink := &memSink{}
	cfg := Config{Upstream: mustURL(t, "http://upstream.test"), Sink: sink, Log: testLog(),
		Transport: s, Now: func() time.Time { return s.now }}
	for _, m := range mutate {
		m(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"m"}`))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	p.ServeHTTP(w, req)
	calls, _ := sink.snapshot()
	return calls
}

const ms = time.Millisecond

func show(v *float64) string {
	if v == nil {
		return "absent"
	}
	return fmt.Sprintf("%.3f", *v)
}

const (
	sse    = "text/event-stream"
	chatUp = `data: {"model":"m","choices":[],"usage":{"prompt_tokens":9,"completion_tokens":7}}` + "\n\ndata: [DONE]\n\n"
)

func chatDelta(delta string) string {
	return `data: {"model":"m","choices":[{"delta":` + delta + `}]}` + "\n\n"
}

// The first token is the first generated content, whatever the protocol calls
// it, and never an event that only opens the stream.
func TestLatencyPerProtocol(t *testing.T) {
	anthropicStart := `event: message_start
data: {"type":"message_start","message":{"model":"m","usage":{"input_tokens":5,"output_tokens":1}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

: ping

`
	anthropicEnd := `data: {"type":"message_delta","usage":{"output_tokens":7}}

data: {"type":"message_stop"}

`
	for _, tc := range []struct {
		name, path, contentType string
		steps                   []step
		first, response         string
	}{
		{"anthropic text", "/v1/messages", sse, []step{
			{100 * ms, anthropicStart},
			{200 * ms, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}` + "\n\n"},
			{700 * ms, anthropicEnd},
		}, "0.300", "1.000"},
		{"anthropic thinking counts", "/v1/messages", sse, []step{
			{100 * ms, anthropicStart},
			{50 * ms, `data: {"type":"content_block_delta","delta":{"type":"signature_delta","signature":"x"}}` + "\n\n"},
			{50 * ms, `data: {"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}` + "\n\n"},
			{300 * ms, `data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}` + "\n\n"},
			{500 * ms, anthropicEnd},
		}, "0.200", "1.000"},
		{"anthropic tool call", "/v1/messages", sse, []step{
			{100 * ms, anthropicStart},
			{150 * ms, `data: {"type":"content_block_start","content_block":{"type":"tool_use","name":"ls","input":{}}}` + "\n\n"},
			{250 * ms, anthropicEnd},
		}, "0.250", "0.500"},
		{"chat skips the role chunk", "/v1/chat/completions", sse, []step{
			{100 * ms, chatDelta(`{"role":"assistant","content":""}`)},
			{100 * ms, chatDelta(`{"content":null}`)},
			{100 * ms, chatDelta(`{"content":"hi"}`)},
			{100 * ms, chatUp},
		}, "0.300", "0.400"},
		{"chat reasoning", "/v1/chat/completions", sse, []step{
			{100 * ms, chatDelta(`{"reasoning_content":"hm"}`)}, {100 * ms, chatDelta(`{"content":"hi"}`)}, {100 * ms, chatUp},
		}, "0.100", "0.300"},
		{"chat tool call", "/v1/chat/completions", sse, []step{
			{100 * ms, chatDelta(`{"role":"assistant"}`)}, {100 * ms, chatDelta(`{"tool_calls":[{"index":0}]}`)}, {100 * ms, chatUp},
		}, "0.200", "0.300"},
		{"legacy completions", "/v1/completions", sse, []step{
			{100 * ms, `data: {"choices":[{"text":"hi"}]}` + "\n\n"}, {100 * ms, chatUp},
		}, "0.100", "0.200"},
		// An event split over two writes is a token only once it is whole.
		{"event split across writes", "/v1/chat/completions", sse, []step{
			{100 * ms, chatDelta(`{"content":"hi"}`)[:30]}, {100 * ms, chatDelta(`{"content":"hi"}`)[30:]}, {100 * ms, chatUp},
		}, "0.200", "0.300"},
		// The Responses API opens by echoing the whole request.
		{"responses with a large preamble", "/v1/responses", sse, []step{
			{100 * ms, `data: {"type":"response.created","response":{"instructions":"` + strings.Repeat("x", 200<<10) + `"}}` + "\n\n"},
			{100 * ms, `data: {"type":"response.output_text.delta","delta":"hi"}` + "\n\n"},
			{100 * ms, `data: {"type":"response.completed","response":{"model":"m","usage":{"input_tokens":5,"output_tokens":7}}}` + "\n\n"},
		}, "0.200", "0.300"},
		{"ollama chat", "/api/chat", "application/x-ndjson", []step{
			{100 * ms, `{"model":"m","message":{"role":"assistant","content":""},"done":false}` + "\n"},
			{100 * ms, `{"model":"m","message":{"role":"assistant","content":"hi"},"done":false}` + "\n"},
			// The engine's own timings feed tokens per second, not latency.
			{100 * ms, `{"model":"m","done":true,"prompt_eval_count":5,"eval_count":7,"eval_duration":50000000}` + "\n"},
		}, "0.200", "0.300"},
		// Nothing streamed: the first token's time is unknown, not equal to
		// the response time.
		{"json", "/v1/chat/completions", "application/json", []step{
			{100 * ms, `{"model":"m","usage":{"prompt_tokens":9,`}, {100 * ms, `"completion_tokens":7}}`},
		}, "absent", "0.200"},
		{"ollama json", "/api/generate", "application/json", []step{
			{100 * ms, `{"model":"m","response":"hi","done":true,"prompt_eval_count":5,"eval_count":7}`},
		}, "absent", "0.100"},
		// Usage without any content, as for a refusal by the model.
		{"stream without content", "/v1/chat/completions", sse, []step{{100 * ms, chatUp}}, "absent", "0.100"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &scripted{contentType: tc.contentType, steps: tc.steps}
			rec := httptest.NewRecorder()
			calls := s.record(t, tc.path, rec, nil)
			if len(calls) != 1 {
				t.Fatalf("recorded %d calls, want 1", len(calls))
			}
			if f, r := show(calls[0].FirstTokenSeconds), show(calls[0].ResponseSeconds); f != tc.first || r != tc.response {
				t.Errorf("first token %s, response %s; want %s and %s", f, r, tc.first, tc.response)
			}
			var sent strings.Builder
			for _, st := range tc.steps {
				sent.WriteString(st.data)
			}
			if rec.Body.String() != sent.String() {
				t.Error("the client did not receive the upstream's bytes unchanged")
			}
		})
	}
}

// A compressed stream is timed by when the compressed bytes arrived.
func TestLatencyOfGzippedStream(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	var steps []step
	for _, data := range []string{chatDelta(`{"role":"assistant"}`), chatDelta(`{"content":"hi"}`), chatUp} {
		io.WriteString(gz, data)
		gz.Flush()
		steps = append(steps, step{100 * ms, buf.String()})
		buf.Reset()
	}
	gz.Close()
	steps = append(steps, step{100 * ms, buf.String()})
	s := &scripted{contentType: sse, encoding: "gzip", steps: steps}
	calls := s.record(t, "/v1/chat/completions", httptest.NewRecorder(), nil)
	if len(calls) != 1 || show(calls[0].FirstTokenSeconds) != "0.200" || show(calls[0].ResponseSeconds) != "0.400" {
		t.Fatalf("got %+v", calls)
	}
}

// brokenWriter is a client that goes away after its first few bytes.
type brokenWriter struct{ *httptest.ResponseRecorder }

func (b brokenWriter) Write(p []byte) (int, error) {
	if b.Body.Len() > 0 {
		return 0, errors.New("client gone")
	}
	return b.ResponseRecorder.Write(p)
}

// A call whose timing would mislead is recorded without one: absent, not zero.
func TestLatencyIsAbsentWhenItWouldMislead(t *testing.T) {
	good := []step{{100 * ms, chatDelta(`{"content":"hi"}`)}, {100 * ms, chatUp}}
	usage := strings.TrimSuffix(chatUp, "data: [DONE]\n\n")
	throttle := blockEngine(t, `{"budgets":[{"name":"t","period":"day","scope":"all","limit_usd":1,"action":"throttle","throttle":{"delay":"1ms"}}]}`)
	throttle.Record(budget.Attrs{}, 2, time.Now())

	for _, tc := range []struct {
		name   string
		s      scripted
		w      http.ResponseWriter
		hdr    map[string]string
		mutate func(*Config)
	}{
		{name: "cut off before the end marker", s: scripted{steps: []step{good[0], {100 * ms, usage}}}},
		{name: "failed mid-stream", s: scripted{steps: []step{good[0], {100 * ms, usage + "data: {\"error\":{\"message\":\"overloaded\"}}\n\ndata: [DONE]\n\n"}}}},
		{name: "client went away", s: scripted{steps: []step{{100 * ms, chatDelta(`{"content":"hi"}`) + usage}, {100 * ms, "data: [DONE]\n\n"}}},
			w: brokenWriter{httptest.NewRecorder()}},
		{name: "retried by the transport", s: scripted{steps: good, conns: 2}},
		{name: "retried by the client", s: scripted{steps: good}, hdr: map[string]string{"X-Stainless-Retry-Count": "1"}},
		{name: "throttled by a budget", s: scripted{steps: good}, mutate: func(c *Config) { c.Gate = throttle }},
		{name: "clock did not move", s: scripted{steps: []step{{0, good[0].data + chatUp}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.s.contentType = sse
			if tc.w == nil {
				tc.w = httptest.NewRecorder()
			}
			if tc.mutate == nil {
				tc.mutate = func(*Config) {}
			}
			calls := tc.s.record(t, "/v1/chat/completions", tc.w, tc.hdr, tc.mutate)
			if len(calls) != 1 || calls[0].OutputTokens != 7 {
				t.Fatalf("the call itself must still be recorded: %+v", calls)
			}
			if calls[0].FirstTokenSeconds != nil || calls[0].ResponseSeconds != nil {
				t.Errorf("first token %s, response %s; want both absent",
					show(calls[0].FirstTokenSeconds), show(calls[0].ResponseSeconds))
			}
		})
	}

	// A first attempt that says so is not a retry.
	s := scripted{contentType: sse, steps: good}
	calls := s.record(t, "/v1/chat/completions", httptest.NewRecorder(), map[string]string{"X-Stainless-Retry-Count": "0"})
	if len(calls) != 1 || calls[0].ResponseSeconds == nil {
		t.Errorf("retry count 0 was treated as a retry: %+v", calls)
	}
}

// Measuring must not hold anything back: the client has each event before the
// upstream produces the next one.
func TestLatencyMeasurementDoesNotBuffer(t *testing.T) {
	seen := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", sse)
		io.WriteString(w, chatDelta(`{"content":"hi"}`))
		w.(http.Flusher).Flush()
		select {
		case <-seen:
		case <-time.After(10 * time.Second):
			t.Error("the client never saw the first event")
		}
		io.WriteString(w, chatUp)
	}))
	defer upstream.Close()
	sink := &memSink{}
	p, err := New(Config{Upstream: mustURL(t, upstream.URL), Sink: sink, Log: testLog()})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(p)
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	if _, err := br.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * ms)
	close(seen)
	io.Copy(io.Discard, br)
	calls := sink.waitCalls(t, 1)
	if len(calls) != 1 || calls[0].FirstTokenSeconds == nil || calls[0].ResponseSeconds == nil {
		t.Fatalf("not measured: %+v", calls)
	}
	if gap := *calls[0].ResponseSeconds - *calls[0].FirstTokenSeconds; gap < 0.015 {
		t.Errorf("response ended %.3fs after the first token, want at least the 20 ms the upstream waited", gap)
	}
}

// A body longer than the capture's head is still one JSON document or gzip
// stream, so the call is recorded and measured.
func TestLongBodiesAreRecordedIntact(t *testing.T) {
	doc := `{"model":"m","choices":[{"message":{"content":"` + strings.Repeat("lorem ipsum ", 20<<10) + `"}}],"usage":{"prompt_tokens":9,"completion_tokens":7}}`
	s := &scripted{contentType: "application/json", steps: []step{{100 * ms, doc}}}
	calls := s.record(t, "/v1/chat/completions", httptest.NewRecorder(), nil)
	if len(calls) != 1 || calls[0].OutputTokens != 7 || show(calls[0].ResponseSeconds) != "0.100" {
		t.Errorf("long JSON response: %+v", calls)
	}

	// Compressed, it has to stay longer than the head, so use noise.
	rng := rand.New(rand.NewSource(1))
	noise := make([]byte, 200<<10)
	for i := range noise {
		noise[i] = byte('a' + rng.Intn(26))
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	io.WriteString(gz, `{"model":"m","id":"`+string(noise)+`","usage":{"prompt_tokens":9,"completion_tokens":7}}`)
	gz.Close()
	if buf.Len() <= 64<<10 {
		t.Fatalf("compressed body is only %d bytes", buf.Len())
	}
	s = &scripted{contentType: "application/json", encoding: "gzip", steps: []step{{100 * ms, buf.String()}}}
	calls = s.record(t, "/v1/chat/completions", httptest.NewRecorder(), nil)
	if len(calls) != 1 || calls[0].OutputTokens != 7 || show(calls[0].ResponseSeconds) != "0.100" {
		t.Errorf("long gzipped response: %+v", calls)
	}
}
