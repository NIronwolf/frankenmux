// SPDX-License-Identifier: GPL-3.0-or-later

// Package sqlitex is the shared SQLite open path of frankenmux's local stores
// (ADR 0003): cache.db and frankenmux.db both use it.
//
// It owns everything that must be identical for every store:
//
//   - the ownership check (a file is ours if it has no tables, or the expected
//     meta table and an application_id of 0 or "FRMX"; any other SQLite file is
//     never changed);
//   - WAL mode, set once and only after the file passed as ours, and the WAL
//     size bound (journal_size_limit, TRUNCATE checkpoint past the limit and on
//     close);
//   - busy retries, with a visible error when they run out;
//   - min_reader and min_writer, checked inside every transaction against the
//     schema versions compiled into the binary;
//   - the migration framework, including the VACUUM INTO backup protocol a
//     store asks for with Config.BackupDir.
//
// What differs between stores is policy, set in Config: whether a damaged file
// may be renamed aside and rebuilt (cache.db) or must be refused and left
// exactly as it is (frankenmux.db), and whether a migration takes a backup first.
package sqlitex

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

// AppID is stored in the application_id of every database frankenmux creates
// ("FRMX"). A database with a different non-zero id is somebody else's file.
const AppID = 0x46524D58

// Limits and defaults from ADR 0003 decision 3.
const (
	WALLimitBytes      = 64 << 20
	DefaultBusyTimeout = 5 * time.Second
	DefaultAttempts    = 5
	DefaultLockTimeout = 30 * time.Second
)

var (
	// ErrBusy is returned when a write could not get the database lock within
	// the bounded number of attempts. The write did not happen.
	ErrBusy = errors.New("database is busy")
	// ErrReadOnly is returned by a write on a database opened read-only because
	// a newer frankenmux requires a newer writer.
	ErrReadOnly = errors.New("database is read-only for this frankenmux version")
	// ErrTooNew is returned by Open when the database needs a newer frankenmux
	// even to read.
	ErrTooNew = errors.New("database was written by a newer frankenmux")

	errNotOurs       = errors.New("not a frankenmux database")
	errSchemaChanged = errors.New("schema is older than this instance")
	errSeqMoved      = errors.New("write_seq moved after the backup")
)

// compatError is returned by the migration when, inside its transaction, the
// database turned out to need a newer reader or writer than this binary. No
// migration function ran and nothing was written.
type compatError struct{ m Meta }

func (e *compatError) Error() string {
	return fmt.Sprintf("database needs schema %d to read and %d to write", e.m.MinReader, e.m.MinWriter)
}

// incompatible says whether this binary may not both read and write a database
// with meta m, i.e. may not migrate it.
func (d *DB) incompatible(m Meta) bool {
	return m.MinReader > d.Target() || m.MinWriter > d.Target()
}

// phrases is what follows the store's label in the text of a sentinel error.
var phrases = map[error]string{
	ErrBusy:     "is busy",
	ErrReadOnly: "is read-only for this frankenmux version",
	ErrTooNew:   "was written by a newer frankenmux",
}

// Error is a sentinel error phrased for one store ("cache database is busy").
// errors.Is(err, ErrBusy) and friends keep working through Unwrap.
type Error struct {
	Label  string // the store, e.g. "cache database"
	Err    error  // ErrBusy, ErrReadOnly or ErrTooNew
	Detail string // may be empty
}

