// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// TestMain points the data directory at a throwaway one, so no test can read or
// write the real per-user data directory even if it forgets to pass a dir.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "frankenmux-store-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Setenv(EnvDir, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

var ctx = context.Background()

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// testNext is a migration, one version past the newest real one, that exists
// only in tests: it adds a column and a table, and can fail after changing
// things.
func testNext(minReader, minWriter int, fail bool) []migration {
	return append(append([]migration{}, migrations...), migration{
		version: SchemaVersion() + 1, minReader: minReader, minWriter: minWriter,
		apply: func(ctx context.Context, tx *sql.Tx) error {
			for _, stmt := range []string{
				`ALTER TABLE pairs ADD COLUMN note TEXT NOT NULL DEFAULT 'migrated'`,
				`CREATE TABLE extra (id INTEGER PRIMARY KEY, pair INTEGER NOT NULL REFERENCES pairs(id))`,
			} {
				if _, err := tx.ExecContext(ctx, stmt); err != nil {
					return err
				}
			}
			if fail {
				return errors.New("injected failure")
			}
			return nil
		},
	})
}

func openMigrated(t *testing.T, dir string, migs []migration) (*Store, error) {
	t.Helper()
	s, err := openWith(ctx, dir, Options{}, migs)
	if err == nil {
		t.Cleanup(func() { s.Close() })
	}
	return s, err
}

// populate gives dir a v1 database with two sources and a pair, then closes it.
func populate(t *testing.T, dir string) {
	t.Helper()
	s, err := Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.UpsertSource(ctx, SourceInput{Path: "/m/a.mkv", Size: 10, MTimeSec: 100, MTimeNsec: 5})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.UpsertSource(ctx, SourceInput{Path: "/m/b.mkv", Size: 20, MTimeSec: 200})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreatePair(ctx, PairInput{SourceA: a, SourceB: b, Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func readAll(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// listing is every entry under dir (recursively), sorted, so a test can prove
// that a refused open created, moved and removed nothing.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			t.Fatal(err)
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel)
		return nil
	})
	sort.Strings(out)
	return out
}

