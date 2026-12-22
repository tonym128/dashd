package main

import (
	"bytes"
	"flag"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// No test may read the config file of whoever runs it.
func init() {
	userConfigDir = func() (string, error) { return "", os.ErrNotExist }
	_ = os.Unsetenv("DASHD_CONFIG")
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// configured is argv parsed and merged with a config file, up to where run
// would go on to read the environment.
func configured(t *testing.T, body string, argv ...string) options {
	t.Helper()
	o, command, err := parseArgs(append([]string{"-config", writeConfig(t, body)}, argv...))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyConfig(&o, command); err != nil {
		t.Fatal(err)
	}
	return o
}

func configError(t *testing.T, body string) string {
	t.Helper()
	fs := newFlagSet(new(options), io.Discard)
	_, err := loadConfigFile(writeConfig(t, body), true, fs)
	if err == nil {
		t.Fatalf("config %s was accepted", body)
	}
	return err.Error()
}

func TestConfigPrecedence(t *testing.T) {
	const body = `{
		"interval": "1m", "backup-keep": 3, "git": true, "daily-budget": 2.5,
		"remote": "https://file.example",
		"push": {"interval": "5m", "redact-paths": "home"},
		"serve": {"interval": "9m"}
	}`
	o := configured(t, body, "push")
	if o.interval != 5*time.Minute || o.redactPaths != "home" {
		t.Errorf("a command's own settings should win: interval %v, redact-paths %q", o.interval, o.redactPaths)
	}
	if o.backupKeep != 3 || !o.git || o.dailyBudget != 2.5 {
		t.Errorf("shared settings not applied: %d %v %v", o.backupKeep, o.git, o.dailyBudget)
	}
	if o = configured(t, body, "scan"); o.interval != time.Minute || o.redactPaths != "none" {
		t.Errorf("another command's settings leaked into scan: %v %q", o.interval, o.redactPaths)
	}
	// The command line wins, including when it repeats a default.
	if o = configured(t, body, "push", "-interval", "30s", "-git=false"); o.interval != 30*time.Second || o.git {
		t.Errorf("the command line should win: %v %v", o.interval, o.git)
	}

	// The environment is read later, by run; the file must leave room for it.
	t.Setenv("DASHD_REMOTE", "https://env.example")
	if o = configured(t, body, "push"); o.remote != "" {
		t.Errorf("remote = %q; DASHD_REMOTE should win over the file", o.remote)
	}
	t.Setenv("DASHD_REMOTE", "")
	if o = configured(t, body, "push"); o.remote != "https://file.example" {
		t.Errorf("remote = %q, want the file's", o.remote)
	}
}

// TestConfigTokenPrecedence: -auth-token and -auth-token-file are one setting,
// so a source that is ahead with either decides both.
func TestConfigTokenPrecedence(t *testing.T) {
	dir := t.TempDir()
	tokenFile := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(p)
	}
	argvFile, cfgFile := tokenFile("argv-file"), tokenFile("config-file")
	inline, byFile := `{"auth-token": "config-inline"}`, `{"auth-token-file": "`+cfgFile+`"}`
	for _, tc := range []struct {
		name, body, env string
		argv            []string
		want            string
	}{
		{"file inline", inline, "", nil, "config-inline"},
		{"file by file", byFile, "", nil, "config-file"},
		{"environment over inline", inline, "env", nil, "env"},
		{"environment over file", byFile, "env", nil, "env"},
		{"argv file over inline", inline, "", []string{"-auth-token-file", argvFile}, "argv-file"},
		{"argv over file", byFile, "env", []string{"-auth-token", "argv"}, "argv"},
		{"argv empty over file", byFile, "", []string{"-auth-token", ""}, ""},
		{"own over shared", `{"auth-token": "shared", "serve": {"auth-token-file": "` + cfgFile + `"}}`, "", nil, "config-file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DASHD_AUTH_TOKEN", tc.env)
			o := configured(t, tc.body, append([]string{"serve"}, tc.argv...)...)
			if err := resolveSecrets(&o); err != nil {
				t.Fatal(err)
			}
			if o.authToken != tc.want {
				t.Errorf("token = %q, want %q", o.authToken, tc.want)
			}
		})
	}
}