func (e *Error) Error() string {
	s := e.Label + " " + phrases[e.Err]
	if e.Detail != "" {
		s += e.Detail
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// DamagedError is returned by Open for a file that is not a usable database of
// ours, by a store that does not rename damaged files aside. Open has not
// changed the file.
type DamagedError struct {
	Path    string
	NotOurs bool // a valid SQLite file that is not this store's; otherwise damaged
	Cause   error
}

func (e *DamagedError) Error() string {
	if !e.NotOurs {
		return fmt.Sprintf("%s is damaged or not a SQLite database (%v)", e.Path, e.Cause)
	}
	why := "it has tables but no frankenmux meta table"
	if e.Cause != errNotOurs {
		why = strings.TrimPrefix(e.Cause.Error(), errNotOurs.Error()+": ")
	}
	return fmt.Sprintf("%s is a SQLite file but not a frankenmux database (%s)", e.Path, why)
}

func (e *DamagedError) Unwrap() error { return e.Cause }

// Querier is the read side shared by *sql.DB and *sql.Tx.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Migration brings the database from Version-1 to Version. MinReader and
// MinWriter are the oldest binary schema versions that may read or write the
// result (ADR 0003 decision 4).
type Migration struct {
	Version              int
	MinReader, MinWriter int
	Apply                func(ctx context.Context, tx *sql.Tx) error
}

// Labels are the words used in messages about one store.
type Labels struct {
	DB  string // "cache database"
	Dir string // "cache directory"
	WAL string // "cache write-ahead log"
}

// Config describes one store.
type Config struct {
	Dir      string // created if missing
	FileName string // "cache.db"
	Labels   Labels

	// Synchronous is "NORMAL" or "FULL" (default NORMAL).
	Synchronous string
	// Migrations is the ordered list; the binary's own schema is the last
	// entry's Version. Append only; never edit an entry that has shipped.
	Migrations []Migration

	// RenameDamaged says what to do with a file that is damaged or not ours:
	// true renames it aside (under the sibling .lock) and rebuilds; false makes
	// Open return a *DamagedError and leave the file untouched.
	RenameDamaged bool
	// BackupDir, if set, makes a migration of an existing database follow the
	// five steps of ADR 0003 decision 4: VACUUM INTO a backup in this directory,
	// check the backup, take the exclusive lock, confirm write_seq, migrate.
	BackupDir string
	// Identify, if set, is an extra ownership test run on a database that has a
	// meta table, before WAL mode is set. Return an error to say it is not ours.
	Identify func(ctx context.Context, q Querier) error

	Warn        func(string) // one-line warnings; nil discards them
	BusyTimeout time.Duration
	// RemoteCheck says why dir looks remote ("" for local). Default RemoteReason.
	RemoteCheck func(dir string) string

	// Test hooks; nil in production.
	BeforeRecover   func() // after Open found the database damaged, before the recovery lock
	AfterWriteCheck func() // in Write, after the up-front permission check
}

// Meta is the content of the meta table.
type Meta struct {
	Schema, MinReader, MinWriter, WriteSeq int
}

// DB is an open store database. It is safe for concurrent use by many
// goroutines and by many processes.
type DB struct {
	cfg  Config
	db   *sql.DB
	dir  string
	path string

	migs        []Migration
	attempts    int
	walLimit    int64
	busyTimeout time.Duration
	lockTimeout time.Duration

	mu       sync.Mutex // guards the fields below
	readOnly bool
	refused  error // set when the database needs a newer reader: every operation fails with it
	walWarn  bool
	closed   bool
}

// afterBackupHook, when set by a test, runs after the backup was taken and
// checked, before the exclusive migration transaction.
var afterBackupHook func()

// Open opens (creating and migrating if needed) the database in cfg.Dir.
func Open(ctx context.Context, cfg Config) (*DB, error) {
	if len(cfg.Migrations) == 0 {
		return nil, errors.New("sqlitex: no migrations")
	}
	abs, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Labels.Dir, err)
	}
	cfg.Dir = abs
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.Labels.Dir, err)
	}
	d := &DB{
		cfg: cfg, dir: abs, path: filepath.Join(abs, cfg.FileName),
		migs: cfg.Migrations, attempts: DefaultAttempts, walLimit: WALLimitBytes,
		busyTimeout: cfg.BusyTimeout, lockTimeout: DefaultLockTimeout,
	}
	if d.busyTimeout <= 0 {
		d.busyTimeout = DefaultBusyTimeout
	}
	if cfg.Synchronous == "" {
		d.cfg.Synchronous = "NORMAL"
	}
	check := cfg.RemoteCheck
	if check == nil {
		check = RemoteReason
	}
	if why := check(abs); why != "" {
		d.warnf("%s \"%s\" is on %s; SQLite files are only supported on local disks, so it may be slow or unreliable", cfg.Labels.Dir, abs, why)
	}
	err = d.openAndInit(ctx)
	if err != nil && isCorrupt(err) {
		if !cfg.RenameDamaged {
			return nil, &DamagedError{Path: d.path, NotOurs: errors.Is(err, errNotOurs), Cause: err}
		}
		err = d.recover(ctx, err)
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}

