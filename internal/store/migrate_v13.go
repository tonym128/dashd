package store

import "database/sql"

// The version 13 step: re-read every Antigravity conversation, because earlier
// builds took the project from file tool arguments in the step payloads. The
// most-edited file, or even a source file's text, became the "project". The
// parser now reads the workspace from the conversation's trajectory metadata,
// and a full re-read replaces both the session and its call rows, so the fix
// reaches calls already stored. A push agent re-sends each conversation as a
// replacement, which corrects the server's copy too.
var v13RereadAntigravityWorkspace = migration{
	version: 13,
	name:    "re-read Antigravity conversations whose project was a file path",
	apply: func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM scan_state WHERE agent = 'agy'`)
		return err
	},
}
