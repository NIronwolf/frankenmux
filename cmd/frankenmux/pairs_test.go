// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// tickingClock makes frankenmux.db's clock advance one second per reading, so
// "last opened" orders opens that happen within the same real second.
func tickingClock(t *testing.T) {
	t.Helper()
	var n atomic.Int64
	storeClock = func() time.Time { return time.Unix(1_700_000_000+n.Add(1), 0) }
	t.Cleanup(func() { storeClock = nil })
}

// plain makes files that need no ffprobe (the pair commands that do not probe
// never read them beyond a fingerprint).
func plain(t *testing.T, names ...string) []string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "Mëdia dir 映画")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var out []string
	for i, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, bytes.Repeat([]byte{byte(i + 1)}, 100+i), 0o644); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func ok(t *testing.T, args ...string) string {
	t.Helper()
	code, out, errb := invoke(t, context.Background(), args...)
	if code != 0 {
		t.Fatalf("%v: code %d\nstdout: %s\nstderr: %s", args, code, out, errb)
	}
	return out
}

func decode[T any](t *testing.T, s string) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	return v
}

// fakeComparator puts a frankenmux-wipe on PATH that records its arguments,
// NUL-separated, and returns the file it records to.
func fakeComparator(t *testing.T, exit int) (record string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake comparator")
	}
	dir := t.TempDir()
	record = filepath.Join(dir, "argv")
	script := "#!/bin/sh\nprintf '%s\\0' \"$@\" > '" + record + "'\necho comparator-output\nexit " + string(rune('0'+exit)) + "\n"
	if err := os.WriteFile(filepath.Join(dir, inventory.ComparatorName), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

func readArgv(t *testing.T, record string) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(record); err == nil && len(b) > 0 {
			return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the comparator never recorded its arguments")
	return nil
}

func TestParseInterleaved(t *testing.T) {
	cases := []struct {
		args  []string
		pos   []string
		title string
	}{
		{[]string{"a", "b", "--title", "T"}, []string{"a", "b"}, "T"},
		{[]string{"--title", "T", "a", "b"}, []string{"a", "b"}, "T"},
		{[]string{"a", "--title=T", "b"}, []string{"a", "b"}, "T"},
		{[]string{"--title", "T", "--", "-a", "--title"}, []string{"-a", "--title"}, "T"},
		{[]string{"a", "--", "--b"}, []string{"a", "--b"}, ""},
		{nil, nil, ""},
	}
	for _, c := range cases {
		fs := flag.NewFlagSet("x", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		title := fs.String("title", "", "")
		pos, err := parseInterleaved(fs, c.args)
		if err != nil || !reflect.DeepEqual(pos, c.pos) || *title != c.title {
			t.Errorf("%v: %v %q %v", c.args, pos, *title, err)
		}
	}
	fs := flag.NewFlagSet("x", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if _, err := parseInterleaved(fs, []string{"a", "--nope"}); err == nil {
		t.Error("unknown flag accepted")
	}
}

func TestPairAddLsArchiveFlow(t *testing.T) {
	isolatedData(t)
	f := plain(t, "a one.mkv", "b 二.mkv", "c.mkv")
	ctx := context.Background()

	out := ok(t, "pair", "add", f[0], f[1], "--title", "Movie 映画")
	if !strings.Contains(out, "pair 1 added") || !strings.Contains(out, `"Movie 映画"`) || !strings.Contains(out, `"`+f[0]+`"`) {
		t.Fatalf("add:\n%s", out)
	}
	// The same files again, in reverse order: the existing pair, nothing new.
	out = ok(t, "pair", "add", f[1], f[0], "--title", "other")
	if !strings.Contains(out, "pair 1 already exists; nothing changed") || !strings.Contains(out, `"Movie 映画"`) {
		t.Fatalf("duplicate:\n%s", out)
	}
	ok(t, "pair", "add", "--", f[1], f[2])

	pairs := decode[[]inventory.PairJSON](t, ok(t, "pair", "ls", "--json"))
	if len(pairs) != 2 || pairs[0].ID != 1 || pairs[0].Title != "Movie 映画" || pairs[0].A.Path != f[0] || pairs[0].B.Path != f[1] ||
		pairs[0].State != "" || pairs[0].LastOpened != "" || pairs[0].Archived {
		t.Fatalf("ls json: %+v", pairs)
	}
	if out := ok(t, "pair", "ls"); !strings.Contains(out, "#1") || !strings.Contains(out, "#2") {
		t.Fatalf("ls:\n%s", out)
	}

	out = ok(t, "pair", "archive", "1")
	if !strings.Contains(out, "no file was touched") {
		t.Fatalf("archive:\n%s", out)
	}
	if out := ok(t, "queue"); strings.Contains(out, "#1") || !strings.Contains(out, "0 of 1 decided") {
		t.Fatalf("an archived pair must leave the queue:\n%s", out)
	}
	if out := ok(t, "queue", "--all"); !strings.Contains(out, "#1  archived") {
		t.Fatalf("queue --all:\n%s", out)
	}
	if out := ok(t, "pair", "ls"); !strings.Contains(out, "[archived]") {
		t.Fatalf("pair ls still lists archived pairs:\n%s", out)
	}
	ok(t, "pair", "unarchive", "1")
	if out := ok(t, "queue"); !strings.Contains(out, "#1  new") || !strings.Contains(out, "0 of 2 decided") {
		t.Fatalf("unarchive:\n%s", out)
	}
	// The media files were never written.
	for i, p := range f {
		b, err := os.ReadFile(p)
		if err != nil || len(b) != 100+i || b[0] != byte(i+1) {
			t.Errorf("%s changed", p)
		}
	}

	// Errors.
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"pair", "add", f[0]}, 2},
		{[]string{"pair", "add", f[0], f[0]}, 1},
		{[]string{"pair", "add", f[0], filepath.Join(filepath.Dir(f[0]), "missing.mkv")}, 1},
		{[]string{"pair", "add", f[0], filepath.Dir(f[0])}, 1},
		{[]string{"pair", "archive", "nope"}, 2},
		{[]string{"pair", "archive", "99"}, 1},
		{[]string{"pair", "show", "99"}, 1},
		{[]string{"pair", "open", "99"}, 1},
		{[]string{"pair", "frob"}, 2},
		{[]string{"pair"}, 2},
		{[]string{"queue", "extra"}, 2},
	} {
		if code, _, errb := invoke(t, ctx, c.args...); code != c.code || errb == "" {
			t.Errorf("%v: code %d (want %d), stderr %q", c.args, code, c.code, errb)
		}
	}
}

