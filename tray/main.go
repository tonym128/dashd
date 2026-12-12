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
	// Windows moves the running app aside to update it; that copy can go now.
	_ = os.Remove(exe + ".old")
	if o.update {
		u := newUpdater(runtime.GOOS, runtime.GOARCH)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		latest, newer, err := u.latest(ctx)
		if err == nil && !newer && version != "dev" {
			fmt.Fprintf(stdout, "dashd-tray %s is up to date (latest release %s).\n", version, latest)
			return 0
		}
		if err == nil {
			err = u.install(ctx, latest, exe)
		}
		if err != nil {
			fmt.Fprintln(stderr, "dashd-tray:", err)
			return 1
		}
		fmt.Fprintf(stdout, "Updated dashd-tray to %s. Quit and reopen it to use the new version.\n", latest)
		return 0
	}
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
	t := &tray{opts: o, exe: exe, args: args, client: &Client{Base: o.Remote, Token: o.token, HTTP: newHTTPClient()},
		updater: newUpdater(runtime.GOOS, runtime.GOARCH)}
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
	// args are the flags the app was started with, for the restart after an
	// update.
	args    []string
	updater *updater
	// update is the menu item that offers a new release; hidden until there
	// is one.
	update *systray.MenuItem
	// available is the release update offers.
	available chan string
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
	t.update = systray.AddMenuItem("", "Install the new release and restart")
	t.update.Hide()
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit", "")

	go t.poll()
	t.available = make(chan string, 1)
	go t.checkUpdates()
	go func() {
		var offered string
		for {
			select {
			case v := <-t.available:
				offered = v
				t.update.SetTitle("Update to " + v)
				t.update.Enable()
				t.update.Show()
			case <-t.update.ClickedCh:
				if offered != "" {
					t.update.SetTitle("Updating to " + offered + "…")
					t.update.Disable()
					go t.installAndRestart(offered)
				}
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

// checkUpdates looks for a new release a minute after start and then daily.
// A new one is offered in the menu, or with -auto-update installed at once.
// Development builds are never updated behind anyone's back.
func (t *tray) checkUpdates() {
	if version == "dev" {
		return
	}
	wait := time.Minute
	for {
		time.Sleep(wait)
		wait = updateEvery
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		latest, newer, err := t.updater.latest(ctx)
		cancel()
		if err != nil || !newer {
			continue
		}
		if t.opts.AutoUpdate {
			t.installAndRestart(latest)
			return
		}
		select {
		case t.available <- latest:
		default:
		}
	}
}

// installAndRestart installs ver and starts the new app in place of this one.
// A failure is shown in the menu item, and this app keeps running.
func (t *tray) installAndRestart(ver string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := t.updater.install(ctx, ver, t.exe); err != nil {
		t.update.SetTitle("Update failed: " + shorten(err.Error(), 60))
		t.update.SetTooltip(err.Error())
		t.update.Show()
		return
	}
	if err := relaunch(t.exe, t.args); err != nil {
		t.update.SetTitle("Updated to " + ver + ": quit and reopen to use it")
		t.update.Show()
		return
	}
	systray.Quit()
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}
