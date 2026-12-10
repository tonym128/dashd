package main

import (
	"errors"
	"os/exec"

	"golang.org/x/sys/windows/registry"
)

// Start at login is a value under the user's Run key.
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func autostartEnabled(exe string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetStringValue("dashd-tray")
	return err == nil && v == autostartValue(exe)
}

func setAutostart(exe string, on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if on {
		return k.SetStringValue("dashd-tray", autostartValue(exe))
	}
	if err := k.DeleteValue("dashd-tray"); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func openURL(u string) error {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
}