// SQL returns the underlying pool. It is for reads that need SQL the store
// package owns (checks, tests); writes go through Write.
func (d *DB) SQL() *sql.DB { return d.db }

// Path returns the database file path.
func (d *DB) Path() string { return d.path }

// Dir returns the (absolute) directory holding the database.
func (d *DB) Dir() string { return d.dir }

// Target is the schema version this binary writes.
func (d *DB) Target() int { return d.migs[len(d.migs)-1].Version }

// SetWALLimit changes the WAL size bound. It exists for tests.
func (d *DB) SetWALLimit(n int64) { d.walLimit = n }

// ReadOnly reports whether writes are refused (a newer frankenmux requires a
// newer writer).
func (d *DB) ReadOnly() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.readOnly
}

func (d *DB) refusal() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.refused
}

func (d *DB) warnf(format string, args ...any) {
	if d.cfg.Warn != nil {
		d.cfg.Warn(fmt.Sprintf(format, args...))
	}
}

func (d *DB) lockName() string { return d.cfg.FileName + ".lock" }

// recover handles a database that looked damaged (RenameDamaged only). Several
// instances can see the same damage at once, so the whole of it runs under an
// exclusive lock on a sibling file: under the lock the database is inspected
// again, and it is moved aside only if it is still damaged. An instance that
// waited finds the healthy database the first one built and uses it; it never
// moves that one away.
func (d *DB) recover(ctx context.Context, damage error) error {
	if d.cfg.BeforeRecover != nil {
		d.cfg.BeforeRecover()
	}
	lctx, cancel := context.WithTimeout(ctx, d.lockTimeout)
	defer cancel()
	lock, err := filelock.Acquire(lctx, filepath.Join(d.dir, d.lockName()))
	if err != nil {
		return fmt.Errorf("%s is damaged (%v) and recovery could not start: %w", d.cfg.Labels.DB, damage, err)
	}
	defer lock.Release()
	err = d.openAndInit(ctx)
	if err == nil || !isCorrupt(err) {
		return err // another instance already repaired it, or it is a different problem
	}
	aside, rerr := d.renameAside()
	if rerr != nil {
		return fmt.Errorf("%s is damaged (%v) and could not be moved aside: %w", d.cfg.Labels.DB, err, rerr)
	}
	d.warnf("%s was damaged (%v); moved it to \"%s\" and started a new one", d.cfg.Labels.DB, err, aside)
	return d.openAndInit(ctx)
}

// dsn builds a file: URI, so a directory with "?", "#" or "%" in its name is
// not mistaken for DSN syntax. Every pragma here runs on each new connection.
// journal_mode(WAL) is not among them: it rewrites the file header, so it is set
// once, by ensureWAL, after the file is known to be ours.
func (d *DB) dsn() string { return fileDSN(d.path, d.cfg.Synchronous, d.busyTimeout, true) }

func fileDSN(path, synchronous string, busy time.Duration, immediate bool) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive path: file:///C:/...
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	if immediate {
		q.Add("_txlock", "immediate")
	}
	for _, pr := range []string{
		fmt.Sprintf("busy_timeout(%d)", busy.Milliseconds()),
		"synchronous(" + synchronous + ")",
		"foreign_keys(ON)",
		fmt.Sprintf("journal_size_limit(%d)", WALLimitBytes),
	} {
		q.Add("_pragma", pr)
	}
	return u.String() + "?" + q.Encode()
}