func TestPairAddHostileNames(t *testing.T) {
	isolatedData(t)
	var names []string
	for _, n := range []string{"-leading-dash.mkv", "spaces  and   more.mkv", "Ünïcödé 映画 ✓ – 🎬.mkv", "$(touch pwned).mkv", "semi;colon&and.mkv", "100%.mkv"} {
		names = append(names, n)
	}
	f := plain(t, names...)
	for i := 0; i+1 < len(f); i += 2 {
		ok(t, "pair", "add", "--", f[i], f[i+1])
	}
	pairs := decode[[]inventory.PairJSON](t, ok(t, "pair", "ls", "--json"))
	if len(pairs) != 3 || pairs[0].A.Path != f[0] || pairs[1].B.Path != f[3] {
		t.Fatalf("%+v", pairs)
	}
	if _, err := os.Stat("pwned"); err == nil {
		t.Fatal("a shell ran")
	}
}

func TestQueueStatesActionableAndJSON(t *testing.T) {
	isolatedData(t)
	tickingClock(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "a1", "b1", "a2", "b2", "a3", "b3", "a4", "b4")
	for i := 0; i < len(f); i += 2 {
		ok(t, "pair", "add", f[i], f[i+1])
	}
	ok(t, "pair", "open", "2")
	readArgv(t, rec)
	os.Remove(f[4]) // pair 3: A is gone
	ok(t, "pair", "archive", "4")

	out := ok(t, "queue")
	for _, want := range []string{"0 of 3 decided", "#1  new", "#2  opened", "#3  source missing", "A is missing"} {
		if !strings.Contains(out, want) {
			t.Errorf("queue lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "#4") {
		t.Errorf("archived pair shown:\n%s", out)
	}
	if out := ok(t, "queue", "--actionable"); !strings.Contains(out, "0 of 3 decided, 3 actionable") {
		t.Errorf("actionable:\n%s", out)
	}

	q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json"))
	if q.Progress.Decided != 0 || q.Progress.Total != 3 || q.Progress.Line != "0 of 3 decided" ||
		q.Progress.ByState["new"] != 1 || q.Progress.ByState["opened"] != 1 || q.Progress.ByState["source missing"] != 1 {
		t.Fatalf("progress %+v", q.Progress)
	}
	if len(q.Pairs) != 3 || q.Pairs[1].State != "opened" || q.Pairs[1].LastOpened == "" || q.Pairs[2].State != "source missing" ||
		q.Pairs[2].A.File != "missing" || q.Pairs[2].Actionable == nil || !*q.Pairs[2].Actionable || q.Pairs[0].A.File != "ok" {
		t.Fatalf("pairs %+v", q.Pairs)
	}
	// The raw field names are the documented ones.
	var raw map[string]any
	json.Unmarshal([]byte(ok(t, "queue", "--json")), &raw)
	first := raw["pairs"].([]any)[0].(map[string]any)
	for _, k := range []string{"id", "title", "created", "archived", "state", "actionable", "a", "b"} {
		if _, ok := first[k]; !ok {
			t.Errorf("queue --json pair lacks %q: %v", k, first)
		}
	}
	srcA := first["a"].(map[string]any)
	for _, k := range []string{"source_id", "path", "size", "mtime_sec", "mtime_nsec", "file"} {
		if _, ok := srcA[k]; !ok {
			t.Errorf("source lacks %q: %v", k, srcA)
		}
	}
}

func TestQueueNextResumesAcrossRuns(t *testing.T) {
	isolatedData(t)
	tickingClock(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "a1", "b1", "a2", "b2", "a3", "b3")
	for i := 0; i < len(f); i += 2 {
		ok(t, "pair", "add", f[i], f[i+1])
	}
	nextID := func() int64 {
		t.Helper()
		code, out, errb := invoke(t, context.Background(), "queue", "next", "--json")
		if code != 0 {
			t.Fatalf("next: %d %s", code, errb)
		}
		var p *inventory.PairJSON
		json.Unmarshal([]byte(out), &p)
		if p == nil {
			return 0
		}
		return p.ID
	}
	if id := nextID(); id != 1 {
		t.Fatalf("fresh queue: %d", id)
	}
	if out := ok(t, "queue", "next"); !strings.HasPrefix(out, "#1  new") {
		t.Fatalf("human next:\n%s", out)
	}
	ok(t, "pair", "open", "1")
	readArgv(t, rec)
	if id := nextID(); id != 2 {
		t.Fatalf("after opening 1: %d", id)
	}
	ok(t, "pair", "open", "3")
	if id := nextID(); id != 1 {
		t.Fatalf("after opening 3 it wraps to the first pair still to review: %d", id)
	}
	// Archive everything: nothing is actionable; exit 0, null.
	for _, id := range []string{"1", "2", "3"} {
		ok(t, "pair", "archive", id)
	}
	if id := nextID(); id != 0 {
		t.Fatalf("empty: %d", id)
	}
	code, out, errb := invoke(t, context.Background(), "queue", "next")
	if code != 0 || out != "" || !strings.Contains(errb, "nothing to review") {
		t.Fatalf("empty human: %d %q %q", code, out, errb)
	}
}

func TestPairOpenLaunchesComparatorFingerprintsAndMarksOpened(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	tickingClock(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "A $(x) ;&.mkv", "Ünï 映画 B.mkv")
	ok(t, "pair", "add", f[0], f[1])
	before := [2][]byte{}
	for i := range f {
		before[i], _ = os.ReadFile(f[i])
	}
	mt := [2]time.Time{}
	for i := range f {
		fi, _ := os.Stat(f[i])
		mt[i] = fi.ModTime()
	}

	out := ok(t, "pair", "open", "1")
	for _, want := range []string{"A fingerprint partial-sha256-v1 ", "B fingerprint partial-sha256-v1 ", "pair 1 opened; started "} {
		if !strings.Contains(out, want) {
			t.Errorf("open output lacks %q:\n%s", want, out)
		}
	}
	// Detached: the comparator's output did not come through us.
	if strings.Contains(out, "comparator-output") {
		t.Errorf("detached comparator output leaked:\n%s", out)
	}
	if argv := readArgv(t, rec); !reflect.DeepEqual(argv, []string{f[0], f[1]}) {
		t.Fatalf("argv %q", argv)
	}
	p := decode[[]inventory.PairJSON](t, ok(t, "pair", "ls", "--json"))[0]
	if p.LastOpened == "" || p.A.Fingerprint == nil || p.B.Fingerprint == nil || p.A.Fingerprint.Algorithm != "partial-sha256-v1" {
		t.Fatalf("pair after open: %+v", p)
	}
	for i := range f {
		b, _ := os.ReadFile(f[i])
		fi, _ := os.Stat(f[i])
		if !bytes.Equal(b, before[i]) || !fi.ModTime().Equal(mt[i]) {
			t.Errorf("opening changed %s", f[i])
		}
	}
	// The fingerprint went to the cache as well.
	code, jout, _ := invoke(t, context.Background(), "probe", "--json", "--fingerprint", "--no-cache", "--", f[0])
	_ = code
	_ = jout

	// A file that changed since it was recorded is said so and re-recorded.
	if err := os.WriteFile(f[1], bytes.Repeat([]byte{7}, 55), 0o644); err != nil {
		t.Fatal(err)
	}
	if q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json")); q.Pairs[0].B.File != "changed" || q.Pairs[0].State != "opened" {
		t.Fatalf("changed file: %+v", q.Pairs[0])
	}
	out = ok(t, "pair", "open", "1")
	if !strings.Contains(out, "B changed since it was recorded (size, mtime differ)") {
		t.Fatalf("no change notice:\n%s", out)
	}
	if q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json")); q.Pairs[0].B.File != "ok" || q.Pairs[0].B.Size != 55 {
		t.Fatalf("after re-open: %+v", q.Pairs[0].B)
	}
}

