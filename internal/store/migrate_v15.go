package store

import "database/sql"

// The version 15 step: per-call metadata for session analytics.
//
// call.subagent names the subagent that made a call (” for the main agent),
// call.tool_uses counts the tool calls the response asked for, and
// call.compacted marks the first call after the agent compacted its context.
// session.parent_uid links a subagent's own session to the session that
// spawned it, and session.subagent is its type ("general-purpose").
//
// Only counts, names and flags: no prompt or response text. Existing rows stay
// valid with the columns empty. Claude Code's scan cursors are dropped so its
// logs still on disk are read once more in full and fill the new columns: a
// finished subagent's log is never appended to again, so without this it
// would never be linked to its parent. Calls whose logs are gone keep empty
// columns.
var v15SessionAnalytics = migration{
	version: 15,
	name:    "per-call metadata for session analytics",
	apply: func(tx *sql.Tx) error {
		for _, c := range []struct{ table, column, decl string }{
			{"call", "subagent", "TEXT NOT NULL DEFAULT ''"},
			{"call", "tool_uses", "INTEGER NOT NULL DEFAULT 0"},
			{"call", "compacted", "INTEGER NOT NULL DEFAULT 0"},
			{"session", "parent_uid", "TEXT NOT NULL DEFAULT ''"},
			{"session", "subagent", "TEXT NOT NULL DEFAULT ''"},
		} {
			if err := addColumn(tx, c.table, c.column, c.decl); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS session_parent ON session(parent_uid) WHERE parent_uid != ''`); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM scan_state WHERE agent = 'claude'`)
		return err
	},
}
