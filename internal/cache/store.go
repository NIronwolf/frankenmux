// SPDX-License-Identifier: GPL-3.0-or-later

// Package cache is the persistent probe cache (ADR 0003): a SQLite file in the
// per-user cache directory that remembers what ffprobe said about each media
// file, together with the file identity needed to tell when that is stale, and
// optional content fingerprints that can propose "this file moved".
//
// The cache is disposable. Nothing here is written next to media, and a
// damaged cache.db is renamed aside and rebuilt. The package has no UI imports;
// it reads the media model from internal/media and never the other way round.
package cache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
)

// DBName is the cache database's file name inside the cache directory.
const DBName = "cache.db"

// LockName is the file, next to the database, that serializes recovery of a
// damaged database between instances.
const LockName = DBName + ".lock"

// appID is stored in the database header's application_id of every cache.db
// this program creates ("FRMX"). A database with a different non-zero id is
// somebody else's file.
const appID = 0x46524D58

// Limits and defaults from ADR 0003 decision 3.
const (
	walLimitBytes      = 64 << 20
	defaultBusyTimeout = 5 * time.Second
	defaultAttempts    = 5
	defaultLockTimeout = 30 * time.Second
)

var (
	// ErrBusy is returned when a write could not get the database lock within
	// the bounded number of attempts. The write did not happen.
	ErrBusy = errors.New("cache database is busy")
	// ErrReadOnly is returned by a write on a cache opened read-only because a
	// newer frankenmux requires a newer writer.
	ErrReadOnly = errors.New("cache database is read-only for this frankenmux version")
	// ErrTooNew is returned by Open when the database needs a newer frankenmux
	// even to read.
	ErrTooNew = errors.New("cache database was written by a newer frankenmux")
	// errNotCache marks a SQLite file that has tables but no frankenmux meta.
	errNotCache = errors.New("not a frankenmux cache database")
	// errSchemaChanged aborts a write transaction when the database is older
	// than this binary (another instance rebuilt it), so it is re-initialized.
	errSchemaChanged = errors.New("cache schema is older than this instance")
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
}

// remoteCheck is remoteReason; tests replace it.
var remoteCheck = remoteReason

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
	db   *sql.DB
	dir  string
	path string
	warn func(string)

	migs        []migration
	attempts    int
	walLimit    int64
	busyTimeout time.Duration
	lockTimeout time.Duration

	// Test hooks; nil in production.
	afterWriteCheck func() // in write, after the up-front permission check

	// Probe and Version are the ffprobe-facing operations. They default to the
	// media package's; tests replace them.
	Probe   ProbeFunc
	Version VersionFunc

	mu       sync.Mutex // guards the fields below
	readOnly bool
	refused  error // set when the database needs a newer reader: every operation fails with it
	walWarn  bool
	version  string // memoized tool version
	closed   bool
}

// Path returns the database file path.
func (c *Cache) Path() string { return c.path }

// ReadOnly reports whether writes are refused (a newer frankenmux requires a
// newer writer).
func (c *Cache) ReadOnly() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readOnly
}

// refusal reports why this instance may not use the database at all, or nil.
func (c *Cache) refusal() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.refused
}

func (c *Cache) warnf(format string, args ...any) {
	if c.warn != nil {
		c.warn(fmt.Sprintf(format, args...))
	}
}

// Open opens (creating and migrating if needed) cache.db in dir.
//
// A file that is not a usable database, or not a frankenmux cache at all, is
// renamed to cache.db.broken-<time> (with its -wal and -shm) and rebuilt; it is
// never deleted. A database that needs a newer frankenmux to read it is left
// alone and Open returns ErrTooNew.
func Open(ctx context.Context, dir string, opts Options) (*Cache, error) {
	return openWith(ctx, dir, opts, migrations)
}

// recoverHook, when set by a test, runs after Open found the database damaged
// and before it takes the recovery lock.
var recoverHook func()