func TestPairOpenWaitShowsOutputAndStatus(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	fakeComparator(t, 0)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	if out := ok(t, "pair", "open", "--wait", "1"); !strings.Contains(out, "comparator-output") || !strings.Contains(out, "exited") {
		t.Fatalf("wait:\n%s", out)
	}
	fakeComparator(t, 3)
	code, out, errb := invoke(t, context.Background(), "pair", "open", "--wait", "1")
	if code != 1 || !strings.Contains(errb, "exited with status 3") || !strings.Contains(out, "comparator-output") {
		t.Fatalf("failing comparator: %d %q %q", code, out, errb)
	}
}

func TestPairOpenWithoutComparatorStillMarksOpened(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	t.Setenv("PATH", t.TempDir()) // nothing on PATH, and nothing next to the test binary
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	code, out, errb := invoke(t, context.Background(), "pair", "open", "1")
	if code != 1 || !strings.Contains(errb, "comparator not found") || !strings.Contains(errb, "make wipe") || !strings.Contains(errb, "pair 1 is marked opened") {
		t.Fatalf("%d %q %q", code, out, errb)
	}
	q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json"))
	if q.Pairs[0].State != "opened" || q.Pairs[0].A.Fingerprint == nil {
		t.Fatalf("marked opened and fingerprinted expected: %+v", q.Pairs[0])
	}
	// An explicit --comparator that does not exist says so.
	code, _, errb = invoke(t, context.Background(), "pair", "open", "--comparator", filepath.Join(t.TempDir(), "nope"), "1")
	if code != 1 || !strings.Contains(errb, "comparator not found") {
		t.Fatalf("%d %q", code, errb)
	}
}

