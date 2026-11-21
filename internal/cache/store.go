// SPDX-License-Identifier: GPL-3.0-or-later

// Package cache is the persistent probe cache (ADR 0003): a SQLite file in the
// per-user cache directory that remembers what ffprobe said about each media
// file, together with the file identity needed to tell when that is stale, and
// optional content fingerprints that can propose "this file moved".
//
// The cache is disposable. Nothing here is written next to media, and a
// damaged cache.db is renamed aside and rebuilt. The package has no UI imports;
// it reads the media model from internal/media and never the other way round.
//
// The SQLite open, validate, WAL, version and retry logic is shared with
// frankenmux.db and lives in internal/sqlitex; this package keeps the cache's
// schema, its policy (rename a damaged file aside) and the probe/fingerprint
// operations.
package cache

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// DBName is the cache database's file name inside the cache directory.
const DBName = "cache.db"

// LockName is the file, next to the database, that serializes recovery of a
// damaged database between instances.
const LockName = DBName + ".lock"

// appID is stored in the database header's application_id of every cache.db
// this program creates ("FRMX"). A database with a different non-zero id is
// somebody else's file.
const appID = sqlitex.AppID

// walLimitBytes is the WAL bound from ADR 0003 decision 3.
const walLimitBytes = sqlitex.WALLimitBytes

var (
	// ErrBusy is returned when a write could not get the database lock within
	// the bounded number of attempts. The write did not happen.
	ErrBusy = sqlitex.ErrBusy
	// ErrReadOnly is returned by a write on a cache opened read-only because a
	// newer frankenmux requires a newer writer.
	ErrReadOnly = sqlitex.ErrReadOnly
	// ErrTooNew is returned by Open when the database needs a newer frankenmux
	// even to read.
	ErrTooNew = sqlitex.ErrTooNew
)

// migration brings the database from version-1 to version. minReader and
// minWriter are the oldest binary schema versions that may read or write the
// result (ADR 0003 decision 4).
type migration struct {
	version              int
	minReader, minWriter int
	apply                func(ctx context.Context, tx *sql.Tx) error
}

// migrations is the ordered list. A binary's own schema version is the last
// entry's version. Append only; never edit an entry that has shipped.
var migrations = []migration{
	{version: 1, minReader: 1, minWriter: 1, apply: migrateV1},
	// 2 adds the timing table. A version-1 binary never touches it, so it may
	// still read and write everything else.
	{version: 2, minReader: 1, minWriter: 1, apply: migrateV2},
}

// remoteCheck is the network-location test; tests replace it.
var remoteCheck = sqlitex.RemoteReason

// recoverHook, when set by a test, runs after Open found the database damaged
// and before it takes the recovery lock.
var recoverHook func()

// querier is the read side of a transaction.
type querier = sqlitex.Querier

// Options configure Open. The zero value is fine.
type Options struct {
	// Warn receives one-line warnings: a network location, a rebuilt cache, a
	// WAL that stays above its limit. Nil discards them.
	Warn func(string)
	// BusyTimeout is how long one attempt waits for a lock. Default 5 s.
	BusyTimeout time.Duration
}

// Cache is an open cache.db. It is safe for concurrent use by many goroutines
// and by many processes.
type Cache struct {
	x  *sqlitex.DB
	db *sql.DB

	// Test hooks; nil in production.
	afterWriteCheck func() // in write, after the up-front permission check

	// Probe and Version are the ffprobe-facing operations. They default to the
	// media package's; tests replace them.
	Probe   ProbeFunc
	Version VersionFunc

	mu      sync.Mutex // guards the field below
	version string     // memoized tool version
}

// Path returns the database file path.
func (c *Cache) Path() string { return c.x.Path() }

// ReadOnly reports whether writes are refused (a newer frankenmux requires a
// newer writer).
func (c *Cache) ReadOnly() bool { return c.x.ReadOnly() }

// Open opens (creating and migrating if needed) cache.db in dir.
//
// A file that is not a usable database, or not a frankenmux cache at all, is
// renamed to cache.db.broken-<time> (with its -wal and -shm) and rebuilt; it is
// never deleted. A database that needs a newer frankenmux to read it is left
// alone and Open returns ErrTooNew.
func Open(ctx context.Context, dir string, opts Options) (*Cache, error) {
	return openWith(ctx, dir, opts, migrations)
}