// openAndInit opens the pool and brings the schema up to date. Switching a new
// file to WAL mode can fail with SQLITE_BUSY even with a busy timeout when
// another process is doing the same, so the open is retried as a whole.
func (d *DB) openAndInit(ctx context.Context) error {
	err := d.retry(ctx, func() error {
		db, err := sql.Open("sqlite", d.dsn())
		if err != nil {
			return err
		}
		db.SetMaxOpenConns(max(4, runtime.NumCPU()))
		if err := db.PingContext(ctx); err != nil {
			db.Close()
			return fmt.Errorf("open %s: %w", d.cfg.Labels.DB, err)
		}
		d.db = db
		return nil
	})
	if err != nil {
		return err
	}
	if err := d.initSchema(ctx); err != nil {
		d.db.Close()
		return err
	}
	return nil
}

// readMeta reads the meta table. exists is false for an empty database. A
// database with tables but no meta is errNotOurs.
func readMeta(ctx context.Context, q Querier) (m Meta, exists bool, err error) {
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
		return m, false, errNotOurs
	}
	m, err = readMetaValues(ctx, q)
	if err != nil {
		return m, false, err
	}
	return m, true, nil
}

// readMetaValues reads the meta rows of a database known to have the table. A
// table without schema_version is errNotOurs.
func readMetaValues(ctx context.Context, q Querier) (Meta, error) {
	var m Meta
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
			m.Schema = v
		case "min_reader":
			m.MinReader = v
		case "min_writer":
			m.MinWriter = v
		case "write_seq":
			m.WriteSeq = v
		}
	}
	if err := rows.Err(); err != nil {
		return m, err
	}
	if !seen["schema_version"] {
		return m, errNotOurs
	}
	return m, nil
}

// MetaFrom reads the meta rows through q, for example inside a Read callback.
// It does not check compatibility.
func MetaFrom(ctx context.Context, q Querier) (Meta, error) { return readMetaValues(ctx, q) }

// ReadMeta reads the meta table of the open database. It does not check
// compatibility.
func (d *DB) ReadMeta(ctx context.Context) (Meta, error) {
	return readMetaValues(ctx, d.db)
}

// initSchema decides what this binary may do with the database and migrates it
// if it is older than the binary.
func (d *DB) initSchema(ctx context.Context) error {
	m, exists, err := readMeta(ctx, d.db)
	if err != nil {
		return err
	}
	if err := d.checkAppID(ctx); err != nil {
		return err
	}
	if exists && d.cfg.Identify != nil {
		if err := d.cfg.Identify(ctx, d.db); err != nil {
			return fmt.Errorf("%w: %v", errNotOurs, err)
		}
	}
	// Compatibility comes before anything that changes the file: a database
	// this binary may not read is refused, and one it may not write is only
	// read, with its bytes and its journal mode exactly as they were.
	if exists {
		if err := d.checkMeta(m, false); err != nil {
			return err
		}
		if m.MinWriter > d.Target() {
			return nil // read-only: no WAL switch, no migration
		}
	}
	if err := d.ensureWAL(ctx); err != nil {
		return err
	}
	if !exists || m.Schema < d.Target() {
		if err := d.migrate(ctx); err != nil {
			var ce *compatError
			if errors.As(err, &ce) {
				// Another instance changed the limits after the check above,
				// and the migration transaction caught it under the lock.
				return d.checkMeta(ce.m, false)
			}
			return err
		}
		if m, _, err = readMeta(ctx, d.db); err != nil {
			return err
		}
	}
	return d.adopt(m)
}

// checkAppID rejects a database tagged by another application. An untagged
// database is accepted when it has our meta table (readMeta already checked), or
// is empty.
func (d *DB) checkAppID(ctx context.Context) error {
	var id int64
	if err := d.db.QueryRowContext(ctx, `PRAGMA application_id`).Scan(&id); err != nil {
		return err
	}
	if id != 0 && id != AppID {
		return fmt.Errorf("%w: application_id %#x", errNotOurs, id)
	}
	return nil
}

