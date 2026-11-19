// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
)

// rawExec runs statements on a fresh plain connection to path, bypassing the
// store, and closes it.
func rawExec(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+fileURIPath(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// rawJournalMode asks SQLite which journal mode the file is in. Opening an
// existing DELETE or WAL file to ask does not change it.
func rawJournalMode(t *testing.T, path string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+fileURIPath(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return strings.ToLower(mode)
}

func dirListing(t *testing.T, dir string) string {
	t.Helper()
	var names []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && p != dir {
			rel, _ := filepath.Rel(dir, p)
			names = append(names, rel)
		}
		return nil
	})
	sort.Strings(names)
	return strings.Join(names, ",")
}

// deleteModeV1 creates a schema-1 database with one row, switches it to the
// DELETE journal, sets the meta limits, and returns its path.
func deleteModeV1(t *testing.T, dir string, minReader, minWriter int) string {
	t.Helper()
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "x.db")
	rawExec(t, path, `PRAGMA journal_mode = DELETE`,
		fmt.Sprintf(`UPDATE meta SET value = %d WHERE key = 'min_reader'`, minReader),
		fmt.Sprintf(`UPDATE meta SET value = %d WHERE key = 'min_writer'`, minWriter))
	if got := rawJournalMode(t, path); got != "delete" {
		t.Fatalf("setup: journal mode %q", got)
	}
	return path
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRefusedDatabaseIsLeftExactlyAsItWas(t *testing.T) {
	dir := t.TempDir()
	path := deleteModeV1(t, dir, 7, 7)
	before, list := mustRead(t, path), dirListing(t, dir)

	for _, migs := range [][]Migration{{m1}, {m1, m2}} { // current binary, and one that would migrate
		_, err := Open(ctx, cfg(dir, migs...))
		if !errors.Is(err, ErrTooNew) {
			t.Fatalf("%d migrations: got %v, want ErrTooNew", len(migs), err)
		}
		if !bytes.Equal(before, mustRead(t, path)) {
			t.Fatalf("%d migrations: refusing the database changed its bytes", len(migs))
		}
		if got := rawJournalMode(t, path); got != "delete" {
			t.Fatalf("%d migrations: journal mode became %q", len(migs), got)
		}
		if got := dirListing(t, dir); got != list {
			t.Fatalf("%d migrations: directory changed: %q, was %q", len(migs), got, list)
		}
	}
}

func TestReadOnlyDatabaseIsLeftExactlyAsItWas(t *testing.T) {
	dir := t.TempDir()
	path := deleteModeV1(t, dir, 1, 7)
	before, list := mustRead(t, path), dirListing(t, dir)

	for _, migs := range [][]Migration{{m1}, {m1, m2}} {
		d, err := Open(ctx, cfg(dir, migs...))
		if err != nil {
			t.Fatalf("%d migrations: %v", len(migs), err)
		}
		if !d.ReadOnly() {
			t.Fatalf("%d migrations: want read-only", len(migs))
		}
		if err := d.Write(ctx, func(tx *sql.Tx) error { return nil }); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("%d migrations: write: %v", len(migs), err)
		}
		var n int
		if err := d.Read(ctx, func(q Querier) error { return q.QueryRowContext(ctx, `SELECT count(*) FROM t`).Scan(&n) }); err != nil || n != 1 {
			t.Fatalf("%d migrations: read %d %v", len(migs), n, err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, mustRead(t, path)) {
			t.Fatalf("%d migrations: opening read-only changed the bytes", len(migs))
		}
		if got := rawJournalMode(t, path); got != "delete" {
			t.Fatalf("%d migrations: journal mode became %q", len(migs), got)
		}
		if got := dirListing(t, dir); got != list {
			t.Fatalf("%d migrations: directory changed: %q, was %q", len(migs), got, list)
		}
	}
}

func TestOlderSchemaWithNewerMinWriterIsNotMigrated(t *testing.T) {
	dir := t.TempDir()
	path := deleteModeV1(t, dir, 1, 3) // min_writer beyond the binary's schema 2
	before := mustRead(t, path)

	var applied atomic.Int64
	counted := m2
	counted.Apply = func(ctx context.Context, tx *sql.Tx) error {
		applied.Add(1)
		return m2.Apply(ctx, tx)
	}
	d, err := Open(ctx, cfg(dir, m1, counted))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !d.ReadOnly() {
		t.Fatal("a database that needs a newer writer must open read-only")
	}
	m, err := d.ReadMeta(ctx)
	if err != nil || m.Schema != 1 || m.WriteSeq != 2 { // creation and one put
		t.Fatalf("meta %+v %v: the database must stay at schema 1", m, err)
	}
	if applied.Load() != 0 {
		t.Fatal("a migration function ran against a database this binary may not write")
	}
	if _, err := os.Stat(filepath.Join(dir, "backups")); !os.IsNotExist(err) {
		t.Fatalf("no backup is taken of a database that is not migrated (%v)", err)
	}
	if !bytes.Equal(before, mustRead(t, path)) {
		t.Fatal("the database changed")
	}
}

// migrateTx is the last line of defence: called directly, with no preflight in
// front of it, it must refuse before running a migration or writing meta.
func TestMigrateTxChecksLimitsBeforeAnyMigrationOrMetaWrite(t *testing.T) {
	for _, c := range []struct {
		name             string
		minReader, minWr int
	}{{"newer min_reader", 9, 1}, {"newer min_writer", 1, 9}} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := deleteModeV1(t, dir, 1, 1)
			var applied atomic.Int64
			counted := m2
			counted.Apply = func(ctx context.Context, tx *sql.Tx) error {
				applied.Add(1)
				return m2.Apply(ctx, tx)
			}
			d, err := Open(ctx, cfg(dir, m1)) // current binary: schema 1
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			d.migs = []Migration{m1, counted}
			rawExec(t, path,
				fmt.Sprintf(`UPDATE meta SET value = %d WHERE key = 'min_reader'`, c.minReader),
				fmt.Sprintf(`UPDATE meta SET value = %d WHERE key = 'min_writer'`, c.minWr))
			metaBefore, _ := d.ReadMeta(ctx)

			for _, wantSeq := range []int{-1, metaBefore.WriteSeq} {
				err = d.migrateTx(ctx, wantSeq, "")
				var ce *compatError
				if !errors.As(err, &ce) {
					t.Fatalf("wantSeq %d: got %v, want a compatibility refusal", wantSeq, err)
				}
			}
			if applied.Load() != 0 {
				t.Fatal("a migration function ran")
			}
			if m, _ := d.ReadMeta(ctx); m != (Meta{Schema: 1, MinReader: c.minReader, MinWriter: c.minWr, WriteSeq: metaBefore.WriteSeq}) {
				t.Fatalf("meta changed: %+v", m)
			}
		})
	}
}

