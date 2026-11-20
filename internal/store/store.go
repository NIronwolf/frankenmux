// SPDX-License-Identifier: GPL-3.0-or-later

// Package store is frankenmux.db (ADR 0003): the per-user database that holds
// pairs, decisions, notes and evidence. Unlike cache.db it is
// irreplaceable, so the rules differ in one way that matters:
//
//	A damaged or foreign frankenmux.db is NEVER renamed aside, recreated or
//	repaired. Open refuses, names the file and the newest backup, and leaves
//	the file exactly as it was.
//
// Migrations take a verified backup first (ADR 0003 decision 4). The SQLite
// open path is shared with cache.db and lives in internal/sqlitex. The package
// has no UI imports.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// DBName is the database's file name inside the data directory.
const DBName = "frankenmux.db"

// BackupDirName is the directory, next to the database, that holds the
// backups taken before migrations.
const BackupDirName = "backups"

var (
	// ErrBusy: a write could not get the lock within the bounded attempts. The
	// write did not happen.
	ErrBusy = sqlitex.ErrBusy
	// ErrReadOnly: a newer frankenmux requires a newer writer; this one only reads.
	ErrReadOnly = sqlitex.ErrReadOnly
	// ErrTooNew: the database needs a newer frankenmux even to read.
	ErrTooNew = sqlitex.ErrTooNew
	// ErrRefused is what errors.Is matches for every refusal to open a file
	// that is not a usable frankenmux.db (damaged, or someone else's). The file
	// was not changed.
	ErrRefused = errors.New("frankenmux.db refused")
)

// refused is the error Open returns for such a file: its text is the
// explanation, and it matches ErrRefused.
type refused struct{ msg string }

func (e *refused) Error() string        { return e.msg }
func (e *refused) Is(target error) bool { return target == ErrRefused }

// Options configure Open. The zero value is fine.
type Options struct {
	// Warn receives one-line warnings (a network location, a WAL that stays
	// above its limit, read-only mode). Nil discards them.
	Warn func(string)
	// BusyTimeout is how long one attempt waits for a lock. Default 5 s.
	BusyTimeout time.Duration
	// Now is the clock for first_seen, last_seen, created and last_opened.
	// Default time.Now; tests set it.
	Now func() time.Time
}

// Store is an open frankenmux.db. It is safe for concurrent use.
type Store struct {
	x     *sqlitex.DB
	clock func() time.Time
}

// Path returns the database file path.
func (s *Store) Path() string { return s.x.Path() }

// BackupDir returns the directory the migration backups go to.
func (s *Store) BackupDir() string { return filepath.Join(s.x.Dir(), BackupDirName) }

// ReadOnly reports whether writes are refused because a newer frankenmux
// requires a newer writer.
func (s *Store) ReadOnly() bool { return s.x.ReadOnly() }

// SchemaVersion is the schema this binary writes.
func SchemaVersion() int { return migrations[len(migrations)-1].version }

// Close truncates the WAL and closes the database. It is safe to call twice.
func (s *Store) Close() error { return s.x.Close() }

// Open opens (creating and migrating if needed) frankenmux.db in dir.
//
// It never renames, recreates or repairs a file. A file that is damaged or is
// not ours makes Open fail with an error that wraps ErrRefused, names the file
// and the newest backup if there is one, and says how to restore. A database
// that needs a newer frankenmux to read it returns ErrTooNew. One that needs a
// newer writer opens read-only (ReadOnly reports it; writes return ErrReadOnly).
func Open(ctx context.Context, dir string, opts Options) (*Store, error) {
	return openWith(ctx, dir, opts, migrations)
}

