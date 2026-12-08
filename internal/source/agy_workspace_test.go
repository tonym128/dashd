package source

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// newAgyWorkspaceDB writes a conversation database with the given trajectory
// metadata blob (nil for none, as an older writer would leave it) and step
// payloads.
func newAgyWorkspaceDB(t *testing.T, meta []byte, payloads ...[]byte) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, s := range []string{
		`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0,
			status INTEGER NOT NULL DEFAULT 0, metadata blob, step_payload blob)`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if meta != nil {
		if _, err := db.Exec(`CREATE TABLE trajectory_metadata_blob (id text DEFAULT "main", data blob, PRIMARY KEY (id))`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, meta); err != nil {
			t.Fatal(err)
		}
	}
	for i, p := range payloads {
		if _, err := db.Exec(`INSERT INTO steps (idx, step_type, step_payload) VALUES (?, 132, ?)`, i, p); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

// agyFileToolPayload is a file tool step: field 140.1.2 holds its argument.
func agyFileToolPayload(arg string) []byte {
	return protoBytes(140, protoBytes(1, protoBytes(2, []byte(arg))))
}

func agyMetaBlob(workspaceURI, gitRoot string) []byte {
	ws := protoBytes(1, []byte(workspaceURI))
	if gitRoot != "" {
		ws = append(ws, protoBytes(2, []byte(gitRoot))...)
	}
	blob := protoBytes(1, ws)
	blob = append(blob, protoBytes(6, []byte("uid"))...)
	return append(blob, protoBytes(7, []byte(workspaceURI))...)
}

func TestAgyWorkspaceFromTrajectoryMetadata(t *testing.T) {
	// The tool steps touch one file far more often than any other; that file
	// must not become the project, and neither must a source file's text.
	steps := [][]byte{
		agyFileToolPayload("/home/u/Projects/game/src/app.rs"),
		agyFileToolPayload("/home/u/Projects/game/src/app.rs"),
		agyFileToolPayload("/home/u/Projects/game/src/app.rs"),
		agyFileToolPayload("// renderer\n#include <x.h>\n"),
	}
	db := newAgyWorkspaceDB(t, agyMetaBlob("file:///home/u/Projects/game", "file:///home/u/Projects/game"), steps...)
	if got := agyReadWorkspace(db); got != "/home/u/Projects/game" {
		t.Fatalf("workspace = %q, want /home/u/Projects/game", got)
	}
}

func TestAgyWorkspaceDecodesURI(t *testing.T) {
	db := newAgyWorkspaceDB(t, agyMetaBlob("file:///home/u/My%20Projects/a%23b/", ""))
	if got := agyReadWorkspace(db); got != "/home/u/My Projects/a#b" {
		t.Fatalf("workspace = %q", got)
	}
}

func TestAgyWorkspaceFallsBackToField7(t *testing.T) {
	blob := append(protoBytes(6, []byte("uid")), protoBytes(7, []byte("file:///srv/repo"))...)
	db := newAgyWorkspaceDB(t, blob)
	if got := agyReadWorkspace(db); got != "/srv/repo" {
		t.Fatalf("workspace = %q, want /srv/repo", got)
	}
}

func TestAgyWorkspaceHeadlessIsEmpty(t *testing.T) {
	// A one-shot headless prompt records no workspace; file tool arguments are
	// not a substitute for one.
	blob := append(protoBytes(6, []byte("uid")), protoBytes(18, []byte("default-cli-project"))...)
	db := newAgyWorkspaceDB(t, blob, agyFileToolPayload("/tmp/out.json"))
	if got := agyReadWorkspace(db); got != "" {
		t.Fatalf("workspace = %q, want empty", got)
	}
}

func TestAgyWorkspaceLegacyStepFallback(t *testing.T) {
	// No trajectory metadata table: the step payload paths still work, and
	// junk in them is rejected.
	db := newAgyWorkspaceDB(t, nil,
		agyWorkspacePayload("/home/u/old"),
		agyWorkspacePayload("// not a path\nint x;"),
		agyWorkspacePayload("//network/share"),
	)
	if got := agyReadWorkspace(db); got != "/home/u/old" {
		t.Fatalf("workspace = %q, want /home/u/old", got)
	}
}

func TestCleanWorkspacePath(t *testing.T) {
	for in, want := range map[string]string{
		"/home/u/p":    "/home/u/p",
		"/home/u/p/":   "/home/u/p",
		"/":            "",
		"relative/p":   "",
		"// comment":   "",
		"/a\nb":        "",
		"/a\x00b":      "",
		"/bad\xffutf8": "",
	} {
		if got := cleanWorkspacePath(in); got != want {
			t.Errorf("cleanWorkspacePath(%q) = %q, want %q", in, got, want)
		}
	}
}
