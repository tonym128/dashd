// The config file: any setting the command line takes, so a service
// definition need not carry a long one.
//
// Everything here is derived from the flag set newFlagSet builds. A key is a
// flag's name, its type is the flag's type, and the environment variable that
// outranks it is the one the flag's own help text names ("also DASHD_TZ"). A
// new flag is therefore configurable without touching this file.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
)

// userConfigDir is a variable so tests never read a developer's own file.
var userConfigDir = os.UserConfigDir

// commandLineOnly are flags a file may not set, because they ask for one run
// to do something or, for insecure-no-auth, switch a safeguard off. A
// forgotten line in a file must not resend all history on every restart, or
// publish a dashboard. Flags that belong to an actionCommand are refused too
// and need no entry.
var commandLineOnly = map[string]bool{
	"config": true, "version": true, "yes": true,
	"once": true, "resync": true, "otel-reset": true,
	"out": true, "install": true, "probe": true, "session": true,
	"sql": true, "schema": true, "since": true, "until": true,
	"insecure-no-auth": true,
}

// actionCommand reports whether a command changes stored data or access when
// run, so what it acts on has to be typed each time.
func actionCommand(command string) bool {
	_, admin := subcommands[command]
	return admin || slices.Contains([]string{"prune", "reprice", "restore"}, command)
}

var (
	envInUsage     = regexp.MustCompile(`\b(?:DASHD|OTEL)_[A-Z0-9_]+\b`)
	commandInUsage = regexp.MustCompile(`'([a-z][a-z-]*)(?: [a-z|]+)?'`)
)

// usageCommands are the commands a flag's help text names in quotes.
func usageCommands(f *flag.Flag) []string {
	var out []string
	for _, m := range commandInUsage.FindAllStringSubmatch(f.Usage, -1) {
		out = append(out, m[1])
	}
	return out
}

// settable reports whether a config file may set a flag at all.
func settable(f *flag.Flag) bool {
	if commandLineOnly[f.Name] {
		return false
	}
	if !strings.HasPrefix(f.Usage, "for '") {
		return true
	}
	// "for 'prune', ...": it exists only for the commands it names.
	named := usageCommands(f)
	return len(named) == 0 || slices.ContainsFunc(named, func(c string) bool { return !actionCommand(c) })
}

// settableFor reports whether a file may set a flag for this command. The
// developer in a file is who this machine's usage belongs to, never whom
// `token create`, `user add` or `developer share` should act on.
func settableFor(f *flag.Flag, command string) bool {
	if !settable(f) {
		return false
	}
	if _, admin := subcommands[command]; admin && f.Name == "developer" {
		return false
	}
	return !actionCommand(command) || !slices.Contains(usageCommands(f), command)
}

// settingGroup joins a secret with its -file flag: -auth-token and
// -auth-token-file are one setting, so whichever source is ahead decides both.
func settingGroup(fs *flag.FlagSet, name string) string {
	if base := strings.TrimSuffix(name, "-file"); fs.Lookup(base) != nil {
		return base
	}
	return name
}

// groupEnv is the first environment variable that is set for a group, or "".
func groupEnv(fs *flag.FlagSet, group string) string {
	for _, name := range []string{group, group + "-file"} {
		if f := fs.Lookup(name); f != nil {
			for _, env := range envInUsage.FindAllString(f.Usage, -1) {
				if os.Getenv(env) != "" {
					return env
				}
			}
		}
	}
	return ""
}

// configFile is a parsed, fully checked file: values by flag name, as the text
// flag.Set takes, for every command and for single commands.
type configFile struct {
	path     string
	shared   map[string]string
	commands map[string]map[string]string
}

// configPath says which file to read, and whether it was asked for by name.
// An empty path means none: -config "" turns the default file off.
func configPath(o options) (path string, named bool) {
	if o.given["config"] {
		return o.config, o.config != ""
	}
	if env := os.Getenv("DASHD_CONFIG"); env != "" {
		return env, true
	}
	dir, err := userConfigDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(dir, "dashd", "config.json"), false
}

