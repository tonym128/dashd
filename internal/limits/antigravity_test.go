package limits

import (
	"context"
	"errors"
	"testing"
	"time"
)

// agyUsage is the shape of `agy usage --json`, trimmed, with the weekly Gemini
// limit spent (which disables the five-hour one).
const agyUsage = `{"conversation_id":"","status":"SUCCESS","response":"...","command":{"name":"usage","data":{"groups":[
 {"name":"Gemini Models","buckets":[
  {"id":"gemini-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2026-12-13T13:42:23Z"},
  {"id":"gemini-5h","window":"5h","disabled":true,"remaining_fraction":1}]},
 {"name":"Claude and GPT models","buckets":[
  {"id":"3p-weekly","window":"weekly","remaining_fraction":0.75},
  {"id":"3p-5h","window":"5h","remaining_fraction":1}]}]}}}`

func TestAntigravityReader(t *testing.T) {
	now := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)
	var gotArgs []string
	r := AntigravityReader{Path: "/opt/agy", Now: func() time.Time { return now },
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			gotArgs = append([]string{path}, args...)
			return []byte(agyUsage), nil
		}}
	rs, err := r.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(gotArgs) != 3 || gotArgs[0] != "/opt/agy" || gotArgs[1] != "usage" || gotArgs[2] != "--json" {
		t.Fatalf("ran %q", gotArgs)
	}
	want := map[string]float64{"gemini-weekly": 100, "3p-weekly": 25, "3p-5h": 0}
	if len(rs) != len(want) {
		t.Fatalf("readings = %+v", rs)
	}
	for _, x := range rs {
		if x.Provider != ProviderAntigravity || want[x.Window] != x.Utilization || !x.ObservedAt.Equal(now) {
			t.Errorf("reading %+v", x)
		}
		if x.Window == "gemini-weekly" && !x.ResetsAt.Equal(time.Date(2026, 12, 13, 13, 42, 23, 0, time.UTC)) {
			t.Errorf("reset = %v", x.ResetsAt)
		}
	}

	for name, body := range map[string]string{
		"not json": `nope`, "failed": `{"status":"ERROR"}`, "no buckets": `{"status":"SUCCESS","command":{"data":{"groups":[]}}}`,
	} {
		r.Run = func(context.Context, string, ...string) ([]byte, error) { return []byte(body), nil }
		if _, err := r.Read(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestAntigravityReaderNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := AntigravityReader{Home: t.TempDir()}.Read(context.Background())
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
}

type fakeReader struct {
	rs  []Reading
	err error
}

func (f fakeReader) Read(context.Context) ([]Reading, error) { return f.rs, f.err }

func TestMultiReader(t *testing.T) {
	one := []Reading{{Provider: "antigravity", Window: "3p-5h"}}
	missing := fakeReader{err: ErrNoCredentials}
	gone := fakeReader{err: ErrNotInstalled}
	broken := fakeReader{err: errors.New("status 500")}

	// A provider that is not on this machine is skipped quietly.
	if rs, err := (MultiReader{missing, fakeReader{rs: one}}).Read(context.Background()); err != nil || len(rs) != 1 {
		t.Errorf("missing + ok = %v %v", rs, err)
	}
	// Other failures are reported, alongside what was read.
	if rs, err := (MultiReader{broken, fakeReader{rs: one}}).Read(context.Background()); err == nil || len(rs) != 1 {
		t.Errorf("broken + ok = %v %v", rs, err)
	}
	// Nothing found anywhere is still worth saying.
	if _, err := (MultiReader{missing, gone}).Read(context.Background()); !errors.Is(err, ErrNoCredentials) || !errors.Is(err, ErrNotInstalled) {
		t.Errorf("none found = %v", err)
	}
}
