// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// Report is the result of Check.
type Report struct {
	Path          string
	BinarySchema  int // the schema this binary writes
	Schema        int
	MinReader     int
	MinWriter     int
	WriteSeq      int
	ReadOnly      bool // this binary may only read it (needs a newer writer)
	ApplicationID int64
	JournalMode   string
	Synchronous   string // of the connection used for the check; frankenmux.db opens with FULL
	WALBytes      int64
	Sources       int
	Pairs         int
	Decisions     int // 0 on a schema 1 database
	Backups       int
	LatestBackup  string
	LatestBackupV int
	LatestBackupT time.Time

	// Integrity is PRAGMA integrity_check: ["ok"] or one line per problem.
	Integrity []string
	// ForeignKeyProblems counts rows PRAGMA foreign_key_check reports.
	ForeignKeyProblems int
}

// OK says the database passed every check.
func (r *Report) OK() bool {
	return len(r.Integrity) == 1 && r.Integrity[0] == "ok" && r.ForeignKeyProblems == 0
}

// Check reports the database's versions and settings and runs SQLite's
// integrity and foreign-key checks. It only reads.
func (s *Store) Check(ctx context.Context) (*Report, error) {
	r := &Report{Path: s.Path(), BinarySchema: s.x.Target()}

	// Everything that describes the database's content comes from one checked read
	// transaction: the min_reader gate runs first, and the meta rows, header id,
	// table counts and both checks all see the same snapshot. The callback can run
	// again after a busy error, so it starts from a clean report each time.
	err := s.x.Read(ctx, func(q sqlitex.Querier) error {
		snap := Report{}
		m, err := sqlitex.MetaFrom(ctx, q)
		if err != nil {
			return err
		}
		snap.Schema, snap.MinReader, snap.MinWriter, snap.WriteSeq = m.Schema, m.MinReader, m.MinWriter, m.WriteSeq
		if err := q.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&snap.ApplicationID); err != nil {
			return err
		}
		for _, c := range []struct {
			table string
			into  *int
		}{{"sources", &snap.Sources}, {"pairs", &snap.Pairs}, {"decisions", &snap.Decisions}} {
			if c.table == "decisions" && snap.Schema < 2 {
				continue // a database this binary has not migrated (read-only open) has no such table
			}
			if err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+c.table).Scan(c.into); err != nil {
				return err
			}
		}
		if snap.Integrity, err = column(ctx, q, `PRAGMA integrity_check`); err != nil {
			return err
		}
		fk, err := column(ctx, q, `PRAGMA foreign_key_check`)
		if err != nil {
			return err
		}
		snap.ForeignKeyProblems = len(fk)
		r.Schema, r.MinReader, r.MinWriter, r.WriteSeq = snap.Schema, snap.MinReader, snap.MinWriter, snap.WriteSeq
		r.ApplicationID, r.Sources, r.Pairs, r.Decisions = snap.ApplicationID, snap.Sources, snap.Pairs, snap.Decisions
		r.Integrity, r.ForeignKeyProblems = snap.Integrity, snap.ForeignKeyProblems
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The read may have taught this instance that the database is read-only now.
	r.ReadOnly = s.ReadOnly()

	// Connection-level and file-level facts are not part of the snapshot.
	db := s.x.SQL()
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&r.JournalMode); err != nil {
		return nil, err
	}
	var sync int
	if err := db.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&sync); err != nil {
		return nil, err
	}
	r.Synchronous = [...]string{"OFF", "NORMAL", "FULL", "EXTRA"}[min(max(sync, 0), 3)]
	if fi, err := os.Stat(s.Path() + "-wal"); err == nil {
		r.WALBytes = fi.Size()
	}

	if all, err := sqlitex.Backups(s.BackupDir(), DBName); err == nil {
		r.Backups = len(all)
		if n := len(all); n > 0 {
			b := all[n-1]
			r.LatestBackup, r.LatestBackupV, r.LatestBackupT = b.Path, b.Schema, b.Time
		}
	}
	return r, nil
}

// String is the human form: one "name value" line per fact.
func (r *Report) String() string {
	var b strings.Builder
	w := func(name, val string) { b.WriteString(name + strings.Repeat(" ", max(1, 16-len(name))) + val + "\n") }
	w("path", r.Path)
	w("schema", itoa(r.Schema)+" (this frankenmux writes "+itoa(r.BinarySchema)+")")
	w("min_reader", itoa(r.MinReader))
	w("min_writer", itoa(r.MinWriter))
	w("write_seq", itoa(r.WriteSeq))
	mode := "read-write"
	if r.ReadOnly {
		mode = "read-only for this frankenmux (a newer writer is required)"
	}
	w("access", mode)
	w("application_id", "0x"+strings.ToUpper(hex(r.ApplicationID)))
	w("journal_mode", r.JournalMode)
	w("synchronous", r.Synchronous)
	w("wal_bytes", itoa(int(r.WALBytes)))
	w("sources", itoa(r.Sources))
	w("pairs", itoa(r.Pairs))
	w("decisions", itoa(r.Decisions))
	if r.Backups == 0 {
		w("backups", "none")
	} else {
		w("backups", itoa(r.Backups)+", newest "+r.LatestBackup+" (schema "+itoa(r.LatestBackupV)+")")
	}
	w("integrity_check", strings.Join(r.Integrity, "; "))
	if r.ForeignKeyProblems == 0 {
		w("foreign_keys", "ok")
	} else {
		w("foreign_keys", itoa(r.ForeignKeyProblems)+" violations")
	}
	if r.OK() {
		w("result", "ok")
	} else {
		w("result", "PROBLEMS FOUND; the database was not changed")
	}
	return b.String()
}

// column runs a query and returns the first column of every row as text. The
// foreign_key_check rows have four columns; only their count matters, so it
// reads the first and ignores the rest.
func column(ctx context.Context, q sqlitex.Querier, query string) ([]string, error) {
	rows, err := q.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		out = append(out, fmt.Sprint(vals[0]))
	}
	return out, rows.Err()
}

func itoa(n int) string { return strconv.Itoa(n) }

func hex(n int64) string { return strconv.FormatInt(n, 16) }
