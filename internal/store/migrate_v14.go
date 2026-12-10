package store

import "database/sql"

// The version 14 step: provider usage readings.
//
// One row per provider window per machine: the latest utilization a push agent
// or scanner read from the provider's own usage endpoint (see
// internal/limits). Only the percentage and reset time are stored; the
// credential used to read them never leaves the machine.
var v14ProviderUsage = migration{
	version: 14,
	name:    "provider usage readings for plan limits",
	apply: func(tx *sql.Tx) error {
		_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS provider_usage (
	provider    TEXT    NOT NULL,
	window_name TEXT    NOT NULL,
	machine     TEXT    NOT NULL DEFAULT '',
	utilization REAL    NOT NULL,
	resets_at   INTEGER NOT NULL DEFAULT 0,
	observed_at INTEGER NOT NULL,
	PRIMARY KEY (provider, window_name, machine)
) WITHOUT ROWID`)
		return err
	},
}
