package web

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonym128/dashd/internal/limits"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/store"
)

// eventsServer serves h over a real connection, with a write timeout far
// shorter than the tests hold streams open for.
func eventsServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(h)
	ts.Config.WriteTimeout = 150 * time.Millisecond
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

type testStream struct {
	*http.Response
	events chan string // data of each event; closed when the stream ends
	cancel context.CancelFunc
}

func openStream(t *testing.T, c *http.Client, url string, hdr ...string) *testStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	for i := 0; i < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	st := &testStream{Response: resp, events: make(chan string, 1000), cancel: cancel}
	if resp.StatusCode != http.StatusOK {
		close(st.events)
		return st
	}
	go func() {
		defer close(st.events)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if v, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				st.events <- v
			}
		}
	}()
	return st
}

// next is the stream's next event, or "" when it ended.
func (st *testStream) next(t *testing.T) string {
	t.Helper()
	select {
	case v := <-st.events:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("no event and no end of stream")
		return ""
	}
}

func (st *testStream) ended(t *testing.T) {
	t.Helper()
	for st.next(t) != "" {
	}
}

func (f *changeFeed) openStreams() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.streams)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never happened: %s", what)
		}
	}
}

func TestEventStreamAnnouncesChangesOnly(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.feed.heartbeat, srv.feed.minGap = time.Hour, 0
	ts := eventsServer(t, srv.Handler())
	// The stream is never compressed: a compressor would hold events back.
	st := openStream(t, ts.Client(), ts.URL+eventsPath, "Accept-Encoding", "gzip")
	if ct := st.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}
	if st.Header.Get("Content-Encoding") != "" || st.Header.Get("X-Accel-Buffering") != "no" || !strings.Contains(st.Header.Get("Cache-Control"), "no-store") {
		t.Errorf("headers = %v", st.Header)
	}
	first := st.next(t)
	push := func(req model.IngestRequest) {
		t.Helper()
		if rec := post(srv.Handler(), "/api/ingest", ingestBody(t, req), nil); rec.Code != 200 {
			t.Fatalf("ingest = %d %s", rec.Code, rec.Body)
		}
	}
	reading := func(pct float64) model.IngestRequest {
		return model.IngestRequest{Machine: "box", ProviderUsage: []limits.Reading{{Provider: "claude", Window: "five_hour", Utilization: pct, ObservedAt: time.Now()}}}
	}
	quiet := func(what string) {
		t.Helper()
		select {
		case v := <-st.events:
			t.Errorf("%s was announced (%s)", what, v)
		case <-time.After(100 * time.Millisecond):
		}
	}
	seen := map[string]bool{first: true}
	announced := func(what string) {
		t.Helper()
		v := st.next(t)
		if v == "" || seen[v] || v != srv.feed.version() {
			t.Errorf("%s: event %q, version %q", what, v, srv.feed.version())
		}
		seen[v] = true
	}

	// Well past the server's write timeout, which must not end the stream.
	time.Sleep(300 * time.Millisecond)
	push(oneSession("u1", "box", 1))
	announced("a push")
	push(model.IngestRequest{Machine: "box"})
	quiet("an idle machine's heartbeat")
	push(reading(40))
	announced("a provider reading")
	push(reading(40))
	quiet("an unchanged reading")
	push(reading(41))
	announced("a changed reading")
	srv.BumpGeneration() // what the scanner calls
	announced("a scan pass")

	req := httptest.NewRequest(http.MethodPost, "/api/admin/budget", strings.NewReader(`{"scope":"project","name":"secret-project","monthly":5}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("budget = %d %s", rec.Code, rec.Body)
	}
	announced("an admin change")
	quiet("nothing")
}

// The version a page is drawn with is the one the stream names, so a page
// neither refreshes for what it already shows nor misses what came after.
func TestPageCarriesTheStreamVersion(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.CachePayloads = true
	h := srv.Handler()
	for range 3 {
		want := `"dataVersion":"` + srv.feed.version() + `"`
		for range 2 { // built, then cached
			if body := get(t, srv, "/?range=all").Body.String(); !strings.Contains(body, want) {
				t.Fatalf("page lacks %s", want)
			}
		}
		if rec := post(h, "/api/ingest", ingestBody(t, oneSession("u1", "box", 1)), nil); rec.Code != 200 {
			t.Fatal(rec.Body)
		}
	}
	other, _ := newTestServer(t)
	if a, b := srv.feed.version(), other.feed.version(); strings.Split(a, "-")[0] == strings.Split(b, "-")[0] {
		t.Errorf("a restart is not visible: %s, %s", a, b)
	}
}

func TestEventStreamCoalescesBursts(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.feed.heartbeat, srv.feed.minGap = time.Hour, 200*time.Millisecond
	ts := eventsServer(t, srv.Handler())
	st := openStream(t, ts.Client(), ts.URL+eventsPath)
	st.next(t)
	start := time.Now()
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 100 {
				srv.bumpGeneration()
			}
		})
	}
	wg.Wait()
	want, n := srv.feed.version(), 0
	for v := ""; v != want; n++ {
		if v = st.next(t); v == "" {
			t.Fatal("stream ended")
		}
	}
	if most := int(time.Since(start)/srv.feed.minGap) + 1; n > most {
		t.Errorf("1000 changes made %d events, want at most %d", n, most)
	}
}

func TestEventStreamNeedsThePagesAuthentication(t *testing.T) {
	srv, st := newTestServer(t)
	srv.feed.heartbeat = 30 * time.Millisecond
	srv.feed.minGap = 0
	tok, secret, err := st.CreateToken(store.TokenRoleRead, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	h := WithAuthConfig(AuthConfig{Tokens: st, UIToken: "ui-token", ReadToken: "read-token", IngestToken: "ingest-token"}, srv.Handler())
	ts := eventsServer(t, h)
	for _, bad := range []string{"", "Bearer nope", "Bearer ingest-token"} {
		if s := openStream(t, ts.Client(), ts.URL+eventsPath, "Authorization", bad); s.StatusCode != http.StatusUnauthorized {
			t.Errorf("%q = %d, want 401", bad, s.StatusCode)
		}
	}
	keeps := openStream(t, ts.Client(), ts.URL+eventsPath, "Authorization", "Bearer read-token")
	revoked := openStream(t, ts.Client(), ts.URL+eventsPath, "Authorization", "Bearer "+secret)
	keeps.next(t)
	revoked.next(t)
	revoked.next(t) // a heartbeat: still allowed
	if ok, err := st.RevokeToken(tok.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	revoked.ended(t)
	if keeps.next(t) == "" {
		t.Error("revoking one token ended another's stream")
	}
	if s := openStream(t, ts.Client(), ts.URL+eventsPath, "Authorization", "Bearer "+secret); s.StatusCode != http.StatusUnauthorized {
		t.Errorf("a revoked token reconnected: %d", s.StatusCode)
	}
}

// A cookie minted from a token, and a server opened without any, are held to
// the same check: the second starts needing a token as soon as one is issued.
func TestEventStreamEndsWhenAccessDoes(t *testing.T) {
	srv, st := newTestServer(t)
	srv.feed.heartbeat = 30 * time.Millisecond
	a := WithAuthConfig(AuthConfig{Tokens: st}, srv.Handler()).(*authHandler)
	ts := eventsServer(t, a)
	open := openStream(t, ts.Client(), ts.URL+eventsPath)
	open.next(t)
	tok, _, err := st.CreateToken(store.TokenRoleRead, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.resetCounts()
	open.ended(t)

	_, hash, _, err := st.TokenHash(context.Background(), tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	cookie := openStream(t, ts.Client(), ts.URL+eventsPath, "Cookie", cookieName+"="+issuedCookieValue(tok.ID, hash))
	if cookie.StatusCode != 200 {
		t.Fatalf("cookie = %d", cookie.StatusCode)
	}
	cookie.next(t)
	// Another token keeps the server protected once this one is gone.
	if _, _, err := st.CreateToken(store.TokenRoleRead, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RevokeToken(tok.ID); err != nil {
		t.Fatal(err)
	}
	cookie.ended(t)
}

func TestEventStreamRefusals(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := eventsServer(t, srv.Handler())
	url := ts.URL + eventsPath
	if s := openStream(t, ts.Client(), url, "Sec-Fetch-Site", "cross-site"); s.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site = %d", s.StatusCode)
	}
	if s := openStream(t, ts.Client(), url+"?browser="+strings.Repeat("x", 65)); s.StatusCode != http.StatusBadRequest {
		t.Errorf("long browser id = %d", s.StatusCode)
	}
	resp, err := ts.Client().Post(url, "text/plain", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST = %d", resp.StatusCode)
	}

	var mine []*testStream
	for range maxStreamsPerBrowser {
		s := openStream(t, ts.Client(), url+"?browser=me")
		s.next(t)
		mine = append(mine, s)
	}
	if s := openStream(t, ts.Client(), url+"?browser=me"); s.StatusCode != http.StatusTooManyRequests {
		t.Errorf("one too many tabs = %d", s.StatusCode)
	}
	if s := openStream(t, ts.Client(), url+"?browser=you"); s.StatusCode != http.StatusOK {
		t.Errorf("another browser = %d", s.StatusCode)
	}
	mine[0].cancel()
	eventually(t, "a closed tab's place is free", func() bool {
		srv.feed.mu.Lock()
		defer srv.feed.mu.Unlock()
		return srv.feed.byBrowser["me"] < maxStreamsPerBrowser
	})
	if s := openStream(t, ts.Client(), url+"?browser=me"); s.StatusCode != http.StatusOK {
		t.Errorf("after closing a tab = %d", s.StatusCode)
	}
}

func TestChangeFeedIsCapped(t *testing.T) {
	f := newChangeFeed()
	var all []*eventStream
	for i := range maxEventStreams {
		st, code := f.open(fmt.Sprint(i))
		if st == nil {
			t.Fatalf("stream %d refused: %d", i, code)
		}
		all = append(all, st)
	}
	if st, code := f.open("last"); st != nil || code != http.StatusServiceUnavailable {
		t.Errorf("over the cap: %v %d", st, code)
	}
	for _, st := range all {
		f.leave(st)
	}
	if len(f.streams) != 0 || len(f.byBrowser) != 0 {
		t.Errorf("left behind: %d streams, %d browsers", len(f.streams), len(f.byBrowser))
	}
}

// Streams come and go while changes are published; none may outlive its
// client, whether it is idle, waiting out a gap or being written to.
func TestEventStreamsLeaveNothingBehind(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.feed.heartbeat, srv.feed.minGap = 10*time.Millisecond, 5*time.Millisecond
	ts := eventsServer(t, srv.Handler())
	tr := &http.Transport{}
	c := &http.Client{Transport: tr}
	before := runtime.NumGoroutine()
	stop := make(chan struct{})
	var publisher, readers sync.WaitGroup
	publisher.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				srv.bumpGeneration()
			}
		}
	})
	for i := range 40 {
		readers.Go(func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+eventsPath, nil)
			resp, err := c.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			buf := make([]byte, 64)
			for range i % 5 {
				if _, err := resp.Body.Read(buf); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	readers.Wait()
	close(stop)
	publisher.Wait()
	eventually(t, "every stream is gone", func() bool { return srv.feed.openStreams() == 0 })
	tr.CloseIdleConnections()
	eventually(t, "every goroutine is gone", func() bool { return runtime.NumGoroutine() <= before })
}

func TestShutdownDoesNotWaitForStreams(t *testing.T) {
	srv, _ := newTestServer(t)
	ts := eventsServer(t, srv.Handler())
	ts.Config.RegisterOnShutdown(srv.CloseStreams)
	st := openStream(t, ts.Client(), ts.URL+eventsPath)
	st.next(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := ts.Config.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown waited for an open page: %v", err)
	}
	st.ended(t)
	srv.CloseStreams() // twice is harmless
	if rec := get(t, srv, eventsPath); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a stream opened after shutdown: %d", rec.Code)
	}
}

// HTTP/2 enforces a write deadline even when nothing is being written.
func TestEventStreamOutlivesTheWriteTimeoutOverHTTP2(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.feed.heartbeat = 100 * time.Millisecond
	ts := httptest.NewUnstartedServer(srv.Handler())
	ts.EnableHTTP2 = true
	ts.Config.WriteTimeout = 150 * time.Millisecond
	ts.StartTLS()
	t.Cleanup(ts.Close)
	st := openStream(t, ts.Client(), ts.URL+eventsPath)
	if st.ProtoMajor != 2 {
		t.Fatalf("spoke %s", st.Proto)
	}
	for range 6 {
		if st.next(t) == "" {
			t.Fatal("the stream was cut")
		}
	}
}
