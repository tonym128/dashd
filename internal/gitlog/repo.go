package gitlog

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tonym128/dashd/internal/model"
)

// Repos returns the repository each project directory checks out, read from
// its origin remote, so checkouts of one repository on several machines (or
// at several paths) can be added up. Directories that are gone, are not git
// repositories or have no origin are skipped.
func Repos(ctx context.Context, projects []string) []model.ProjectRepo {
	var out []model.ProjectRepo
	for _, p := range projects {
		if !filepath.IsAbs(p) {
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
			continue
		}
		if repo := NormalizeRemote(origin(ctx, p)); repo != "" {
			out = append(out, model.ProjectRepo{Project: p, Repo: repo})
		}
	}
	return out
}

func origin(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// As in read: the repository's own config is not trusted to run anything.
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null", "config", "--get", "remote.origin.url")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// NormalizeRemote turns a remote URL into "host/path" without a scheme,
// credentials, port or ".git": git@github.com:o/r.git,
// https://user:token@github.com/o/r and ssh://git@github.com:22/o/r all
// become github.com/o/r. Credentials never survive. A local path or an
// unrecognised form gives "".
func NormalizeRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}
	var host, path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil || u.Host == "" || u.Scheme == "file" {
			return ""
		}
		host, path = u.Hostname(), u.Path
	} else {
		// scp-like: [user@]host:path. A Windows drive letter or a plain
		// path has no host before the colon.
		at := strings.LastIndex(remote, "@")
		colon := strings.Index(remote, ":")
		if colon <= 0 || colon < at || strings.ContainsAny(remote[:colon], `/\`) || colon == 1 {
			return ""
		}
		host, path = remote[at+1:colon], remote[colon+1:]
	}
	host = strings.ToLower(host)
	path = strings.Trim(strings.TrimSuffix(strings.Trim(path, "/"), ".git"), "/")
	if host == "" || path == "" {
		return ""
	}
	return host + "/" + path
}
