// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// pattern is the deterministic input of the fingerprint vectors: byte i is i mod 251.
func pattern(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// The expected digests were computed with an independent implementation of ADR
// 0003 decision 9 (Python hashlib), not with this package.
func TestPartialFingerprintVectors(t *testing.T) {
	const MiB = 1 << 20
	for _, v := range []struct {
		name string
		data []byte
		want string
	}{
		{"0 bytes", nil, "868613ddeaf8ae6e1bb8534b4877dea0412355df8ced735ab1dc7210b3411715"},
		{"1 byte", []byte{0x41}, "5f287bf1d5312764f766d25d6b845cad30055ae813feaac2a94a76b1c5f639d5"},
		{"1 MiB", pattern(MiB), "d24cea20d3943d3d2c2ddf0016f291b83bf3971cd3d4fe2089e8395d3c817024"},
		{"exactly 3 MiB (hashed whole)", pattern(3 * MiB), "e3cca80071acb53c795bb6b5204fc05fbf2c19fb7a33a420ce1d9a044db583be"},
		{"3 MiB + 1 (sampled)", pattern(3*MiB + 1), "70f467cb8b07ef89ebacf279a23001bc19f76639ad9ce4e972aa46d0115f43d9"},
		{"10 MiB + 12345 (sampled)", pattern(10*MiB + 12345), "ea72c16c193aa04a6768910c269351c01700f2a2d3a7afb3309e0850f02ba487"},
	} {
		got, err := PartialSum(context.Background(), bytes.NewReader(v.data), int64(len(v.data)))
		if err != nil || got != v.want {
			t.Errorf("%s: got %s (%v), want %s", v.name, got, err, v.want)
		}
	}
}

func TestPartialFingerprintSamplesExactlyThreeChunks(t *testing.T) {
	const MiB = 1 << 20
	size := 10*MiB + 12345
	base := pattern(size)
	sum := func(b []byte) string {
		s, err := PartialSum(context.Background(), bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	want := sum(base)
	mid := (size - MiB) / 2
	flip := func(i int) string {
		b := bytes.Clone(base)
		b[i] ^= 0xff
		return sum(b)
	}
	for name, i := range map[string]int{
		"first byte": 0, "last byte of the start chunk": MiB - 1,
		"first byte of the middle chunk": mid, "last byte of the middle chunk": mid + MiB - 1,
		"first byte of the end chunk": size - MiB, "last byte": size - 1,
	} {
		if flip(i) == want {
			t.Errorf("a change in the %s must change the fingerprint", name)
		}
	}
	for name, i := range map[string]int{"just after the start chunk": MiB, "just before the middle chunk": mid - 1, "just after the middle chunk": mid + MiB, "just before the end chunk": size - MiB - 1} {
		if flip(i) != want {
			t.Errorf("a change %s is outside every sample and is not seen (sampling, by design)", name)
		}
	}
	if sum(base[:size-1]) == want {
		t.Error("the size is part of the digest")
	}
}

func TestPartialFingerprintRejectsShrunkFile(t *testing.T) {
	_, err := PartialSum(context.Background(), bytes.NewReader(make([]byte, 100)), 200)
	if !errors.Is(err, ErrChangedDuringRead) {
		t.Fatalf("got %v", err)
	}
}

func TestFullFingerprintIsPlainSHA256(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	data := pattern(5<<20 + 3)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256(data)
	got, _, err := ComputeFingerprint(context.Background(), p, AlgoFull)
	if err != nil || got != hex.EncodeToString(want[:]) {
		t.Fatalf("%s %v", got, err)
	}
	if _, _, err := ComputeFingerprint(context.Background(), p, "md5"); err == nil {
		t.Fatal("unknown algorithm")
	}
}

func TestDefaultDirPerOS(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		goos string
		env  map[string]string
		home string
		want string
	}{
		{"linux", map[string]string{"XDG_CACHE_HOME": "/x/cache"}, "/h", "/x/cache/frankenmux"},
		{"linux", nil, "/h", "/h/.cache/frankenmux"},
		{"linux", map[string]string{"XDG_CACHE_HOME": "relative"}, "/h", "/h/.cache/frankenmux"},
		{"darwin", nil, "/Users/u", "/Users/u/Library/Caches/frankenmux"},
		{"windows", map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`}, "", filepath.Join(`C:\Users\u\AppData\Local`, "frankenmux", "cache")},
	} {
		if runtime.GOOS == "windows" && c.goos != "windows" {
			// filepath.IsAbs follows the host, so POSIX paths are not absolute here.
			continue
		}
		got, err := defaultDir(c.goos, env(c.env), c.home)
		if err != nil || got != filepath.FromSlash(c.want) {
			t.Errorf("%s: got %q (%v), want %q", c.goos, got, err, c.want)
		}
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		if _, err := defaultDir(goos, env(nil), ""); err == nil {
			t.Errorf("%s with no home must be an error", goos)
		}
	}
}

func TestResolveDirPrecedence(t *testing.T) {
	flagDir, envDir := t.TempDir(), t.TempDir()
	t.Setenv(EnvDir, envDir)
	if got, _ := ResolveDir(flagDir); got != flagDir {
		t.Errorf("flag must win: %q", got)
	}
	if got, _ := ResolveDir(""); got != envDir {
		t.Errorf("env next: %q", got)
	}
	t.Setenv(EnvDir, "")
	t.Setenv("XDG_CACHE_HOME", envDir)
	t.Setenv("HOME", envDir)
	t.Setenv("LOCALAPPDATA", envDir)
	got, err := ResolveDir("")
	if err != nil || !strings.HasPrefix(got, envDir) || !strings.Contains(got, "frankenmux") {
		t.Errorf("default: %q %v", got, err)
	}
	t.Chdir(envDir)
	if got, _ := ResolveDir("rel"); got != filepath.Join(envDir, "rel") {
		t.Errorf("relative flag must be made absolute: %q", got)
	}
}

// v1SQL is the schema of cache version 1 as it shipped, written out here so the
// migration test does not depend on the current code to build its old database.
const v1SQL = `
CREATE TABLE meta (key TEXT PRIMARY KEY, value INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE probe (
	path TEXT PRIMARY KEY, size INTEGER NOT NULL, mtime_sec INTEGER NOT NULL, mtime_nsec INTEGER NOT NULL,
	ffprobe_version TEXT NOT NULL, probe_schema INTEGER NOT NULL, cache_schema INTEGER NOT NULL,
	probed_at INTEGER NOT NULL, model TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE fingerprint (
	path TEXT NOT NULL, algorithm TEXT NOT NULL, value TEXT NOT NULL, size INTEGER NOT NULL,
	mtime_sec INTEGER NOT NULL, mtime_nsec INTEGER NOT NULL, computed_at INTEGER NOT NULL,
	PRIMARY KEY (path, algorithm)) WITHOUT ROWID;
CREATE INDEX fingerprint_by_value ON fingerprint(algorithm, value);
INSERT INTO meta VALUES ('schema_version', 1), ('min_reader', 1), ('min_writer', 1), ('write_seq', 7);
INSERT INTO probe VALUES ('/old/a.mkv', 10, 1700000000, 123456789, 'old-ffprobe', 2, 1, 1700000000000000000, '{"schema_version":2}');
INSERT INTO fingerprint VALUES ('/old/a.mkv', 'partial-sha256-v1', 'abc', 10, 1700000000, 123456789, 1700000000000000000);
`

func metaValues(t *testing.T, db *sql.DB) map[string]int {
	t.Helper()
	rows, err := db.Query(`SELECT key, value FROM meta`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	m := map[string]int{}
	for rows.Next() {
		var k string
		var v int
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		m[k] = v
	}
	return m
}

func TestMigrationFromOldSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DBName)
	old, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(v1SQL); err != nil {
		t.Fatal(err)
	}
	old.Close()

	// A version-2 migration that exists only in this test: add a column and
	// raise min_writer, as a real schema change that old writers must not touch.
	var applied atomic.Int64
	migs := append(append([]migration{}, migrations...), migration{
		version: latest() + 1, minReader: 1, minWriter: newerThanUs(2),
		apply: func(ctx context.Context, tx *sql.Tx) error {
			applied.Add(1)
			_, err := tx.ExecContext(ctx, `ALTER TABLE probe ADD COLUMN note TEXT NOT NULL DEFAULT 'migrated'`)
			return err
		},
	})

	// Two instances open at the same moment; the loser waits for the lock,
	// re-reads the version and skips the migration.
	var wg sync.WaitGroup
	caches := make([]*Cache, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range caches {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			caches[i], errs[i] = openWith(context.Background(), dir, Options{}, migs)
		}()
	}
	close(start)
	wg.Wait()
	for i := range caches {
		if errs[i] != nil {
			t.Fatalf("instance %d: %v", i, errs[i])
		}
		defer caches[i].Close()
	}
	if applied.Load() != 1 {
		t.Fatalf("the migration ran %d times, want 1", applied.Load())
	}
	c := caches[0]
	var size int64
	var note string
	if err := c.db.QueryRow(`SELECT size, note FROM probe WHERE path = '/old/a.mkv'`).Scan(&size, &note); err != nil || size != 10 || note != "migrated" {
		t.Fatalf("old row after migration: %d %q %v", size, note, err)
	}
	if n := countRows(t, c.db, "fingerprint"); n != 1 {
		t.Fatalf("fingerprint rows: %d", n)
	}
	m := metaValues(t, c.db)
	if m["schema_version"] != latest()+1 || m["min_reader"] != 1 || m["min_writer"] != latest()+1 || m["write_seq"] != 8 {
		t.Fatalf("meta after migration: %v", m)
	}
	if c.ReadOnly() {
		t.Fatal("a binary at the new schema writes")
	}
	c.Close()
	caches[1].Close()

	// The binary that only knows version 1 is below min_writer: it reads, it does not write.
	var warns []string
	v1, err := Open(context.Background(), dir, Options{Warn: func(m string) { warns = append(warns, m) }})
	if err != nil {
		t.Fatal(err)
	}
	defer v1.Close()
	if !v1.ReadOnly() || len(warns) != 1 {
		t.Fatalf("old binary: read-only %v, warnings %v", v1.ReadOnly(), warns)
	}
	if err := v1.putEntry(context.Background(), "/x", Identity{}, media.Source{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("old binary write: %v", err)
	}
}

func TestMigrationFailureRollsBackWhole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, DBName)
	old, _ := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if _, err := old.Exec(v1SQL); err != nil {
		t.Fatal(err)
	}
	old.Close()
	migs := append(append([]migration{}, migrations...), migration{
		version: latest() + 1, minReader: 1, minWriter: 1,
		apply: func(ctx context.Context, tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `ALTER TABLE probe ADD COLUMN half TEXT`); err != nil {
				return err
			}
			return errors.New("boom")
		},
	})
	if _, err := openWith(context.Background(), dir, Options{}, migs); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("got %v", err)
	}
	db, _ := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	defer db.Close()
	if m := metaValues(t, db); m["schema_version"] != 1 || m["write_seq"] != 7 {
		t.Fatalf("a failed migration changed meta: %v", m)
	}
	if _, err := db.Exec(`SELECT half FROM probe`); err == nil {
		t.Fatal("a failed migration left its column behind")
	}
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func integrityOK(t *testing.T, dir string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, DBName)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var res string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&res); err != nil || res != "ok" {
		t.Fatalf("integrity_check: %q %v", res, err)
	}
}

func TestCancelMidBatchLeavesStoreUsableAndResumes(t *testing.T) {
	dir := t.TempDir()
	c, ft, _ := openTest(t, filepath.Join(dir, "cache"))
	const n = 24
	var paths []string
	for i := range n {
		p := filepath.Join(dir, fmt.Sprintf("m%02d.mkv", i))
		writeFile(t, p, strings.Repeat("x", i+1))
		paths = append(paths, p)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var started atomic.Int64
	slow := ft.probe
	c.Probe = func(ctx context.Context, path string) (media.Source, error) {
		if started.Add(1) == 8 {
			cancel()
		}
		select { // a probe in flight when the cancel arrives is killed
		case <-time.After(5 * time.Millisecond):
		case <-ctx.Done():
			return media.Source{}, ctx.Err()
		}
		return slow(ctx, path)
	}
	done := make(chan []Outcome, 1)
	go func() { done <- c.ProbeAll(ctx, paths, BatchOptions{Jobs: 3}) }()
	var out []Outcome
	select {
	case out = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("a cancelled batch must return promptly")
	}
	var ok, clean, cancelled int
	for _, o := range out {
		switch {
		case o.Err == nil:
			ok++
			if o.Result.CacheErr == nil {
				clean++
			}
		case errors.Is(o.Err, context.Canceled):
			cancelled++
		default:
			t.Fatalf("unexpected error %v", o.Err)
		}
	}
	if ok == 0 || cancelled == 0 || ok+cancelled != n {
		t.Fatalf("%d ok, %d cancelled", ok, cancelled)
	}

	// The store is intact, holds exactly the finished entries, and Close works.
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	integrityOK(t, filepath.Join(dir, "cache"))
	c2, ft2, _ := openTest(t, filepath.Join(dir, "cache"))
	// A probe that finished just as the cancel arrived may have failed to store
	// (reported in CacheErr); every one that reported success is stored.
	stored := countRows(t, c2.db, "probe")
	if stored < clean || stored > ok {
		t.Fatalf("%d stored entries, %d probes finished cleanly, %d finished", stored, clean, ok)
	}
	// Resuming skips the fresh ones.
	out = c2.ProbeAll(context.Background(), paths, BatchOptions{Jobs: 3})
	var hits int
	for _, o := range out {
		if o.Err != nil {
			t.Fatal(o.Err)
		}
		if o.Result.Kind == Hit {
			hits++
		}
	}
	if hits != stored || ft2.calls.Load() != int64(n-stored) {
		t.Fatalf("%d hits (want %d), %d re-probes (want %d)", hits, stored, ft2.calls.Load(), n-stored)
	}
}

func TestProbeAllOrderAndEach(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	var paths []string
	for i := range 10 {
		p := filepath.Join(dir, fmt.Sprintf("m%d.mkv", i))
		writeFile(t, p, "x")
		paths = append(paths, p)
	}
	paths = append(paths[:5], append([]string{filepath.Join(dir, "gone.mkv")}, paths[5:]...)...)
	var order []int
	out := c.ProbeAll(context.Background(), paths, BatchOptions{Jobs: 4, Each: func(i int, o Outcome) { order = append(order, i) }})
	for i, o := range out {
		if o.Path != paths[i] || (i == 5) != (o.Err != nil) {
			t.Fatalf("outcome %d: %+v", i, o)
		}
		if order[i] != i {
			t.Fatalf("Each must run in input order: %v", order)
		}
	}
	if o := c.ProbeAll(context.Background(), nil, BatchOptions{}); len(o) != 0 {
		t.Fatal("empty batch")
	}
}

// TestHelperProcess is the body of the child processes of
// TestTwoProcessesWriteOneDatabase; it does nothing in a normal run.
func TestHelperProcess(t *testing.T) {
	dir := os.Getenv("FRANKENMUX_TEST_HELPER_DIR")
	if dir == "" {
		t.Skip("helper for TestTwoProcessesWriteOneDatabase")
	}
	id, _ := strconv.Atoi(os.Getenv("FRANKENMUX_TEST_HELPER_ID"))
	c, err := Open(context.Background(), dir, Options{})
	if err != nil {
		t.Fatalf("child %d: open: %v", id, err)
	}
	for i := range 150 {
		// Half the keys are private to this process, half are fought over.
		key := fmt.Sprintf("/child%d/%d", id, i)
		if i%2 == 1 {
			key = fmt.Sprintf("/shared/%d", i)
		}
		src := media.Source{SchemaVersion: media.ProbeSchemaVersion, FFprobeVersion: media.Some("v")}
		if err := c.putEntry(context.Background(), key, Identity{Size: int64(i), MTimeSec: int64(id)}, src); err != nil {
			t.Fatalf("child %d write %d: %v", id, i, err)
		}
		if err := c.putFingerprint(context.Background(), key, AlgoPartial, fmt.Sprint(i), Identity{Size: int64(i)}); err != nil {
			t.Fatalf("child %d fingerprint %d: %v", id, i, err)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatalf("child %d: close: %v", id, err)
	}
}

func TestTwoProcessesWriteOneDatabase(t *testing.T) {
	dir := t.TempDir()
	const procs = 3
	var wg sync.WaitGroup
	outs := make([]string, procs)
	errs := make([]error, procs)
	for i := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "-test.v")
			cmd.Env = append(os.Environ(), "FRANKENMUX_TEST_HELPER_DIR="+dir, "FRANKENMUX_TEST_HELPER_ID="+strconv.Itoa(i))
			b, err := cmd.CombinedOutput()
			outs[i], errs[i] = string(b), err
		}()
	}
	wg.Wait()
	for i := range procs {
		if errs[i] != nil || !strings.Contains(outs[i], "--- PASS: TestHelperProcess") {
			t.Fatalf("child %d: %v\n%s", i, errs[i], outs[i])
		}
	}
	integrityOK(t, dir)
	c, _, _ := openTest(t, dir)
	// 75 private keys per child + 75 shared keys.
	if got := countRows(t, c.db, "probe"); got != procs*75+75 {
		t.Fatalf("%d probe rows, want %d", got, procs*75+75)
	}
	if got := countRows(t, c.db, "fingerprint"); got != procs*75+75 {
		t.Fatalf("%d fingerprint rows", got)
	}
	m := metaValues(t, c.db)
	// Every committed write (2 per iteration) and the migration bumped write_seq.
	if m["write_seq"] != procs*150*2+1 || m["schema_version"] != latest() {
		t.Fatalf("meta: %v", m)
	}
}

func TestHostileAndUnicodeFileNames(t *testing.T) {
	dir := t.TempDir()
	mediaDir := filepath.Join(dir, "m")
	if err := os.Mkdir(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	c, ft, _ := openTest(t, filepath.Join(dir, "cache"))
	names := testmedia.HostileNames()
	if runtime.GOOS != "windows" {
		names = append(names, "invalid-utf8-\xff\xfe.mkv")
	}
	var paths []string
	for i, n := range names {
		p := filepath.Join(mediaDir, n)
		if err := os.WriteFile(p, []byte(strings.Repeat("v", i+1)), 0o600); err != nil {
			t.Fatalf("create %q: %v", n, err)
		}
		paths = append(paths, p)
	}
	out := c.ProbeAll(context.Background(), paths, BatchOptions{Jobs: 4, Fingerprint: AlgoPartial})
	for i, o := range out {
		if o.Err != nil || o.FP == nil || o.FPErr != nil || o.Result.CacheErr != nil {
			t.Fatalf("%q: %+v", names[i], o)
		}
		l := lookup(t, c, paths[i])
		if l.State != Fresh || l.Entry.Path != paths[i] || l.Entry.Identity.Size != int64(i+1) {
			t.Fatalf("%q: %+v", names[i], l)
		}
		if utf8.ValidString(paths[i]) && !utf8.ValidString(l.Entry.Path) {
			t.Fatalf("%q: key mangled", names[i])
		}
	}
	if n := countRows(t, c.db, "probe"); n != len(names) {
		t.Fatalf("%d rows for %d distinct names", n, len(names))
	}
	before := ft.calls.Load()
	for i, o := range c.ProbeAll(context.Background(), paths, BatchOptions{}) {
		if o.Err != nil || o.Result.Kind != Hit {
			t.Fatalf("%q second run: %+v", names[i], o)
		}
	}
	if ft.calls.Load() != before {
		t.Fatal("second run probed again")
	}
	if _, err := os.Lstat(filepath.Join(mediaDir, "pwned")); err == nil {
		t.Fatal("a file name was run as a command")
	}
	// A hostile name that is renamed shows up as a candidate move.
	if runtime.GOOS != "windows" {
		old, moved := paths[len(paths)-3], filepath.Join(mediaDir, "moved-\n-name.mkv")
		if err := os.Rename(old, moved); err != nil {
			t.Fatal(err)
		}
		fp, err := c.Fingerprint(context.Background(), moved, AlgoPartial)
		if err != nil || len(fp.MovedFrom) != 1 || fp.MovedFrom[0] != old {
			t.Fatalf("%+v %v", fp, err)
		}
	}
}

func TestPathsAreComparedExactly(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	// Spellings of one name that differ only in case or Unicode normalization.
	// A filesystem that folds them (Windows, macOS default) cannot hold both;
	// then there is nothing to distinguish and the test says so.
	pairs := [][2]string{{"Case.mkv", "case.mkv"}, {"caf\u00e9.mkv", "cafe\u0301.mkv"}}
	tested := 0
	for _, pair := range pairs {
		a, b := filepath.Join(dir, pair[0]), filepath.Join(dir, pair[1])
		writeFile(t, a, "aaaa")
		writeFile(t, b, "bb")
		sa, _ := os.Stat(a)
		sb, _ := os.Stat(b)
		if sa.Size() == sb.Size() { // same file under both spellings
			continue
		}
		tested++
		mustGet(t, c, a, UseCache)
		if l := lookup(t, c, b); l.State != Absent {
			t.Errorf("%q must not match the entry of %q: %+v", pair[1], pair[0], l)
		}
		mustGet(t, c, b, UseCache)
		la, lb := lookup(t, c, a), lookup(t, c, b)
		if la.Entry.Identity.Size != 4 || lb.Entry.Identity.Size != 2 {
			t.Errorf("entries were merged: %+v %+v", la.Entry.Identity, lb.Entry.Identity)
		}
	}
	if tested == 0 {
		t.Skip("this filesystem folds both case and normalization")
	}
}

// TestRealFFprobeRoundTrip uses the real ffprobe: the version the cache asks
// for must equal the one stored with a probe, or nothing would ever be fresh.
func TestRealFFprobeRoundTrip(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	dir := t.TempDir()
	p, err := testmedia.GenerateTracks(ctx, "rich", testmedia.TracksVariants()["rich"], dir)
	if errors.Is(err, testmedia.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, filepath.Join(dir, "cache"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	first, err := c.Get(ctx, p, UseCache)
	if err != nil || first.Kind != Miss || first.CacheErr != nil {
		t.Fatalf("%+v %v", first.Kind, err)
	}
	second, err := c.Get(ctx, p, UseCache)
	if err != nil || second.Kind != Hit {
		t.Fatalf("a second read with the real ffprobe must be a hit: %v %v", second.Kind, err)
	}
	if fmt.Sprintf("%#v", first.Source) != fmt.Sprintf("%#v", second.Source) {
		t.Fatalf("cached model differs from the probed one")
	}
	if len(second.Source.Audio) != 6 {
		t.Fatalf("model: %d audio streams", len(second.Source.Audio))
	}
}

// A running instance notices that another instance migrated the database under
// it: it re-checks what it may do, and either carries on (a compatible change)
// or stops writing (a change that needs a newer writer). It never writes blind.
func TestWriteRechecksSchemaAfterAnotherInstanceMigrates(t *testing.T) {
	for _, minWriter := range []int{1, 2} {
		t.Run(fmt.Sprintf("min_writer=%d", minWriter), func(t *testing.T) {
			dir := t.TempDir()
			old, err := Open(context.Background(), dir, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			migs := append(append([]migration{}, migrations...), migration{
				version: latest() + 1, minReader: 1, minWriter: newerThanUs(minWriter),
				apply: func(ctx context.Context, tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, `ALTER TABLE probe ADD COLUMN note TEXT NOT NULL DEFAULT ''`)
					return err
				},
			})
			newer, err := openWith(context.Background(), dir, Options{}, migs)
			if err != nil {
				t.Fatal(err)
			}
			defer newer.Close()

			err = old.putEntry(context.Background(), "/x", Identity{Size: 1}, media.Source{SchemaVersion: 1})
			if minWriter == 1 {
				if err != nil || old.ReadOnly() || countRows(t, old.db, "probe") != 1 {
					t.Fatalf("a compatible migration: %v, read-only %v", err, old.ReadOnly())
				}
				return
			}
			if !errors.Is(err, ErrReadOnly) || !old.ReadOnly() || countRows(t, old.db, "probe") != 0 {
				t.Fatalf("the old binary must stop writing: %v, read-only %v", err, old.ReadOnly())
			}
		})
	}
}

func TestUndecodableModelReadsAsStale(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	p := filepath.Join(dir, "m.mkv")
	writeFile(t, p, "x")
	mustGet(t, c, p, UseCache)
	if _, err := c.db.Exec(`UPDATE probe SET model = '{not json'`); err != nil {
		t.Fatal(err)
	}
	if l := lookup(t, c, p); l.State != Stale || !contains(l.Reasons, ReasonUndecodable) {
		t.Fatalf("%+v", l)
	}
	if r := mustGet(t, c, p, UseCache); r.Kind != Miss {
		t.Fatalf("%+v", r.Kind)
	}
	if l := lookup(t, c, p); l.State != Fresh {
		t.Fatalf("%+v", l)
	}
}
