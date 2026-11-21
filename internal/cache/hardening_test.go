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
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// latest is the schema version this binary writes.
func latest() int { return migrations[len(migrations)-1].version }

// newerThanUs maps the minimum versions the tests state as "1: any binary" and
// "2: only the new binary" onto the real schema numbers, so the tests keep their
// meaning as the schema grows.
func newerThanUs(n int) int {
	if n <= 1 {
		return 1
	}
	return latest() + 1
}

// v2 returns the migration list of a hypothetical newer binary, one schema
// version past this one.
func v2(minReader, minWriter int) []migration {
	return append(append([]migration{}, migrations...), migration{
		version: latest() + 1, minReader: newerThanUs(minReader), minWriter: newerThanUs(minWriter),
		apply: func(ctx context.Context, tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `ALTER TABLE probe ADD COLUMN note TEXT NOT NULL DEFAULT ''`)
			return err
		},
	})
}

// --- Finding 1: recovery is serialized across processes -----------------------

const garbage = "this is not a database, not at all. "

// TestRecoveryHelper is the child of TestRecoveryIsSerializedAcrossProcesses. Each
// child opens the same damaged cache.db, but only after every child has seen the
// damage (the barrier), which is exactly the race the recovery lock closes.
func TestRecoveryHelper(t *testing.T) {
	dir := os.Getenv("FRANKENMUX_TEST_RECOVER_DIR")
	if dir == "" {
		t.Skip("helper for TestRecoveryIsSerializedAcrossProcesses")
	}
	id, _ := strconv.Atoi(os.Getenv("FRANKENMUX_TEST_RECOVER_ID"))
	barrier := os.Getenv("FRANKENMUX_TEST_RECOVER_BARRIER")
	procs, _ := strconv.Atoi(os.Getenv("FRANKENMUX_TEST_RECOVER_PROCS"))
	recoverHook = func() {
		if err := os.WriteFile(filepath.Join(barrier, fmt.Sprint("ready.", id)), nil, 0o600); err != nil {
			t.Errorf("barrier: %v", err)
			return
		}
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if got, _ := filepath.Glob(filepath.Join(barrier, "ready.*")); len(got) >= procs {
				return
			}
		}
		t.Errorf("child %d: the other children never saw the damage", id)
	}
	c, err := Open(context.Background(), dir, Options{Warn: func(m string) { fmt.Println("WARN", m) }})
	if err != nil {
		t.Fatalf("child %d: open: %v", id, err)
	}
	src := media.Source{SchemaVersion: media.ProbeSchemaVersion, FFprobeVersion: media.Some("v")}
	if err := c.putEntry(context.Background(), fmt.Sprint("/child", id), Identity{Size: int64(id)}, src); err != nil {
		t.Fatalf("child %d: write: %v", id, err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("child %d: close: %v", id, err)
	}
	fmt.Println("DONE", id)
}

func TestRecoveryIsSerializedAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	barrier := t.TempDir()
	damaged := strings.Repeat(garbage, 100)
	writeFile(t, filepath.Join(dir, DBName), damaged)

	const procs = 3
	var wg sync.WaitGroup
	outs := make([]string, procs)
	errs := make([]error, procs)
	for i := range procs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestRecoveryHelper$", "-test.v")
			cmd.Env = append(os.Environ(),
				"FRANKENMUX_TEST_RECOVER_DIR="+dir, "FRANKENMUX_TEST_RECOVER_ID="+strconv.Itoa(i),
				"FRANKENMUX_TEST_RECOVER_BARRIER="+barrier, "FRANKENMUX_TEST_RECOVER_PROCS="+strconv.Itoa(procs))
			b, err := cmd.CombinedOutput()
			outs[i], errs[i] = string(b), err
		}()
	}
	wg.Wait()
	moved := 0
	for i := range procs {
		if errs[i] != nil || !strings.Contains(outs[i], fmt.Sprintf("DONE %d", i)) {
			t.Fatalf("child %d: %v\n%s", i, errs[i], outs[i])
		}
		moved += strings.Count(outs[i], "moved it to")
	}
	if moved != 1 {
		t.Fatalf("exactly one process may move the damaged file aside, %d did:\n%q", moved, outs)
	}
	var asides []string
	all, _ := filepath.Glob(filepath.Join(dir, DBName+".broken-*"))
	for _, a := range all {
		if !strings.HasSuffix(a, "-wal") && !strings.HasSuffix(a, "-shm") {
			asides = append(asides, a)
		}
	}
	if len(asides) != 1 {
		t.Fatalf("moved-aside databases: %v (all: %v)", asides, all)
	}
	if b, _ := os.ReadFile(asides[0]); string(b) != damaged {
		t.Fatal("the damaged file must be kept byte for byte, and nothing else may be moved aside")
	}
	integrityOK(t, dir)
	c, _, _ := openTest(t, dir)
	// Every process's write landed in the one database that is in place now.
	if got := countRows(t, c.db, "probe"); got != procs {
		t.Fatalf("%d rows, want %d: some process wrote to a database that was moved away", got, procs)
	}
}