func openWith(ctx context.Context, dir string, opts Options, migs []migration) (*Cache, error) {
	c := &Cache{Probe: defaultProbe, Version: defaultVersion}
	sm := make([]sqlitex.Migration, len(migs))
	for i, m := range migs {
		sm[i] = sqlitex.Migration{Version: m.version, MinReader: m.minReader, MinWriter: m.minWriter, Apply: m.apply}
	}
	x, err := sqlitex.Open(ctx, sqlitex.Config{
		Dir:           dir,
		FileName:      DBName,
		Labels:        sqlitex.Labels{DB: "cache database", Dir: "cache directory", WAL: "cache write-ahead log"},
		Synchronous:   "NORMAL",
		Migrations:    sm,
		RenameDamaged: true,
		Warn:          opts.Warn,
		BusyTimeout:   opts.BusyTimeout,
		RemoteCheck:   func(d string) string { return remoteCheck(d) },
		BeforeRecover: func() {
			if recoverHook != nil {
				recoverHook()
			}
		},
		AfterWriteCheck: func() {
			if c.afterWriteCheck != nil {
				c.afterWriteCheck()
			}
		},
	})
	if err != nil {
		return nil, err
	}
	c.x, c.db = x, x.SQL()
	return c, nil
}

// write runs fn inside one short write transaction (see sqlitex.DB.Write).
func (c *Cache) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return c.x.Write(ctx, fn)
}

// read runs fn in a short read transaction (see sqlitex.DB.Read).
func (c *Cache) read(ctx context.Context, fn func(q querier) error) error {
	return c.x.Read(ctx, fn)
}

// Close truncates the WAL and closes the database. It is safe to call twice.
func (c *Cache) Close() error { return c.x.Close() }

// migrateV1 creates the first schema. Paths are stored exactly as keyed (no
// case folding); mtime is kept as whole seconds plus nanoseconds so the full
// precision survives and no time range overflows.
func migrateV1(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key   TEXT PRIMARY KEY,
			value INTEGER NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE probe (
			path            TEXT PRIMARY KEY,
			size            INTEGER NOT NULL,
			mtime_sec       INTEGER NOT NULL,
			mtime_nsec      INTEGER NOT NULL,
			ffprobe_version TEXT NOT NULL,
			probe_schema    INTEGER NOT NULL,
			cache_schema    INTEGER NOT NULL,
			probed_at       INTEGER NOT NULL,
			model           TEXT NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE fingerprint (
			path        TEXT NOT NULL,
			algorithm   TEXT NOT NULL,
			value       TEXT NOT NULL,
			size        INTEGER NOT NULL,
			mtime_sec   INTEGER NOT NULL,
			mtime_nsec  INTEGER NOT NULL,
			computed_at INTEGER NOT NULL,
			PRIMARY KEY (path, algorithm)
		) WITHOUT ROWID`,
		`CREATE INDEX fingerprint_by_value ON fingerprint(algorithm, value)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// migrateV2 adds the compact picture-timing records (see timing.go).
func migrateV2(ctx context.Context, tx *sql.Tx) error {
	// A record is valid for one file identity: the same bytes at the same size
	// and modification time. The partial fingerprint alone is not enough, since an
	// in-place edit outside its three hashed regions leaves it unchanged.
	_, err := tx.ExecContext(ctx, `CREATE TABLE timing (
		algorithm   TEXT NOT NULL,
		fingerprint TEXT NOT NULL,
		size        INTEGER NOT NULL,
		mtime_sec   INTEGER NOT NULL,
		mtime_nsec  INTEGER NOT NULL,
		level       INTEGER NOT NULL,
		schema      INTEGER NOT NULL,
		computed_at INTEGER NOT NULL,
		payload     BLOB NOT NULL,
		PRIMARY KEY (algorithm, fingerprint, size, mtime_sec, mtime_nsec, level)
	) WITHOUT ROWID`)
	return err
}

// target is the schema version this binary writes.
func (c *Cache) target() int { return c.x.Target() }