func openWith(ctx context.Context, dir string, opts Options, migs []migration) (*Cache, error) {
	// One absolute path for everything: the DSN, the lock and the rename-aside
	// all name the same file, whatever the working directory.
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("cache directory: %w", err)
	}
	dir = abs
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("cache directory: %w", err)
	}
	c := &Cache{
		dir: dir, path: filepath.Join(dir, DBName), warn: opts.Warn,
		migs: migs, attempts: defaultAttempts, walLimit: walLimitBytes,
		busyTimeout: opts.BusyTimeout, lockTimeout: defaultLockTimeout,
		Probe: defaultProbe, Version: defaultVersion,
	}
	if c.busyTimeout <= 0 {
		c.busyTimeout = defaultBusyTimeout
	}
	if why := remoteCheck(dir); why != "" {
		c.warnf("cache directory %q is on %s; SQLite files are only supported on local disks, so the cache may be slow or unreliable", dir, why)
	}
	err = c.openAndInit(ctx)
	if err != nil && isCorrupt(err) {
		err = c.recover(ctx, err)
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// recover handles a database that looked damaged. Several instances can see the
// same damage at once, so the whole of it runs under an exclusive lock on a
// sibling file: under the lock the database is inspected again, and it is moved
// aside only if it is still damaged. An instance that waited finds the healthy
// database the first one built and uses it; it never moves that one away.
func (c *Cache) recover(ctx context.Context, damage error) error {
	if recoverHook != nil {
		recoverHook()
	}
	lctx, cancel := context.WithTimeout(ctx, c.lockTimeout)
	defer cancel()
	lock, err := filelock.Acquire(lctx, filepath.Join(c.dir, LockName))
	if err != nil {
		return fmt.Errorf("cache database is damaged (%v) and recovery could not start: %w", damage, err)
	}
	defer lock.Release()
	err = c.openAndInit(ctx)
	if err == nil || !isCorrupt(err) {
		return err // another instance already repaired it, or it is a different problem
	}
	aside, rerr := c.renameAside()
	if rerr != nil {
		return fmt.Errorf("cache database is damaged (%v) and could not be moved aside: %w", err, rerr)
	}
	c.warnf("cache database was damaged (%v); moved it to %q and started a new one", err, aside)
	return c.openAndInit(ctx)
}

// dsn builds a file: URI, so a directory with "?", "#" or "%" in its name is
// not mistaken for DSN syntax. Every pragma here runs on each new connection.
// journal_mode(WAL) is not among them: it rewrites the file header, so it is set
// once, by ensureWAL, after the file is known to be ours.
func (c *Cache) dsn() string {
	p := filepath.ToSlash(c.path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive path: file:///C:/...
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	q.Add("_txlock", "immediate")
	for _, pr := range []string{
		fmt.Sprintf("busy_timeout(%d)", c.busyTimeout.Milliseconds()),
		"synchronous(NORMAL)",
		"foreign_keys(ON)",
		fmt.Sprintf("journal_size_limit(%d)", walLimitBytes),
	} {
		q.Add("_pragma", pr)
	}
	return u.String() + "?" + q.Encode()
}

// openAndInit opens the pool and brings the schema up to date. Switching a new
// file to WAL mode can fail with SQLITE_BUSY even with a busy timeout when
// another process is doing the same, so the open is retried as a whole.
func (c *Cache) openAndInit(ctx context.Context) error {
	err := c.retry(ctx, func() error {
		db, err := sql.Open("sqlite", c.dsn())
		if err != nil {
			return err
		}
		db.SetMaxOpenConns(max(4, runtime.NumCPU()))
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return fmt.Errorf("open cache database: %w", err)
		}
		c.db = db
		return nil
	})
	if err != nil {
		return err
	}
	if err := c.initSchema(ctx); err != nil {
		c.db.Close()
		return err
	}
	return nil
}

// target is the schema version this binary writes.
func (c *Cache) target() int { return c.migs[len(c.migs)-1].version }

type metaRow struct {
	schema, minReader, minWriter, writeSeq int
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// readMeta reads the meta table. exists is false for an empty database. A
// database with tables but no meta is errNotCache.
func readMeta(ctx context.Context, q querier) (m metaRow, exists bool, err error) {
	var tables, hasMeta int
	if err = q.QueryRowContext(ctx,
		`SELECT count(*), coalesce(sum(name = 'meta'), 0) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).
		Scan(&tables, &hasMeta); err != nil {
		return m, false, err
	}
	if tables == 0 {
		return m, false, nil
	}
	if hasMeta == 0 {
		return m, false, errNotCache
	}
	m, err = readMetaValues(ctx, q)
	if err != nil {
		return m, false, err
	}
	return m, true, nil
}

// readMetaValues reads the meta rows of a database known to have the table. A
// table without schema_version is errNotCache.
func readMetaValues(ctx context.Context, q querier) (metaRow, error) {
	var m metaRow
	rows, err := q.QueryContext(ctx, `SELECT key, value FROM meta`)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var k string
		var v int
		if err := rows.Scan(&k, &v); err != nil {
			return m, err
		}
		seen[k] = true
		switch k {
		case "schema_version":
			m.schema = v
		case "min_reader":
			m.minReader = v
		case "min_writer":
			m.minWriter = v
		case "write_seq":
			m.writeSeq = v
		}
	}
	if err := rows.Err(); err != nil {
		return m, err
	}
	if !seen["schema_version"] {
		return m, errNotCache
	}
	return m, nil
}

// initSchema decides what this binary may do with the database and migrates it
// if it is older than the binary.
func (c *Cache) initSchema(ctx context.Context) error {
	m, exists, err := readMeta(ctx, c.db)
	if err != nil {
		return err
	}
	if err := c.checkAppID(ctx); err != nil {
		return err
	}
	if err := c.ensureWAL(ctx); err != nil {
		return err
	}
	if !exists || m.schema < c.target() {
		if exists && m.minReader > c.target() {
			return c.tooNew(m)
		}
		if err := c.migrate(ctx); err != nil {
			return err
		}
		if m, _, err = readMeta(ctx, c.db); err != nil {
			return err
		}
	}
	return c.adopt(m)
}

// checkAppID rejects a database tagged by another application. An untagged
// database is accepted when it has our meta table (readMeta already checked), or
// is empty.
func (c *Cache) checkAppID(ctx context.Context) error {
	var id int64
	if err := c.db.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&id); err != nil {
		return err
	}
	if id != 0 && id != appID {
		return fmt.Errorf("%w: application_id %#x", errNotCache, id)
	}
	return nil
}

// ensureWAL switches the database to WAL mode if it is not in it. It runs only
// after the file passed as ours, so a foreign SQLite file is never touched.
func (c *Cache) ensureWAL(ctx context.Context) error {
	return c.retry(ctx, func() error {
		var mode string
		if err := c.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			return err
		}
		if strings.EqualFold(mode, "wal") {
			return nil
		}
		if err := c.db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
			return err
		}
		if !strings.EqualFold(mode, "wal") {
			return fmt.Errorf("cache database stayed in %q journal mode", mode)
		}
		return nil
	})
}

func (c *Cache) tooNew(m metaRow) error {
	return fmt.Errorf("%w: it needs schema %d or newer to read, this frankenmux has schema %d",
		ErrTooNew, m.minReader, c.target())
}

// adopt applies the compatibility rules to the meta row Open or a recheck read.
func (c *Cache) adopt(m metaRow) error { return c.checkMeta(m, false) }

// checkMeta decides, from the database's min_reader and min_writer and from the
// schema constants compiled into THIS binary (never from state another
// goroutine may have changed), whether this binary may read it and write it. It
// updates the instance's mode, so a database another instance migrated under a
// running one stops that one at its next operation. write says the caller is
// about to write: a read-only verdict is then returned as ErrReadOnly.
func (c *Cache) checkMeta(m metaRow, write bool) error {
	if m.minReader > c.target() {
		err := c.tooNew(m)
		c.mu.Lock()
		c.refused = err
		c.readOnly = true
		c.mu.Unlock()
		return err
	}
	if m.minWriter > c.target() {
		c.mu.Lock()
		first := !c.readOnly
		c.readOnly = true
		c.mu.Unlock()
		if first {
			c.warnf("cache database needs schema %d or newer to write (this frankenmux has %d); using it read-only", m.minWriter, c.target())
		}
		if write {
			return ErrReadOnly
		}
	}
	return nil
}

// migrate runs the pending migrations in one exclusive transaction. An
// instance that waited for the lock re-reads the version first and skips the
// work if another instance already migrated.
func (c *Cache) migrate(ctx context.Context) error {
	return c.retry(ctx, func() error {
		tx, err := c.db.BeginTx(ctx, nil) // _txlock=immediate: takes the write lock now
		if err != nil {
			return err
		}
		defer tx.Rollback()
		m, exists, err := readMeta(ctx, tx)
		if err != nil {
			return err
		}
		if exists && m.schema >= c.target() {
			return tx.Commit()
		}
		for _, mg := range c.migs {
			if mg.version <= m.schema {
				continue
			}
			if err := mg.apply(ctx, tx); err != nil {
				return fmt.Errorf("migrate cache to schema %d: %w", mg.version, err)
			}
		}
		if !exists {
			// PRAGMA does not take parameters; appID is a constant.
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA application_id = %d`, appID)); err != nil {
				return err
			}
		}
		last := c.migs[len(c.migs)-1]
		for k, v := range map[string]int{
			"schema_version": last.version,
			"min_reader":     max(m.minReader, last.minReader),
			"min_writer":     max(m.minWriter, last.minWriter),
			"write_seq":      m.writeSeq + 1,
		} {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
}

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

// sqliteCode returns the primary SQLite result code of err, or 0.
func sqliteCode(err error) int {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code() & 0xff
	}
	return 0
}

