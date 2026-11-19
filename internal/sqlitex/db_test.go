// SPDX-License-Identifier: GPL-3.0-or-later

package sqlitex

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var ctx = context.Background()

func v1(ctx context.Context, tx *sql.Tx) error {
	for _, s := range []string{
		`CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL) WITHOUT ROWID`,
		`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`,
	} {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

func cfg(dir string, migs ...Migration) Config {
	return Config{
		Dir: dir, FileName: "x.db", Synchronous: "FULL",
		Labels:     Labels{DB: "test database", Dir: "test directory", WAL: "test log"},
		Migrations: migs, BackupDir: filepath.Join(dir, "backups"),
	}
}

var (
	m1 = Migration{Version: 1, MinReader: 1, MinWriter: 1, Apply: v1}
	m2 = Migration{Version: 2, MinReader: 1, MinWriter: 1, Apply: func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `ALTER TABLE t ADD COLUMN w TEXT DEFAULT 'm2'`)
		return err
	}}
)

func put(t *testing.T, d *DB, v string) {
	t.Helper()
	if err := d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO t(v) VALUES(?)`, v)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestErrorTextsAndSentinels(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{&Error{Label: "cache database", Err: ErrBusy, Detail: " after 5 attempts: x"}, "cache database is busy after 5 attempts: x"},
		{&Error{Label: "frankenmux database", Err: ErrReadOnly}, "frankenmux database is read-only for this frankenmux version"},
		{&Error{Label: "cache database", Err: ErrTooNew}, "cache database was written by a newer frankenmux"},
	} {
		if c.err.Error() != c.want || !errors.Is(c.err, errors.Unwrap(c.err)) {
			t.Errorf("%q, want %q", c.err.Error(), c.want)
		}
	}
}

func TestStaleBackupIsRedoneWhenWriteSeqMoves(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	d.Close()

	// Another instance writes after the backup was taken and before the
	// migration got its lock: the first backup is stale, so a second is taken.
	var once sync.Once
	var writer *DB
	afterBackupHook = func() {
		once.Do(func() {
			var err error
			if writer, err = Open(ctx, cfg(dir, m1)); err != nil {
				t.Error(err)
				return
			}
			put(t, writer, "two")
		})
	}
	defer func() { afterBackupHook = nil }()
	d2, err := Open(ctx, cfg(dir, m1, m2))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if writer != nil {
		defer writer.Close()
	}
	bks, _ := Backups(filepath.Join(dir, "backups"), "x.db")
	if len(bks) != 2 {
		t.Fatalf("want a stale and a fresh backup, got %v", bks)
	}
	var n int
	if err := d2.SQL().QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows %d %v: the write between backup and migration must survive", n, err)
	}
	// The fresh (newest) backup holds both rows; the stale one only the first.
	counts := []int{}
	for _, b := range bks {
		bdb, _ := sql.Open("sqlite", "file:"+fileURIPath(b.Path)+"?mode=ro")
		var c int
		bdb.QueryRow(`SELECT count(*) FROM t`).Scan(&c)
		bdb.Close()
		counts = append(counts, c)
	}
	if counts[0] != 1 || counts[1] != 2 {
		t.Fatalf("backup row counts %v, want [1 2]", counts)
	}
	m, _ := d2.ReadMeta(ctx)
	if m.Schema != 2 {
		t.Fatalf("schema %d", m.Schema)
	}
}

func TestConcurrentOpenersMigrateOnceWithOneBackup(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	d.Close()

	var applied atomic.Int64
	counted := m2
	counted.Apply = func(ctx context.Context, tx *sql.Tx) error {
		applied.Add(1)
		return m2.Apply(ctx, tx)
	}
	var wg sync.WaitGroup
	dbs := make([]*DB, 3)
	errs := make([]error, 3)
	start := make(chan struct{})
	for i := range dbs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			dbs[i], errs[i] = Open(ctx, cfg(dir, m1, counted))
		}()
	}
	close(start)
	wg.Wait()
	for i := range dbs {
		if errs[i] != nil {
			t.Fatalf("instance %d: %v", i, errs[i])
		}
		defer dbs[i].Close()
	}
	if applied.Load() != 1 {
		t.Fatalf("the migration ran %d times", applied.Load())
	}
	// Whoever lost the race found the database current: at most the winner's
	// backups exist, and every backup is a valid pre-migration copy.
	bks, _ := Backups(filepath.Join(dir, "backups"), "x.db")
	if len(bks) < 1 {
		t.Fatal("no backup")
	}
	for _, b := range bks {
		if b.Schema != 1 {
			t.Fatalf("backup %+v", b)
		}
	}
}

func TestNewDatabaseGetsNoBackupAndForeignFileIsNotTouched(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := os.Stat(filepath.Join(dir, "backups")); !os.IsNotExist(err) {
		t.Fatalf("a new database needs no backup (%v)", err)
	}

	foreign := filepath.Join(dir, "x.db")
	os.Remove(foreign)
	os.WriteFile(foreign, []byte("not sqlite, not at all "), 0o600)
	_, err = Open(ctx, cfg(dir, m1))
	var dm *DamagedError
	if !errors.As(err, &dm) || dm.Path != foreign {
		t.Fatalf("got %v, want a DamagedError for %s", err, foreign)
	}
	if b, _ := os.ReadFile(foreign); string(b) != "not sqlite, not at all " {
		t.Fatal("the file was modified")
	}
}

func TestBackupsListingAndLatest(t *testing.T) {
	dir := t.TempDir()
	if bs, err := Backups(filepath.Join(dir, "missing"), "x.db"); err != nil || bs != nil {
		t.Fatalf("a missing directory is an empty list: %v %v", bs, err)
	}
	for _, n := range []string{
		"x-v1-20261119T100000Z.db",
		"x-v1-20261119T100000Z-1.db",
		"x-v2-20261119T090000Z.db",
		"x-v1-20261120T000000Z.db",
		"other-v1-20270101T000000Z.db", // another database's backup
		"x-v1-notatime.db",
		"x-v1-20261119T100000Z.db.tmp",
	} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	bs, err := Backups(dir, "x.db")
	if err != nil || len(bs) != 4 {
		t.Fatalf("%v %v", bs, err)
	}
	wantOrder := []string{"x-v2-20261119T090000Z.db", "x-v1-20261119T100000Z.db", "x-v1-20261119T100000Z-1.db", "x-v1-20261120T000000Z.db"}
	for i, w := range wantOrder {
		if filepath.Base(bs[i].Path) != w {
			t.Fatalf("order %d: %s, want %s", i, filepath.Base(bs[i].Path), w)
		}
	}
	l, ok := LatestBackup(dir, "x.db")
	if !ok || filepath.Base(l.Path) != "x-v1-20261120T000000Z.db" || l.Schema != 1 || !l.Time.Equal(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", l, ok)
	}
	if _, ok := LatestBackup(dir, "nothing.db"); ok {
		t.Fatal("no backups of another name")
	}
}

func TestBackupToPathWithSpecialCharacters(t *testing.T) {
	name := "we ird ?#%' dir"
	if runtime.GOOS == "windows" {
		name = "we ird #%' dir" // ? is not allowed in Windows file names
	}
	dir := filepath.Join(t.TempDir(), name)
	d, err := Open(ctx, cfg(dir, m1))
	if err != nil {
		t.Fatal(err)
	}
	put(t, d, "one")
	d.Close()
	d2, err := Open(ctx, cfg(dir, m1, m2))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if bs, _ := Backups(filepath.Join(dir, "backups"), "x.db"); len(bs) != 1 || !strings.Contains(bs[0].Path, name) {
		t.Fatalf("%v", bs)
	}
}