// --- Finding 2: an obsolete writer cannot slip past min_writer ----------------

func TestObsoleteWriterIsRefusedWhenSchemaIsAdoptedMidWrite(t *testing.T) {
	dir := t.TempDir()
	old, err := Open(context.Background(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()

	atCheck, resume := make(chan struct{}), make(chan struct{})
	old.afterWriteCheck = func() { close(atCheck); <-resume }
	done := make(chan error, 1)
	go func() {
		done <- old.putEntry(context.Background(), "/x", Identity{Size: 1}, media.Source{SchemaVersion: 1})
	}()
	<-atCheck // the writer passed its permission check and is paused before its transaction

	newer, err := openWith(context.Background(), dir, Options{}, v2(1, 2))
	if err != nil {
		t.Fatal(err)
	}
	defer newer.Close()
	close(resume)

	if err := <-done; !errors.Is(err, ErrReadOnly) {
		t.Fatalf("the paused writer must be refused, got %v", err)
	}
	if !old.ReadOnly() {
		t.Fatal("the refused instance must switch to read-only")
	}
	if n := countRows(t, newer.db, "probe"); n != 0 {
		t.Fatalf("the refused write changed %d rows", n)
	}
	if err := old.putEntry(context.Background(), "/y", Identity{}, media.Source{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("later writes are refused too: %v", err)
	}
}

// --- Finding 3: readers recheck min_reader ------------------------------------

func TestRunningInstanceIsRefusedAfterMinReaderIsRaised(t *testing.T) {
	dir := t.TempDir()
	media1 := filepath.Join(dir, "m.mkv")
	writeFile(t, media1, "x")
	old, ft, _ := openTest(t, filepath.Join(dir, "cache"))
	mustGet(t, old, media1, UseCache)
	if lookup(t, old, media1).State != Fresh {
		t.Fatal("setup: the entry is fresh")
	}

	newer, err := openWith(context.Background(), filepath.Join(dir, "cache"), Options{}, v2(2, 2))
	if err != nil {
		t.Fatal(err)
	}
	defer newer.Close()

	if _, err := old.Lookup(context.Background(), media1); !errors.Is(err, ErrTooNew) {
		t.Fatalf("a running reader must be refused after min_reader is raised, got %v", err)
	}
	// A fingerprint is still computed (it needs no cache); the cache failure is reported.
	if fp, err := old.Fingerprint(context.Background(), media1, AlgoPartial); err != nil || fp.Value == "" || !errors.Is(fp.CacheErr, ErrTooNew) {
		t.Fatalf("fingerprint reads are checked too: %+v %v", fp, err)
	}
	// The refusal sticks, and writes stop with the same reason.
	if err := old.putEntry(context.Background(), media1, Identity{}, media.Source{}); !errors.Is(err, ErrTooNew) {
		t.Fatalf("write: %v", err)
	}
	// Get degrades the way the CLI needs: the probe still works, the cache error is reported.
	before := ft.calls.Load()
	r, err := old.Get(context.Background(), media1, UseCache)
	if err != nil || !errors.Is(r.CacheErr, ErrTooNew) || ft.calls.Load() != before+1 {
		t.Fatalf("Get: %v, cache error %v, probes %d", err, r.CacheErr, ft.calls.Load()-before)
	}
}

func TestWriterIsRefusedAfterMinReaderIsRaised(t *testing.T) {
	dir := t.TempDir()
	old, err := Open(context.Background(), dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	newer, err := openWith(context.Background(), dir, Options{}, v2(2, 2))
	if err != nil {
		t.Fatal(err)
	}
	defer newer.Close()
	if err := old.putEntry(context.Background(), "/x", Identity{}, media.Source{}); !errors.Is(err, ErrTooNew) {
		t.Fatalf("got %v, want ErrTooNew", err)
	}
	if n := countRows(t, newer.db, "probe"); n != 0 {
		t.Fatalf("%d rows written", n)
	}
}

// --- Finding 4: fingerprinting honours cancellation ---------------------------

// cancelAfter cancels its context once n bytes were read, and counts the bytes.
type cancelAfter struct {
	r      *os.File
	n      int64
	cancel context.CancelFunc
	read   int64
}

func (c *cancelAfter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read >= c.n {
		c.cancel()
	}
	return n, err
}

func randomFile(t *testing.T, size int) string {
	t.Helper()
	b := make([]byte, size)
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < len(b); i += 8 {
		v := rng.Uint64()
		for j := 0; j < 8 && i+j < len(b); j++ {
			b[i+j] = byte(v >> (8 * j))
		}
	}
	p := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFullHashStopsWhenCancelled(t *testing.T) {
	const size = 48 << 20
	p := randomFile(t, size)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &cancelAfter{r: f, n: 5 << 20, cancel: cancel}
	if _, err := fullSum(ctx, r, size); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if r.read >= size/2 || r.read > r.n+2*chunk {
		t.Fatalf("read %d of %d bytes after cancelling at %d: the hash must stop within a read or two", r.read, size, r.n)
	}

	// The same file, uncancelled, gives the plain SHA-256.
	want := sha256.Sum256(mustRead(t, p))
	got, _, err := ComputeFingerprint(context.Background(), p, AlgoFull)
	if err != nil || got != hex.EncodeToString(want[:]) {
		t.Fatalf("uncancelled: %v %s", err, got)
	}
}

func TestComputeFingerprintWithCancelledContext(t *testing.T) {
	p := randomFile(t, 8<<20)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, algo := range []string{AlgoFull, AlgoPartial} {
		if _, _, err := ComputeFingerprint(ctx, p, algo); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: got %v, want context.Canceled", algo, err)
		}
	}
	c, _, _ := openTest(t, filepath.Join(t.TempDir(), "cache"))
	if _, err := c.Fingerprint(ctx, p, AlgoFull); !errors.Is(err, context.Canceled) {
		t.Errorf("Cache.Fingerprint: %v", err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// --- Finding 6: relative cache directory --------------------------------------

func TestOpenWithRelativeDirectory(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	c, err := Open(context.Background(), filepath.Join("rel", "cache"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want, _ := filepath.EvalSymlinks(filepath.Join(tmp, "rel", "cache", DBName))
	got, _ := filepath.EvalSymlinks(c.Path())
	if !filepath.IsAbs(c.Path()) || got != want {
		t.Fatalf("path %q, want the absolute %q", c.Path(), want)
	}
	if _, err := os.Stat(filepath.Join(tmp, "rel", "cache", DBName)); err != nil {
		t.Fatalf("the database must be in the relative directory: %v", err)
	}
	// Moving the working directory afterwards changes nothing: the path was fixed once.
	t.Chdir(t.TempDir())
	p := filepath.Join(tmp, "m.mkv")
	writeFile(t, p, "x")
	c.Probe, c.Version = (&fakeTools{version: "v"}).probe, func(context.Context) (string, error) { return "v", nil }
	mustGet(t, c, p, UseCache)
	if lookup(t, c, p).State != Fresh {
		t.Fatal("the cache works after the working directory changed")
	}
}

// --- application_id and WAL ---------------------------------------------------

func TestNewDatabaseCarriesApplicationIDAndWAL(t *testing.T) {
	c, _, _ := openTest(t, t.TempDir())
	var id int64
	var mode string
	if err := c.db.QueryRow(`PRAGMA application_id`).Scan(&id); err != nil || id != appID {
		t.Fatalf("application_id %#x %v", id, err)
	}
	if err := c.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q %v", mode, err)
	}
}

// A SQLite file that is not ours is moved aside as it was: opening it must not
// switch it to WAL first (that rewrites its header), whether or not it carries
// another application's id.
func TestForeignDatabaseIsNotSwitchedToWAL(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"untagged", `CREATE TABLE other(x); INSERT INTO other VALUES (1)`},
		{"tagged", `PRAGMA application_id = 123456; CREATE TABLE other(x); INSERT INTO other VALUES (1)`},
		{"tagged-empty", `PRAGMA application_id = 123456`},
		{"tagged-with-our-table-names", `PRAGMA application_id = 123456; CREATE TABLE meta(key TEXT, value INTEGER); INSERT INTO meta VALUES ('schema_version', 1)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, DBName)
			db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(tc.sql); err != nil {
				t.Fatal(err)
			}
			db.Close()
			before := mustRead(t, path)
			if before[18] != 1 || before[19] != 1 {
				t.Fatalf("setup: not a rollback-journal database: %d %d", before[18], before[19])
			}
			c, err := Open(context.Background(), dir, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			aside, _ := filepath.Glob(filepath.Join(dir, DBName+".broken-*"))
			if len(aside) != 1 {
				t.Fatalf("moved-aside files: %v", aside)
			}
			if after := mustRead(t, aside[0]); !bytes.Equal(before, after) {
				t.Fatalf("the foreign file was modified before it was set aside (header bytes 18,19: %d %d)", after[18], after[19])
			}
			if _, err := os.Stat(aside[0] + "-wal"); err == nil {
				t.Fatal("a WAL file was created next to the foreign database")
			}
		})
	}
}

// swapFile replaces path with a different file of the same size and mtime, the
// way an editor or a sync client would (write a sibling, rename over).
func swapFile(t *testing.T, path string, content []byte, mtime time.Time) {
	t.Helper()
	tmp := path + ".swap"
	if err := os.WriteFile(tmp, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tmp, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

// readHook runs fn once, on the first read of the file, then reads normally.
type readHook struct {
	fpFile
	fn   func()
	done bool
}

func (h *readHook) ReadAt(p []byte, off int64) (int, error) {
	if !h.done {
		h.done = true
		h.fn()
	}
	return h.fpFile.ReadAt(p, off)
}

func (h *readHook) Read(p []byte) (int, error) {
	if !h.done {
		h.done = true
		h.fn()
	}
	return h.fpFile.Read(p)
}

// skipIfOpenFileLocked skips tests that replace a file by renaming over it while
// it is open. Windows refuses that rename (Go opens files without
// FILE_SHARE_DELETE), so the race these tests inject cannot happen that way there.
func skipIfOpenFileLocked(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows refuses renaming over an open file, so this replacement race cannot occur there")
	}
}

func TestFingerprintRejectsFileReplacedMidRead(t *testing.T) {
	skipIfOpenFileLocked(t)
	for _, algo := range []string{AlgoPartial, AlgoFull} {
		p := randomFile(t, 1<<20)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		other := make([]byte, st.Size())
		ops := osOps
		ops.open = func(path string) (fpFile, error) {
			f, err := osOps.open(path)
			if err != nil {
				return nil, err
			}
			// Same size and mtime: only the file's identity differs.
			return &readHook{fpFile: f, fn: func() { swapFile(t, p, other, st.ModTime()) }}, nil
		}
		_, _, err = computeFingerprint(context.Background(), p, algo, ops)
		if !errors.Is(err, ErrChangedDuringRead) {
			t.Errorf("%s: replaced mid-read: got %v, want ErrChangedDuringRead", algo, err)
		}
	}
}

// The pathname is swapped before the open and put back before the end: the
// bytes came from the other file, and the old pathname-stat checks passed.
func TestFingerprintRejectsPathSwappedAroundOpen(t *testing.T) {
	skipIfOpenFileLocked(t)
	for _, algo := range []string{AlgoPartial, AlgoFull} {
		p := randomFile(t, 1<<20)
		orig := mustRead(t, p)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		impostor := make([]byte, len(orig))
		ops := osOps
		ops.open = func(path string) (fpFile, error) {
			swapFile(t, p, impostor, st.ModTime())
			f, err := osOps.open(path)
			swapFile(t, p, orig, st.ModTime()) // restored: same size, same mtime
			return f, err
		}
		v, _, err := computeFingerprint(context.Background(), p, algo, ops)
		if !errors.Is(err, ErrChangedDuringRead) || v != "" {
			t.Errorf("%s: swapped around open: got %q, %v; want no value and ErrChangedDuringRead", algo, v, err)
		}
	}
}

func TestFingerprintFromHandleMatchesUntouchedFile(t *testing.T) {
	p := randomFile(t, 5<<20)
	want := sha256.Sum256(mustRead(t, p))
	v, id, err := computeFingerprint(context.Background(), p, AlgoFull, osOps)
	st, _ := os.Stat(p)
	if err != nil || v != hex.EncodeToString(want[:]) || id != identityOf(st) {
		t.Fatalf("untouched file: %q %+v %v", v, id, err)
	}
}

// A changed file records nothing in the cache.
func TestCacheFingerprintRecordsNothingForChangedFile(t *testing.T) {
	skipIfOpenFileLocked(t)
	p := randomFile(t, 1<<20)
	st, _ := os.Stat(p)
	other := make([]byte, st.Size())
	saved := osOps
	t.Cleanup(func() { osOps = saved })
	osOps.open = func(path string) (fpFile, error) {
		f, err := saved.open(path)
		if err != nil {
			return nil, err
		}
		return &readHook{fpFile: f, fn: func() { swapFile(t, p, other, st.ModTime()) }}, nil
	}
	c, _, _ := openTest(t, filepath.Join(t.TempDir(), "cache"))
	if _, err := c.Fingerprint(context.Background(), p, AlgoPartial); !errors.Is(err, ErrChangedDuringRead) {
		t.Fatalf("got %v, want ErrChangedDuringRead", err)
	}
	osOps = saved
	var n int
	if err := c.read(context.Background(), func(q querier) error {
		return q.QueryRowContext(context.Background(), `SELECT count(*) FROM fingerprint`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("fingerprint rows = %d, %v; want 0", n, err)
	}
}
