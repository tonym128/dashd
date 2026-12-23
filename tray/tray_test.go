package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fakeServer(t *testing.T, token string, line string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token != "" && r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/line":
			w.Write([]byte(line))
		case "/api/summary":
			w.Write([]byte(`{"burn":[{"Label":"Today","Value":"$1.50","Delta":"+20%"},{"Label":"Last 7 days","Value":"$9.00","Delta":"no prior spend"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchAndFormat(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	srv := fakeServer(t, "tok", `{"today_usd":1.5,"limit":{"account":"max","window":"5h","percent":85,"reset":"2026-12-11T09:30:00Z"}}`)
	c := &Client{Base: srv.URL + "/", Token: "tok", HTTP: newHTTPClient()}
	s := c.Fetch(context.Background(), now)
	if s.Err != nil {
		t.Fatal(s.Err)
	}
	if s.Title() != "$1.50 · 85%" || s.Level() != LevelWarn {
		t.Errorf("title %q level %v", s.Title(), s.Level())
	}
	if !strings.Contains(s.Tooltip(), "max 5h: 85%, resets in 30m") {
		t.Errorf("tooltip %q", s.Tooltip())
	}
	lines := strings.Join(s.Lines(), "|")
	// This server has no /api/limits, so the tightest window comes from /api/line.
	if lines != "Today: $1.50 (+20%)|Last 7 days: $9.00|🟡 max 5h: 85%, resets in 30m|Updated 09:00" {
		t.Errorf("lines %q", lines)
	}

	// Without a limit, and without the cost cards.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/line" {
			w.Write([]byte(`{"today_usd":1234.5}`))
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv2.Close()
	s = (&Client{Base: srv2.URL, HTTP: newHTTPClient()}).Fetch(context.Background(), now)
	if s.Title() != "$1,234" || s.Level() != LevelOK || s.Lines()[0] != "Today: $1,234" {
		t.Errorf("no limit: %q %v %v", s.Title(), s.Level(), s.Lines())
	}

	// Errors: a bad token, an unreachable server, a server error.
	for name, c := range map[string]*Client{
		"token":       {Base: srv.URL, Token: "wrong", HTTP: newHTTPClient()},
		"unreachable": {Base: "http://127.0.0.1:1", HTTP: newHTTPClient()},
		"server":      {Base: srv2.URL + "/nope", HTTP: newHTTPClient()},
	} {
		s := c.Fetch(context.Background(), now)
		if s.Err == nil || s.Level() != LevelUnknown || s.Title() != "dashd ?" || !strings.HasPrefix(s.Lines()[0], "Not updated") || !strings.HasPrefix(s.Tooltip(), "dashd: ") {
			t.Errorf("%s: %+v", name, s)
		}
	}
	if (Status{HasPct: true, Percent: 120}).Level() != LevelOver {
		t.Error("over")
	}
}

func TestResetTextAndMoney(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		-time.Minute:        "now",
		5 * time.Hour:       "14:00",
		30 * time.Hour:      "Sat 15:00",
		10 * 24 * time.Hour: "Dec 21 09:00",
	} {
		if got := resetText(now.Add(d), now); got != want {
			t.Errorf("resetText(+%v) = %q, want %q", d, got, want)
		}
	}
	if (currency{}).text(0.5) != "$0.50" || (currency{}).text(150) != "$150.0" {
		t.Error("money")
	}
}

func TestIcons(t *testing.T) {
	for _, st := range []Status{{Err: errNotRead}, {}, {HasPct: true, Percent: 42}, {HasPct: true, Percent: 85}, {HasPct: true, Percent: 130}} {
		for _, data := range [][]byte{IconPNG(st), TemplatePNG(st)} {
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil || img.Bounds().Dx() != iconSize {
				t.Fatalf("%+v: %v", st, err)
			}
		}
	}
	// The arc takes the level's colour and fills to the percentage: at the
	// top of the bowl (27, 23) it is filled at 85%, not at 10%.
	at := func(st Status, x, y int) color.NRGBA {
		img, _ := png.Decode(bytes.NewReader(IconPNG(st)))
		return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
	}
	if c := at(Status{HasPct: true, Percent: 85}, 27, 23); c != levelColor[LevelWarn] {
		t.Errorf("85%%: %v", c)
	}
	if c := at(Status{HasPct: true, Percent: 10}, 27, 23); c == levelColor[LevelOK] || c == tileColor {
		t.Errorf("10%%: the top of the bowl should be the faint track, got %v", c)
	}
	if c := at(Status{}, 0, 0); c.A != 0 {
		t.Errorf("the tile's corner should be transparent: %v", c)
	}
	if c := at(Status{}, 49, 30); c != inkColor {
		t.Errorf("stem: %v", c)
	}
	p := IconPNG(Status{})
	ico := ICO(p)
	if binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint32(ico[14:]) != uint32(len(p)) ||
		binary.LittleEndian.Uint32(ico[18:]) != 22 || !bytes.Equal(ico[22:], p) {
		t.Error("ico header")
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "tray.json")
	tokFile := filepath.Join(dir, "read.token")
	os.WriteFile(tokFile, []byte(" secret \n"), 0o600)
	var errb bytes.Buffer

	o, err := parseArgs([]string{"-config", cfg, "-remote", "https://dashd.example/", "-read-token-file", tokFile, "-interval", "2m"}, &errb)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.load(); err != nil || o.token != "secret" || o.Remote != "https://dashd.example" {
		t.Fatalf("load: %v %+v", err, o)
	}
	if path, err := o.saveConfig(); err != nil || path != cfg {
		t.Fatalf("save: %v", err)
	}
	if fi, _ := os.Stat(cfg); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("config mode %v", fi.Mode())
	}
	// A bare start reads the saved defaults; a flag still wins.
	o, _ = parseArgs([]string{"-config", cfg}, &errb)
	if err := o.load(); err != nil || o.Remote != "https://dashd.example" || o.Interval != 2*time.Minute || o.token != "secret" {
		t.Errorf("saved: %v %+v", err, o)
	}
	o, _ = parseArgs([]string{"-config", cfg, "-remote", "http://other:1", "-interval", "1s"}, &errb)
	if err := o.load(); err != nil || o.Remote != "http://other:1" || o.Interval != 10*time.Second {
		t.Errorf("override: %+v", o)
	}
	// The token can come from the environment instead.
	t.Setenv("DASHD_READ_TOKEN", "envtok")
	o, _ = parseArgs([]string{"-config", filepath.Join(dir, "none.json")}, &errb)
	if err := o.load(); err != nil || o.token != "envtok" || o.Remote != defaultRemote {
		t.Errorf("env: %v %+v", err, o)
	}
	for _, args := range [][]string{{"-remote", "ftp://x"}, {"-read-token-file", filepath.Join(dir, "missing")}} {
		o, _ := parseArgs(append(args, "-config", filepath.Join(dir, "none.json")), &errb)
		if err := o.load(); err == nil {
			t.Errorf("%v accepted", args)
		}
	}
	os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{"), 0o600)
	o, _ = parseArgs([]string{"-config", filepath.Join(dir, "bad.json")}, &errb)
	if err := o.load(); err == nil {
		t.Error("bad config accepted")
	}
	for _, args := range [][]string{{"-autostart", "maybe"}, {"extra"}, {"-nope"}} {
		if _, err := parseArgs(args, &errb); err == nil {
			t.Errorf("%v parsed", args)
		}
	}
}

func TestRunCommands(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	var out, errb bytes.Buffer
	if code := run([]string{"-version"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "dashd-tray dev") {
		t.Errorf("version: %d %s", code, out.String())
	}
	out.Reset()
	cfg := filepath.Join(dir, "tray.json")
	if code := run([]string{"-config", cfg, "-remote", "https://d.example", "-save"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "Saved") {
		t.Errorf("save: %d %s %s", code, out.String(), errb.String())
	}
	if code := run([]string{"-bogus"}, &out, &errb); code != 2 {
		t.Errorf("bad flag: %d", code)
	}
	if code := run([]string{"-config", cfg, "-remote", "nope"}, &out, &errb); code != 1 {
		t.Errorf("bad remote: %d", code)
	}
	if autostartValue(`C:\x\dashd-tray.exe`) != `"C:\x\dashd-tray.exe"` {
		t.Error("autostart value")
	}
}

func TestFetchAllLimits(t *testing.T) {
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/line":
			w.Write([]byte(`{"today_usd":2,"limit":{"account":"x","window":"y","percent":100}}`))
		case "/api/limits":
			w.Write([]byte(`{"windows":[
			 {"account":"Claude Pro","window":"5-hour","percent":60,"reset":"2026-12-11T12:00:00Z","provider":{"utilization":70,"resets_at":"2026-12-11T11:30:00Z"}},
			 {"account":"Claude Pro","window":"weekly","percent":45,"reset":"2026-12-15T09:00:00Z"},
			 {"account":"Gemini","window":"weekly","reset":"2026-12-17T00:00:00Z","provider":{"utilization":100,"resets_at":"2026-12-13T13:42:00Z"}},
			 {"account":"Gemini","window":"5-hour"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := (&Client{Base: srv.URL, HTTP: newHTTPClient()}).Fetch(context.Background(), now)
	if s.Err != nil {
		t.Fatal(s.Err)
	}
	// Every window with a percentage, tightest first, the provider's figures
	// preferred; a window with no percentage is left out.
	var names []string
	for _, l := range s.Limits {
		names = append(names, l.text(now))
	}
	want := "Gemini weekly: 100%, resets Sun 13:42|Claude Pro 5-hour: 70%, resets 11:30|Claude Pro weekly: 45%, resets Tue 09:00"
	if got := strings.Join(names, "|"); got != want {
		t.Errorf("limits %q\nwant   %q", got, want)
	}
	// The spent weekly window resets days away, so the icon follows the 5-hour one.
	if s.Percent != 70 || s.Level() != LevelOK || s.Title() != "$2.00 · 70%" {
		t.Errorf("icon window %v%% level %v title %q", s.Percent, s.Level(), s.Title())
	}
	lines := strings.Join(s.Lines(), "|")
	if !strings.Contains(lines, "🔴 Gemini weekly: 100%") || !strings.Contains(lines, "🟢 Claude Pro 5-hour: 70%") {
		t.Errorf("lines %q", lines)
	}
	if tip := s.Tooltip(); strings.Count(tip, "\n") != 3 {
		t.Errorf("tooltip %q", tip)
	}

	// A spent window that resets within a day still turns the icon red.
	soon := Limit{Name: "Claude Pro 5-hour", Percent: 100, Reset: now.Add(3 * time.Hour)}
	later := Limit{Name: "Gemini weekly", Percent: 100, Reset: now.Add(60 * time.Hour)}
	if !soon.countsForIcon(now) || later.countsForIcon(now) || !(Limit{Percent: 100}).countsForIcon(now) {
		t.Error("countsForIcon")
	}
}

func TestAlerterNotifiesOncePerRise(t *testing.T) {
	var a alerter
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	st := func(pcts ...float64) Status {
		s := Status{At: at}
		for i, p := range pcts {
			s.Limits = append(s.Limits, Limit{Name: []string{"A", "B"}[i], Percent: p})
		}
		return s
	}
	steps := []struct {
		s    Status
		want string
	}{
		{st(50, 10), ""},
		{st(82, 10), "dashd: A at 82%|A: 82%"},
		{st(90, 85), "dashd: B at 85%|B: 85%"},
		{Status{Err: errNotRead}, ""},
		{st(101, 85), "dashd: A limit reached|A: 101%"},
		{st(100, 100), "dashd: B limit reached|B: 100%"},
		{st(10, 100), ""},
		{st(85, 100), "dashd: A at 85%|A: 85%"},
	}
	for i, step := range steps {
		var got []string
		for _, al := range a.check(step.s) {
			got = append(got, al.title+"|"+al.body)
		}
		if g := strings.Join(got, ";"); g != step.want {
			t.Errorf("step %d: %q, want %q", i, g, step.want)
		}
	}
}

func TestNotifyFlagIsSaved(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "tray.json")
	var errb bytes.Buffer
	o, err := parseArgs([]string{"-config", cfg, "-notify=false"}, &errb)
	if err != nil || !o.NoNotify {
		t.Fatalf("%+v %v", o, err)
	}
	o.Remote = "http://127.0.0.1:8753"
	if _, err := o.saveConfig(); err != nil {
		t.Fatal(err)
	}
	o2, _ := parseArgs([]string{"-config", cfg}, &errb)
	if err := o2.load(); err != nil || !o2.NoNotify {
		t.Fatalf("saved -notify=false not loaded: %+v %v", o2, err)
	}
	o3, _ := parseArgs([]string{"-config", cfg, "-notify"}, &errb)
	if err := o3.load(); err != nil || o3.NoNotify {
		t.Fatalf("-notify must override the saved value: %v", err)
	}
}

func TestAutoUpdateFlagIsSaved(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "tray.json")
	var errb bytes.Buffer
	o, err := parseArgs([]string{"-config", cfg, "-auto-update"}, &errb)
	if err != nil || !o.AutoUpdate {
		t.Fatalf("%+v %v", o, err)
	}
	if _, err := o.saveConfig(); err != nil {
		t.Fatal(err)
	}
	o2, _ := parseArgs([]string{"-config", cfg}, &errb)
	if err := o2.load(); err != nil || !o2.AutoUpdate {
		t.Fatalf("saved -auto-update not loaded: %+v %v", o2, err)
	}
	o3, _ := parseArgs([]string{"-config", cfg, "-auto-update=false"}, &errb)
	if err := o3.load(); err != nil || o3.AutoUpdate {
		t.Fatalf("-auto-update=false must override the saved value: %v", err)
	}
}