func TestLimitsRaisedDuringBackupWindowAreCaughtUnderTheLock(t *testing.T) {
	for _, c := range []struct {
		name         string
		set          string
		wantTooNew   bool
		wantReadOnly bool
	}{
		{"min_reader raised", `UPDATE meta SET value = 9 WHERE key = 'min_reader'`, true, false},
		{"min_writer raised", `UPDATE meta SET value = 9 WHERE key = 'min_writer'`, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			path := deleteModeV1(t, dir, 1, 1)
			var applied atomic.Int64
			counted := m2
			counted.Apply = func(ctx context.Context, tx *sql.Tx) error {
				applied.Add(1)
				return m2.Apply(ctx, tx)
			}
			// Another instance raises the limit after the backup was taken and
			// checked, before the migration took its lock. It leaves write_seq
			// alone, so only the limits check can stop the migration.
			afterBackupHook = func() { rawExec(t, path, c.set) }
			defer func() { afterBackupHook = nil }()

			d, err := Open(ctx, cfg(dir, m1, counted))
			if c.wantTooNew {
				if !errors.Is(err, ErrTooNew) {
					t.Fatalf("got %v, want ErrTooNew", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if d.ReadOnly() != c.wantReadOnly {
					t.Fatalf("read-only %v", d.ReadOnly())
				}
			}
			if applied.Load() != 0 {
				t.Fatal("the migration ran although the limits were raised before it got its lock")
			}
			var schema, seq int
			rawQuery(t, path, `SELECT value FROM meta WHERE key = 'schema_version'`, &schema)
			rawQuery(t, path, `SELECT value FROM meta WHERE key = 'write_seq'`, &seq)
			if schema != 1 || seq != 2 { // creation and one put
				t.Fatalf("schema %d, write_seq %d: the migration must not have committed", schema, seq)
			}
		})
	}
}

func rawQuery(t *testing.T, path, query string, into *int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+fileURIPath(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(query).Scan(into); err != nil {
		t.Fatal(err)
	}
}

// --- backup durability -------------------------------------------------------

func TestBackupDirectoryEntriesAreFlushedBeforeTheMigrationCommits(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.db")
	backups := filepath.Join(dir, "backups")
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	d.Close()

	type call struct {
		dir          string
		schemaThen   int
		backupsThere bool
	}
	var calls []call
	syncDirFn = func(p string) error {
		var schema int
		rawQuery(t, path, `SELECT value FROM meta WHERE key = 'schema_version'`, &schema)
		fi, err := os.Stat(backups)
		calls = append(calls, call{p, schema, err == nil && fi.IsDir()})
		return syncDir(p)
	}
	defer func() { syncDirFn = syncDir }()

	// The backups directory does not exist yet: its parent must be flushed (the
	// new entry), then the backups directory itself (the backup file's entry).
	d2, err := Open(ctx, cfg(dir, m1, m2))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := d2.ReadMeta(ctx)
	d2.Close()
	if m.Schema != 2 {
		t.Fatalf("schema %d", m.Schema)
	}
	want := []string{dir, backups}
	if len(calls) != len(want) {
		t.Fatalf("flushed %+v, want %v", calls, want)
	}
	for i, w := range want {
		if calls[i].dir != w {
			t.Fatalf("flush %d was %q, want %q", i, calls[i].dir, w)
		}
		if calls[i].schemaThen != 1 {
			t.Fatalf("flush %d happened after the migration committed (schema %d)", i, calls[i].schemaThen)
		}
	}

	// With the directory already there only the backups directory is flushed.
	// (Rewind to schema 1 by hand: the next migration is a second m2-shaped step.)
	calls = nil
	m3 := Migration{Version: 3, MinReader: 1, MinWriter: 1, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `ALTER TABLE t ADD COLUMN z TEXT`)
		return err
	}}
	d3, err := Open(ctx, cfg(dir, m1, m2, m3))
	if err != nil {
		t.Fatal(err)
	}
	d3.Close()
	if len(calls) != 1 || calls[0].dir != backups || calls[0].schemaThen != 2 {
		t.Fatalf("existing backups directory: flushed %+v, want only %q", calls, backups)
	}
}

