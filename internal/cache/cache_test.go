// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// fakeTools replaces ffprobe: the probe returns a model derived from the file
// size and counts its calls; the version is whatever the test sets.
type fakeTools struct {
	calls   atomic.Int64
	mu      sync.Mutex
	version string
	during  func(path string) // runs inside Probe, to change the file mid-probe
}

func (f *fakeTools) probe(ctx context.Context, path string) (media.Source, error) {
	f.calls.Add(1)
	if f.during != nil {
		f.during(path)
	}
	if err := ctx.Err(); err != nil {
		return media.Source{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return media.Source{}, err
	}
	if !st.Mode().IsRegular() {
		return media.Source{}, media.ErrNotRegular
	}
	f.mu.Lock()
	v := f.version
	f.mu.Unlock()
	return media.Source{
		SchemaVersion:  media.ProbeSchemaVersion,
		Path:           path,
		FFprobeVersion: media.Some(v),
		Container:      media.Container{Size: media.Some(st.Size())},
		Warnings:       []string{},
	}, nil
}

func (f *fakeTools) setVersion(v string) {
	f.mu.Lock()
	f.version = v
	f.mu.Unlock()
}

func (f *fakeTools) versionFn(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.version, nil
}

func openTest(t *testing.T, dir string) (*Cache, *fakeTools, *[]string) {
	t.Helper()
	ft := &fakeTools{version: "fake-1"}
	var warns []string
	var mu sync.Mutex
	c, err := Open(context.Background(), dir, Options{Warn: func(m string) {
		mu.Lock()
		warns = append(warns, m)
		mu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	c.Probe, c.Version = ft.probe, ft.versionFn
	t.Cleanup(func() { c.Close() })
	return c, ft, &warns
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustGet(t *testing.T, c *Cache, path string, mode Mode) Result {
	t.Helper()
	r, err := c.Get(context.Background(), path, mode)
	if err != nil {
		t.Fatalf("Get %q: %v", path, err)
	}
	if r.CacheErr != nil {
		t.Fatalf("Get %q: cache error %v", path, r.CacheErr)
	}
	return r
}

func lookup(t *testing.T, c *Cache, path string) Lookup {
	t.Helper()
	l, err := c.Lookup(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestLookupStates(t *testing.T) {
	dir := t.TempDir()
	c, ft, _ := openTest(t, filepath.Join(dir, "cache"))
	media := filepath.Join(dir, "m.mkv")
	writeFile(t, media, "0123456789")
	st0, _ := os.Stat(media)

	if l := lookup(t, c, media); l.State != Absent {
		t.Fatalf("never probed: %+v", l)
	}
	if r := mustGet(t, c, media, UseCache); r.Kind != Miss || ft.calls.Load() != 1 {
		t.Fatalf("first get: %+v, %d probes", r.Kind, ft.calls.Load())
	}
	if r := mustGet(t, c, media, UseCache); r.Kind != Hit || ft.calls.Load() != 1 || r.Source.Path != media {
		t.Fatalf("second get: kind %s, %d probes, path %q", r.Kind, ft.calls.Load(), r.Source.Path)
	}
	if l := lookup(t, c, media); l.State != Fresh || l.Entry.Identity.Size != 10 {
		t.Fatalf("after probe: %+v", l)
	}

	// Touched: only the modification time changed, by the smallest step this
	// filesystem keeps (1 ns on ext4, 100 ns on NTFS, 2 s on FAT).
	kept := false
	for _, step := range []time.Duration{1, 100, time.Microsecond, time.Millisecond, 2 * time.Second} {
		touched := st0.ModTime().Add(step)
		if err := os.Chtimes(media, touched, touched); err != nil {
			t.Fatal(err)
		}
		if st, _ := os.Stat(media); !st.ModTime().Equal(st0.ModTime()) {
			kept = true
			break
		}
	}
	if !kept {
		t.Skip("this filesystem did not keep a 2 s modification-time change")
	}
	if l := lookup(t, c, media); l.State != Stale || strings.Join(l.Reasons, ",") != ReasonMTime {
		t.Fatalf("touched: %+v", l)
	}
	if r := mustGet(t, c, media, UseCache); r.Kind != Miss || r.Lookup.State != Stale {
		t.Fatalf("touched get: %+v", r)
	}
	if l := lookup(t, c, media); l.State != Fresh {
		t.Fatalf("re-probed: %+v", l)
	}

	// Changed: the size differs (and the time moved on too).
	writeFile(t, media, "0123456789-and-more")
	if l := lookup(t, c, media); l.State != Stale || !contains(l.Reasons, ReasonSize) {
		t.Fatalf("changed: %+v", l)
	}
	r := mustGet(t, c, media, UseCache)
	if sz, _ := r.Source.Container.Size.Get(); r.Kind != Miss || sz != 19 {
		t.Fatalf("changed get: %+v", r)
	}

	// Refresh re-probes a fresh entry.
	n := ft.calls.Load()
	if r := mustGet(t, c, media, Refresh); r.Kind != Refreshed || ft.calls.Load() != n+1 || r.Lookup.State != Fresh {
		t.Fatalf("refresh: %+v", r)
	}

	// Tool version change.
	ft.setVersion("fake-2")
	c.mu.Lock()
	c.version = "" // a new process would ask ffprobe again
	c.mu.Unlock()
	if l := lookup(t, c, media); l.State != Stale || strings.Join(l.Reasons, ",") != ReasonFFprobeVersion {
		t.Fatalf("tool version change: %+v", l)
	}
	mustGet(t, c, media, UseCache)
	if l := lookup(t, c, media); l.State != Fresh {
		t.Fatalf("after re-probe with new tool: %+v", l)
	}

	// A row written by an older model or an older cache schema reads as stale.
	for col, reason := range map[string]string{"probe_schema": ReasonProbeSchema, "cache_schema": ReasonCacheSchema} {
		key, _ := Key(media)
		if _, err := c.db.Exec(fmt.Sprintf(`UPDATE probe SET %s = 0 WHERE path = ?`, col), key); err != nil {
			t.Fatal(err)
		}
		if l := lookup(t, c, media); l.State != Stale || strings.Join(l.Reasons, ",") != reason {
			t.Fatalf("%s: %+v", col, l)
		}
		mustGet(t, c, media, UseCache)
	}

	// Deleted: missing, with the last known entry still visible.
	if err := os.Remove(media); err != nil {
		t.Fatal(err)
	}
	l := lookup(t, c, media)
	if l.State != Missing || l.Entry == nil || !errors.Is(l.Err, os.ErrNotExist) {
		t.Fatalf("deleted: %+v", l)
	}
	if _, err := c.Get(context.Background(), media, UseCache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Get of a missing file: %v", err)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestUnavailableIsNotMissing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory this user cannot search")
	}
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(locked, "m.mkv")
	writeFile(t, media, "data")
	mustGet(t, c, media, UseCache)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	l := lookup(t, c, media)
	if l.State != Unavailable || l.Entry == nil || !errors.Is(l.Err, os.ErrPermission) {
		t.Fatalf("permission error must be unavailable, not missing: %+v", l)
	}
}

func TestProbeDiscardedWhenFileChangesDuringProbe(t *testing.T) {
	dir := t.TempDir()
	c, ft, _ := openTest(t, filepath.Join(dir, "cache"))
	media := filepath.Join(dir, "m.mkv")
	writeFile(t, media, "before")
	ft.during = func(path string) { writeFile(t, path, "after, and longer") }
	_, err := c.Get(context.Background(), media, UseCache)
	if !errors.Is(err, ErrChangedDuringRead) {
		t.Fatalf("got %v, want ErrChangedDuringRead", err)
	}
	ft.during = nil
	if l := lookup(t, c, media); l.State != Absent {
		t.Fatalf("a result taken while the file changed must not be cached: %+v", l)
	}
}

func TestRenamedSourceIsMissingThenCandidateMove(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	oldPath, newPath := filepath.Join(dir, "old.mkv"), filepath.Join(dir, "new name.mkv")
	writeFile(t, oldPath, strings.Repeat("content ", 100))
	mustGet(t, c, oldPath, UseCache)
	if _, err := c.Fingerprint(ctx, oldPath, AlgoPartial); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		t.Fatal(err)
	}

	if l := lookup(t, c, oldPath); l.State != Missing {
		t.Fatalf("old path: %+v", l)
	}
	// Not fingerprinted yet: nothing links the new path to the old one.
	if l := lookup(t, c, newPath); l.State != Absent {
		t.Fatalf("new path before fingerprint: %+v", l)
	}
	fp, err := c.Fingerprint(ctx, newPath, AlgoPartial)
	if err != nil {
		t.Fatal(err)
	}
	if fp.FromCache || len(fp.MovedFrom) != 1 || fp.MovedFrom[0] != oldPath {
		t.Fatalf("fingerprint of the new path: %+v", fp)
	}
	l := lookup(t, c, newPath)
	if l.State != CandidateMove || len(l.MovedFrom) != 1 || l.MovedFrom[0] != oldPath {
		t.Fatalf("new path after fingerprint: %+v", l)
	}
	// Never relinked: the old entry is untouched and the new path has none.
	if l := lookup(t, c, oldPath); l.State != Missing || l.Entry == nil {
		t.Fatalf("old entry must stay: %+v", l)
	}
	if e, err := c.getEntry(ctx, newPath); err != nil || e != nil {
		t.Fatalf("new path has an entry: %v %v", e, err)
	}

	// A copy (the old path still exists) is not a move.
	copyPath := filepath.Join(dir, "copy.mkv")
	writeFile(t, oldPath, strings.Repeat("content ", 100))
	mustGet(t, c, oldPath, UseCache)
	if _, err := c.Fingerprint(ctx, oldPath, AlgoPartial); err != nil {
		t.Fatal(err)
	}
	writeFile(t, copyPath, strings.Repeat("content ", 100))
	fp, err = c.Fingerprint(ctx, copyPath, AlgoPartial)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range fp.MovedFrom {
		if m == oldPath {
			t.Fatalf("a path that still exists is not a move source: %+v", fp)
		}
	}
}

func TestFingerprintStoredSeparatelyAndRecomputedOnChange(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	ctx := context.Background()
	p := filepath.Join(dir, "f.bin")
	writeFile(t, p, "version one")
	a, err := c.Fingerprint(ctx, p, AlgoPartial)
	if err != nil || a.FromCache {
		t.Fatalf("%+v %v", a, err)
	}
	if lookup(t, c, p).State != Absent {
		t.Fatal("a fingerprint must not create a probe entry")
	}
	if b, _ := c.Fingerprint(ctx, p, AlgoPartial); !b.FromCache || b.Value != a.Value {
		t.Fatalf("second call must reuse the stored value: %+v", b)
	}
	writeFile(t, p, "version two, longer")
	d, err := c.Fingerprint(ctx, p, AlgoPartial)
	if err != nil || d.FromCache || d.Value == a.Value {
		t.Fatalf("identity changed, so it must be recomputed: %+v %v", d, err)
	}
	full, err := c.Fingerprint(ctx, p, AlgoFull)
	if err != nil || full.Value == d.Value || len(full.Value) != 64 {
		t.Fatalf("full: %+v %v", full, err)
	}
	if _, err := c.Fingerprint(ctx, dir, AlgoPartial); err == nil {
		t.Fatal("a directory has no fingerprint")
	}
}

func TestStoredModelRoundTripsExactly(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	p := filepath.Join(dir, "m.mkv")
	writeFile(t, p, "x")
	hit := func() media.Source { return mustGet(t, c, p, UseCache).Source }
	c.Probe = func(ctx context.Context, path string) (media.Source, error) {
		return media.Source{
			SchemaVersion:  media.ProbeSchemaVersion,
			Path:           path,
			FFprobeVersion: media.Some("fake-1"),
			Container:      media.Container{Format: media.Some("matroska,webm"), Duration: media.Some(1.5)},
			Video: []media.VideoStream{{
				StreamBase: media.StreamBase{Index: 0, Codec: media.Some("h264"), Title: media.Some("日本語 \"quoted\"")},
				Width:      media.Some(1920),
			}},
			Audio:     []media.AudioStream{{StreamBase: media.StreamBase{Index: 1}}},
			Chapters:  []media.Chapter{{Title: media.Some("c")}},
			Warnings:  []string{"w"},
			Subtitles: []media.SubtitleStream{},
		}, nil
	}
	first := mustGet(t, c, p, UseCache)
	second := hit()
	if first.Kind != Miss || mustGet(t, c, p, UseCache).Kind != Hit {
		t.Fatal("expected miss then hit")
	}
	want, _ := c.Probe(context.Background(), p)
	if fmt.Sprintf("%#v", second) != fmt.Sprintf("%#v", want) {
		t.Fatalf("cached model differs:\n got %#v\nwant %#v", second, want)
	}
}

func TestReadOnlyWhenBelowMinWriterAndRefusedBelowMinReader(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, dir)
	p := filepath.Join(dir, "m.mkv")
	writeFile(t, p, "x")
	mustGet(t, c, p, UseCache)
	c.Close()

	setMeta := func(k string, v int) {
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, DBName)))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`UPDATE meta SET value = ? WHERE key = ?`, v, k); err != nil {
			t.Fatal(err)
		}
	}
	setMeta("min_writer", 99)
	var warns []string
	ro, err := Open(context.Background(), dir, Options{Warn: func(m string) { warns = append(warns, m) }})
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if !ro.ReadOnly() || len(warns) != 1 {
		t.Fatalf("read-only %v, warnings %v", ro.ReadOnly(), warns)
	}
	if l, err := ro.Lookup(context.Background(), p); err != nil || l.Entry == nil {
		t.Fatalf("reads must still work: %+v %v", l, err)
	}
	if err := ro.putEntry(context.Background(), p, Identity{}, media.Source{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("write on a read-only cache: %v", err)
	}
	ro.Close()

	setMeta("min_reader", 99)
	before, _ := os.ReadFile(filepath.Join(dir, DBName))
	_, err = Open(context.Background(), dir, Options{})
	if !errors.Is(err, ErrTooNew) {
		t.Fatalf("got %v, want ErrTooNew", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, DBName))
	if string(before) != string(after) {
		t.Fatal("a database that needs a newer reader must be left untouched")
	}
	if got, _ := filepath.Glob(filepath.Join(dir, "*.broken-*")); len(got) != 0 {
		t.Fatalf("a newer database must not be moved aside: %v", got)
	}
}

func TestCorruptDatabaseIsMovedAsideNotDeleted(t *testing.T) {
	for name, content := range map[string]string{
		"garbage":     strings.Repeat("this is not a database ", 200),
		"foreign-sql": "",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, DBName)
			if name == "garbage" {
				writeFile(t, path, content)
			} else { // a valid SQLite file that is not ours
				db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`CREATE TABLE other(x); INSERT INTO other VALUES (1)`); err != nil {
					t.Fatal(err)
				}
				db.Close()
				b, _ := os.ReadFile(path)
				content = string(b)
			}
			var warns []string
			c, err := Open(context.Background(), dir, Options{Warn: func(m string) { warns = append(warns, m) }})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			aside, _ := filepath.Glob(filepath.Join(dir, DBName+".broken-*"))
			if len(aside) != 1 {
				t.Fatalf("moved-aside files: %v", aside)
			}
			if name == "garbage" {
				if b, _ := os.ReadFile(aside[0]); string(b) != content {
					t.Fatal("the damaged file must be kept byte for byte")
				}
			} else { // it was set aside untouched (see TestForeignDatabaseIsNotSwitchedToWAL); its data is intact
				db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(aside[0]))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var x int
				if err := db.QueryRow(`SELECT x FROM other`).Scan(&x); err != nil || x != 1 {
					t.Fatalf("the foreign database's data must be kept: %v", err)
				}
			}
			if len(warns) == 0 {
				t.Fatal("the rebuild must be reported")
			}
			p := filepath.Join(dir, "m.mkv")
			writeFile(t, p, "x")
			c.Probe, c.Version = (&fakeTools{version: "v"}).probe, func(context.Context) (string, error) { return "v", nil }
			mustGet(t, c, p, UseCache)
			if lookup(t, c, p).State != Fresh {
				t.Fatal("the rebuilt cache works")
			}
		})
	}
}

