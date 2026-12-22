package main

import (
	"bytes"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tonym128/dashd/internal/line"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/tui"
)

func completionScript(t *testing.T, shell string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := runCLI([]string{"completion", shell}, &stdout, &stderr); code != 0 {
		t.Fatalf("completion %s: exit %d: %s", shell, code, &stderr)
	}
	return stdout.String()
}

// TestCompletionCoversTheCommandLine is what keeps the scripts and the parser
// together: everything parseArgs accepts must be offered in every shell.
func TestCompletionCoversTheCommandLine(t *testing.T) {
	for _, shell := range subcommands["completion"] {
		t.Run(shell, func(t *testing.T) {
			script := completionScript(t, shell)
			// has finds a whole word: serve must not pass because
			// serve-and-scan is there.
			has := func(word string) bool {
				return regexp.MustCompile(`(^|[\s'|])` + regexp.QuoteMeta(word) + `($|[\s':;)|])`).MatchString(script)
			}
			for _, c := range commands {
				if !has(c) {
					t.Errorf("command %q is missing", c)
				}
				for _, sub := range subcommands[c] {
					if !has(sub) {
						t.Errorf("%s %s is missing", c, sub)
					}
				}
			}
			newFlagSet(&options{}, io.Discard).VisitAll(func(f *flag.Flag) {
				var ok bool
				switch shell {
				case "bash":
					// Offered by the last list, not merely known as a flag.
					_, offered, _ := strings.Cut(script, "cur=${cur#-} pre=$dash")
					ok = regexp.MustCompile(`(?m)^ +` + regexp.QuoteMeta(f.Name) + `(=false|'=false')?( \\)?$`).MatchString(offered)
				case "zsh":
					ok = strings.Contains(script, "'-"+f.Name+"=") || strings.Contains(script, "'-"+f.Name+"[")
				case "fish":
					ok = strings.Contains(script, " -o '"+f.Name+"' ") && strings.Contains(script, " -l '"+f.Name+"' ")
				}
				if !ok {
					t.Errorf("flag -%s is missing", f.Name)
				}
			})
		})
	}
}

func TestCompletionDescribesEveryCommand(t *testing.T) {
	for _, c := range completionCommands() {
		if c.desc == "" {
			t.Errorf("no description for %q: is it in printUsage's command list?", c.name)
		}
	}
}

// The scripts ship in packages, so they must not carry the builder's home
// directory or host name, which are flag defaults.
func TestCompletionHoldsNothingFromThisMachine(t *testing.T) {
	home := filepath.Join(t.TempDir(), "builder-home")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, shell := range subcommands["completion"] {
		if strings.Contains(completionScript(t, shell), "builder-home") {
			t.Errorf("%s script contains the home directory", shell)
		}
	}
}

// TestFlagChoicesAreAccepted checks each offered value against the code that
// reads the flag, and that the flag still exists.
func TestFlagChoicesAreAccepted(t *testing.T) {
	fs := newFlagSet(&options{}, io.Discard)
	accepts := map[string]func(string) error{
		"format": func(v string) error {
			st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
			if err != nil {
				return err
			}
			defer st.Close()
			return runExport(t.Context(), options{format: v}, st, io.Discard)
		},
		"redact-paths": func(v string) error { _, err := parseRedactMode(v); return err },
		"otel-signals": func(v string) error {
			_, err := newOTelExporter(options{otelSignals: v}, nil, nil)
			return err
		},
		"fields": func(v string) error { _, err := line.ParseFields(v); return err },
	}
	for name, c := range flagChoices() {
		f := fs.Lookup(name)
		if f == nil {
			t.Errorf("flagChoices has -%s, which is not a flag", name)
			continue
		}
		if len(c.values) == 0 {
			t.Errorf("-%s has no values", name)
		}
		for _, v := range strings.Split(f.DefValue, ",") {
			if v != "" && !slices.Contains(c.values, v) {
				t.Errorf("-%s does not offer its default %q", name, v)
			}
		}
		if check := accepts[name]; check != nil {
			for _, v := range c.values {
				if err := check(v); err != nil {
					t.Errorf("-%s offers %q: %v", name, v, err)
				}
			}
		}
	}
	for _, v := range flagChoices()["period"].values {
		if _, ok := tui.PeriodIndex(v); !ok {
			t.Errorf("-period offers %q, which top refuses", v)
		}
	}
	for _, v := range flagChoices()["role"].values {
		if !store.ValidTokenRole(v) {
			t.Errorf("-role offers %q, which is not a token role", v)
		}
	}
}

func TestPathFlagsCompletePaths(t *testing.T) {
	for _, f := range completionFlags(newFlagSet(&options{}, io.Discard)) {
		want := valueKind(-1)
		switch {
		case strings.HasSuffix(f.name, "-file"), slices.Contains([]string{"db", "state-db", "models", "opencode", "out", "tls-cert", "tls-key"}, f.name):
			want = valueFile
		case f.name == "home", f.name == "backup-dir":
			want = valueDir
		}
		if want >= 0 && f.kind != want {
			t.Errorf("-%s completes as kind %d, want %d", f.name, f.kind, want)
		}
	}
}

