// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func drawable(t *testing.T, s string) {
	t.Helper()
	if len(s) > noticeMax {
		t.Errorf("%q is %d glyphs, the strip fits %d", s, len(s), noticeMax)
	}
	for _, r := range s {
		if !strings.ContainsRune(statusGlyphSet, r) {
			t.Errorf("%q: the status strip cannot draw %q", s, r)
		}
	}
}

func TestTimingStateLinesAreDrawable(t *testing.T) {
	now := time.Unix(1000, 0)
	odd := &sampledSource{Advertised: 500. / 21, Grid: timeline.Grid{Rate: 23.986, Constant: true, Origin: 0, End: 7200}}
	dropped := &sampledSource{Advertised: ntscRate(), Grid: timeline.Grid{Rate: ntscRate(), Constant: true, End: 7200, Dropped: 20, Exceptions: []timeline.Exception{{At: 240.5, Missing: 1}}, ExceptionCount: 20, Full: true}}
	variable := &sampledSource{Advertised: 25, Grid: timeline.Grid{Rate: 24.5, Constant: false}}
	cases := map[string]timingState{
		"checking":     {phaseStart: now.Add(-3 * time.Second)},
		"scan-running": {sampled: [2]*sampledSource{odd, dropped}, fullPhase: fullRunning, fullSide: 1, phaseStart: now.Add(-42 * time.Second)},
		"scan-failed":  {sampled: [2]*sampledSource{odd, dropped}, fullPhase: fullFailed},
		"no-scan":      {sampled: [2]*sampledSource{odd, variable}, fullPhase: fullOff},
		"unavailable":  {sampledFailed: [2]bool{true, true}, fullPhase: fullFailed},
		"unthrottled":  {sampled: [2]*sampledSource{odd, dropped}, fullPhase: fullRunning, unthrottled: true},
		"fallback":     {sampledFailed: [2]bool{true, false}, sampled: [2]*sampledSource{nil, odd}, fullPhase: fullRunning},
	}
	for name, ts := range cases {
		t.Run(name, func(t *testing.T) {
			for _, l := range ts.lines(now) {
				drawable(t, l)
			}
		})
	}
	ts := cases["scan-running"]
	lines := ts.lines(now)
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "FULL SCAN (B) 42 S") || !strings.Contains(strings.Join(lines, "|"), "A ODD RATE 23.986 (LABEL 23.81)") || !strings.Contains(strings.Join(lines, "|"), "B DROPPED PICTURES: 20 - FIRST AT 240 S") {
		t.Fatalf("%q", lines)
	}
	if ts.verified() != "UNVERIFIED" {
		t.Fatal(ts.verified())
	}
	done := timingState{sampled: ts.sampled, fullPhase: fullDone}
	if done.verified() != "" || done.progress(now) != "" {
		t.Fatalf("a finished scan says nothing: %q %q", done.verified(), done.progress(now))
	}
	off := cases["no-scan"]
	if off.verified() != "SAMPLED" {
		t.Fatal(off.verified())
	}
	// The label of a variable file is reported.
	if w := off.warnings(); len(w) != 2 || !strings.Contains(w[1], "TIMING VARIABLE") {
		t.Fatalf("%q", w)
	}
}

func TestTimingStateReadiness(t *testing.T) {
	var ts timingState
	if ts.samplingDone() || ts.sampledBoth() {
		t.Fatal("nothing measured yet")
	}
	g := &sampledSource{Grid: timeline.Grid{Rate: 24, Constant: true}}
	ts.sampled[0] = g
	ts.sampledFailed[1] = true
	if !ts.samplingDone() || ts.sampledBoth() {
		t.Fatal("one side failed: done, but anchored sync stays off")
	}
	ts.sampledFailed[1] = false
	ts.sampled[1] = g
	if !ts.sampledBoth() {
		t.Fatal("both measured")
	}
	// The full scan's grid replaces the sampled one.
	full := timeline.Grid{Rate: 24, Full: true, Pictures: 100}
	ts.full[0] = &full
	if got, _ := ts.grid(0); got.Pictures != 100 {
		t.Fatal("full grid must win")
	}
	if got, _ := ts.grid(1); got.Pictures != 0 {
		t.Fatal("sampled grid for the side without a full scan")
	}
	if got := rotate([]string{"a", "b"}, time.Unix(0, 0)); got != "a" {
		t.Fatal(got)
	}
	if got := rotate([]string{"a", "b"}, time.Unix(3, 0)); got != "b" {
		t.Fatal(got)
	}
	if rotate(nil, time.Now()) != "" {
		t.Fatal("no lines, no line")
	}
}

