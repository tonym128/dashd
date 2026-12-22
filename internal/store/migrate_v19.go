package store

import "database/sql"

// The version 19 step: latency measured by `dashd proxy`.
//
// Both columns are NULL for a call that was not measured, which includes every
// row that exists when this runs: llm_seconds holds an engine's own timings for
// some of them, so it cannot stand in for a wall-clock measurement.
//
// The index is partial, so it costs scanned calls nothing, and it bounds the
// percentile query to the measured rows however long the history is.
var v19Latency = migration{
	version: 19,
	name:    "response time and time to first token",
	apply: func(tx *sql.Tx) error {
		for _, c := range []string{"response_seconds", "first_token_seconds"} {
			if err := addColumn(tx, "call", c, "REAL"); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`
CREATE INDEX IF NOT EXISTS call_latency
	ON call(model, response_seconds, first_token_seconds)
	WHERE response_seconds IS NOT NULL;`)
		return err
	},
}
