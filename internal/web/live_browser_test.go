package web

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// liveProbe is probe in real time, with the event stream: the page posts what
// body returns, because --dump-dom would wait for the stream to end.
func liveProbe(t *testing.T, h http.Handler, path, body string, out any) {
	t.Helper()
	browser := findBrowser(t)
	result := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__probe":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<!doctype html><iframe id="f" width="1280" height="900" src="%s"></iframe><script>
const f = document.getElementById('f');
const sleep = ms => new Promise(r => setTimeout(r, ms));
// until waits for a condition, and reports whether it came true.
const until = async (ok, ms) => { for (const end = Date.now() + ms; Date.now() < end; await sleep(50)) if (ok()) return true; return false; };
f.onload = async () => {
  f.onload = null;
  let v;
  try { v = await (async (win, sleep) => { const doc = win.document; %s })(f.contentWindow, sleep); }
  catch (e) { v = { error: String(e && e.stack || e) }; }
  fetch('/__result', { method: 'POST', body: JSON.stringify(v) });
};
</script>`, path, body)
		case "/__result":
			b, _ := io.ReadAll(r.Body)
			select {
			case result <- b:
			default:
			}
		default:
			h.ServeHTTP(&framable{ResponseWriter: w}, r)
		}
	}))
	defer srv.Close()
	cmd := exec.Command(browser, "--headless", "--disable-gpu", "--no-sandbox", "--no-first-run",
		"--disable-dev-shm-usage", "--user-data-dir="+filepath.Join(t.TempDir(), "p"), "--window-size=1600,1000",
		"--remote-debugging-port=0", srv.URL+"/__probe")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		time.Sleep(200 * time.Millisecond) // its children let go of the profile
	}()
	select {
	case raw := <-result:
		var failed struct{ Error string }
		if json.Unmarshal(raw, &failed); failed.Error != "" {
			t.Fatal(failed.Error)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("probe returned %s: %v", raw, err)
		}
	case <-time.After(90 * time.Second):
		t.Fatal("the probe never finished")
	}
}

// The whole path in a real browser: a push reaches an open page, which redraws
// in place, but not while the reader is typing, and only marks the button for
// someone who turned refreshing off.
func TestBrowserLiveUpdates(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.Generated = time.Now
	srv.CachePayloads = true
	ingest, err := json.Marshal(oneSession("u-live", "live-box", 1))
	if err != nil {
		t.Fatal(err)
	}
	srv.feed.minGap = 50 * time.Millisecond
	seedReq := oneSession("u-first", "first-box", 1)
	if rec := post(srv.Handler(), "/api/ingest", ingestBody(t, seedReq), nil); rec.Code != 200 {
		t.Fatal(rec.Body)
	}
	var got struct {
		Mode, Button                 string
		Typing, Redrawn, SamePage    bool
		Open, OffRedrawn, OffNoticed bool
		Search                       string
	}
	liveProbe(t, srv.Handler(), "/?range=all&view=breakdown", fmt.Sprintf(`
		const push = machine => win.fetch('/api/ingest', { method: 'POST', headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify(%s).replaceAll('live', machine) });
		const has = m => (doc.getElementById('machines-tbody') || doc.body).textContent.includes(m);
		const button = () => doc.querySelector('.topbar [data-reload]').textContent;
		const r = { Mode: doc.getElementById('auto-refresh').value };
		await sleep(1500);
		win.stillHere = true;
		doc.querySelector('[data-toggle-project]').click();
		const search = doc.getElementById('sessions-search');
		win.dashdSetView('sessions');
		search.focus(); search.value = 'half typed';
		await push('second');
		r.Typing = await until(() => has('second-box'), 9000);
		r.Button = button();
		r.Search = search.value;
		search.blur();
		r.Redrawn = await until(() => has('second-box'), 9000);
		r.SamePage = win.stillHere === true;
		r.Open = !!doc.querySelector('#projects-tbody tr.expanded');
		const choice = doc.getElementById('auto-refresh');
		choice.value = '0'; choice.dispatchEvent(new win.Event('change'));
		await push('third');
		r.OffNoticed = await until(() => button() !== 'Refresh', 9000);
		r.OffRedrawn = has('third-box');
		return r;`, ingest), &got)
	if got.Mode != "live" {
		t.Errorf("a new reader's choice is %q", got.Mode)
	}
	if got.Typing || got.Search != "half typed" {
		t.Errorf("redrew under someone typing: %+v", got)
	}
	if got.Button != "Refresh (new data)" {
		t.Errorf("waiting data is not shown: %q", got.Button)
	}
	if !got.Redrawn || !got.SamePage || !got.Open {
		t.Errorf("did not redraw in place: %+v", got)
	}
	if !got.OffNoticed || got.OffRedrawn {
		t.Errorf("with refreshing off: %+v", got)
	}
}
