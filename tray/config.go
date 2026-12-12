package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config is where the tray reads from. Flags override the config file, which
// is how a tray started at login (with no arguments) finds its server.
type Config struct {
	Remote        string        `json:"remote"`
	ReadTokenFile string        `json:"read_token_file,omitempty"`
	Interval      time.Duration `json:"-"`
	IntervalText  string        `json:"interval,omitempty"`
	// NoNotify turns off desktop notifications when a limit turns amber or red.
	NoNotify bool `json:"no_notify,omitempty"`
	// AutoUpdate installs a new release as soon as the daily check finds one,
	// instead of offering it in the menu.
	AutoUpdate bool `json:"auto_update,omitempty"`
	// token is resolved from ReadTokenFile or DASHD_READ_TOKEN.
	token string
}

const defaultRemote = "http://127.0.0.1:8753"

// configPath is <user config dir>/dashd/tray.json.
func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "dashd", "tray.json"), nil
}

// options is the parsed command line.
type options struct {
	Config
	save          bool
	autostart     string
	showVersion   bool
	update        bool
	autoUpdateSet bool
	configFile    string
	remoteSet     bool
	tokenSet      bool
	intervalSet   bool
	notifySet     bool
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("dashd-tray", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.Remote, "remote", defaultRemote, "the dashd server to show (its dashboard URL)")
	fs.StringVar(&o.ReadTokenFile, "read-token-file", "", "a file holding a read token for the server (or set DASHD_READ_TOKEN)")
	fs.DurationVar(&o.Interval, "interval", time.Minute, "how often to refresh")
	notifyOn := fs.Bool("notify", true, "show a desktop notification when a plan limit reaches 80% or 100%")
	fs.BoolVar(&o.save, "save", false, "save -remote, -read-token-file, -interval, -notify and -auto-update as the defaults, then exit")
	fs.StringVar(&o.autostart, "autostart", "", "on: start the tray at login; off: stop doing so; then exit")
	fs.BoolVar(&o.showVersion, "version", false, "print the version and exit")
	fs.BoolVar(&o.update, "update", false, "install the latest release over this app, then exit")
	fs.BoolVar(&o.AutoUpdate, "auto-update", false, "install new releases automatically (otherwise the menu offers them)")
	fs.StringVar(&o.configFile, "config", "", "the config file (default: <user config dir>/dashd/tray.json)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, `dashd-tray shows dashd's spend and plan-limit use in the menu bar or
notification area, and opens the dashboard.

  dashd-tray -remote https://dashd.example.com -read-token-file ~/.config/dashd/read.token -save
  dashd-tray -autostart on
  dashd-tray -update

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "remote":
			o.remoteSet = true
		case "read-token-file":
			o.tokenSet = true
		case "interval":
			o.intervalSet = true
		case "notify":
			o.notifySet = true
		case "auto-update":
			o.autoUpdateSet = true
		}
	})
	o.NoNotify = !*notifyOn
	if o.autostart != "" && o.autostart != "on" && o.autostart != "off" {
		return o, errors.New(`-autostart takes "on" or "off"`)
	}
	return o, nil
}

// load merges the config file under the flags given and resolves the token.
func (o *options) load() error {
	path := o.configFile
	if path == "" {
		var err error
		if path, err = configPath(); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	default:
		var saved Config
		if err := json.Unmarshal(data, &saved); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if !o.remoteSet && saved.Remote != "" {
			o.Remote = saved.Remote
		}
		if !o.tokenSet && saved.ReadTokenFile != "" {
			o.ReadTokenFile = saved.ReadTokenFile
		}
		if d, err := time.ParseDuration(saved.IntervalText); !o.intervalSet && err == nil {
			o.Interval = d
		}
		if !o.notifySet {
			o.NoNotify = saved.NoNotify
		}
		if !o.autoUpdateSet {
			o.AutoUpdate = saved.AutoUpdate
		}
	}
	if o.Interval < 10*time.Second {
		o.Interval = 10 * time.Second
	}
	if !strings.HasPrefix(o.Remote, "http://") && !strings.HasPrefix(o.Remote, "https://") {
		return fmt.Errorf("-remote must start with http:// or https://")
	}
	o.Remote = strings.TrimSuffix(o.Remote, "/")
	if o.ReadTokenFile != "" {
		b, err := os.ReadFile(expandHome(o.ReadTokenFile))
		if err != nil {
			return fmt.Errorf("-read-token-file: %w", err)
		}
		o.token = strings.TrimSpace(string(b))
	} else {
		o.token = os.Getenv("DASHD_READ_TOKEN")
	}
	return nil
}

// saveConfig writes the defaults a tray started at login will use.
func (o *options) saveConfig() (string, error) {
	path := o.configFile
	if path == "" {
		var err error
		if path, err = configPath(); err != nil {
			return "", err
		}
	}
	c := Config{Remote: o.Remote, ReadTokenFile: o.ReadTokenFile, IntervalText: o.Interval.String(), NoNotify: o.NoNotify, AutoUpdate: o.AutoUpdate}
	if c.ReadTokenFile != "" {
		if abs, err := filepath.Abs(expandHome(c.ReadTokenFile)); err == nil {
			c.ReadTokenFile = abs
		}
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, append(data, '\n'), 0o600)
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}
