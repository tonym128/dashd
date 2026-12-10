//go:build !windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Autostart is tested on macOS and Linux against a temporary home. On
// Windows it would write the real Run key, so it is left alone there.
func TestAutostart(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, ".config"))
	var out, errb bytes.Buffer
	exe := executable()
	if autostartEnabled(exe) {
		t.Fatal("autostart on in a fresh home")
	}
	out.Reset()
	if code := run([]string{"-autostart", "on"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "will start at login") {
		t.Errorf("autostart on: %d %s %s", code, out.String(), errb.String())
	}
	path, _ := autostartPath()
	if !strings.HasPrefix(path, dir) || !autostartEnabled(exe) {
		t.Errorf("autostart entry at %s, enabled %v", path, autostartEnabled(exe))
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), exe) && !strings.Contains(string(data), xmlEscape(exe)) {
		t.Errorf("entry does not run this executable: %s", data)
	}
	if code := run([]string{"-autostart", "off"}, &out, &errb); code != 0 || autostartEnabled(exe) {
		t.Error("autostart off")
	}
	if code := run([]string{"-autostart", "off"}, &out, &errb); code != 0 {
		t.Error("autostart off twice")
	}
	if xmlEscape(`a&<"`) != "a&amp;&lt;&quot;" {
		t.Error("xmlEscape")
	}
}
