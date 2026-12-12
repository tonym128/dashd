//go:build !darwin && !windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Start at login is an XDG autostart entry, which GNOME, KDE, XFCE and
// most other desktops read.
func autostartPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "autostart", "dashd-tray.desktop"), nil
}

func autostartFile(exe string) []byte {
	// The Exec key quotes its argument and escapes \ " ` $ inside quotes.
	quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`).Replace(exe) + `"`
	return []byte("[Desktop Entry]\nType=Application\nName=dashd tray\nComment=AI coding spend in the system tray\nExec=" +
		quoted + "\nTerminal=false\nX-GNOME-Autostart-enabled=true\n")
}

func openURL(u string) error { return exec.Command("xdg-open", u).Start() }

// notify shows a desktop notification through the freedesktop service.
func notify(title, body string) error {
	return exec.Command("notify-send", "-a", "dashd", title, body).Run()
}

// relaunch starts the app at exe in its own session, so it outlives this one.
func relaunch(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}