func openWith(ctx context.Context, dir string, opts Options, migs []migration) (*Store, error) {
	sm := make([]sqlitex.Migration, len(migs))
	for i, m := range migs {
		sm[i] = sqlitex.Migration{Version: m.version, MinReader: m.minReader, MinWriter: m.minWriter, Apply: m.apply}
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	x, err := sqlitex.Open(ctx, sqlitex.Config{
		Dir:         absDir,
		FileName:    DBName,
		Labels:      sqlitex.Labels{DB: "frankenmux database", Dir: "data directory", WAL: "frankenmux write-ahead log"},
		Synchronous: "FULL",
		Migrations:  sm,
		BackupDir:   filepath.Join(absDir, BackupDirName),
		Identify:    identify,
		Warn:        opts.Warn,
		BusyTimeout: opts.BusyTimeout,
	})
	if err != nil {
		var dm *sqlitex.DamagedError
		if errors.As(err, &dm) {
			return nil, refusal(absDir, dm)
		}
		return nil, err
	}
	return &Store{x: x, clock: opts.Now}, nil
}

// refusal explains why a file was left alone and how to get back to a good state.
func refusal(dir string, dm *sqlitex.DamagedError) error {
	msg := fmt.Sprintf("%v; the file was left exactly as it is", dm)
	if b, ok := sqlitex.LatestBackup(filepath.Join(dir, BackupDirName), DBName); ok {
		msg += fmt.Sprintf("\nThe newest backup is %s (schema %d, %s UTC).\n"+
			"To restore it: close frankenmux, move the damaged file and its -wal and -shm files somewhere safe, then copy the backup to %s",
			b.Path, b.Schema, b.Time.Format("2006-01-02 15:04:05"), dm.Path)
	} else {
		msg += "\nThere is no backup in " + filepath.Join(dir, BackupDirName) + ".\n" +
			"If this file is yours, do not delete it: keep a copy and ask for help. If it is not a frankenmux database, point --data-dir (or FRANKENMUX_DATA_DIR) at another directory."
	}
	return &refused{msg: msg}
}

// identify is the extra ownership test: cache.db also has a meta table and the
// FRMX application_id, so a cache.db renamed to frankenmux.db must be told apart
// by what it holds. Every schema version has sources and pairs.
func identify(ctx context.Context, q sqlitex.Querier) error {
	var n int
	if err := q.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name IN ('sources', 'pairs')`).Scan(&n); err != nil {
		return err
	}
	if n != 2 {
		return errors.New("it has no sources and pairs tables")
	}
	return nil
}

// migration is one step of the schema (see sqlitex.Migration).
type migration struct {
	version              int
	minReader, minWriter int
	apply                func(ctx context.Context, tx *sql.Tx) error
}

// migrations is the ordered list. A binary's own schema version is the last
// entry's version. Append only; never edit an entry that has shipped. To add a
// version, append an entry and a migrateVN function, update docs/schema.md, and
// extend Export (bumping ExportSchemaVersion if the document's shape changes).
var migrations = []migration{
	{version: 1, minReader: 1, minWriter: 1, apply: migrateV1},
	// Version 2 only adds tables. An older binary can still read everything it
	// knows (min_reader 1), but it must not write: it cannot see the decisions
	// that its own writes would sit beside (min_writer 2).
	{version: 2, minReader: 1, minWriter: 2, apply: migrateV2},
}

// migrateV1 creates the first schema. Timestamps are Unix seconds (UTC). A
// file's mtime is whole seconds plus nanoseconds so its full precision survives.
// Paths are stored exactly as keyed: no case folding (ADR 0003 decision 8).
func migrateV1(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key   TEXT PRIMARY KEY,
			value INTEGER NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE sources (
			id                    INTEGER PRIMARY KEY,
			path                  TEXT NOT NULL UNIQUE,
			size                  INTEGER NOT NULL,
			mtime_sec             INTEGER NOT NULL,
			mtime_nsec            INTEGER NOT NULL,
			fingerprint_algorithm TEXT,
			fingerprint           TEXT,
			first_seen            INTEGER NOT NULL,
			last_seen             INTEGER NOT NULL,
			CHECK ((fingerprint_algorithm IS NULL) = (fingerprint IS NULL))
		)`,
		`CREATE TABLE pairs (
			id          INTEGER PRIMARY KEY,
			source_a    INTEGER NOT NULL REFERENCES sources(id),
			source_b    INTEGER NOT NULL REFERENCES sources(id),
			title       TEXT NOT NULL DEFAULT '',
			created     INTEGER NOT NULL,
			last_opened INTEGER,
			archived    INTEGER NOT NULL DEFAULT 0 CHECK (archived IN (0, 1)),
			CHECK (source_a <> source_b)
		)`,
		`CREATE INDEX pairs_by_source_a ON pairs(source_a)`,
		`CREATE INDEX pairs_by_source_b ON pairs(source_b)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