// loadConfigFile reads and checks the whole file, including the parts for
// other commands: a mistake should show when it is made, not when that
// service next restarts. It returns nil when there is no file to read.
func loadConfigFile(path string, named bool, fs *flag.FlagSet) (*configFile, error) {
	if path == "" {
		return nil, nil
	}
	if !named {
		// The default file is optional. One that cannot even be looked up,
		// such as under a home this account may not enter, is not there.
		if _, err := os.Stat(path); err != nil {
			return nil, nil
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config file: %w", err)
	}
	c := &configFile{path: path, shared: map[string]string{}, commands: map[string]map[string]string{}}
	members, err := jsonMembers(raw)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	for _, m := range members {
		if slices.Contains(commands, m.key) && fs.Lookup(m.key) == nil {
			if m.raw[0] != '{' {
				return nil, fmt.Errorf("config file %s: %q is a command, so it needs an object of settings", path, m.key)
			}
			inner, err := jsonMembers(m.raw)
			if err != nil {
				return nil, fmt.Errorf("config file %s: %q: %w", path, m.key, err)
			}
			section := map[string]string{}
			for _, im := range inner {
				if section[im.key], err = configValue(fs, im, m.key); err != nil {
					return nil, fmt.Errorf("config file %s: in %q: %w", path, m.key, err)
				}
			}
			c.commands[m.key] = section
			continue
		}
		if c.shared[m.key], err = configValue(fs, m, ""); err != nil {
			return nil, fmt.Errorf("config file %s: %w", path, err)
		}
	}
	c.warnMode(fs)
	return c, nil
}

type jsonMember struct {
	key string
	raw json.RawMessage
}

// jsonMembers splits one JSON object. Unlike decoding into a map it refuses a
// repeated key, which would otherwise silently drop the first value.
func jsonMembers(raw []byte) ([]jsonMember, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("it is empty; it needs a JSON object, {} at least")
	}
	if err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if tok != json.Delim('{') {
		return nil, errors.New("want a JSON object of settings")
	}
	var out []jsonMember
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("not valid JSON: %w", err)
		}
		m := jsonMember{key: tok.(string)}
		if err := dec.Decode(&m.raw); err != nil {
			return nil, fmt.Errorf("not valid JSON after %q: %w", m.key, err)
		}
		if seen[m.key] {
			return nil, fmt.Errorf("%q is given twice", m.key)
		}
		seen[m.key] = true
		out = append(out, m)
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("not valid JSON: something follows the closing }")
	}
	return out, nil
}

