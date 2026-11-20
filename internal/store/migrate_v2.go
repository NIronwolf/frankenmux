// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"database/sql"
	"strings"
)

// The allowed values of the decision columns. The CHECK constraints below and
// the Go validation in internal/decision spell the same lists; a new value needs
// a migration.
const (
	outcomeList = `'merge', 'keep-both', 'restore-candidate', 'removal-candidate', 'unresolved', 'skip'`
	kindList    = `'video', 'audio', 'subtitle', 'chapters'`
)

const appendOnlyMessage = "decisions are append-only: a saved decision is never changed or removed"

// collisions gives, for each decision table, the condition under which an insert
// of NEW collides with an existing row on a primary or unique key. It must list every
// key of every decision table: a key missing here could be used to replace a saved row.
var collisions = map[string]string{
	"decisions": `EXISTS (SELECT 1 FROM decisions WHERE id = NEW.id)
				OR EXISTS (SELECT 1 FROM decisions WHERE pair_id = NEW.pair_id AND seq = NEW.seq)`,
	"decision_sources":  `EXISTS (SELECT 1 FROM decision_sources WHERE decision_id = NEW.decision_id AND side = NEW.side)`,
	"decision_evidence": `EXISTS (SELECT 1 FROM decision_evidence WHERE decision_id = NEW.decision_id)`,
	"decision_selections": `EXISTS (SELECT 1 FROM decision_selections WHERE decision_id = NEW.decision_id AND position = NEW.position)
				OR EXISTS (SELECT 1 FROM decision_selections WHERE decision_id = NEW.decision_id AND kind = NEW.kind AND side = NEW.side AND stream_index = NEW.stream_index)`,
	"decision_overrides": `EXISTS (SELECT 1 FROM decision_overrides WHERE decision_id = NEW.decision_id AND position = NEW.position)
				OR EXISTS (SELECT 1 FROM decision_overrides WHERE decision_id = NEW.decision_id AND kind = NEW.kind AND side = NEW.side AND stream_index = NEW.stream_index AND field = NEW.field)`,
}

// appendOnly lists the tables a decision is written to. Each gets a trigger
// that aborts every UPDATE and DELETE, and one that aborts an insert that collides with a saved row: a saved decision is never rewritten, by
// this binary, by a later one, or by anything else that opens the file. A later
// migration that has to change one drops the trigger on purpose.
var appendOnly = []string{"decisions", "decision_sources", "decision_evidence", "decision_selections", "decision_overrides"}

// migrateV2 adds the decision tables (docs/schema.md, version 2). It changes no
// existing table or row.
func migrateV2(ctx context.Context, tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE decisions (
			id         INTEGER PRIMARY KEY,
			pair_id    INTEGER NOT NULL REFERENCES pairs(id),
			seq        INTEGER NOT NULL CHECK (seq >= 1),
			supersedes INTEGER REFERENCES decisions(id),
			created    INTEGER NOT NULL,
			outcome    TEXT NOT NULL CHECK (outcome IN (` + outcomeList + `)),
			target     TEXT CHECK (target IS NULL OR target IN ('A', 'B')),
			note       TEXT NOT NULL DEFAULT '',
			UNIQUE (pair_id, seq),
			CHECK ((seq = 1) = (supersedes IS NULL)),
			CHECK ((outcome IN ('restore-candidate', 'removal-candidate')) = (target IS NOT NULL))
		)`,
		`CREATE TABLE decision_sources (
			decision_id          INTEGER NOT NULL REFERENCES decisions(id),
			side                 TEXT NOT NULL CHECK (side IN ('A', 'B')),
			source_id            INTEGER NOT NULL REFERENCES sources(id),
			path                 TEXT NOT NULL,
			size                 INTEGER NOT NULL,
			mtime_sec            INTEGER NOT NULL,
			mtime_nsec           INTEGER NOT NULL,
			fingerprint_algorithm TEXT NOT NULL,
			fingerprint          TEXT NOT NULL,
			ffprobe_version      TEXT NOT NULL,
			probe_schema_version INTEGER NOT NULL,
			probe_json           TEXT NOT NULL CHECK (json_valid(probe_json)),
			PRIMARY KEY (decision_id, side)
		) WITHOUT ROWID`,
		`CREATE TABLE decision_evidence (
			decision_id             INTEGER PRIMARY KEY REFERENCES decisions(id),
			evidence_schema         INTEGER NOT NULL,
			frankenmux_version      TEXT NOT NULL,
			recommend_rules_version INTEGER NOT NULL,
			preferences_revision    INTEGER NOT NULL,
			preferences_hash        TEXT NOT NULL,
			preservation_json       TEXT NOT NULL CHECK (json_valid(preservation_json)),
			comparison_profile_json TEXT NOT NULL CHECK (json_valid(comparison_profile_json)),
			original_language       TEXT NOT NULL,
			recommendation_json     TEXT NOT NULL CHECK (json_valid(recommendation_json))
		)`,
		`CREATE TABLE decision_selections (
			decision_id  INTEGER NOT NULL REFERENCES decisions(id),
			position     INTEGER NOT NULL,
			kind         TEXT NOT NULL CHECK (kind IN (` + kindList + `)),
			side         TEXT NOT NULL CHECK (side IN ('A', 'B')),
			stream_index INTEGER NOT NULL,
			PRIMARY KEY (decision_id, position),
			UNIQUE (decision_id, kind, side, stream_index)
		) WITHOUT ROWID`,
		`CREATE TABLE decision_overrides (
			decision_id  INTEGER NOT NULL REFERENCES decisions(id),
			position     INTEGER NOT NULL,
			kind         TEXT NOT NULL CHECK (kind IN ('audio', 'subtitle')),
			side         TEXT NOT NULL CHECK (side IN ('A', 'B')),
			stream_index INTEGER NOT NULL,
			field        TEXT NOT NULL CHECK (field IN ('language', 'role')),
			value        TEXT NOT NULL,
			PRIMARY KEY (decision_id, position),
			UNIQUE (decision_id, kind, side, stream_index, field)
		) WITHOUT ROWID`,
	}
	for _, t := range appendOnly {
		for _, op := range []string{"UPDATE", "DELETE"} {
			stmts = append(stmts, `CREATE TRIGGER `+t+`_no_`+strings.ToLower(op)+` BEFORE `+op+` ON `+t+`
				BEGIN SELECT RAISE(ABORT, '`+appendOnlyMessage+`'); END`)
		}
		// INSERT OR REPLACE, REPLACE and an upsert resolve a key collision by
		// deleting or rewriting the old row, and SQLite fires the DELETE trigger
		// for that only when the connection has recursive_triggers on. So an
		// insert that collides with a saved row on any primary or unique key is
		// refused here, before any conflict resolution, whatever the
		// connection's pragmas are. Every key of the table is listed in
		// collisions; a key added to a table must be added there too.
		stmts = append(stmts, `CREATE TRIGGER `+t+`_no_collision BEFORE INSERT ON `+t+`
			WHEN `+collisions[t]+`
			BEGIN SELECT RAISE(ABORT, '`+appendOnlyMessage+`'); END`)
	}
	for _, stmt := range stmts {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
