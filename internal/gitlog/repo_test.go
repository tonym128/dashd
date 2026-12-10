package gitlog

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestNormalizeRemote(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:tonym128/dashd.git":             "github.com/tonym128/dashd",
		"https://user:secret@GitHub.com/tonym128/dashd": "github.com/tonym128/dashd",
		"ssh://git@github.com:22/tonym128/dashd.git/":   "github.com/tonym128/dashd",
		"https://gitlab.example.com/group/sub/repo.git": "gitlab.example.com/group/sub/repo",
		"/srv/git/repo.git":                             "",
		"file:///srv/git/repo.git":                      "",
		`C:\repos\x`:                                    "",
		"":                                              "",
		"https://github.com/":                           "",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRepos(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	repo := filepath.Join(dir, "r")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "remote", "add", "origin", "git@github.com:o/r.git"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	got := Repos(context.Background(), []string{repo, filepath.Join(dir, "missing"), "relative", dir})
	if len(got) != 1 || got[0].Project != repo || got[0].Repo != "github.com/o/r" {
		t.Errorf("Repos = %+v", got)
	}
}