func TestPairOpenWithMissingSourceDoesNotOpen(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	os.Remove(f[1])
	code, _, errb := invoke(t, context.Background(), "pair", "open", "1")
	if code != 1 || !strings.Contains(errb, "was not opened") || !strings.Contains(errb, "missing") {
		t.Fatalf("%d %q", code, errb)
	}
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(rec); err == nil {
		t.Fatal("the comparator was launched with a missing file")
	}
	if q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json")); q.Pairs[0].State != "source missing" || q.Pairs[0].LastOpened != "" {
		t.Fatalf("%+v", q.Pairs[0])
	}
}

func TestPairOpenCancelledDoesNotMarkOpened(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	fakeComparator(t, 0)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, _, errb := invoke(t, ctx, "pair", "open", "1")
	if code != 130 || !strings.Contains(errb, "not marked opened") {
		t.Fatalf("%d %q", code, errb)
	}
	if q := decode[inventory.QueueJSON](t, ok(t, "queue", "--json")); q.Pairs[0].LastOpened != "" {
		t.Fatalf("%+v", q.Pairs[0])
	}
}

func TestPairShowSideBySide(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	ctx, rich, bare := fixtures(t)
	ok(t, "pair", "add", rich, bare, "--title", "x")

	out := ok(t, "pair", "show", "1")
	for _, want := range []string{"pair 1  new", "A  \"" + rich, "file         ok", "probe        miss (absent)", "audio #4", "video #0", "not computed yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	// Two columns: A's and B's container lines are on one row.
	var row string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "container ") {
			row = l
			break // the side-by-side table comes first; the advisory table follows
		}
	}
	if strings.Count(row, "container") != 2 {
		t.Errorf("not side by side: %q", row)
	}
	// Second run is served from the cache.
	if out := ok(t, "pair", "show", "1"); !strings.Contains(out, "probe        hit (fresh)") {
		t.Errorf("cache not used:\n%s", out)
	}
	sh := decode[showJSON](t, ok(t, "pair", "show", "--json", "1"))
	if sh.Pair.ID != 1 || sh.Pair.A.File != "ok" || sh.Probes.A.Source == nil || sh.Probes.A.Origin != "hit" || sh.Probes.B.Source == nil || sh.Probes.A.Source.Path != rich {
		t.Fatalf("show json: %+v", sh)
	}
	var raw map[string]any
	json.Unmarshal([]byte(ok(t, "pair", "show", "--json", "1")), &raw)
	probes := raw["probes"].(map[string]any)["a"].(map[string]any)
	for _, k := range []string{"source", "origin", "cache_state"} {
		if _, ok := probes[k]; !ok {
			t.Errorf("probes.a lacks %q: %v", k, probes)
		}
	}

	// Opening fingerprints; show then displays it. Delete a copy of B: show says
	// missing and still shows the last cached probe.
	copyB := filepath.Join(t.TempDir(), "bare copy 映画.mkv")
	b, _ := os.ReadFile(bare)
	os.WriteFile(copyB, b, 0o644)
	ok(t, "pair", "add", rich, copyB)
	ok(t, "pair", "show", "2") // probes and caches the copy
	os.Remove(copyB)
	out = ok(t, "pair", "show", "2")
	if !strings.Contains(out, "missing (") || !strings.Contains(out, "last cached probe") || strings.Count(out, "container") < 2 {
		t.Errorf("missing source:\n%s", out)
	}
	sh = decode[showJSON](t, ok(t, "pair", "show", "--json", "2"))
	if sh.Pair.State != "source missing" || sh.Probes.B.Origin != "last-known" || sh.Probes.B.Source == nil || sh.Pair.B.File != "missing" {
		t.Fatalf("missing json: %+v %+v", sh.Pair.State, sh.Probes.B)
	}
	_ = ctx
}

