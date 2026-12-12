package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestOTelCommand(t *testing.T) {
	db := seededDB(t)
	var mu sync.Mutex
	paths := map[string]int{}
	var key string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		paths[r.URL.Path]++
		key = r.Header.Get("X-Key")
	}))
	defer srv.Close()

	headers := filepath.Join(t.TempDir(), "headers")
	if err := os.WriteFile(headers, []byte("X-Key=secret%21\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// -out writes the requests and sends nothing.
	out, code := cli(t, "otel", "-db", db, "-otel-endpoint", srv.URL, "-out", "-")
	if code != 0 || !strings.Contains(out, `"path":"/v1/traces"`) || !strings.Contains(out, `"path":"/v1/metrics"`) {
		t.Fatalf("otel -out - = %d %s", code, out)
	}
	if len(paths) != 0 {
		t.Errorf("-out sent requests: %v", paths)
	}

	out, code = cli(t, "otel", "-db", db, "-otel-endpoint", srv.URL, "-otel-headers-file", headers)
	if code != 0 || !strings.Contains(out, "exported 2 calls and 0 tool calls") {
		t.Fatalf("otel = %d %s", code, out)
	}
	if paths["/v1/traces"] != 1 || paths["/v1/metrics"] != 1 || key != "secret!" {
		t.Errorf("collector saw %v with key %q", paths, key)
	}

	out, code = cli(t, "otel", "-db", db, "-otel-endpoint", srv.URL)
	if code != 0 || !strings.Contains(out, "nothing new to export") {
		t.Errorf("second otel = %d %s", code, out)
	}

	// Metrics only, after a reset: everything again, no traces.
	out, code = cli(t, "otel", "-db", db, "-otel-endpoint", srv.URL, "-otel-signals", "metrics", "-otel-reset")
	if code != 0 || !strings.Contains(out, "exported 2 calls") || paths["/v1/traces"] != 1 || paths["/v1/metrics"] != 2 {
		t.Errorf("metrics-only otel = %d %s, collector saw %v", code, out, paths)
	}

	// The standard environment variable is honoured.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	if out, code := cli(t, "otel", "-db", db, "-otel-reset"); code != 0 || !strings.Contains(out, srv.URL) {
		t.Errorf("env endpoint: %d %s", code, out)
	}

	for _, bad := range [][]string{
		{"-otel-signals", "logs"},
		{"-otel-signals", ","},
		{"-otel-endpoint", "localhost:4318"},
		{"-otel-reset", "-out", "-"},
	} {
		if out, code := cli(t, append([]string{"otel", "-db", db}, bad...)...); code == 0 {
			t.Errorf("%v accepted: %s", bad, out)
		}
	}
}

func TestOTelCommandCollectorDown(t *testing.T) {
	db := seededDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()
	out, code := cli(t, "otel", "-db", db, "-otel-endpoint", srv.URL)
	if code == 0 || !strings.Contains(out, "401") {
		t.Errorf("a refusing collector: %d %s", code, out)
	}
}

func TestPlural(t *testing.T) {
	if plural(1, "call") != "1 call" || plural(0, "tool call") != "0 tool calls" {
		t.Error(plural(1, "call"), plural(0, "tool call"))
	}
}

func TestServeRefusesBadOTelFlags(t *testing.T) {
	db := seededDB(t)
	out, code := cli(t, "serve", "-db", db, "-addr", "127.0.0.1:0", "-otel-every", "1m", "-otel-signals", "logs")
	if code == 0 || !strings.Contains(out, "otel-signals") {
		t.Errorf("serve with a bad signal: %d %s", code, out)
	}
}