func isBusy(err error) bool {
	c := sqliteCode(err)
	return c == 5 || c == 6 // SQLITE_BUSY, SQLITE_LOCKED
}

func isCorrupt(err error) bool {
	if errors.Is(err, errNotCache) {
		return true
	}
	c := sqliteCode(err)
	return c == 11 || c == 26 // SQLITE_CORRUPT, SQLITE_NOTADB
}

// retry runs op, repeating it as a whole while it fails with SQLITE_BUSY, at
// most c.attempts times. When the attempts run out the error wraps ErrBusy.
func (c *Cache) retry(ctx context.Context, op func() error) error {
	var err error
	for attempt := 0; attempt < c.attempts; attempt++ {
		if attempt > 0 {
			d := time.Duration(attempt) * 25 * time.Millisecond
			d += time.Duration(rand.Int64N(int64(d)))
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err = op(); err == nil || !isBusy(err) {
			return err
		}
	}
	return fmt.Errorf("%w after %d attempts: %v", ErrBusy, c.attempts, err)
}

// permitted says whether this instance may write right now, from its current
// mode. It is only a fast first check: the transaction decides.
func (c *Cache) permitted() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused != nil {
		return c.refused
	}
	if c.readOnly {
		return ErrReadOnly
	}
	return nil
}