// memStore is a TimingStore in memory, for the job tests.
type memStore struct {
	mu      sync.Mutex
	records map[string][]byte
	loads   atomic.Int32
}

func (m *memStore) Entry(_ context.Context, path string) (TimingEntry, error) {
	return memEntry{m, filepath.Base(path)}, nil
}

func (m *memStore) Pair(_ context.Context, paths [2]string) (TimingEntry, error) {
	return memEntry{m, filepath.Base(paths[0]) + "+" + filepath.Base(paths[1])}, nil
}

type memEntry struct {
	m   *memStore
	key string
}

func (e memEntry) Load(level int) ([]byte, bool) {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	e.m.loads.Add(1)
	b, ok := e.m.records[e.key+string(rune('0'+level))]
	return b, ok
}
func (e memEntry) Save(level int, p []byte) error {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if e.m.records == nil {
		e.m.records = map[string][]byte{}
	}
	e.m.records[e.key+string(rune('0'+level))] = p
	return nil
}

func runJob(t *testing.T, paths [2]string, store TimingStore, noFull bool) (samples [2]sampledMsg, full *indexed) {
	t.Helper()
	sc := make(chan sampledMsg, 2)
	fc := make(chan indexed, 1)
	var side atomic.Int32
	j := &timingJob{paths: paths, store: store, probe: runFFprobe, noFull: noFull, side: &side, samples: sc, full: fc}
	j.run(context.Background())
	for range 2 {
		m := <-sc
		samples[m.side] = m
	}
	select {
	case r := <-fc:
		full = &r
	default:
	}
	return
}

func TestTimingJobSampledThenFullAndCache(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, e := exec.LookPath(tool); e != nil {
			t.Skip(tool + " unavailable")
		}
	}
	dir := t.TempDir()
	a, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 160, Height: 90, FPSNum: 24, FPSDen: 1, Frames: 1680}, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 160, Height: 90, FPSNum: 25, FPSDen: 1, Frames: 1750}, dir)
	if err != nil {
		t.Fatal(err)
	}
	store := &memStore{}
	s, full := runJob(t, [2]string{a, b}, store, false)
	if s[0].err != nil || s[1].err != nil || s[0].s.Cached || s[0].s.Grid.Rate != 24 || s[1].s.Grid.Rate != 25 {
		t.Fatalf("sampled: %+v %+v", s[0], s[1])
	}
	if full == nil || full.err != nil || full.grids[0].Pictures != 1680 || full.grids[1].Pictures != 1750 || !full.grids[0].Full {
		t.Fatalf("full: %+v", full)
	}
	// Both levels are stored, and compactly.
	for key, payload := range store.records {
		if len(payload) > 400 {
			t.Errorf("%s: %d bytes for a regular file", key, len(payload))
		}
		var r timingRecord
		if err := json.Unmarshal(payload, &r); err != nil || r.Grid.Rate <= 0 {
			t.Errorf("%s: %v %+v", key, err, r)
		}
	}
	if len(store.records) != 4 {
		t.Fatalf("%d records, want a sampled and a full one per file", len(store.records))
	}
	// A second run reads nothing from the files for the sampled answer, and the
	// full-scan record is the better one.
	s, full = runJob(t, [2]string{a, b}, store, true)
	if full != nil {
		t.Fatal("no full scan was asked for")
	}
	if !s[0].s.Cached || !s[0].s.Grid.Full || s[0].s.Grid.Pictures != 1680 {
		t.Fatalf("cached: %+v", s[0].s)
	}
	// A pair naming one file twice reads it once and answers for both sides.
	s, full = runJob(t, [2]string{a, a}, &memStore{}, false)
	if s[0].err != nil || s[1].err != nil || s[1].s.Grid.Rate != 24 || full == nil || full.grids[1].Pictures != 1680 {
		t.Fatalf("same file twice: %+v %+v", s, full)
	}
}