func TestConfigErrorsNameTheKey(t *testing.T) {
	for _, tc := range []struct {
		body string
		want []string
	}{
		{`{"intervall": "1m"}`, []string{`"intervall"`, `"interval"`}},
		{`{"auth_token_file": "x"}`, []string{`"auth_token_file"`, `did you mean "auth-token-file"`}},
		{`{"authTokenFile": "x"}`, []string{`did you mean "auth-token-file"`}},
		{`{"-addr": "x"}`, []string{`did you mean "addr"`}},
		{`{"completely-different-thing": 1}`, []string{`"completely-different-thing"`, "dashd -h"}},
		{`{"pusj": {}}`, []string{`did you mean "push"`}},
		{`{"push": {"intervl": "1m"}}`, []string{`in "push"`, `did you mean "interval"`}},
		{`{"push": "1m"}`, []string{`"push" is a command`}},
		{`{"interval": 30}`, []string{`"interval"`, "duration"}},
		{`{"interval": "soon"}`, []string{`"interval"`, "duration"}},
		{`{"backup-keep": "7"}`, []string{`"backup-keep"`, "whole number"}},
		{`{"backup-keep": 1.5}`, []string{`"backup-keep"`, "whole number"}},
		{`{"daily-budget": true}`, []string{`"daily-budget"`, "a number"}},
		{`{"git": "yes"}`, []string{`"git"`, "true or false"}},
		{`{"addr": null}`, []string{`"addr"`, "a string"}},
		{`{"addr": ["a"]}`, []string{`"addr"`, "a string"}},
		{`{"git": true, "git": false}`, []string{`"git" is given twice`}},
		{`{"git": true} {}`, []string{"closing }"}},
		{`{"git": true,}`, []string{"not valid JSON"}},
		{`{"git": true`, []string{"not valid JSON"}},
		{`[]`, []string{"want a JSON object"}},
		{``, []string{"empty"}},
	} {
		got := configError(t, tc.body)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: error %q does not contain %q", tc.body, got, want)
			}
		}
	}
	if got := configError(t, `{"auth-token": 12345678}`); strings.Contains(got, "12345678") {
		t.Errorf("error repeats a secret: %s", got)
	}
}

func TestConfigRefusesOneShotFlags(t *testing.T) {
	fs := newFlagSet(new(options), io.Discard)
	for name := range commandLineOnly {
		if fs.Lookup(name) == nil {
			t.Errorf("commandLineOnly names -%s, which is not a flag", name)
		}
	}
	for _, name := range []string{"yes", "sql", "resync", "otel-reset", "once", "out", "install", "version",
		"config", "insecure-no-auth",
		// Refused by the rule about commands that change data or access.
		"before", "include-undated", "current-prices", "role", "id", "label", "email", "disabled"} {
		if f := fs.Lookup(name); f == nil || settable(f) {
			t.Errorf("-%s can be set from a config file", name)
			continue
		}
		if got := configError(t, `{"`+name+`": true}`); !strings.Contains(got, "command line") {
			t.Errorf("-%s: error %q does not say where it goes", name, got)
		}
	}
	// The rule must not swallow ordinary settings.
	for _, name := range []string{"db", "addr", "interval", "developer", "remote", "upstream", "template",
		"redact-paths", "limits-file", "auth-token-file", "webhook-url"} {
		if !settable(fs.Lookup(name)) {
			t.Errorf("-%s cannot be set from a config file", name)
		}
	}
}

// A developer or machine configured for this machine's usage is not whom an
// administrative command acts on.
func TestConfigDoesNotAimAdminCommands(t *testing.T) {
	const body = `{"developer": "maya", "machine": "laptop", "db": "/x.db"}`
	if o := configured(t, body, "scan"); o.developer != "maya" {
		t.Errorf("developer = %q for scan", o.developer)
	}
	for _, argv := range [][]string{{"token", "create"}, {"developer", "share"}, {"user", "add"}} {
		o := configured(t, body, argv...)
		if o.developer != "" || o.machineSet {
			t.Errorf("%v: developer %q, machineSet %v came from the file", argv, o.developer, o.machineSet)
		}
		if o.db != "/x.db" {
			t.Errorf("%v: db = %q, want the file's", argv, o.db)
		}
	}
	if got := configError(t, `{"user": {"developer": "maya"}}`); !strings.Contains(got, `"developer" cannot be set for user`) {
		t.Errorf("error = %q", got)
	}
}

// A shared db is the dashboard's; push's cursors must stay out of it.
func TestConfigSharedDBIsNotPushState(t *testing.T) {
	def := configured(t, `{}`, "push").db
	if got := configured(t, `{"db": "/dash.db"}`, "push").db; got != def {
		t.Errorf("push would keep its cursors in the dashboard database %q", got)
	}
	if got := configured(t, `{"push": {"db": "/old.db"}}`, "push").db; got != "/old.db" {
		t.Errorf("db = %q, want push's own", got)
	}
}