// ensureWAL switches the database to WAL mode if it is not in it. It runs only
// after the file passed as ours, so a foreign SQLite file is never touched.
func (d *DB) ensureWAL(ctx context.Context) error {
	return d.retry(ctx, func() error {
		var mode string
		if err := d.db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
			return err
		}
		if strings.EqualFold(mode, "wal") {
			return nil
		}
		if err := d.db.QueryRowContext(ctx, `PRAGMA journal_mode = WAL`).Scan(&mode); err != nil {
			return err
		}
		if !strings.EqualFold(mode, "wal") {
			return fmt.Errorf("%s stayed in %q journal mode", d.cfg.Labels.DB, mode)
		}
		return nil
	})
}

func (d *DB) tooNew(m Meta) error {
	return &Error{Label: d.cfg.Labels.DB, Err: ErrTooNew,
		Detail: fmt.Sprintf(": it needs schema %d or newer to read, this frankenmux has schema %d", m.MinReader, d.Target())}
}

// adopt applies the compatibility rules to the meta row Open or a recheck read.
func (d *DB) adopt(m Meta) error { return d.checkMeta(m, false) }

// checkMeta decides, from the database's min_reader and min_writer and from the
// schema constants compiled into THIS binary (never from state another
// goroutine may have changed), whether this binary may read it and write it. It
// updates the instance's mode, so a database another instance migrated under a
// running one stops that one at its next operation. write says the caller is
// about to write: a read-only verdict is then returned as ErrReadOnly.
func (d *DB) checkMeta(m Meta, write bool) error {
	if m.MinReader > d.Target() {
		err := d.tooNew(m)
		d.mu.Lock()
		d.refused = err
		d.readOnly = true
		d.mu.Unlock()
		return err
	}
	if m.MinWriter > d.Target() {
		d.mu.Lock()
		first := !d.readOnly
		d.readOnly = true
		d.mu.Unlock()
		if first {
			d.warnf("%s needs schema %d or newer to write (this frankenmux has %d); using it read-only", d.cfg.Labels.DB, m.MinWriter, d.Target())
		}
		if write {
			return &Error{Label: d.cfg.Labels.DB, Err: ErrReadOnly}
		}
	}
	return nil
}

// migrate runs the pending migrations. Without a backup directory it is one
// exclusive transaction. With one, and an existing older database, it follows
// ADR 0003 decision 4: backup, check the backup, exclusive transaction,
// write_seq unchanged (or start over), migrate and set the versions together.
func (d *DB) migrate(ctx context.Context) error {
	if d.cfg.BackupDir == "" {
		return d.migrateTx(ctx, -1, "")
	}
	m, exists, err := readMeta(ctx, d.db)
	if err != nil {
		return err
	}
	if !exists || m.Schema >= d.Target() {
		// A new database has nothing to lose; one that is current was just
		// migrated by another instance. Either way the transaction decides.
		return d.migrateTx(ctx, -1, "")
	}
	const rounds = 5
	for range rounds {
		bk, err := d.backup(ctx, m)
		if err != nil {
			return fmt.Errorf("migrate %s to schema %d: backup first: %w", d.cfg.Labels.DB, d.Target(), err)
		}
		if afterBackupHook != nil {
			afterBackupHook()
		}
		err = d.migrateTx(ctx, bk.writeSeq, bk.path)
		if !errors.Is(err, errSeqMoved) {
			return err
		}
		// Someone wrote between the backup and the lock: the backup is stale.
		// Take a fresh one; the stale one stays (cheap, and it is a valid copy).
		if m, _, err = readMeta(ctx, d.db); err != nil {
			return err
		}
		if m.Schema >= d.Target() {
			return nil
		}
	}
	return fmt.Errorf("migrate %s to schema %d: the database kept changing under the backup (%d rounds); close other frankenmux instances and try again", d.cfg.Labels.DB, d.Target(), rounds)
}

