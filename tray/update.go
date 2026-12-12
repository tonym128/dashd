package main

// Self-update: the tray app replaces itself with the latest release, as
// `dashd self-update` does for the CLI.
//
// The download is checked against the release's dashd-tray_checksums.txt
// before anything is unpacked, and the new file is written beside the old one
// and renamed over it, so a failed update leaves the old app in place. On
// macOS the whole "dashd tray.app" bundle is swapped, because its code
// signature covers the bundle, not just the binary inside it.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	latestReleaseURL = "https://api.github.com/repos/tonym128/dashd/releases/latest"
	releaseDownloads = "https://github.com/tonym128/dashd/releases/download"
	appBundleName    = "dashd tray.app"
	// updateEvery is how often a running tray looks for a new release.
	updateEvery = 24 * time.Hour
)

// updater finds and installs releases. Its URLs and platform are fields so
// the tests can point it at a local server and a pretend OS.
type updater struct {
	apiURL, downloadBase string
	goos, goarch         string
	current              string
	http                 *http.Client
}

func newUpdater(goos, goarch string) *updater {
	return &updater{apiURL: latestReleaseURL, downloadBase: releaseDownloads, goos: goos, goarch: goarch,
		current: version, http: &http.Client{Timeout: 2 * time.Minute}}
}

// latest returns the newest release's version (without the v) and whether it
// is newer than this build. A development build is never "older": it updates
// only when asked to outright.
func (u *updater) latest(ctx context.Context) (string, bool, error) {
	body, err := u.get(ctx, u.apiURL, 1<<20)
	if err != nil {
		return "", false, fmt.Errorf("check for updates: %w", err)
	}
	var rel struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &rel); err != nil || rel.TagName == "" {
		return "", false, errors.New("check for updates: the release has no tag")
	}
	latest := strings.TrimPrefix(rel.TagName, "v")
	cmp, ok := compareVersions(u.current, latest)
	return latest, ok && cmp < 0, nil
}

// install downloads release ver for this platform, verifies it, and puts it
// in place of the app at exe.
func (u *updater) install(ctx context.Context, ver, exe string) error {
	ext := "tar.gz"
	if u.goos == "windows" || u.goos == "darwin" {
		ext = "zip"
	}
	archive := fmt.Sprintf("dashd-tray_%s_%s_%s.%s", ver, u.goos, u.goarch, ext)
	base := strings.TrimRight(u.downloadBase, "/") + "/v" + ver + "/"
	raw, err := u.get(ctx, base+archive, 256<<20)
	if err != nil {
		return fmt.Errorf("download %s: %w", archive, err)
	}
	sums, err := u.get(ctx, base+"dashd-tray_checksums.txt", 1<<20)
	if err != nil {
		return fmt.Errorf("download checksums: %w", err)
	}
	want, err := checksumFor(sums, archive)
	if err != nil {
		return err
	}
	got := sha256.Sum256(raw)
	if hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("%s does not match the release's checksum; not installing", archive)
	}
	switch u.goos {
	case "darwin":
		return installMac(raw, exe)
	case "windows":
		bin, err := fromZip(raw, "dashd-tray.exe")
		if err != nil {
			return err
		}
		return replaceFile(exe, bin, true)
	default:
		bin, err := fromTarGz(raw, "dashd-tray")
		if err != nil {
			return err
		}
		return replaceFile(exe, bin, false)
	}
}

func (u *updater) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "dashd-tray/"+version)
	resp, err := u.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: status %d", url, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s is larger than expected", url)
	}
	return body, nil
}

// checksumFor finds name's sha256 in a sha256sum-style list.
func checksumFor(sums []byte, name string) (string, error) {
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s is not listed in the release's checksums; not installing", name)
}

func fromTarGz(raw []byte, name string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("%s is not in the archive", name)
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && path.Base(h.Name) == name {
			return io.ReadAll(io.LimitReader(tr, 256<<20))
		}
	}
}