func TestCompletionNeedsAKnownShell(t *testing.T) {
	for _, argv := range [][]string{{"completion"}, {"completion", "tcsh"}} {
		var stdout, stderr bytes.Buffer
		if code := runCLI(argv, &stdout, &stderr); code == 0 || stdout.Len() > 0 {
			t.Errorf("%q: exit %d, stdout %q; want a failure and nothing to source", argv, code, &stdout)
		}
	}
}

// runShell runs a script in a real shell with an empty home, or skips.
func runShell(t *testing.T, shell string, args ...string) string {
	t.Helper()
	path, err := exec.LookPath(shell)
	if err != nil || runtime.GOOS == "windows" {
		t.Skipf("no usable %s here", shell)
	}
	cmd := exec.Command(path, args...)
	home := t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "LC_ALL=C"}
	cmd.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(cmd.Dir, "limits.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %q: %v\n%s", shell, args, err, out)
	}
	return string(out)
}

// awkward holds every character that means something to one of the shells.
const awkward = `it's [a] "test": $HOME $(exit 1) ` + "`exit 1`" + ` \ (x|y); #1 *`

func writeScript(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "completion")
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCompletionParsesInRealShells(t *testing.T) {
	cmds := append(completionCommands(), completionCommand{name: "extra", desc: awkward})
	fs := newFlagSet(&options{}, io.Discard)
	fs.String("extra-file", "", awkward)
	fs.Bool("extra-switch", false, awkward)
	flags := completionFlags(fs)
	for shell, script := range map[string]string{
		"bash": bashCompletion(cmds, flags),
		"zsh":  zshCompletion(cmds, flags),
		"fish": fishCompletion(cmds, flags),
	} {
		t.Run(shell, func(t *testing.T) {
			runShell(t, shell, "-n", writeScript(t, script))
		})
	}
	t.Run("fish descriptions", func(t *testing.T) {
		got := runShell(t, "fish", "--no-config", "-c", "source $argv[1]; complete -C 'dashd ext'; complete -C 'dashd -extra-s'", writeScript(t, fishCompletion(cmds, flags)))
		if want := "extra\t" + awkward + "\n-extra-switch\t" + awkward + "\n"; got != want {
			t.Errorf("got %q\nwant %q", got, want)
		}
	})
}

// completionCases are command lines, split as bash splits them, with the
// candidates that must and must not come back.
var completionCases = []struct {
	words    string
	want     string
	wantNone string
}{
	{words: "dashd se", want: "serve serve-and-scan self-update", wantNone: "scan"},
	{words: "dashd -verbose sc", want: "scan"},
	{words: "dashd -db scan pu", want: "push"},
	{words: "dashd token ", want: "create list revoke", wantNone: "push"},
	{words: "dashd -label x token c", want: "create"},
	{words: "dashd token create -ro", want: "-role"},
	{words: "dashd token create --ro", want: "--role"},
	{words: "dashd token create -role ", want: "ingest read admin", wantNone: "push"},
	{words: "dashd top -period ", want: "today 7d 30d mtd all"},
	{words: "dashd top --period t", want: "today", wantNone: "7d"},
	{words: "dashd line -fields today,wee", want: "today,week today,week-tokens", wantNone: "today,today"},
	{words: "dashd completion ", want: "bash zsh fish"},
	{words: "dashd -limits-file l", want: "limits.json"},
	{words: "dashd -label s", wantNone: "scan serve"},
}

func checkCandidates(t *testing.T, words, got, want, wantNone string) {
	t.Helper()
	have := strings.Fields(got)
	for _, w := range strings.Fields(want) {
		if !slices.Contains(have, w) {
			t.Errorf("%q does not offer %q; got %q", words, w, have)
		}
	}
	for _, w := range strings.Fields(wantNone) {
		if slices.Contains(have, w) {
			t.Errorf("%q offers %q", words, w)
		}
	}
}

func TestBashCompletionBehaviour(t *testing.T) {
	path := writeScript(t, completionScript(t, "bash"))
	const drive = `source "$1"; shift; COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); _dashd; printf '%s\n' "${COMPREPLY[@]}"`
	for _, c := range completionCases {
		args := append([]string{"--norc", "--noprofile", "-c", drive, "bash", path}, strings.Split(c.words, " ")...)
		checkCandidates(t, c.words, runShell(t, "bash", args...), c.want, c.wantNone)
	}
	// Bash hands -period=t over as three words.
	got := runShell(t, "bash", "--norc", "--noprofile", "-c", drive, "bash", path, "dashd", "top", "-period", "=", "t")
	checkCandidates(t, "dashd top -period=t", got, "today", "7d")
}

func TestFishCompletionBehaviour(t *testing.T) {
	path := writeScript(t, completionScript(t, "fish"))
	const drive = `source $argv[1]; complete -C $argv[2] | string replace -r '\t.*' ''; true`
	for _, c := range completionCases {
		checkCandidates(t, c.words, runShell(t, "fish", "--no-config", "-c", drive, path, c.words), c.want, c.wantNone)
	}
	checkCandidates(t, "dashd top -period=t", runShell(t, "fish", "--no-config", "-c", drive, path, "dashd top -period=t"), "-period=today", "-period=7d")
}