func TestBusyIsRetriedThenReportedNeverDropped(t *testing.T) {
	dir := t.TempDir()
	c, err := Open(context.Background(), dir, Options{BusyTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	blocker, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, DBName))+"?_txlock=immediate&_pragma=busy_timeout(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close()
	tx, err := blocker.Begin() // takes the write lock and keeps it
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "m.mkv")
	writeFile(t, p, "x")
	start := time.Now()
	err = c.putEntry(context.Background(), p, Identity{Size: 1}, media.Source{SchemaVersion: 1})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v, want ErrBusy", err)
	}
	if time.Since(start) < 4*20*time.Millisecond {
		t.Fatalf("gave up after %v: not retried the bounded number of times", time.Since(start))
	}
	tx.Rollback()
	if e, _ := c.getEntry(context.Background(), p); e != nil {
		t.Fatal("a failed write left a row behind")
	}
	if err := c.putEntry(context.Background(), p, Identity{Size: 1}, media.Source{SchemaVersion: 1}); err != nil {
		t.Fatalf("after the lock is released: %v", err)
	}
}

func TestWALIsTruncated(t *testing.T) {
	dir := t.TempDir()
	c, _, _ := openTest(t, dir)
	walPath := filepath.Join(dir, DBName+"-wal")
	p := filepath.Join(dir, "m.mkv")
	writeFile(t, p, "x")

	mustGet(t, c, p, UseCache)
	if fi, err := os.Stat(walPath); err != nil || fi.Size() == 0 {
		t.Fatalf("a small write stays in the WAL below the limit: %v %v", fi, err)
	}
	// Past the limit, the write that crossed it truncates the WAL.
	c.x.SetWALLimit(1)
	mustGet(t, c, p, Refresh)
	if fi, err := os.Stat(walPath); err == nil && fi.Size() != 0 {
		t.Fatalf("WAL above its limit was not truncated: %d bytes", fi.Size())
	}
	c.x.SetWALLimit(walLimitBytes)
	mustGet(t, c, p, Refresh)

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(walPath); err == nil && fi.Size() != 0 {
		t.Fatalf("after Close the WAL must be gone or empty, got %d bytes", fi.Size())
	}
	if c.Close() != nil {
		t.Fatal("a second Close is harmless")
	}
	var one int
	db, _ := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, DBName)))
	defer db.Close()
	if err := db.QueryRow(`SELECT count(*) FROM probe`).Scan(&one); err != nil || one != 1 {
		t.Fatalf("data survived: %d %v", one, err)
	}
}