func TestConfigFileLocation(t *testing.T) {
	dir := t.TempDir()
	old := userConfigDir
	userConfigDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userConfigDir = old })
	load := func(argv ...string) (options, error) {
		o, command, err := parseArgs(argv)
		if err != nil {
			t.Fatal(err)
		}
		_, err = applyConfig(&o, command)
		return o, err
	}

	// No file: the options are exactly what the command line gave.
	plain, _, _ := parseArgs([]string{"serve", "-verbose"})
	o, err := load("serve", "-verbose")
	if err != nil {
		t.Fatalf("a missing default file is an error: %v", err)
	}
	newFlagSet(new(options), io.Discard).VisitAll(func(f *flag.Flag) {
		// Read both through a flag set bound to each.
		if a, b := flagText(plain, f.Name), flagText(o, f.Name); a != b {
			t.Errorf("-%s changed from %q to %q with no config file", f.Name, a, b)
		}
	})

	if err := os.MkdirAll(filepath.Join(dir, "dashd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dashd", "config.json"), []byte(`{"backup-keep": 9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if o, err = load("serve"); err != nil || o.backupKeep != 9 {
		t.Errorf("default file not read: %d, %v", o.backupKeep, err)
	}
	if o, err = load("serve", "-config", ""); err != nil || o.backupKeep != 7 {
		t.Errorf(`-config "" should read none: %d, %v`, o.backupKeep, err)
	}
	t.Setenv("DASHD_CONFIG", writeConfig(t, `{"backup-keep": 4}`))
	if o, err = load("serve"); err != nil || o.backupKeep != 4 {
		t.Errorf("DASHD_CONFIG not read: %d, %v", o.backupKeep, err)
	}
	if o, err = load("serve", "-config", writeConfig(t, `{"backup-keep": 5}`)); err != nil || o.backupKeep != 5 {
		t.Errorf("-config should win over DASHD_CONFIG: %d, %v", o.backupKeep, err)
	}
	missing := filepath.Join(dir, "missing.json")
	if _, err = load("serve", "-config", missing); err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("a named file that is missing gave %v", err)
	}
	t.Setenv("DASHD_CONFIG", missing)
	if _, err = load("serve"); err == nil {
		t.Error("a missing DASHD_CONFIG file is not an error")
	}
}

func flagText(o options, name string) string {
	saved := o
	fs := newFlagSet(&o, io.Discard)
	o = saved
	return fs.Lookup(name).Value.String()
}

// TestConfigCannotExpose: an address from the default file meets the same
// refusal as one from the command line, and nothing in it lifts that.
func TestConfigCannotExpose(t *testing.T) {
	if err := checkExposure(configured(t, `{"addr": "0.0.0.0:8753"}`, "serve")); err == nil {
		t.Error("a config file published a server with no token")
	}
	if err := checkExposure(configured(t, `{"addr": "0.0.0.0:8753", "auth-token": "s3cret"}`, "serve")); err != nil {
		t.Errorf("with a token: %v", err)
	}
	var stdout, stderr bytes.Buffer
	path := writeConfig(t, `{"addr": "0.0.0.0:0", "insecure-no-auth": true}`)
	if code := runCLI([]string{"serve", "-config", path, "-db", filepath.Join(t.TempDir(), "d.db")}, &stdout, &stderr); code == 0 {
		t.Error("insecure-no-auth was accepted from a config file")
	}
	if !strings.Contains(stderr.String(), `"insecure-no-auth"`) {
		t.Errorf("stderr = %q", &stderr)
	}
}

func TestConfigExpandsHome(t *testing.T) {
	home := defaultHome(t)
	o := configured(t, `{"db": "~/x/d.db", "project": "~/src/app"}`, "stats")
	if o.db != filepath.Join(home, "x/d.db") {
		t.Errorf("db = %q", o.db)
	}
	if o.project != "~/src/app" {
		t.Errorf("project = %q: stored redacted paths start with ~", o.project)
	}
}

func TestConfigWarnsAboutReadableSecrets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no permission bits")
	}
	warned := func(body string, mode os.FileMode) string {
		path := writeConfig(t, body)
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		defer slog.SetDefault(old)
		if _, err := loadConfigFile(path, true, newFlagSet(new(options), io.Discard)); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	const secret = `{"push": {"ingest-token": "s3cret"}}`
	got := warned(secret, 0o644)
	if !strings.Contains(got, "ingest-token") || !strings.Contains(got, "chmod 600") || strings.Contains(got, "s3cret") {
		t.Errorf("warning = %q", got)
	}
	if got := warned(secret, 0o600); got != "" {
		t.Errorf("a private file warned: %q", got)
	}
	if got := warned(`{"ingest-token-file": "/t", "addr": "127.0.0.1:1"}`, 0o644); got != "" {
		t.Errorf("a file with no secrets warned: %q", got)
	}
	if got := warned(`{}`, 0o666); !strings.Contains(got, "changed by any user") {
		t.Errorf("a world-writable file gave %q", got)
	}
}

func TestConfigCommand(t *testing.T) {
	t.Setenv("DASHD_READ_TOKEN", "env-secret")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "key=header-secret")
	t.Setenv("DASHD_NTFY_TOKEN", "env-secret")
	t.Setenv("DASHD_TZ", "Australia/Sydney")
	path := writeConfig(t, `{
		"auth-token": "file-secret", "db": "/dash.db", "tz": "UTC",
		"webhook-url": "https://hooks.example/services/hook-secret",
		"ntfy-url": "https://ntfy.sh/topic-secret",
		"push": {"interval": "5m", "remote": "https://user:url-secret@dash.example"}
	}`)
	show := func(argv ...string) (string, map[string]string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if code := runCLI(append([]string{"config", "-config", path}, argv...), &stdout, &stderr); code != 0 {
			t.Fatalf("exit %d: %s", code, &stderr)
		}
		rows := map[string]string{}
		for _, line := range strings.Split(stdout.String(), "\n") {
			if name, rest, ok := strings.Cut(line, " "); ok {
				rows[name] = strings.Join(strings.Fields(rest), " ")
			}
		}
		if strings.Contains(stdout.String()+stderr.String(), "secret ") || regexp.MustCompile(`(env|file|header|hook|topic|url|argv)-secret\b`).MatchString(stdout.String()) {
			t.Errorf("output shows a secret:\n%s", &stdout)
		}
		return stdout.String(), rows
	}

	out, rows := show("-ingest-token", "argv-secret", "-verbose")
	if !strings.Contains(out, path) || !strings.Contains(out, "settings for: "+defaultCommand) {
		t.Errorf("header does not name the file and command:\n%s", out)
	}
	for name, want := range map[string]string{
		"auth-token":        "(hidden) config file",
		"read-token":        "(hidden) environment (DASHD_READ_TOKEN)",
		"otel-headers-file": "(hidden) environment (OTEL_EXPORTER_OTLP_HEADERS)",
		"ingest-token":      "(hidden) command line",
		"verbose":           "true command line",
		"tz":                "Australia/Sydney environment (DASHD_TZ)",
		"webhook-url":       "(hidden) config file",
		"ntfy-url":          "(hidden) config file",
		"ntfy-token-file":   "(hidden) environment (DASHD_NTFY_TOKEN)",
		"interval":          "30s default",
		"db":                "/dash.db config file",
	} {
		if rows[name] != want {
			t.Errorf("%s = %q, want %q", name, rows[name], want)
		}
	}

	out, rows = show("push")
	if rows["interval"] != "5m0s config file (push)" || rows["remote"] != "https://dash.example/(hidden) config file (push)" {
		t.Errorf("push: interval %q, remote %q", rows["interval"], rows["remote"])
	}
	if !strings.Contains(out, "note: push keeps its own database") {
		t.Errorf("nothing says why db is not used:\n%s", out)
	}
}

// A mistake in the file must not reach the prompt a status line is drawn in,
// and must not stop -version.
func TestBrokenConfigStaysOutOfTheWay(t *testing.T) {
	path := writeConfig(t, `{"nope": 1}`)
	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"line", "-config", path}, &stdout, &stderr); code != 0 || stdout.String() != "\n" || stderr.Len() != 0 {
		t.Errorf("line: exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
	stdout.Reset()
	if code := runCLI([]string{"-version", "-config", path}, &stdout, &stderr); code != 0 || stdout.Len() == 0 {
		t.Errorf("-version: exit %d, stdout %q", code, &stdout)
	}
	if code := runCLI([]string{"stats", "-config", path}, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), `"nope"`) {
		t.Errorf("stats: exit %d, stderr %q", code, &stderr)
	}
}

// TestEnvironmentIsInFlagHelp keeps precedence honest: the config file learns
// which variable outranks it from the flag's help text, so a variable the
// code reads and no flag mentions would silently lose to the file.
func TestEnvironmentIsInFlagHelp(t *testing.T) {
	owner := map[string]string{}
	fs := newFlagSet(new(options), io.Discard)
	fs.VisitAll(func(f *flag.Flag) {
		for _, env := range envInUsage.FindAllString(f.Usage, -1) {
			group := settingGroup(fs, f.Name)
			if prev, ok := owner[env]; ok && prev != group {
				t.Errorf("%s is named by both -%s and -%s", env, prev, group)
			}
			owner[env] = group
		}
	})
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources: %v", err)
	}
	literal := regexp.MustCompile(`"((?:DASHD|OTEL)_[A-Z0-9_]+)"`)
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range literal.FindAllStringSubmatch(string(src), -1) {
			found++
			if owner[m[1]] == "" {
				t.Errorf("%s reads %s, but no flag's help text names it", file, m[1])
			}
		}
	}
	if found < 10 {
		t.Errorf("found only %d variables; has the way they are read changed?", found)
	}
}