// configValue checks one key and returns its value as flag text. Errors name
// the key and never the value, which may be a secret.
func configValue(fs *flag.FlagSet, m jsonMember, command string) (string, error) {
	f := fs.Lookup(m.key)
	if f == nil {
		msg := fmt.Sprintf("unknown setting %q", m.key)
		if near := nearestSetting(fs, m, command); near != "" {
			msg += fmt.Sprintf("; did you mean %q?", near)
		} else {
			msg += "; keys are flag names without the dash (see dashd -h)"
		}
		return "", errors.New(msg)
	}
	if !settable(f) {
		return "", fmt.Errorf("%q cannot be set in a config file; pass -%s on the command line", m.key, m.key)
	}
	if command != "" && !settableFor(f, command) {
		return "", fmt.Errorf("%q cannot be set for %s in a config file; pass -%s on the command line", m.key, command, m.key)
	}

	var kind any = ""
	if g, ok := f.Value.(flag.Getter); ok {
		kind = g.Get()
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(m.raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("%q: %w", m.key, err)
	}
	var want, text string
	ok := false
	switch kind.(type) {
	case bool:
		want = "true or false"
		var b bool
		if b, ok = v.(bool); ok {
			text = fmt.Sprint(b)
		}
	case int, int64, uint, uint64, float64:
		want = "a number"
		if _, isFloat := kind.(float64); !isFloat {
			want = "a whole number"
		}
		var n json.Number
		if n, ok = v.(json.Number); ok {
			text = n.String()
		}
	default:
		want = "a string"
		if _, isDuration := kind.(time.Duration); isDuration {
			want = `a duration in quotes, such as "30s" or "24h"`
		}
		text, ok = v.(string)
	}
	if ok {
		// The flag's own parser has the last word, on a throwaway set so that
		// checking a value never applies it.
		var scratch options
		ok = newFlagSet(&scratch, io.Discard).Set(m.key, text) == nil
	}
	if !ok {
		return "", fmt.Errorf("%q: want %s", m.key, want)
	}
	// No shell expands ~ here. -project is left alone: a server stores paths
	// as ~/... when agents push with -redact-paths home.
	if rest, isHome := strings.CutPrefix(text, "~/"); isHome && m.key != "project" {
		if home, err := os.UserHomeDir(); err == nil {
			text = filepath.Join(home, rest)
		}
	}
	return text, nil
}

// nearestSetting suggests what an unknown key was meant to be, or "".
func nearestSetting(fs *flag.FlagSet, m jsonMember, command string) string {
	var names []string
	if m.raw[0] == '{' && command == "" {
		names = commands
	} else {
		fs.VisitAll(func(f *flag.Flag) {
			if settable(f) && (command == "" || settableFor(f, command)) {
				names = append(names, f.Name)
			}
		})
	}
	// auth_token, authToken and -auth-token are all auth-token.
	var sb strings.Builder
	for i, r := range strings.TrimLeft(m.key, "-") {
		switch {
		case r == '_' || r == ' ':
			sb.WriteByte('-')
		case unicode.IsUpper(r) && i > 0:
			sb.WriteByte('-')
			sb.WriteRune(unicode.ToLower(r))
		default:
			sb.WriteRune(unicode.ToLower(r))
		}
	}
	key := sb.String()
	best, bestDist := "", max(2, len(key)/3)+1
	for _, name := range names {
		if d := editDistance(key, name); d < bestDist {
			best, bestDist = name, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between two short strings.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		diag := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := diag
			if a[i] != b[j] {
				cost++
			}
			diag = row[j+1]
			row[j+1] = min(cost, row[j+1]+1, row[j]+1)
		}
	}
	return row[len(b)]
}

// secretSetting reports whether a flag's value is itself a credential. A
// webhook URL is one: whoever has it can post.
func secretSetting(fs *flag.FlagSet, name string) bool {
	if strings.HasSuffix(name, "-file") {
		return false // a path
	}
	if fs.Lookup(name+"-file") != nil {
		return true
	}
	// Anyone who knows an ntfy address can read an open topic.
	return slices.ContainsFunc([]string{"token", "secret", "password", "webhook", "ntfy-url"}, func(s string) bool {
		return strings.Contains(name, s)
	})
}

// warnMode is loud about a file other accounts can read a credential from, or
// change.
func (c *configFile) warnMode(fs *flag.FlagSet) {
	fi, err := os.Stat(c.path)
	// Unix permission bits only, as in readSecretFile.
	if err != nil || runtime.GOOS == "windows" {
		return
	}
	mode := fmt.Sprintf("%04o", fi.Mode().Perm())
	if fi.Mode().Perm()&0o002 != 0 {
		slog.Default().Warn("config file can be changed by any user; chmod 600 it", "path", c.path, "mode", mode)
	}
	if fi.Mode().Perm()&0o077 == 0 {
		return
	}
	var secrets []string
	collect := func(values map[string]string) {
		for name, v := range values {
			if v != "" && secretSetting(fs, name) && !slices.Contains(secrets, name) {
				secrets = append(secrets, name)
			}
		}
	}
	collect(c.shared)
	for _, section := range c.commands {
		collect(section)
	}
	if len(secrets) == 0 {
		return
	}
	sort.Strings(secrets)
	fix := "chmod 600 it"
	if slices.ContainsFunc(secrets, func(s string) bool { return fs.Lookup(s+"-file") != nil }) {
		fix += ", or keep each token in its own file and name that with the matching -file setting"
	}
	slog.Default().Warn("config file holds secrets and is readable by other users", "path", c.path,
		"mode", mode, "settings", strings.Join(secrets, ","), "fix", fix)
}

// appliedConfig is what `dashd config` reports: the flag set bound to the
// merged options, and where each setting that is not a default came from.
type appliedConfig struct {
	fs     *flag.FlagSet
	file   *configFile
	source map[string]string
	notes  []string
}

// applyConfig fills in from the config file whatever neither the command line
// nor the environment decides, for the command about to run. The environment
// itself is read where it always was, by run and resolveSecrets: a setting it
// decides is simply left alone here.
func applyConfig(o *options, command string) (*appliedConfig, error) {
	// Defining the flags resets the fields to defaults, so what was parsed is
	// put back. The set then reads and writes o as it stands.
	parsed := *o
	fs := newFlagSet(o, io.Discard)
	*o = parsed

	a := &appliedConfig{fs: fs, source: map[string]string{}}
	path, named := configPath(*o)
	var err error
	if a.file, err = loadConfigFile(path, named, fs); err != nil {
		return nil, err
	}

	decided := map[string]bool{}
	for name := range o.given {
		decided[settingGroup(fs, name)] = true
		a.source[name] = "command line"
	}
	fs.VisitAll(func(f *flag.Flag) {
		group := settingGroup(fs, f.Name)
		// An empty value on the command line has always let the environment
		// through, and still does.
		if f.Name != group || fs.Lookup(group).Value.String() != "" {
			return
		}
		if pair := fs.Lookup(group + "-file"); pair != nil && pair.Value.String() != "" {
			return
		}
		if env := groupEnv(fs, group); env != "" {
			decided[group] = true
			a.source[group] = "environment (" + env + ")"
		}
	})
	if a.file == nil {
		return a, nil
	}

	for _, layer := range []struct {
		values map[string]string
		source string
		shared bool
	}{
		{a.file.commands[command], "config file (" + command + ")", false},
		{a.file.shared, "config file", true},
	} {
		var groups []string
		for name, v := range layer.values {
			if group := settingGroup(fs, name); decided[group] || !settableFor(fs.Lookup(name), command) {
				continue
			} else if layer.shared && name == "db" && (command == "push" || command == "status") {
				// A push agent's cursors live in -state-db. A db meant for the
				// dashboard would have the two skip each other's logs.
				a.notes = append(a.notes, command+` keeps its own database (state-db); the shared "db" does not apply to it`)
				continue
			} else {
				groups = append(groups, group)
			}
			if err := fs.Set(name, v); err != nil {
				return nil, fmt.Errorf("config file %s: %q: %w", a.file.path, name, err)
			}
			a.source[name] = layer.source
		}
		// After the layer, so a token and its -file from one layer both count
		// and resolveSecrets picks between them as it does for flags.
		for _, group := range groups {
			decided[group] = true
		}
	}
	return a, nil
}

// runConfig prints what a command would run with and where each setting came
// from. It opens nothing but the config file, and shows no secrets.
func runConfig(o options, stdout io.Writer) error {
	command := o.sub
	if command == "" {
		command = defaultCommand
	}
	a, err := applyConfig(&o, command)
	if err != nil {
		return err
	}
	if a.file != nil {
		fmt.Fprintf(stdout, "config file: %s\n", a.file.path)
	} else if path, _ := configPath(o); path != "" {
		fmt.Fprintf(stdout, "config file: none (%s does not exist)\n", path)
	} else {
		fmt.Fprintln(stdout, "config file: none")
	}
	fmt.Fprintf(stdout, "settings for: %s", command)
	if o.sub == "" {
		fmt.Fprint(stdout, " (for another command: dashd config push)")
	}
	fmt.Fprintln(stdout)
	if a.file != nil {
		var others []string
		for name := range a.file.commands {
			if name != command {
				others = append(others, name)
			}
		}
		if sort.Strings(others); len(others) > 0 {
			fmt.Fprintf(stdout, "the file also has settings only for: %s\n", strings.Join(others, ", "))
		}
	}
	for _, n := range a.notes {
		fmt.Fprintf(stdout, "note: %s\n", n)
	}
	fmt.Fprintln(stdout)

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SETTING\tVALUE\tFROM")
	// What somebody chose first, then the defaults.
	for _, defaults := range []bool{false, true} {
		a.fs.VisitAll(func(f *flag.Flag) {
			source, set := a.source[f.Name]
			if set == defaults || !set && !settableFor(f, command) {
				return
			}
			if !set {
				source = "default"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", f.Name, a.display(f, source), source)
		})
	}
	return tw.Flush()
}

// display is a setting's value fit to print and paste into a bug report.
func (a *appliedConfig) display(f *flag.Flag, source string) string {
	v := f.Value.String()
	if env, ok := strings.CutPrefix(source, "environment ("); ok {
		if strings.HasSuffix(f.Name, "-file") {
			// The variable holds the secret itself, not a path to it.
			return "(hidden)"
		}
		v = os.Getenv(strings.TrimSuffix(env, ")"))
	}
	if v != "" && secretSetting(a.fs, f.Name) {
		return "(hidden)"
	}
	// Some URLs are credentials in part: a user:password, a query, or a path
	// only its owner knows. The scheme and host are enough to recognise one.
	if strings.Contains(v, "://") {
		u, err := url.Parse(v)
		if err != nil || u.Host == "" {
			return "(hidden)"
		}
		shown := u.Scheme + "://" + u.Host
		if v != shown && v != shown+"/" {
			shown += "/(hidden)"
		}
		return shown
	}
	if v == "" || v != strings.TrimSpace(v) || strings.ContainsFunc(v, unicode.IsControl) {
		return fmt.Sprintf("%q", v)
	}
	return v
}