// migrateTx is steps 3 to 5: the exclusive transaction. wantSeq < 0 means no
// backup is involved; otherwise the transaction aborts with errSeqMoved if
// write_seq is not what the backup captured. A database that is already current
// is left alone.
func (d *DB) migrateTx(ctx context.Context, wantSeq int, backupPath string) error {
	return d.retry(ctx, func() error {
		tx, err := d.db.BeginTx(ctx, nil) // _txlock=immediate: takes the write lock now
		if err != nil {
			return err
		}
		defer tx.Rollback()
		m, exists, err := readMeta(ctx, tx)
		if err != nil {
			return err
		}
		// Under the write lock, before any migration function or meta write:
		// another instance may have raised min_reader or min_writer since the
		// preflight. The caller turns this into the usual refusal or read-only.
		if exists && d.incompatible(m) {
			return &compatError{m}
		}
		if exists && m.Schema >= d.Target() {
			return tx.Commit()
		}
		if wantSeq >= 0 && exists && m.WriteSeq != wantSeq {
			return errSeqMoved
		}
		for _, mg := range d.migs {
			if mg.Version <= m.Schema {
				continue
			}
			if err := mg.Apply(ctx, tx); err != nil {
				err = fmt.Errorf("migrate %s to schema %d: %w", d.cfg.Labels.DB, mg.Version, err)
				if backupPath != "" {
					err = fmt.Errorf("%w (nothing was changed; the backup taken before is \"%s\")", err, backupPath)
				}
				return err
			}
		}
		if !exists {
			// PRAGMA does not take parameters; AppID is a constant.
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA application_id = %d`, AppID)); err != nil {
				return err
			}
		}
		last := d.migs[len(d.migs)-1]
		for k, v := range map[string]int{
			"schema_version": last.Version,
			"min_reader":     max(m.MinReader, last.MinReader),
			"min_writer":     max(m.MinWriter, last.MinWriter),
			"write_seq":      m.WriteSeq + 1,
		} {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, v); err != nil {
				return err
			}
		}
		return tx.Commit()
	})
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
	if errors.Is(err, errNotOurs) {
		return true
	}
	c := sqliteCode(err)
	return c == 11 || c == 26 // SQLITE_CORRUPT, SQLITE_NOTADB
}

// retry runs op, repeating it as a whole while it fails with SQLITE_BUSY, at
// most d.attempts times. When the attempts run out the error wraps ErrBusy.
func (d *DB) retry(ctx context.Context, op func() error) error {
	var err error
	for attempt := 0; attempt < d.attempts; attempt++ {
		if attempt > 0 {
			wait := time.Duration(attempt) * 25 * time.Millisecond
			wait += time.Duration(rand.Int64N(int64(wait)))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err = op(); err == nil || !isBusy(err) {
			return err
		}
	}
	return &Error{Label: d.cfg.Labels.DB, Err: ErrBusy, Detail: fmt.Sprintf(" after %d attempts: %v", d.attempts, err)}
}

// permitted says whether this instance may write right now, from its current
// mode. It is only a fast first check: the transaction decides.
func (d *DB) permitted() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refused != nil {
		return d.refused
	}
	if d.readOnly {
		return &Error{Label: d.cfg.Labels.DB, Err: ErrReadOnly}
	}
	return nil
}

// Write runs fn inside one short BEGIN IMMEDIATE transaction, bumps write_seq,
// and commits. A busy database is retried as a whole; running out of attempts
// returns an error wrapping ErrBusy. A write that fails is never dropped
// silently.
//
// Inside the transaction, before fn, the database's meta is read and checked
// against this binary's compiled-in schema (checkMeta), so an obsolete writer
// cannot slip in after another instance raised min_writer.
func (d *DB) Write(ctx context.Context, fn func(tx *sql.Tx) error) error {
	if err := d.permitted(); err != nil {
		return err
	}
	if d.cfg.AfterWriteCheck != nil {
		d.cfg.AfterWriteCheck()
	}
	for range 3 { // a database older than this binary is re-initialized, not retried forever
		err := d.retry(ctx, func() error { return d.writeOnce(ctx, fn) })
		if errors.Is(err, errSchemaChanged) {
			if rerr := d.recheck(ctx); rerr != nil {
				return rerr
			}
			if perr := d.permitted(); perr != nil {
				return perr
			}
			continue
		}
		if err == nil {
			d.maybeCheckpoint(ctx)
		}
		return err
	}
	return errSchemaChanged
}

func (d *DB) writeOnce(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m, err := readMetaValues(ctx, tx)
	if err != nil {
		return err
	}
	if err := d.checkMeta(m, true); err != nil {
		return err
	}
	if m.Schema < d.Target() {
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

// Read runs fn in a short read transaction that first reads the meta table and
// checks min_reader against this binary's compiled-in schema. A database another
// instance migrated to need a newer reader is refused here, on the next read,
// instead of being read with the wrong idea of its layout. The refusal sticks
// for the life of the instance.
func (d *DB) Read(ctx context.Context, fn func(q Querier) error) error {
	if err := d.refusal(); err != nil {
		return err
	}
	return d.retry(ctx, func() error {
		tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true}) // deferred BEGIN: takes no write lock
		if err != nil {
			return err
		}
		defer tx.Rollback()
		m, err := readMetaValues(ctx, tx)
		if err != nil {
			return err
		}
		if err := d.checkMeta(m, false); err != nil {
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
func (d *DB) recheck(ctx context.Context) error {
	m, exists, err := readMeta(ctx, d.db)
	if err != nil {
		return err
	}
	if !exists || m.Schema < d.Target() {
		return d.initSchema(ctx)
	}
	return d.adopt(m)
}

// maybeCheckpoint truncates the WAL when it has grown past the limit (a reader
// blocked SQLite's automatic checkpoints). No transaction of ours is open here.
func (d *DB) maybeCheckpoint(ctx context.Context) {
	fi, err := os.Stat(d.path + "-wal")
	if err != nil || fi.Size() <= d.walLimit {
		return
	}
	d.checkpointTruncate(ctx, true)
}

// checkpointTruncate runs a TRUNCATE checkpoint. A checkpoint that cannot
// finish because another instance holds a reader is logged once, not an error.
// warn is false on Close, where the WAL is usually small: a busy checkpoint there
// is normal while another instance reads, and only an oversized WAL is reported.
func (d *DB) checkpointTruncate(ctx context.Context, warn bool) {
	var busy, logFrames, checkpointed int
	err := d.db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed)
	if err != nil || busy != 0 {
		if !warn {
			fi, serr := os.Stat(d.path + "-wal")
			if serr != nil || fi.Size() <= d.walLimit {
				return
			}
		}
		d.mu.Lock()
		first := !d.walWarn
		d.walWarn = true
		d.mu.Unlock()
		if first {
			d.warnf("%s is above %d MiB and could not be truncated (another frankenmux instance is probably reading); it will be truncated later", d.cfg.Labels.WAL, d.walLimit>>20)
		}
	}
}

// Close truncates the WAL and closes the database. It is safe to call twice.
func (d *DB) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	readOnly := d.readOnly
	d.mu.Unlock()
	if !readOnly {
		d.checkpointTruncate(context.Background(), false)
	}
	return d.db.Close()
}

// renameAside moves the database and its -wal and -shm to <name>.broken-<time>.
// The files are kept, never deleted. Only the RenameDamaged policy calls it.
func (d *DB) renameAside() (string, error) {
	stamp := time.Now().UTC().Format("20060102T150405Z")
	base := d.path + ".broken-" + stamp
	for i := 1; ; i++ {
		if _, err := os.Lstat(base); os.IsNotExist(err) {
			break
		}
		base = fmt.Sprintf("%s.broken-%s-%d", d.path, stamp, i)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Rename(d.path+suffix, base+suffix); err != nil && !(suffix != "" && os.IsNotExist(err)) {
			return "", err
		}
	}
	return base, nil
}