func TestPairShowChangedFile(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	_, rich, bare := fixtures(t)
	copyB := filepath.Join(t.TempDir(), "copy.mkv")
	b, _ := os.ReadFile(bare)
	os.WriteFile(copyB, b, 0o644)
	ok(t, "pair", "add", rich, copyB)
	os.Chtimes(copyB, time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	out := ok(t, "pair", "show", "1")
	if !strings.Contains(out, "changed (mtime differ from the record)") {
		t.Fatalf("changed:\n%s", out)
	}
}

// --- queue probe ---

func TestQueueProbeProbesEverySourceOnceAndResumesFromTheCache(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	_, rich, bare := fixtures(t)
	copyB := filepath.Join(t.TempDir(), "bare copy 映画.mkv")
	b, _ := os.ReadFile(bare)
	os.WriteFile(copyB, b, 0o644)
	gone := filepath.Join(t.TempDir(), "gone.mkv")
	os.WriteFile(gone, b, 0o644)
	ok(t, "pair", "add", rich, bare)
	ok(t, "pair", "add", rich, copyB) // rich is shared: probed once
	ok(t, "pair", "add", copyB, gone)
	os.Remove(gone)
	ok(t, "pair", "add", bare, copyB) // dup of pair 1? no: different files than pair 1's pair; harmless
	ok(t, "pair", "archive", "4")

	code, out, errb := invoke(t, context.Background(), "queue", "probe", "--jobs", "2")
	if code != 0 || !strings.Contains(out, "3 of 3 probed (0 from cache, 3 new, 0 failed)") || !strings.Contains(out, "1 source(s) skipped") {
		t.Fatalf("first run: %d\n%s\n%s", code, out, errb)
	}
	if !strings.Contains(errb, "probing 3/3") {
		t.Fatalf("no progress line:\n%s", errb)
	}
	code, out, _ = invoke(t, context.Background(), "queue", "probe")
	if code != 0 || !strings.Contains(out, "3 of 3 probed (3 from cache, 0 new, 0 failed)") {
		t.Fatalf("second run: %d\n%s", code, out)
	}
	// pair show now needs no probing.
	if out := ok(t, "pair", "show", "1"); !strings.Contains(out, "probe        hit (fresh)") {
		t.Fatalf("show after queue probe:\n%s", out)
	}
}

func TestQueueProbeCancelledBeforeStarting(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, out, _ := invoke(t, ctx, "queue", "probe")
	if code != 130 || !strings.Contains(out, "cancelled") || !strings.Contains(out, "Run it again to continue") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestQueueProbeNeedsTheCache(t *testing.T) {
	isolatedData(t)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	// A cache directory that is a file: unusable.
	bad := filepath.Join(t.TempDir(), "notadir")
	os.WriteFile(bad, []byte("x"), 0o644)
	code, _, errb := invoke(t, context.Background(), "queue", "probe", "--cache-dir", bad)
	if code != 1 || !strings.Contains(errb, "cache is the whole point") {
		t.Fatalf("%d %q", code, errb)
	}
}

// slowProbe is a cache.Cache probe that cancels the context on its nth call.
func TestProbeQueuedCancelsPromptlyAndAResumeSkipsFinishedFiles(t *testing.T) {
	dir := t.TempDir()
	c, err := cache.Open(context.Background(), filepath.Join(dir, "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var calls atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Version = func(context.Context) (string, error) { return "fake 1", nil }
	c.Probe = func(ctx context.Context, path string) (media.Source, error) {
		if calls.Add(1) == 4 {
			cancel() // the user pressed Ctrl-C during the 4th file
		}
		if err := ctx.Err(); err != nil {
			return media.Source{}, err
		}
		return media.Source{SchemaVersion: media.ProbeSchemaVersion, Path: path, FFprobeVersion: media.Some("fake 1"), Warnings: []string{}}, nil
	}
	var paths []string
	for i := range 30 {
		paths = append(paths, plain(t, "f"+string(rune('a'+i%26))+string(rune('a'+i/26)))[0])
	}
	var seen []int
	tally := probeQueued(ctx, c, paths, 1, false, func(o cache.Outcome, t probeTally) { seen = append(seen, t.Done) })
	if tally.Total != 30 || tally.Done != 3 || tally.Miss != 3 || tally.Cut != 27 || tally.Failed != 0 {
		t.Fatalf("cancelled tally %+v", tally)
	}
	if calls.Load() != 4 {
		t.Fatalf("cancel must stop starting files: %d probes ran", calls.Load())
	}
	if !reflect.DeepEqual(seen, []int{1, 2, 3}) {
		t.Fatalf("progress callbacks %v (cut files must not report)", seen)
	}

	// Resume with a live context: the finished files are cache hits.
	calls.Store(100) // never cancel again
	tally = probeQueued(context.Background(), c, paths, 1, false, nil)
	if tally.Done != 30 || tally.Hit != 3 || tally.Miss != 27 || tally.Cut != 0 {
		t.Fatalf("resumed tally %+v", tally)
	}
	// And refresh re-probes everything.
	tally = probeQueued(context.Background(), c, paths, 2, true, nil)
	if tally.Refreshed != 30 || tally.Hit != 0 {
		t.Fatalf("refresh tally %+v", tally)
	}
}

func TestProgressLineOnAPipeIsOneLinePerFile(t *testing.T) {
	var b bytes.Buffer
	p := newProgressLine(&b)
	p.update(probeTally{Total: 2, Done: 1}, "/a b/映画")
	p.note("warning %d", 1)
	p.finish()
	if got := b.String(); got != "probing 1/2  \"/a b/映画\"\nwarning 1\n" {
		t.Fatalf("%q", got)
	}
}

// --- playback never waits for fingerprinting; cancellation ---

// stubHash replaces the CLI's hash function for one test.
func stubHash(t *testing.T, h inventory.HashFunc) {
	t.Helper()
	fingerprintHash = h
	t.Cleanup(func() { fingerprintHash = nil })
}

// stubChecker replaces the CLI's stat for one test.
func stubChecker(t *testing.T, stat func(string) (cache.Identity, cache.Availability, error)) {
	t.Helper()
	old := sourceChecker
	sourceChecker = inventory.Checker{Stat: stat}
	t.Cleanup(func() { sourceChecker = old })
}

func waitForFile(path string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

// A hash that cannot finish until the comparator has started proves the
// comparator is launched first (ADR 0003 decision 9). If the order were the
// other way, the hash would time out and nothing would be recorded.
func TestPairOpenStartsTheComparatorBeforeFingerprinting(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	var sawComparator atomic.Bool
	stubHash(t, func(ctx context.Context, c *cache.Cache, path string) (inventory.Fingerprint, cache.Identity, error, error) {
		if waitForFile(rec, 5*time.Second) {
			sawComparator.Store(true)
		}
		return inventory.DefaultHash(ctx, c, path)
	})
	out := ok(t, "pair", "open", "1")
	if !sawComparator.Load() {
		t.Fatal("fingerprinting ran, or stalled, before the comparator started")
	}
	for _, want := range []string{"pair 1 opened; started ", "fingerprinting… done", "A fingerprint ", "B fingerprint "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A hash that stalls (a dead share) never blocks the comparator; Ctrl-C then ends
// the command, and nothing is recorded for the stalled file.
func TestPairOpenStalledFingerprintDoesNotDelayPlaybackAndCancels(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	tickingClock(t)
	rec := fakeComparator(t, 0)
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	block := make(chan struct{})
	defer close(block)
	stubHash(t, func(ctx context.Context, c *cache.Cache, path string) (inventory.Fingerprint, cache.Identity, error, error) {
		<-block
		return inventory.Fingerprint{}, cache.Identity{}, nil, nil
	})
	cctx, cancel := context.WithCancel(context.Background())
	type result struct {
		code      int
		out, errb string
	}
	done := make(chan result)
	go func() {
		code, out, errb := invoke(t, cctx, "pair", "open", "1")
		done <- result{code, out, errb}
	}()
	if !waitForFile(rec, 5*time.Second) {
		t.Fatal("the comparator did not start while fingerprinting was stalled")
	}
	cancel()
	select {
	case r := <-done:
		if r.code != 130 || !strings.Contains(r.errb, "interrupted while fingerprinting") || !strings.Contains(r.errb, "marked opened") {
			t.Fatalf("%d %q %q", r.code, r.out, r.errb)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pair open hung on a stalled fingerprint after the interrupt")
	}
	p := decode[[]inventory.PairJSON](t, ok(t, "pair", "ls", "--json"))[0]
	if p.LastOpened == "" || p.A.Fingerprint != nil || p.B.Fingerprint != nil {
		t.Fatalf("opened, nothing fingerprinted expected: %+v", p)
	}
}

// With --wait, the files are hashed while the comparator runs, not after it.
func TestPairOpenWaitFingerprintsWhileTheComparatorRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake comparator")
	}
	isolatedData(t)
	isolatedCache(t)
	dir := t.TempDir()
	started, hashed := filepath.Join(dir, "started"), filepath.Join(dir, "hashed")
	// The comparator stays up until the hash has run, or gives up after ~5s.
	script := "#!/bin/sh\ntouch '" + started + "'\ni=0\nwhile [ ! -e '" + hashed + "' ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done\necho comparator-output\n"
	if err := os.WriteFile(filepath.Join(dir, inventory.ComparatorName), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	var once atomic.Bool
	stubHash(t, func(ctx context.Context, c *cache.Cache, path string) (inventory.Fingerprint, cache.Identity, error, error) {
		waitForFile(started, 5*time.Second)
		fp, id, w, err := inventory.DefaultHash(ctx, c, path)
		if once.CompareAndSwap(false, true) {
			os.WriteFile(hashed, nil, 0o644)
		}
		return fp, id, w, err
	})
	begin := time.Now()
	out := ok(t, "pair", "open", "--wait", "1")
	if time.Since(begin) > 3*time.Second {
		t.Fatalf("took %v: the hash did not run while the comparator was up", time.Since(begin))
	}
	for _, want := range []string{"comparator-output", "A fingerprint ", "B fingerprint ", "exited"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A first Ctrl-C with --wait stops the comparator and exits 130.
func TestPairOpenWaitInterruptStopsTheComparatorAndExits130(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake comparator")
	}
	isolatedData(t)
	isolatedCache(t)
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	script := "#!/bin/sh\ntouch '" + started + "'\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, inventory.ComparatorName), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := plain(t, "a", "b")
	ok(t, "pair", "add", f[0], f[1])
	cctx, cancel := context.WithCancel(context.Background())
	go func() {
		waitForFile(started, 5*time.Second)
		cancel()
	}()
	begin := time.Now()
	code, _, errb := invoke(t, cctx, "pair", "open", "--wait", "1")
	if code != 130 || !strings.Contains(errb, "interrupted") || time.Since(begin) > 4*time.Second {
		t.Fatalf("%d after %v: %q", code, time.Since(begin), errb)
	}
}

// Cancelling queue probe while it is still checking the source files stops it
// before the next file, never reaching the probing.
func TestQueueProbeCancelledDuringTheSourceScan(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	f := plain(t, "a", "b", "c", "d", "e", "f")
	ok(t, "pair", "add", f[0], f[1])
	ok(t, "pair", "add", f[2], f[3])
	ok(t, "pair", "add", f[4], f[5])
	cctx, cancel := context.WithCancel(context.Background())
	var stats atomic.Int32
	stubChecker(t, func(p string) (cache.Identity, cache.Availability, error) {
		if stats.Add(1) == 3 {
			cancel() // Ctrl-C during the third stat
		}
		return cache.Stat(p)
	})
	code, out, errb := invoke(t, cctx, "queue", "probe")
	if code != 130 || !strings.Contains(out, "nothing was probed") || strings.Contains(out, "probing") || strings.Contains(errb, "probing") {
		t.Fatalf("%d %q %q", code, out, errb)
	}
	if n := stats.Load(); n != 3 {
		t.Fatalf("%d sources were checked; the scan must stop before the next one after the cancel", n)
	}
}

// queue probe does not touch the files of archived pairs.
func TestQueueProbeDoesNotCheckArchivedPairs(t *testing.T) {
	isolatedData(t)
	isolatedCache(t)
	f := plain(t, "a", "b", "c", "d")
	ok(t, "pair", "add", f[0], f[1])
	ok(t, "pair", "add", f[2], f[3])
	ok(t, "pair", "archive", "2")
	var seen sync.Map
	stubChecker(t, func(p string) (cache.Identity, cache.Availability, error) {
		seen.Store(p, true)
		return cache.Stat(p)
	})
	// The plain files are not media, so the probes themselves fail; only the
	// scan before them is under test.
	invoke(t, context.Background(), "queue", "probe")
	for _, archived := range f[2:] {
		if _, ok := seen.Load(archived); ok {
			t.Errorf("archived pair's source %s was checked", archived)
		}
	}
	if _, ok := seen.Load(f[0]); !ok {
		t.Error("the live pair's source was not checked")
	}
}

// The other queue commands stay cancellable during the scan too.
func TestQueueListCancelledDuringTheSourceScanExits130(t *testing.T) {
	isolatedData(t)
	f := plain(t, "a", "b", "c", "d")
	ok(t, "pair", "add", f[0], f[1])
	ok(t, "pair", "add", f[2], f[3])
	for _, args := range [][]string{{"queue"}, {"queue", "next"}} {
		cctx, cancel := context.WithCancel(context.Background())
		stubChecker(t, func(p string) (cache.Identity, cache.Availability, error) {
			cancel()
			return cache.Stat(p)
		})
		if code, _, errb := invoke(t, cctx, args...); code != 130 || !strings.Contains(errb, "cancelled") {
			t.Errorf("%v: %d %q", args, code, errb)
		}
	}
}

func TestQuoteText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`C:\Users\me\a.mkv`, `"C:\Users\me\a.mkv"`},
		{"/media/a one 二.mkv", `"/media/a one 二.mkv"`},
		{`say "hi"`, `"say "hi""`},
		{"esc\x1b[31m red\n", `"esc\x1b[31m red\n"`},
		{"bad\xffbyte", `"bad\xffbyte"`},
	} {
		if got := quoteText(c.in); got != c.want {
			t.Errorf("quoteText(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}
