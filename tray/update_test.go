package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		h.SetMode(0o755)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

// release serves a pretend GitHub: the latest tag and one archive with its
// checksums. sum overrides the archive's listed checksum when set.
func release(t *testing.T, tag, archive string, data []byte, sum string) *httptest.Server {
	t.Helper()
	if sum == "" {
		s := sha256.Sum256(data)
		sum = hex.EncodeToString(s[:])
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name": %q}`, tag)
		case "/dl/" + tag + "/" + archive:
			w.Write(data)
		case "/dl/" + tag + "/dashd-tray_checksums.txt":
			fmt.Fprintf(w, "%s  %s\n%s  other.zip\n", sum, archive, strings.Repeat("0", 64))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func testUpdater(srv *httptest.Server, goos, current string) *updater {
	return &updater{apiURL: srv.URL + "/latest", downloadBase: srv.URL + "/dl", goos: goos, goarch: "amd64",
		current: current, http: srv.Client()}
}

func writeExe(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateLatest(t *testing.T) {
	srv := release(t, "v1.2.0", "x", nil, "")
	for _, c := range []struct {
		current string
		newer   bool
	}{{"1.1.9", true}, {"1.2.0", false}, {"1.3.0", false}, {"dev", false}} {
		v, newer, err := testUpdater(srv, "linux", c.current).latest(context.Background())
		if err != nil || v != "1.2.0" || newer != c.newer {
			t.Errorf("current %s: latest = %q, newer %v, %v; want 1.2.0, %v", c.current, v, newer, err, c.newer)
		}
	}
}

func TestUpdateInstallsLinux(t *testing.T) {
	archive := "dashd-tray_1.2.0_linux_amd64.tar.gz"
	srv := release(t, "v1.2.0", archive, tarGz(t, map[string]string{"dashd-tray": "new"}), "")
	exe := filepath.Join(t.TempDir(), "dashd-tray")
	writeExe(t, exe, "old")
	if err := testUpdater(srv, "linux", "1.1.0").install(context.Background(), "1.2.0", exe); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, exe); got != "new" {
		t.Errorf("exe = %q, want new", got)
	}
	// Windows has no execute bit to check.
	if fi, _ := os.Stat(exe); runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("updated exe is not executable: %v", fi.Mode())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".dashd-tray-update-*")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}
}

func TestUpdateRefusesBadChecksum(t *testing.T) {
	archive := "dashd-tray_1.2.0_linux_amd64.tar.gz"
	srv := release(t, "v1.2.0", archive, tarGz(t, map[string]string{"dashd-tray": "evil"}), strings.Repeat("ab", 32))
	exe := filepath.Join(t.TempDir(), "dashd-tray")
	writeExe(t, exe, "old")
	err := testUpdater(srv, "linux", "1.1.0").install(context.Background(), "1.2.0", exe)
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("err = %v, want a checksum refusal", err)
	}
	if got := readFile(t, exe); got != "old" {
		t.Errorf("exe changed to %q after a refused update", got)
	}
	// An archive the checksums don't list is refused too.
	err = testUpdater(srv, "linux", "1.1.0").install(context.Background(), "1.2.0-other", exe)
	if err == nil {
		t.Error("an unlisted archive was installed")
	}
}

func TestUpdateInstallsWindows(t *testing.T) {
	archive := "dashd-tray_1.2.0_windows_amd64.zip"
	srv := release(t, "v1.2.0", archive, zipOf(t, map[string]string{"dashd-tray.exe": "new"}), "")
	exe := filepath.Join(t.TempDir(), "dashd-tray.exe")
	writeExe(t, exe, "old")
	if err := testUpdater(srv, "windows", "1.1.0").install(context.Background(), "1.2.0", exe); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, exe); got != "new" {
		t.Errorf("exe = %q", got)
	}
	if got := readFile(t, exe+".old"); got != "old" {
		t.Errorf("the running copy was not moved aside: %q", got)
	}
}

func TestUpdateSwapsMacBundle(t *testing.T) {
	archive := "dashd-tray_1.2.0_darwin_amd64.zip"
	srv := release(t, "v1.2.0", archive, zipOf(t, map[string]string{
		"dashd tray.app/Contents/MacOS/dashd-tray": "new",
		"dashd tray.app/Contents/Info.plist":       "plist 1.2.0",
	}), "")
	apps := t.TempDir()
	exe := filepath.Join(apps, "dashd tray.app", "Contents", "MacOS", "dashd-tray")
	writeExe(t, exe, "old")
	writeExe(t, filepath.Join(apps, "dashd tray.app", "Contents", "stale-file"), "x")
	if err := testUpdater(srv, "darwin", "1.1.0").install(context.Background(), "1.2.0", exe); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, exe); got != "new" {
		t.Errorf("binary = %q", got)
	}
	if got := readFile(t, filepath.Join(apps, "dashd tray.app", "Contents", "Info.plist")); got != "plist 1.2.0" {
		t.Errorf("Info.plist = %q: the bundle was not replaced whole", got)
	}
	if _, err := os.Stat(filepath.Join(apps, "dashd tray.app", "Contents", "stale-file")); err == nil {
		t.Error("a file from the old bundle survived")
	}
	if left, _ := os.ReadDir(apps); len(left) != 1 {
		t.Errorf("Applications holds %d entries, want just the app", len(left))
	}
}

func TestUnzipRefusesEscapingPaths(t *testing.T) {
	raw := zipOf(t, map[string]string{"../evil": "x"})
	if err := unzipTo(raw, t.TempDir()); err == nil {
		t.Error("an entry outside the target was extracted")
	}
}

func TestBundleOf(t *testing.T) {
	want := filepath.FromSlash("/Applications/dashd tray.app")
	if b, ok := bundleOf(filepath.Join(want, "Contents", "MacOS", "dashd-tray")); !ok || b != want {
		t.Errorf("bundleOf = %q, %v", b, ok)
	}
	if _, ok := bundleOf("/usr/local/bin/dashd-tray"); ok {
		t.Error("a bare binary was taken for a bundle")
	}
}
