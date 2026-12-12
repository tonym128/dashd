package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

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

// toastScript shows a toast through the Windows Runtime, as PowerShell, so
// no module is needed. The text comes from the environment, never from the
// script, so nothing in it can be read as PowerShell.
const toastScript = `[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
$t = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$x = $t.GetElementsByTagName('text')
$x.Item(0).AppendChild($t.CreateTextNode($env:DASHD_NOTIFY_TITLE)) | Out-Null
$x.Item(1).AppendChild($t.CreateTextNode($env:DASHD_NOTIFY_BODY)) | Out-Null
$app = '{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($app).Show([Windows.UI.Notifications.ToastNotification]::new($t))`

// notify shows a toast notification.
func notify(title, body string) error {
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", toastScript)
	cmd.Env = append(os.Environ(), "DASHD_NOTIFY_TITLE="+title, "DASHD_NOTIFY_BODY="+body)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}

// relaunch starts the updated app.
func relaunch(exe string, args []string) error {
	return exec.Command(exe, args...).Start()
}