// write runs fn inside one short BEGIN IMMEDIATE transaction, bumps write_seq,
// and commits. A busy database is retried as a whole; running out of attempts
// returns an error wrapping ErrBusy. A write that fails is never dropped
// silently.
//
// Inside the transaction, before fn, the database's meta is read and checked
// against this binary's compiled-in schema (checkMeta), so an obsolete writer
// cannot slip in after another instance raised min_writer.
func (c *Cache) write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if err := c.permitted(); err != nil {
		return err
	}
	if c.afterWriteCheck != nil {
		c.afterWriteCheck()
	}
	for range 3 { // a database older than this binary is re-initialized, not retried forever
		err := c.retry(ctx, func() error { return c.writeOnce(ctx, fn) })
		if errors.Is(err, errSchemaChanged) {
			if rerr := c.recheck(ctx); rerr != nil {
				return rerr
			}
			if perr := c.permitted(); perr != nil {
				return perr
			}
			continue
		}
		if err == nil {
			c.maybeCheckpoint(ctx)
		}
		return err
	}
	return errSchemaChanged
}

func (c *Cache) writeOnce(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := readMetaValues(ctx, tx)
	if err != nil {
		return err
	}
	if err := c.checkMeta(m, true); err != nil {
		return err
	}
	if m.schema < c.target() {
		return errSchemaChanged
	}
	if err := fn(tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE meta SET value = value + 1 WHERE key = 'write_seq'`); err != nil {
		return err
	}
	return tx.Commit()
}

// read runs fn in a short read transaction that first reads the meta table and
// checks min_reader against this binary's compiled-in schema. A database another
// instance migrated to need a newer reader is refused here, on the next read,
// instead of being read with the wrong idea of its layout. The refusal sticks
// for the life of the instance.
func (c *Cache) read(ctx context.Context, fn func(q querier) error) error {
	if err := c.refusal(); err != nil {
		return err
	}
	return c.retry(ctx, func() error {
		tx, err := c.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}) // deferred BEGIN: takes no write lock
		if err != nil {
			return err
		}
		defer tx.Rollback()
		m, err := readMetaValues(ctx, tx)
		if err != nil {
			return err
		}
		if err := c.checkMeta(m, false); err != nil {
			return err
		}
		if err := fn(tx); err != nil {
			return err
		}
		return tx.Commit()
	})
}

// recheck re-reads the meta table after another instance changed the schema
// and re-decides what this binary may do.
func (c *Cache) recheck(ctx context.Context) error {
	m, exists, err := readMeta(ctx, c.db)
	if err != nil {
		return err
	}
	if !exists || m.schema < c.target() {
		return c.initSchema(ctx)
	}
	return c.adopt(m)
}

// maybeCheckpoint truncates the WAL when it has grown past the limit (a reader
// blocked SQLite's automatic checkpoints). No transaction of ours is open here.
func (c *Cache) maybeCheckpoint(ctx context.Context) {
	fi, err := os.Stat(c.path + "-wal")
	if err != nil || fi.Size() <= c.walLimit {
		return
	}
	c.checkpointTruncate(ctx)
}

// checkpointTruncate runs a TRUNCATE checkpoint. A checkpoint that cannot
// finish because another instance holds a reader is logged once, not an error.
func (c *Cache) checkpointTruncate(ctx context.Context) {
	var busy, logFrames, checkpointed int
	err := c.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed)
	if err != nil || busy != 0 {
		c.mu.Lock()
		first := !c.walWarn
		c.walWarn = true
		c.mu.Unlock()
		if first {
			c.warnf("cache write-ahead log is above %d MiB and could not be truncated (another frankenmux instance is probably reading); it will be truncated later", c.walLimit>>20)
		}
	}
}

// Close truncates the WAL and closes the database. It is safe to call twice.
func (c *Cache) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	readOnly := c.readOnly
	c.mu.Unlock()
	if !readOnly {
		c.checkpointTruncate(context.Background())
	}
	return c.db.Close()
}

// renameAside moves cache.db and its -wal and -shm to cache.db.broken-<time>.
// The files are kept, never deleted.
func (c *Cache) renameAside() (string, error) {
	stamp := time.Now().UTC().Format("20060102T150405Z")
	base := c.path + ".broken-" + stamp
	for i := 1; ; i++ {
		if _, err := os.Lstat(base); os.IsNotExist(err) {
			break
		}
		base = fmt.Sprintf("%s.broken-%s-%d", c.path, stamp, i)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Rename(c.path+suffix, base+suffix); err != nil && !(suffix != "" && os.IsNotExist(err)) {
			return "", err
		}
	}
	return base, nil
}