func fromZip(raw []byte, name string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if path.Base(f.Name) == name && !f.FileInfo().IsDir() {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, 256<<20))
		}
	}
	return nil, fmt.Errorf("%s is not in the archive", name)
}

// replaceFile writes data beside path and renames it over path. Windows
// cannot replace a running executable, but it can rename one, so there the
// old file is moved aside first; it is removed on the next start.
func replaceFile(path string, data []byte, windows bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dashd-tray-update-*")
	if err != nil {
		return fmt.Errorf("cannot write beside %s (%w); update it the way it was installed", path, err)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if windows {
		old := path + ".old"
		_ = os.Remove(old)
		if err := os.Rename(path, old); err != nil {
			return err
		}
		if err := os.Rename(name, path); err != nil {
			_ = os.Rename(old, path)
			return err
		}
		return nil
	}
	return os.Rename(name, path)
}

// installMac replaces the app bundle exe runs from. Outside a bundle (a bare
// binary someone copied out), only the binary is replaced.
func installMac(raw []byte, exe string) error {
	bundle, inBundle := bundleOf(exe)
	if !inBundle {
		bin, err := fromZip(raw, "dashd-tray")
		if err != nil {
			return err
		}
		return replaceFile(exe, bin, false)
	}
	parent := filepath.Dir(bundle)
	stage, err := os.MkdirTemp(parent, ".dashd-tray-update-*")
	if err != nil {
		return fmt.Errorf("cannot write beside %s (%w); update it the way it was installed", bundle, err)
	}
	defer os.RemoveAll(stage)
	if err := unzipTo(raw, stage); err != nil {
		return err
	}
	fresh := filepath.Join(stage, appBundleName)
	if _, err := os.Stat(filepath.Join(fresh, "Contents", "MacOS", "dashd-tray")); err != nil {
		return fmt.Errorf("the download has no %s", appBundleName)
	}
	old := filepath.Join(stage, "old.app")
	if err := os.Rename(bundle, old); err != nil {
		return err
	}
	if err := os.Rename(fresh, bundle); err != nil {
		_ = os.Rename(old, bundle)
		return err
	}
	return nil
}

// bundleOf returns the .app directory exe runs from, if it is one.
func bundleOf(exe string) (string, bool) {
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	app := filepath.Dir(contents)
	if filepath.Base(macOS) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(app, ".app") {
		return app, true
	}
	return "", false
}

// unzipTo extracts every regular file and directory in raw under dir,
// refusing any entry that would land outside it.
func unzipTo(raw []byte, dir string) error {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return err
	}
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		target := filepath.Join(dir, name)
		if !strings.HasPrefix(target, filepath.Clean(dir)+string(filepath.Separator)) {
			return fmt.Errorf("the download has an unsafe path %q", f.Name)
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			perm := mode.Perm() | 0o600
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
			if err != nil {
				rc.Close()
				return err
			}
			_, err = io.Copy(out, io.LimitReader(rc, 256<<20))
			rc.Close()
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("the download has an unexpected entry %q", f.Name)
		}
	}
	return nil
}

// compareVersions compares dotted numeric versions, ignoring a leading v and
// any suffix after - or +. ok is false when either is not a version, such as
// a "dev" build. (The same rule as dashd self-update.)
func compareVersions(a, b string) (cmp int, ok bool) {
	parse := func(v string) ([3]int, bool) {
		var out [3]int
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if i := strings.IndexAny(v, "-+"); i >= 0 {
			v = v[:i]
		}
		parts := strings.Split(v, ".")
		if len(parts) == 0 || len(parts) > 3 {
			return out, false
		}
		for i, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || n < 0 {
				return out, false
			}
			out[i] = n
		}
		return out, true
	}
	x, okA := parse(a)
	y, okB := parse(b)
	if !okA || !okB {
		return 0, false
	}
	for i := range 3 {
		if x[i] != y[i] {
			if x[i] < y[i] {
				return -1, true
			}
			return 1, true
		}
	}
	return 0, true
}
