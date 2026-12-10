package store

import "database/sql"

// The version 16 step: developers, their tokens and repositories.
//
// call.developer and session.developer attribute usage to a person, set from
// the ingest token that pushed it (or the push agent's -developer when the
// token names nobody). The developer table records each one and whether they
// share their figures with the team; nobody does until they opt in.
//
// api_token holds the tokens `dashd token create` issues. Only a SHA-256 of
// each token is kept, so a copy of the database cannot be used to sign in.
//
// project_repo maps a machine's project directory to the git repository it is
// a checkout of, so checkouts of one repository on several machines add up.
var v16Developers = migration{
	version: 16,
	name:    "developers, issued tokens and project repositories",
	apply: func(tx *sql.Tx) error {
		for _, c := range []struct{ table, column, decl string }{
			{"call", "developer", "TEXT NOT NULL DEFAULT ''"},
			{"session", "developer", "TEXT NOT NULL DEFAULT ''"},
		} {
			if err := addColumn(tx, c.table, c.column, c.decl); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`
CREATE INDEX IF NOT EXISTS call_developer_ts ON call(developer, ts) WHERE developer != '';
CREATE TABLE IF NOT EXISTS developer (
	name       TEXT    PRIMARY KEY,
	share      INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS api_token (
	id         TEXT    PRIMARY KEY,
	hash       TEXT    NOT NULL UNIQUE,
	role       TEXT    NOT NULL,
	developer  TEXT    NOT NULL DEFAULT '',
	machine    TEXT    NOT NULL DEFAULT '',
	label      TEXT    NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	revoked_at INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS project_repo (
	machine    TEXT    NOT NULL DEFAULT '',
	project    TEXT    NOT NULL,
	repo       TEXT    NOT NULL,
	updated_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (machine, project)
) WITHOUT ROWID;`)
		return err
	},
}