func TestPragmasAreSetOnEveryConnection(t *testing.T) {
	c, _, _ := openTest(t, t.TempDir())
	ctx := context.Background()
	var conns []*sql.Conn
	for range 3 { // three simultaneous connections force the pool to open new ones
		cn, err := c.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, cn)
	}
	for _, cn := range conns {
		for pragma, want := range map[string]string{
			"journal_mode": "wal", "foreign_keys": "1", "synchronous": "1",
			"journal_size_limit": fmt.Sprint(walLimitBytes), "wal_autocheckpoint": "1000", "busy_timeout": "5000",
		} {
			var got string
			if err := cn.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("PRAGMA %s = %q (%v), want %q", pragma, got, err, want)
			}
		}
		cn.Close()
	}
}

func TestOpenWarnsOnRemoteDirectory(t *testing.T) {
	old := remoteCheck
	remoteCheck = func(string) string { return "a test network filesystem" }
	defer func() { remoteCheck = old }()
	_, _, warns := openTest(t, t.TempDir())
	if len(*warns) != 1 || !strings.Contains((*warns)[0], "a test network filesystem") {
		t.Fatalf("warnings: %v", *warns)
	}
	remoteCheck = old
	if _, _, warns := openTest(t, t.TempDir()); len(*warns) != 0 {
		t.Fatalf("a local temp dir must not warn: %v", *warns)
	}
}

func TestWritesNeverLandNextToMedia(t *testing.T) {
	dir := t.TempDir()
	mediaDir := filepath.Join(dir, "media")
	if err := os.Mkdir(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(mediaDir, "m.mkv")
	writeFile(t, p, "x")
	c, _, _ := openTest(t, filepath.Join(dir, "cache"))
	mustGet(t, c, p, UseCache)
	if _, err := c.Fingerprint(context.Background(), p, AlgoPartial); err != nil {
		t.Fatal(err)
	}
	c.Close()
	entries, _ := os.ReadDir(mediaDir)
	if len(entries) != 1 {
		t.Fatalf("the media directory changed: %v", entries)
	}
}