func TestNestedBackupDirectoriesFlushEveryNewParent(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c")
	var got []string
	syncDirFn = func(p string) error { got = append(got, p); return nil }
	defer func() { syncDirFn = syncDir }()
	if err := mkdirAllDurable(deep); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(root, "a", "b"), filepath.Join(root, "a"), root}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("flushed %v, want %v", got, want)
	}
	got = nil
	if err := mkdirAllDurable(deep); err != nil || len(got) != 0 {
		t.Fatalf("existing directory: flushed %v, %v", got, err)
	}
}

func TestFailedDirectoryFlushStopsTheMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x.db")
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	d.Close()
	before := mustRead(t, path)

	syncDirFn = func(p string) error { return errors.New("injected flush failure") }
	defer func() { syncDirFn = syncDir }()
	_, err = Open(ctx, cfg(dir, m1, m2))
	if err == nil || !strings.Contains(err.Error(), "injected flush failure") {
		t.Fatalf("got %v, want the flush failure", err)
	}
	var schema int
	rawQuery(t, path, `SELECT value FROM meta WHERE key = 'schema_version'`, &schema)
	if schema != 1 {
		t.Fatalf("schema %d: the migration committed without a durable backup", schema)
	}
	if !bytes.Equal(before, mustRead(t, path)) {
		t.Fatal("the database file changed")
	}
}

func TestSyncDirOnARealDirectory(t *testing.T) {
	if err := syncDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
