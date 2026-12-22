package store

import "database/sql"

// The version 21 step: git branches and pull requests.
//
// call.branch is the git branch the agent's log says a call was made on, ”
// when the log does not say or dashd ran without -git. commit_log gains the
// time a commit was authored (its ts is when it was committed, which a rebase
// moves), the branch it was made on, the pull request it belongs to (0 when
// unknown) and the developer whose machine reported it, so a private
// developer's commits can be kept from other viewers.
//
// It only adds columns, and touches nothing that versions 19 and 20 do, so it
// applies the same whether or not they ran before it. Existing rows keep the
// defaults: they are attributed by project and time, as before.
var v21Branches = migration{
	version: 21,
	name:    "git branches and pull requests",
	apply: func(tx *sql.Tx) error {
		for _, c := range []struct{ table, column, decl string }{
			{"call", "branch", "TEXT NOT NULL DEFAULT ''"},
			{"commit_log", "authored", "INTEGER NOT NULL DEFAULT 0"},
			{"commit_log", "branch", "TEXT NOT NULL DEFAULT ''"},
			{"commit_log", "pr", "INTEGER NOT NULL DEFAULT 0"},
			{"commit_log", "developer", "TEXT NOT NULL DEFAULT ''"},
		} {
			if err := addColumn(tx, c.table, c.column, c.decl); err != nil {
				return err
			}
		}
		return nil
	},
}
