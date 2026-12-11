// Command dashd-tray shows a dashd server's spend and plan-limit use in the
// macOS menu bar, the Windows notification area or a Linux system tray, and
// opens the dashboard. It only reads the server's JSON API with a read token.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"fyne.io/systray"
)

// version is set at release time.
var version = "dev"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	o, err := parseArgs(args, stderr)
	if err != nil {
		if err.Error() != "flag: help requested" {
			fmt.Fprintln(stderr, "dashd-tray:", err)
		}
		return 2
	}
	if o.showVersion {
		fmt.Fprintln(stdout, "dashd-tray", version)
		return 0
	}
	exe := executable()
	if o.autostart != "" {
		if err := setAutostart(exe, o.autostart == "on"); err != nil {
			fmt.Fprintln(stderr, "dashd-tray:", err)
			return 1
		}
		fmt.Fprintf(stdout, "dashd-tray will %sstart at login.\n", map[bool]string{true: "", false: "not "}[o.autostart == "on"])
		return 0
	}
	if err := o.load(); err != nil {
		fmt.Fprintln(stderr, "dashd-tray:", err)
		return 1
	}
	if o.save {
		path, err := o.saveConfig()
		if err != nil {
			fmt.Fprintln(stderr, "dashd-tray:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Saved to %s. Run dashd-tray with no flags to use it, and -autostart on to start it at login.\n", path)
		return 0
	}
	t := &tray{opts: o, exe: exe, client: &Client{Base: o.Remote, Token: o.token, HTTP: newHTTPClient()}}
	systray.Run(t.ready, func() {})
	return 0
}

func executable() string {
	exe, err := os.Executable()
	if err != nil {
		return "dashd-tray"
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		return real
	}
	return exe
}

// lineSlots is how many informational lines the menu can show: four
// periods, the limit windows and the update time.
const lineSlots = 20

type tray struct {
	opts    options
	exe     string
	client  *Client
	lines   []*systray.MenuItem
	refresh chan struct{}
	alerts  alerter
}

func (t *tray) ready() {
	t.refresh = make(chan struct{}, 1)
	setIcon(Status{Err: errNotRead})
	systray.SetTitle("dashd")
	systray.SetTooltip("dashd: loading…")
	for range lineSlots {
		item := systray.AddMenuItem("", "")
		item.Disable()
		item.Hide()
		t.lines = append(t.lines, item)
	}
	t.lines[0].SetTitle("Loading…")
	t.lines[0].Show()
	systray.AddSeparator()
	open := systray.AddMenuItem("Open dashboard", "Open "+t.opts.Remote+" in the browser")
	refresh := systray.AddMenuItem("Refresh now", "")
	login := systray.AddMenuItemCheckbox("Start at login", "Start dashd-tray when you sign in", autostartEnabled(t.exe))
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "")

	go t.poll()
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				_ = openURL(t.opts.Remote + "/")
			case <-refresh.ClickedCh:
				select {
				case t.refresh <- struct{}{}:
				default:
				}
			case <-login.ClickedCh:
				on := !login.Checked()
				if err := setAutostart(t.exe, on); err == nil {
					if on {
						login.Check()
					} else {
						login.Uncheck()
					}
				}
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}

func (t *tray) poll() {
	tick := time.NewTicker(t.opts.Interval)
	defer tick.Stop()
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		t.show(t.client.Fetch(ctx, time.Now()))
		cancel()
		select {
		case <-tick.C:
		case <-t.refresh:
		}
	}
}

func (t *tray) show(s Status) {
	if alerts := t.alerts.check(s); len(alerts) > 0 && !t.opts.NoNotify {
		go func() {
			for _, a := range alerts {
				_ = notifyFunc(a.title, a.body)
			}
		}()
	}
	setIcon(s)
	systray.SetTitle(s.Title())
	systray.SetTooltip(s.Tooltip())
	lines := s.Lines()
	for i, item := range t.lines {
		if i < len(lines) {
			item.SetTitle(lines[i])
			item.Show()
		} else {
			item.Hide()
		}
	}
}

// errNotRead stands for a status before the first read: a grey icon.
var errNotRead = errors.New("not read yet")

// setIcon uses each platform's own form: a template image macOS recolours
// for the menu bar (colour only when a limit needs attention), an .ico on
// Windows, and a PNG elsewhere.
func setIcon(s Status) {
	switch l := s.Level(); {
	case runtime.GOOS == "darwin" && (l == LevelOK || l == LevelUnknown):
		systray.SetTemplateIcon(TemplatePNG(s), IconPNG(s))
	case runtime.GOOS == "windows":
		systray.SetIcon(ICO(IconPNG(s)))
	default:
		systray.SetIcon(IconPNG(s))
	}
}
