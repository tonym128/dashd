package store

import "database/sql"

// The version 18 step: the OpenTelemetry export ledger.
//
// otel_sent records each call and tool call that has been exported, so an
// export sends every record once however often it runs. A ledger rather than
// a column on call, because a re-read session rewrites its call rows and would
// clear such a column, sending the whole session again. A ledger rather than a
// timestamp cursor, because pushed and re-scanned history arrives out of time
// order, and a cursor would skip it.
//
// ts is the record's own time, kept so a prune can drop ledger rows along with
// the records they stand for.
var v18OTelLedger = migration{
	version: 18,
	name:    "OpenTelemetry export ledger",
	apply: func(tx *sql.Tx) error {
		_, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS otel_sent (
	kind        TEXT    NOT NULL,
	session_uid TEXT    NOT NULL,
	call_key    TEXT    NOT NULL,
	ts          INTEGER NOT NULL DEFAULT 0,
	sent_at     INTEGER NOT NULL,
	PRIMARY KEY (kind, session_uid, call_key)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS otel_sent_ts ON otel_sent(ts);`)
		return err
	},
}