func metaOf(t *testing.T, path string) map[string]int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT key, value FROM meta`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var k string
		var v int
		rows.Scan(&k, &v)
		m[k] = v
	}
	return m
}

func TestOpenCreatesV1(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	s := open(t, dir)
	if s.ReadOnly() {
		t.Fatal("a new database is writable")
	}
	var id int64
	var mode string
	var sync int
	db := s.x.SQL()
	if err := db.QueryRow(`PRAGMA application_id`).Scan(&id); err != nil || id != sqlitex.AppID {
		t.Fatalf("application_id %#x %v", id, err)
	}
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q %v", mode, err)
	}
	// Every pooled connection gets synchronous=FULL (2) from the DSN.
	for range 3 {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = conn.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&sync)
		conn.Close()
		if err != nil || sync != 2 {
			t.Fatalf("synchronous %d %v, want FULL (2)", sync, err)
		}
	}
	m := metaOf(t, s.Path())
	if m["schema_version"] != 2 || m["min_reader"] != 1 || m["min_writer"] != 2 || m["write_seq"] != 1 {
		t.Fatalf("meta: %v", m)
	}
	if SchemaVersion() != 2 {
		t.Fatalf("SchemaVersion %d", SchemaVersion())
	}
	if _, err := os.Stat(s.BackupDir()); !os.IsNotExist(err) {
		t.Fatalf("a new database must not create a backup (err %v)", err)
	}
	// Reopening an existing database changes nothing and needs no migration.
	s.Close()
	s2 := open(t, dir)
	if m2 := metaOf(t, s2.Path()); m2["write_seq"] != 1 {
		t.Fatalf("reopen changed the database: %v", m2)
	}
}

func TestWritesBumpWriteSeqAndEnforceConstraints(t *testing.T) {
	s := open(t, t.TempDir())
	a, _ := s.UpsertSource(ctx, SourceInput{Path: "/a", Size: 1})
	b, _ := s.UpsertSource(ctx, SourceInput{Path: "/b", Size: 1})
	if m := metaOf(t, s.Path()); m["write_seq"] != 3 {
		t.Fatalf("write_seq %d, want 3", m["write_seq"])
	}
	if _, err := s.CreatePair(ctx, PairInput{SourceA: a, SourceB: a}); err == nil {
		t.Fatal("a pair of one source")
	}
	if _, err := s.CreatePair(ctx, PairInput{SourceA: a, SourceB: 999}); err == nil {
		t.Fatal("foreign keys are on: a pair needs real sources")
	}
	p, err := s.CreatePair(ctx, PairInput{SourceA: a, SourceB: b})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPairOpened(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if err := s.SetPairArchived(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertSource(ctx, SourceInput{Path: "/c", Fingerprint: "x"}); err == nil {
		t.Fatal("a fingerprint without an algorithm")
	}
	if _, err := s.UpsertSource(ctx, SourceInput{}); err == nil {
		t.Fatal("an empty path")
	}
}

func TestUpsertSourceFingerprintLifetime(t *testing.T) {
	now := time.Unix(1000, 0)
	s, err := Open(ctx, t.TempDir(), Options{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	in := SourceInput{Path: "/a", Size: 5, MTimeSec: 7, MTimeNsec: 9, FingerprintAlgorithm: "partial-sha256-v1", Fingerprint: "abc"}
	id1, err := s.UpsertSource(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	now = time.Unix(2000, 0)
	// Same identity, no fingerprint given: the stored one stays.
	in2 := in
	in2.FingerprintAlgorithm, in2.Fingerprint = "", ""
	id2, err := s.UpsertSource(ctx, in2)
	if err != nil || id2 != id1 {
		t.Fatalf("id %d vs %d, %v", id2, id1, err)
	}
	ex, _ := s.Export(ctx)
	if got := ex.Sources[0]; got.Fingerprint != "abc" || got.FirstSeen != ts(1000) || got.LastSeen != ts(2000) {
		t.Fatalf("after same-identity upsert: %+v", got)
	}
	// The file changed and no new fingerprint is known: the old one is dropped.
	in3 := in2
	in3.Size = 6
	if _, err := s.UpsertSource(ctx, in3); err != nil {
		t.Fatal(err)
	}
	ex, _ = s.Export(ctx)
	if got := ex.Sources[0]; got.Fingerprint != "" || got.FingerprintAlgorithm != "" || got.Size != 6 {
		t.Fatalf("after changed upsert: %+v", got)
	}
}

// --- ownership: a file that is not ours is never changed ---------------------

func rawDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesFilesThatAreNotOurs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		build func(t *testing.T, path string)
	}{
		{"garbage", func(t *testing.T, p string) {
			os.WriteFile(p, []byte(strings.Repeat("this is not a database. ", 50)), 0o600)
		}},
		{"foreign sqlite file", func(t *testing.T, p string) {
			rawDB(t, p, `CREATE TABLE notes(id INTEGER PRIMARY KEY, body TEXT)`, `INSERT INTO notes(body) VALUES('mine')`)
		}},
		{"foreign application_id with a meta table", func(t *testing.T, p string) {
			rawDB(t, p, `CREATE TABLE meta(key TEXT PRIMARY KEY, value INTEGER NOT NULL)`,
				`INSERT INTO meta VALUES('schema_version', 1)`, `PRAGMA application_id = 1234`)
		}},
		{"cache.db renamed to frankenmux.db", func(t *testing.T, p string) {
			rawDB(t, p, `CREATE TABLE meta(key TEXT PRIMARY KEY, value INTEGER NOT NULL)`,
				`INSERT INTO meta VALUES('schema_version', 1)`, `INSERT INTO meta VALUES('min_reader', 1)`,
				`INSERT INTO meta VALUES('min_writer', 1)`, `INSERT INTO meta VALUES('write_seq', 3)`,
				`CREATE TABLE probe(path TEXT PRIMARY KEY, model TEXT)`, `PRAGMA application_id = 1179668824`)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, DBName)
			tc.build(t, path)
			before, list := readAll(t, path), listing(t, dir)
			s, err := Open(ctx, dir, Options{})
			if err == nil {
				s.Close()
				t.Fatal("opened a file that is not frankenmux.db")
			}
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("got %v, want ErrRefused", err)
			}
			if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "left exactly as it is") {
				t.Fatalf("the message must name the file and say it was left alone: %v", err)
			}
			if after := readAll(t, path); !bytes.Equal(before, after) {
				t.Fatal("the refused file was modified")
			}
			if got := listing(t, dir); fmt.Sprint(got) != fmt.Sprint(list) {
				t.Fatalf("a refused open changed the directory: %v -> %v", list, got)
			}
		})
	}
}

func TestRefusalNamesTheLatestBackup(t *testing.T) {
	dir := t.TempDir()
	populate(t, dir)
	// A migration leaves a backup; the refusal must name it.
	s, err := openMigrated(t, dir, testNext(1, 1, false))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	bks, _ := sqlitex.Backups(filepath.Join(dir, BackupDirName), DBName)
	if len(bks) != 1 {
		t.Fatalf("backups: %v", bks)
	}
	// Damage the database itself.
	path := filepath.Join(dir, DBName)
	os.Remove(path + "-wal")
	os.Remove(path + "-shm")
	os.WriteFile(path, []byte(strings.Repeat("damaged! ", 100)), 0o600)
	before := readAll(t, path)

	_, err = Open(ctx, dir, Options{})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), bks[0].Path) || !strings.Contains(err.Error(), "To restore it") {
		t.Fatalf("the message must name the newest backup and say how to restore it: %v", err)
	}
	if !bytes.Equal(before, readAll(t, path)) {
		t.Fatal("the damaged file was modified")
	}
	if all, _ := filepath.Glob(filepath.Join(dir, "*.broken-*")); len(all) != 0 {
		t.Fatalf("a damaged frankenmux.db must never be renamed aside: %v", all)
	}
}

func TestMinReaderAndMinWriterRules(t *testing.T) {
	t.Run("newer min_reader is refused and untouched", func(t *testing.T) {
		dir := t.TempDir()
		populate(t, dir)
		s, err := openMigrated(t, dir, testNext(SchemaVersion()+1, SchemaVersion()+1, false))
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		path := filepath.Join(dir, DBName)
		before, list := readAll(t, path), listing(t, dir)
		_, err = Open(ctx, dir, Options{}) // this binary knows schema 2 only
		if !errors.Is(err, ErrTooNew) {
			t.Fatalf("got %v, want ErrTooNew", err)
		}
		if !bytes.Equal(before, readAll(t, path)) || fmt.Sprint(listing(t, dir)) != fmt.Sprint(list) {
			t.Fatal("refusing a too-new database changed it")
		}
	})
	t.Run("newer min_writer opens read-only", func(t *testing.T) {
		dir := t.TempDir()
		populate(t, dir)
		s, err := openMigrated(t, dir, testNext(1, SchemaVersion()+1, false))
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		var warns []string
		old, err := Open(ctx, dir, Options{Warn: func(m string) { warns = append(warns, m) }})
		if err != nil {
			t.Fatal(err)
		}
		defer old.Close()
		if !old.ReadOnly() || len(warns) != 1 {
			t.Fatalf("read-only %v, warnings %v", old.ReadOnly(), warns)
		}
		if _, err := old.UpsertSource(ctx, SourceInput{Path: "/z"}); !errors.Is(err, ErrReadOnly) {
			t.Fatalf("write: %v", err)
		}
		ex, err := old.Export(ctx)
		if err != nil || len(ex.Sources) != 2 || len(ex.Pairs) != 1 {
			t.Fatalf("a read-only binary still exports: %+v %v", ex, err)
		}
		rep, err := old.Check(ctx)
		if err != nil || !rep.ReadOnly || !rep.OK() {
			t.Fatalf("check: %+v %v", rep, err)
		}
	})
	t.Run("a running instance is refused after another raised min_reader", func(t *testing.T) {
		dir := t.TempDir()
		populate(t, dir)
		old := open(t, dir)
		newer, err := openMigrated(t, dir, testNext(SchemaVersion()+1, SchemaVersion()+1, false))
		if err != nil {
			t.Fatal(err)
		}
		defer newer.Close()
		if _, err := old.UpsertSource(ctx, SourceInput{Path: "/late"}); !errors.Is(err, ErrTooNew) {
			t.Fatalf("write: %v", err)
		}
		if _, err := old.Export(ctx); !errors.Is(err, ErrTooNew) {
			t.Fatalf("export: %v", err)
		}
	})
}

// --- migration framework -----------------------------------------------------

func TestMigrationTakesVerifiedBackup(t *testing.T) {
	dir := t.TempDir()
	populate(t, dir)
	before := metaOf(t, filepath.Join(dir, DBName))

	s, err := openMigrated(t, dir, testNext(1, SchemaVersion()+1, false))
	if err != nil {
		t.Fatal(err)
	}
	m := metaOf(t, s.Path())
	if m["schema_version"] != 3 || m["min_reader"] != 1 || m["min_writer"] != 3 || m["write_seq"] != before["write_seq"]+1 {
		t.Fatalf("meta after migration: %v (before %v)", m, before)
	}
	var note string
	if err := s.x.SQL().QueryRow(`SELECT note FROM pairs`).Scan(&note); err != nil || note != "migrated" {
		t.Fatalf("migrated row: %q %v", note, err)
	}

	bks, err := sqlitex.Backups(s.BackupDir(), DBName)
	if err != nil || len(bks) != 1 {
		t.Fatalf("backups: %v %v", bks, err)
	}
	b := bks[0]
	if b.Schema != 2 || filepath.Dir(b.Path) != s.BackupDir() || !strings.HasPrefix(filepath.Base(b.Path), "frankenmux-v2-") ||
		time.Since(b.Time) > time.Minute || b.Time.After(time.Now().Add(time.Minute)) {
		t.Fatalf("backup name or time: %+v", b)
	}
	bm := metaOf(t, b.Path)
	if bm["schema_version"] != 2 || bm["write_seq"] != before["write_seq"] {
		t.Fatalf("the backup must hold the pre-migration state: %v", bm)
	}
	bdb, err := sql.Open("sqlite", "file:"+filepath.ToSlash(b.Path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer bdb.Close()
	var n int
	if err := bdb.QueryRow(`SELECT count(*) FROM sources`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("backup rows: %d %v", n, err)
	}
	if _, err := bdb.Exec(`SELECT note FROM pairs`); err == nil {
		t.Fatal("the backup must not have the migrated column")
	}

	// Opening again: already current, no second backup.
	s.Close()
	s2, err := openMigrated(t, dir, testNext(1, SchemaVersion()+1, false))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if bks, _ := sqlitex.Backups(s2.BackupDir(), DBName); len(bks) != 1 {
		t.Fatalf("a current database must not be backed up again: %v", bks)
	}
}

func TestMigrationFailureLeavesOriginalByteForByteAndKeepsBackup(t *testing.T) {
	dir := t.TempDir()
	populate(t, dir)
	path := filepath.Join(dir, DBName)
	before := readAll(t, path)
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Fatal("setup: a cleanly closed database has no WAL file")
	}

	_, err := openMigrated(t, dir, testNext(1, 1, true))
	if err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("got %v", err)
	}
	if !bytes.Equal(before, readAll(t, path)) {
		t.Fatal("a failed migration changed the database file")
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
		t.Fatalf("a failed migration left %d bytes in the WAL", fi.Size())
	}
	bks, _ := sqlitex.Backups(filepath.Join(dir, BackupDirName), DBName)
	if len(bks) != 1 {
		t.Fatalf("the backup must exist after a failed migration: %v", bks)
	}
	if !strings.Contains(err.Error(), bks[0].Path) {
		t.Fatalf("the error must name the backup: %v", err)
	}
	if m := metaOf(t, path); m["schema_version"] != 2 {
		t.Fatalf("meta: %v", m)
	}
	// The database still opens with the binary that knows v1, and nothing is lost.
	s := open(t, dir)
	ex, err := s.Export(ctx)
	if err != nil || len(ex.Sources) != 2 || len(ex.Pairs) != 1 {
		t.Fatalf("after the failure: %+v %v", ex, err)
	}
}

func TestOpenCreatesPrivateDirectories(t *testing.T) {
	if filepath.Separator == '\\' {
		t.Skip("no Unix permission bits on Windows")
	}
	dir := filepath.Join(t.TempDir(), "data")
	populate(t, dir)
	s, err := openMigrated(t, dir, testNext(1, 1, false))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, s.BackupDir()} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v %v", p, fi.Mode(), err)
		}
	}
	bks, _ := sqlitex.Backups(s.BackupDir(), DBName)
	if fi, err := os.Stat(bks[0].Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v %v", fi.Mode(), err)
	}
}

// --- export ------------------------------------------------------------------

func TestExportRoundTripOfFields(t *testing.T) {
	clock := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	s, err := Open(ctx, t.TempDir(), Options{Now: func() time.Time { return clock }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, _ := s.UpsertSource(ctx, SourceInput{Path: "/média/a — ü.mkv", Size: 1 << 40, MTimeSec: 1700000000, MTimeNsec: 123456789,
		FingerprintAlgorithm: "partial-sha256-v1", Fingerprint: "deadbeef"})
	clock = clock.Add(time.Hour)
	b, _ := s.UpsertSource(ctx, SourceInput{Path: `C:\b "quoted".mkv`, Size: 0, MTimeSec: -5})
	p, err := s.CreatePair(ctx, PairInput{SourceA: b, SourceB: a, Title: "Title <&> \"q\""})
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(time.Hour)
	if err := s.MarkPairOpened(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPairArchived(ctx, p, true); err != nil {
		t.Fatal(err)
	}
	p2, _ := s.CreatePair(ctx, PairInput{SourceA: a, SourceB: b})

	ex, err := s.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := ex.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var got Export
	dec := json.NewDecoder(&buf)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.ExportSchemaVersion != 1 || got.Database.SchemaVersion != 2 || got.Database.WriteSeq != 7 {
		t.Fatalf("header: %+v", got)
	}
	wantA := ExportSource{ID: a, Path: "/média/a — ü.mkv", Size: 1 << 40, MTimeSec: 1700000000, MTimeNsec: 123456789,
		FingerprintAlgorithm: "partial-sha256-v1", Fingerprint: "deadbeef",
		FirstSeen: "2026-11-19T12:00:00Z", LastSeen: "2026-11-19T12:00:00Z"}
	wantB := ExportSource{ID: b, Path: `C:\b "quoted".mkv`, MTimeSec: -5, FirstSeen: "2026-11-19T13:00:00Z", LastSeen: "2026-11-19T13:00:00Z"}
	if len(got.Sources) != 2 || got.Sources[0] != wantA || got.Sources[1] != wantB {
		t.Fatalf("sources:\n got %+v\nwant %+v / %+v", got.Sources, wantA, wantB)
	}
	wantP := ExportPair{ID: p, SourceA: b, SourceB: a, Title: "Title <&> \"q\"", Created: "2026-11-19T13:00:00Z",
		LastOpened: "2026-11-19T14:00:00Z", Archived: true}
	wantP2 := ExportPair{ID: p2, SourceA: a, SourceB: b, Created: "2026-11-19T14:00:00Z"}
	if len(got.Pairs) != 2 || got.Pairs[0] != wantP || got.Pairs[1] != wantP2 {
		t.Fatalf("pairs:\n got %+v\nwant %+v / %+v", got.Pairs, wantP, wantP2)
	}
}

func TestExportIsDeterministicAndEmptyListsAreArrays(t *testing.T) {
	s := open(t, t.TempDir())
	render := func() string {
		ex, err := s.Export(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := ex.WriteJSON(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	empty := render()
	if !strings.Contains(empty, `"sources": []`) || !strings.Contains(empty, `"pairs": []`) {
		t.Fatalf("empty export:\n%s", empty)
	}
	for i := range 5 {
		s.UpsertSource(ctx, SourceInput{Path: fmt.Sprintf("/f/%d", 5-i), Size: int64(i)})
	}
	first := render()
	if second := render(); first != second {
		t.Fatal("two exports of the same database differ")
	}
	var ex Export
	json.Unmarshal([]byte(first), &ex)
	for i := 1; i < len(ex.Sources); i++ {
		if ex.Sources[i-1].ID >= ex.Sources[i].ID {
			t.Fatalf("sources are not in id order: %+v", ex.Sources)
		}
	}
}

func TestCheckReport(t *testing.T) {
	dir := t.TempDir()
	populate(t, dir)
	s := open(t, dir)
	r, err := s.Check(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() || r.Schema != 2 || r.BinarySchema != 2 || r.Decisions != 0 || r.Sources != 2 || r.Pairs != 1 || r.JournalMode != "wal" ||
		r.ApplicationID != sqlitex.AppID || r.Synchronous != "FULL" || r.Backups != 0 {
		t.Fatalf("%+v", r)
	}
	for _, want := range []string{"path", "schema", "journal_mode", "integrity_check ok", "result"} {
		if !strings.Contains(r.String(), want) {
			t.Fatalf("report text lacks %q:\n%s", want, r)
		}
	}
	// A foreign-key violation (written behind the store's back) is a problem, not a crash.
	conn, _ := s.x.SQL().Conn(ctx)
	conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`)
	conn.ExecContext(ctx, `INSERT INTO pairs(source_a, source_b, created) VALUES(1, 99, 0)`)
	conn.Close()
	r, err = s.Check(ctx)
	if err != nil || r.OK() || r.ForeignKeyProblems != 1 {
		t.Fatalf("%+v %v", r, err)
	}
}

