package main

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Start at login is a LaunchAgent; it takes effect at the next login.
const launchAgent = "com.github.tonym128.dashd-tray"

func autostartPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgent+".plist"), nil
}

func autostartFile(exe string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>` + launchAgent + `</string>
	<key>ProgramArguments</key><array><string>` + xmlEscape(exe) + `</string></array>
	<key>RunAtLoad</key><true/>
	<key>LimitLoadToSessionType</key><string>Aqua</string>
	<key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
`)
}

func openURL(u string) error { return exec.Command("open", u).Start() }

// notify shows a notification. The text goes in as arguments, never into the
// script, so nothing in it can be read as AppleScript.
func notify(title, body string) error {
	return exec.Command("osascript", "-e", "on run argv", "-e",
		"display notification (item 2 of argv) with title (item 1 of argv)", "-e", "end run", title, body).Run()
}

// relaunch starts the updated app: through Launch Services when it is a
// bundle, so it runs as the app rather than as a bare binary.
func relaunch(exe string, args []string) error {
	if bundle, ok := bundleOf(exe); ok {
		return exec.Command("open", append([]string{"-n", bundle, "--args"}, args...)...).Start()
	}
	return exec.Command(exe, args...).Start()
}