func TestTimingJobFailureIsReported(t *testing.T) {
	s, full := runJob(t, [2]string{"/nonexistent/a.mkv", "/nonexistent/b.mkv"}, nil, false)
	if s[0].err == nil || s[1].err == nil {
		t.Fatal("a missing file must report a sampled failure")
	}
	if full == nil || full.err == nil {
		t.Fatalf("and a failed full scan: %+v", full)
	}
}

func TestCacheTimingsAdapter(t *testing.T) {
	dir := t.TempDir()
	c, err := cache.Open(context.Background(), filepath.Join(dir, "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	media := filepath.Join(dir, "f.mkv")
	if err := writeFileForTest(media, "bytes of a movie"); err != nil {
		t.Fatal(err)
	}
	store := NewCacheTimings(c)
	e, err := store.Entry(context.Background(), media)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loadRecord(e, levelSampled); ok {
		t.Fatal("empty")
	}
	rec := timingRecord{Grid: timeline.Grid{Rate: ntscRate(), Constant: true, Windows: 11}, Advertised: ntscRate()}
	if err := saveRecord(e, levelSampled, rec); err != nil {
		t.Fatal(err)
	}
	e2, _ := store.Entry(context.Background(), media)
	got, ok := loadRecord(e2, levelSampled)
	if !ok || got.Grid.Rate != ntscRate() || got.Grid.Windows != 11 {
		t.Fatalf("%+v %v", got, ok)
	}
	if _, ok := loadRecord(e2, levelFull); ok {
		t.Fatal("levels are separate")
	}
	if _, err := store.Entry(context.Background(), media+".gone"); err == nil {
		t.Fatal("a file that is not there has no key")
	}
}

func writeFileForTest(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }

// After the full scan installs, the rate interactive sync uses for a file with a
// whole-picture gap or a long first interval comes from the gap-aware grid, not
// from DetectRate (which numbers packets one after another and calls such a file
// variable).
func TestNativeRateAfterFullScanForGapAndLateStart(t *testing.T) {
	cases := map[string]func(i int, t float64) (float64, bool){
		"gap":        func(i int, t float64) (float64, bool) { return t, i == 1000 },
		"late-start": func(i int, t float64) (float64, bool) { return t, i == 1 || i == 2 },
		"clean":      nil,
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			tl := buildTimeline(t, reel(1680, 24, edit))
			rate, constant := timeline.DetectRate(tl)
			if name != "clean" && constant {
				t.Fatalf("premise: DetectRate calls a %s file variable (got %.5f constant=%v)", name, rate, constant)
			}
			g := timeline.Summarize(tl)
			got, ok := nativeRate(g, rate, constant)
			if !ok || got != 24 {
				t.Fatalf("native rate %.6f constant=%v, want 24 constant", got, ok)
			}
		})
	}
	// A file that really is variable stays variable.
	pts := reel(1680, 24, func(i int, t float64) (float64, bool) { return t + .015*math.Sin(float64(i)*1.7), false })
	tl := buildTimeline(t, pts)
	r, c := timeline.DetectRate(tl)
	if _, ok := nativeRate(timeline.Summarize(tl), r, c); ok {
		t.Fatal("jittered file must stay non-constant")
	}
	// No usable grid: DetectRate's answer stands.
	if r, c := nativeRate(timeline.Grid{}, 25, true); r != 25 || !c {
		t.Fatal(r, c)
	}
}

func buildTimeline(t *testing.T, pts []float64) timeline.Timeline {
	t.Helper()
	tl, err := timeline.New(pts, pts[len(pts)-1]+1.0/24)
	if err != nil {
		t.Fatal(err)
	}
	return tl
}