// --- directories -------------------------------------------------------------

func TestDefaultDirPerOS(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		goos string
		env  map[string]string
		home string
		want string
	}{
		{"linux", nil, "/home/u", "/home/u/.local/share/frankenmux"},
		{"linux", map[string]string{"XDG_DATA_HOME": "/x/data"}, "/home/u", "/x/data/frankenmux"},
		{"linux", map[string]string{"XDG_DATA_HOME": "relative"}, "/home/u", "/home/u/.local/share/frankenmux"},
		{"darwin", nil, "/Users/u", "/Users/u/Library/Application Support/frankenmux"},
		{"windows", map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`}, "", filepath.Join(`C:\Users\u\AppData\Local`, "frankenmux", "data")},
	} {
		if runtime.GOOS == "windows" && c.goos != "windows" {
			continue // Unix paths are not absolute under Windows filepath rules
		}
		got, err := defaultDir(c.goos, env(c.env), c.home)
		if err != nil || got != filepath.FromSlash(c.want) && got != c.want {
			t.Errorf("%s %v: got %q %v, want %q", c.goos, c.env, got, err, c.want)
		}
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		if _, err := defaultDir(goos, env(nil), ""); err == nil {
			t.Errorf("%s with no home and no env must fail", goos)
		}
	}
}

func TestResolveDirPrecedence(t *testing.T) {
	flagDir, envDir := t.TempDir(), t.TempDir()
	t.Setenv(EnvDir, envDir)
	if got, err := ResolveDir(flagDir); err != nil || got != flagDir {
		t.Fatalf("flag: %q %v", got, err)
	}
	if got, err := ResolveDir(""); err != nil || got != envDir {
		t.Fatalf("env: %q %v", got, err)
	}
	t.Setenv(EnvDir, "")
	rel, err := ResolveDir("some/relative")
	if err != nil || !filepath.IsAbs(rel) {
		t.Fatalf("relative flag must resolve to an absolute path: %q %v", rel, err)
	}
}

// A store in the DELETE journal (an older copy, or one written by other tooling)
// that this binary may not read or write must come back from Open byte for byte,
// and still in the DELETE journal: compatibility is decided before WAL is set.
func TestIncompatibleStoreInDeleteJournalIsNotChanged(t *testing.T) {
	for _, c := range []struct {
		name    string
		set     string
		wantErr error
		wantRO  bool
	}{
		{"newer min_reader", `UPDATE meta SET value = 7 WHERE key = 'min_reader'`, ErrTooNew, false},
		{"newer min_writer", `UPDATE meta SET value = 7 WHERE key = 'min_writer'`, nil, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			populate(t, dir)
			path := filepath.Join(dir, DBName)
			rawDB(t, path, `PRAGMA journal_mode = DELETE`, c.set)
			before, list := readAll(t, path), listing(t, dir)

			s, err := Open(ctx, dir, Options{})
			if c.wantErr != nil {
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("got %v, want %v", err, c.wantErr)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if s.ReadOnly() != c.wantRO {
					t.Fatalf("read-only %v", s.ReadOnly())
				}
				if rep, err := s.Check(ctx); err != nil || rep.JournalMode != "delete" || !rep.ReadOnly {
					t.Fatalf("check %+v %v", rep, err)
				}
				s.Close()
			}
			if !bytes.Equal(before, readAll(t, path)) {
				t.Fatal("the database file changed (its journal mode is in the header)")
			}
			if fmt.Sprint(listing(t, dir)) != fmt.Sprint(list) {
				t.Fatalf("directory changed: %v, was %v", listing(t, dir), list)
			}
		})
	}
}

// Check reads through the checked read path: a running store whose database
// another instance made unreadable is refused, and one made read-only reports it.
func TestCheckFollowsCompatibilityChangesByOtherInstances(t *testing.T) {
	t.Run("min_reader raised", func(t *testing.T) {
		dir := t.TempDir()
		populate(t, dir)
		s := open(t, dir)
		if r, err := s.Check(ctx); err != nil || !r.OK() {
			t.Fatalf("%+v %v", r, err)
		}
		rawDB(t, filepath.Join(dir, DBName), `UPDATE meta SET value = 9 WHERE key = 'min_reader'`)
		if _, err := s.Check(ctx); !errors.Is(err, ErrTooNew) {
			t.Fatalf("got %v, want ErrTooNew", err)
		}
	})
	t.Run("min_writer raised", func(t *testing.T) {
		dir := t.TempDir()
		populate(t, dir)
		s := open(t, dir)
		if r, err := s.Check(ctx); err != nil || r.ReadOnly {
			t.Fatalf("%+v %v", r, err)
		}
		rawDB(t, filepath.Join(dir, DBName), `UPDATE meta SET value = 9 WHERE key = 'min_writer'`)
		r, err := s.Check(ctx)
		if err != nil || !r.ReadOnly || r.MinWriter != 9 || !s.ReadOnly() {
			t.Fatalf("%+v %v: the report must show the access mode after the read", r, err)
		}
	})
}
