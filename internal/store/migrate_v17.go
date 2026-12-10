package store

import "database/sql"

// The version 17 step: single sign-on users and their browser sessions.
//
// sso_user is who may sign in with OpenID Connect, keyed by email, with the
// role and developer they get. subject is the provider's stable id for the
// account, recorded at first sign-in and required to match afterwards, so a
// different account that later claims the same email is refused.
//
// web_session is a signed-in browser. Only a SHA-256 of each session secret
// is kept, so a copy of the database cannot be used to sign in, and deleting
// a row signs that browser out at once.
var v17SSO = migration{
	version: 17,
	name:    "single sign-on users and sessions",
	apply: func(tx *sql.Tx) error {
		_, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS sso_user (
	email      TEXT    PRIMARY KEY,
	subject    TEXT    NOT NULL DEFAULT '',
	name       TEXT    NOT NULL DEFAULT '',
	role       TEXT    NOT NULL,
	developer  TEXT    NOT NULL DEFAULT '',
	disabled   INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	last_login INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS web_session (
	hash       TEXT    PRIMARY KEY,
	email      TEXT    NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS web_session_email ON web_session(email);`)
		return err
	},
}
