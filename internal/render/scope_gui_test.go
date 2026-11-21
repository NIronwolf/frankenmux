// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Scoped alignments in the app (ADR 0004, issue 67). There is no UI to create a
// scoped alignment yet, so the tests install one through Options.FrameAlignment,
// exactly as the command line installs an unscoped one. The fixtures are the 23.976
// fps base clip against a copy of itself (same burned-in picture IDs), so the
// expected B picture is known without any timestamp arithmetic: A picture n maps
// to B picture n, inside the Range [scopedFirst, scopedLast]; outside it B holds
// the mapped picture of the nearest endpoint.
//
// All tier only (FRANKENMUX_GUI_SYNC=all): they cover sync-algorithm behavior in
// internal/sync and its consumers. They check the pictures composed into the
// backbuffer and the controls' landings; they are not display or color tests.
const (
	scopedFirst = 96  // First matched picture, A start 4.004 s.
	scopedLast  = 192 // Last matched picture, A start 8.008 s.
)

func scopedStart(n int) float64 { return float64(n) * 1001 / 24000 }

func scopedRange() timeline.Range {
	return timeline.Range{scopedStart(scopedFirst), scopedStart(scopedLast)}
}

// scopedClamp is the B picture a scoped alignment shows for A picture n.
func scopedClamp(n int) int { return max(scopedFirst, min(scopedLast, n)) }

// statusLog collects the status strip's text through the statusHook seam.
type statusLog struct {
	mu   sync.Mutex
	list []string
}

func (l *statusLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = append(l.list, s)
}

// mark is a position in the log, for since.
func (l *statusLog) mark() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.list)
}

// last is the status text on the strip now: the hook fires only when it changes.
func (l *statusLog) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.list) == 0 {
		return ""
	}
	return l.list[len(l.list)-1]
}

func (l *statusLog) since(mark int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.list[mark:]...)
}

func anyContains(list []string, sub string) bool {
	for _, s := range list {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// TestScopedAlignmentInApp plays and seeks across both edges of a Range and checks
// what B shows and does:
//   - outside the Range B holds the mapped picture of the nearest endpoint (the
//     first matched picture before it, the last after it), whatever it decoded;
//   - resuming play outside the Range does not release B into the outside state;
//   - when A enters the Range B resumes with the mapping, when A leaves it B holds
//     the mapped last picture;
//   - the strip says NO MATCH OUTSIDE ALIGNED RANGE outside, and not inside;
//   - a seek into the Range lands the mapped pair.
//
// "ordinal" is a scoped cadence alignment, "timestamp" a scoped timestamp offset
// against a copy whose timestamps are one second later.
func TestScopedAlignmentInApp(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	a := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	shifted := syncTranscode(t, "shift1s-"+strings.TrimSuffix(filepath.Base(a), ".mkv"), "-i", a, "-vf", "settb=1/1000,setpts=PTS+1000", "-fps_mode", "passthrough", "-enc_time_base", "1:1000", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-crf", "10", "-c:a", "copy")
	for _, c := range []struct {
		name string
		b    string
		fa   *timeline.FrameAlignment
	}{
		{"ordinal", a, &timeline.FrameAlignment{FPS: 24000.0 / 1001, Anchors: [2]float64{scopedStart(scopedFirst), scopedStart(scopedFirst)}, Range: scopedRange()}},
		{"timestamp", shifted, &timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{scopedStart(scopedFirst), scopedStart(scopedFirst) + 1}, Range: scopedRange()}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var log statusLog
			statusHook = log.add
			defer func() { statusHook = nil }()
			o := Options{Paths: [2]string{a, c.b}, IdentityCorrespondence: true, FrameAlignment: c.fa, IndexDelay: 0}
			runAnchorExercise(t, o, func(r anchorRig) error { return scopedCrossing(r, &log) })
		})
	}
}

// sample services the loop once and returns the composed pair: one service step and
// one present per sample, so the sampling rate follows the swap interval instead of
// being slowed by a drive loop that presents several times (at interval 1 each
// present can wait a refresh).
func (r anchorRig) sample() ([2]int, error) {
	if e := r.service(); e != nil {
		return [2]int{}, e
	}
	time.Sleep(time.Millisecond)
	return r.ids(), nil
}

func scopedCrossing(r anchorRig, log *statusLog) error {
	// Start of the file, as the anchor exercises do: the picture a window shows
	// straight after startup is not part of what is under test (a first landing can
	// be a picture late on some platforms). A is on picture 0, before the Range; B
	// is on the first matched picture.
	if ids, e := r.jump(0); e != nil || ids[0] != 0 || ids[1] != scopedFirst {
		return fmt.Errorf("start: composed %v (%v), want A 0 with B holding %d", ids, e, scopedFirst)
	}
	if !anyContains(log.since(0), "NO MATCH OUTSIDE ALIGNED RANGE") {
		return fmt.Errorf("start: the strip never said NO MATCH OUTSIDE ALIGNED RANGE: %q", log.since(0))
	}

	// A seek to 3.0 s lands A before the Range (picture 72) and B on the hold.
	if ids, e := r.jump(1); e != nil || ids[0] < 60 || ids[0] >= scopedFirst || ids[1] != scopedFirst {
		return fmt.Errorf("seek before the range: composed %v (%v), want A before %d and B %d", ids, e, scopedFirst, scopedFirst)
	}

	// Resume. B must not be released into the outside state: A plays, B stays paused.
	if e := r.dispatch(32, 0); e != nil {
		return e
	}
	if a, b := r.cs[0].get("pause"), r.cs[1].get("pause"); a != "no" || b != "yes" {
		return fmt.Errorf("resumed outside the range: A pause=%s B pause=%s, want A playing and B held", a, b)
	}

	// Play across both edges. Every sample is the composed pair; whatever B's decoder
	// offers, the pair is B = clamp(A) to the mapped first and last pictures.
	var before, inside, after, entered, left int
	var insideStatus []string // The strip's text at every sample well inside the Range.
	deadline := time.Now().Add(14 * time.Second)
	for time.Now().Before(deadline) {
		ids, e := r.sample()
		if e != nil {
			return e
		}
		if want := scopedClamp(ids[0]); ids[1] != want {
			return fmt.Errorf("playing: composed A %d, B %d; B must show %d", ids[0], ids[1], want)
		}
		switch {
		case ids[0] < scopedFirst:
			before++
		case ids[0] <= scopedLast:
			inside++
			if ids[0] > scopedFirst+30 && ids[0] < scopedLast-30 {
				// Well inside, past the re-engagement repair. The strip's current text
				// is what a viewer sees at this sample; a stale outside label shows here.
				insideStatus = append(insideStatus, log.last())
			}
		default:
			after++
			if ids[0] > scopedLast+3 && left == 0 {
				left = 1
			}
		}
		if inside > 0 && entered == 0 {
			entered = 1
		}
		// Past the far edge long enough, and sampled enough times to say so: a slow
		// loop can take only a few samples to cover this stretch of A's time.
		if left == 1 && ids[0] > scopedLast+40 && after >= 5 {
			break
		}
	}
	// The thresholds are sample counts, which follow the swap interval and, on Windows,
	// can be a handful over the one second of A's time before the Range while B is
	// held (the seek above already put A before the Range); the property is checked
	// at every sample.
	if before < 1 || inside < 5 || after < 5 || entered == 0 || left == 0 {
		return fmt.Errorf("the playback did not cross both edges: samples before %d, inside %d, after %d", before, inside, after)
	}
	// Past the Range B is held, not playing.
	if b := r.cs[1].get("pause"); b != "yes" {
		return fmt.Errorf("A is past the range: B pause=%s, want held", b)
	}
	if len(insideStatus) < 5 {
		return fmt.Errorf("status reason: only %d samples were taken well inside the range", len(insideStatus))
	}
	for _, text := range insideStatus {
		if !strings.Contains(text, "A PTS") || strings.Contains(text, "OUTSIDE ALIGNED RANGE") {
			return fmt.Errorf("status reason: the strip inside the range reads %q", text)
		}
	}
	if !anyContains(log.since(0), "NO MATCH OUTSIDE ALIGNED RANGE") {
		return fmt.Errorf("status reason: the strip never said NO MATCH OUTSIDE ALIGNED RANGE")
	}

	// Pause: the pair stays the hold; then a seek back outside, before the Range.
	if e := r.dispatch(32, 0); e != nil {
		return e
	}
	if e := r.drive(200 * time.Millisecond); e != nil {
		return e
	}
	if ids := r.ids(); ids[1] != scopedLast || ids[0] <= scopedLast {
		return fmt.Errorf("paused after the range: composed %v, want B %d", ids, scopedLast)
	}
	if ids, e := r.jump(0); e != nil || ids[0] != 0 || ids[1] != scopedFirst {
		return fmt.Errorf("seek to the start: composed %v (%v), want A 0 and B %d", ids, e, scopedFirst)
	}
	// A seek into the Range lands the mapped pair, paused.
	if ids, e := r.jump(2); e != nil || ids[0] < scopedFirst || ids[0] > scopedLast || ids[0] != ids[1] {
		return fmt.Errorf("seek into the range: composed %v (%v), want a matching pair inside [%d,%d]", ids, e, scopedFirst, scopedLast)
	}
	// The strip's text now is the one for this landing, drawn after the seek.
	if e := r.drive(100 * time.Millisecond); e != nil {
		return e
	}
	if text := log.last(); !strings.Contains(text, "A PTS") || strings.Contains(text, "OUTSIDE ALIGNED RANGE") {
		return fmt.Errorf("paused inside the range: the strip reads %q", text)
	}
	if ids, e := r.jump(0); e != nil || ids[1] != scopedFirst {
		return fmt.Errorf("back to the start: %v (%v)", ids, e)
	}
	return nil
}

// A manual anchor is an unscoped alignment: it replaces a scoped Range with the
// whole file instead of failing because the pair on screen is outside the Range.
func TestScopedAlignmentManualAnchorIsWholeFile(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	a := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	fa := &timeline.FrameAlignment{FPS: 24000.0 / 1001, Anchors: [2]float64{scopedStart(scopedFirst), scopedStart(scopedFirst)}, Range: scopedRange()}
	o := Options{Paths: [2]string{a, a}, IdentityCorrespondence: true, FrameAlignment: fa, IndexDelay: 0}
	runAnchorExercise(t, o, func(r anchorRig) error {
		// A is on picture 0 (outside), B on its hold (as in the anchor exercises, from
		// a seek to the start). Step B alone four pictures and A alone three, then set
		// the anchor: the pair on screen is the new relation.
		if ids, e := r.jump(0); e != nil || ids[0] != 0 || ids[1] != scopedFirst {
			return fmt.Errorf("start: composed %v (%v)", ids, e)
		}
		if e := r.step(1, 4); e != nil {
			return e
		}
		if e := r.step(0, 3); e != nil {
			return e
		}
		shown := r.ids()
		if shown != [2]int{3, scopedFirst + 4} {
			return fmt.Errorf("stepping: composed %v, want [3 %d]", shown, scopedFirst+4)
		}
		if e := r.press(keySetAnchor, 0); e != nil {
			return e
		}
		if !fa.Range.Whole() {
			return fmt.Errorf("manual anchor kept the range %v", fa.Range)
		}
		if got := fa.Anchors; math.Abs(got[0]-scopedStart(shown[0])) > .0011 || math.Abs(got[1]-scopedStart(shown[1])) > .0011 {
			return fmt.Errorf("anchors %v, want the pair on screen: A %.3f B %.3f", got, scopedStart(shown[0]), scopedStart(shown[1]))
		}
		return nil
	})
}

// Timed playback in the measurement harness: samples whose reference picture is
// outside the Range are "no matching frame" samples and nothing else. They are
// not scored as matches or mismatches, are not in the budget, and do not make the
// run fail; the samples inside the Range are scored as before. "ordinal" uses the
// identity oracle on the base clip; "mixed-timestamp" is a scoped timestamp offset
// on a 23.976 against a 25 fps pair, so the content-time budget gates playback.
// The mixed case scores presentation timing against content time (the budget
// verdict is part of Run's result), so its window is visible, like the "mixed" sync
// mode: a hidden window's swaps do not behave like a mapped window's, and a hidden
// run at swap interval 1 on Windows failed that verdict.
func TestScopedAlignmentMeasured(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	base := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	spec25 := syncBaseSpec()
	spec25.FPSNum, spec25.FPSDen = 25, 1
	pal := syncGenerate(t, "pal-"+specKey(spec25), spec25)
	for _, c := range []struct {
		name     string
		b        string
		identity bool
		fa       func() *timeline.FrameAlignment
	}{
		{"ordinal", base, true, func() *timeline.FrameAlignment {
			return &timeline.FrameAlignment{FPS: 24000.0 / 1001, Anchors: [2]float64{scopedStart(scopedFirst), scopedStart(scopedFirst)}, Range: scopedRange()}
		}},
		{"mixed-timestamp", pal, false, func() *timeline.FrameAlignment {
			// A picture 96 (4.004 s) pairs with B picture 100 (4.000 s).
			return &timeline.FrameAlignment{Kind: timeline.TimestampOffset, Anchors: [2]float64{scopedStart(scopedFirst), 4}, Range: scopedRange()}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			counts := map[string]measureCounts{}
			measureReportHook = func(phase string, m measureCounts) {
				mu.Lock()
				defer mu.Unlock()
				counts[phase] = m
			}
			defer func() { measureReportHook = nil }()
			o := Options{Paths: [2]string{base, c.b}, Measure: true, Visible: guiVisible(!c.identity), VSync: guiVSync(), Duration: 8, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
			o.IdentityCorrespondence = c.identity
			o.FrameAlignment = c.fa()
			if err := Run(o); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			play, ok := counts["play"]
			if !ok {
				t.Fatalf("no play phase reported: %v", counts)
			}
			// Playback runs from 2 s for 8 s: 2..10 s crosses both edges (4.004 s, 8.008 s).
			if play.NoMatch == 0 {
				t.Errorf("play: no outside-range samples counted as no matching frame: %+v", play)
			}
			if inside := play.Samples - play.NoMatch - play.Invalid - play.Mismatch; inside < 10 {
				t.Errorf("play: only %d samples were scored inside the range: %+v", inside, play)
			}
			if play.Invalid != 0 || play.Mismatch != 0 {
				t.Errorf("play: outside-range samples must not produce failures: %+v", play)
			}
			if c.identity && play.Budget != 0 {
				t.Errorf("play: the strict identity run reported budget samples: %+v", play)
			}
			if !c.identity {
				if play.Budget == 0 {
					t.Errorf("play: the mixed pair scored nothing inside the range: %+v", play)
				}
				if inside := play.Samples - play.NoMatch; play.Budget > inside {
					t.Errorf("play: budget has %d samples, more than the %d inside the range: outside samples reached the budget denominator: %+v", play.Budget, inside, play)
				} else if play.Budget < inside*95/100 {
					t.Errorf("play: budget has %d samples of the %d inside the range: inside samples were not scored: %+v", play.Budget, inside, play)
				}
			}
		})
	}
}

// A Range shorter than B's seek to re-enter it: A crosses the far edge while B's
// re-entry seek may still be running. B is released only after its seek has landed
// and A is judged again, so it is never left playing into the outside state; it
// ends on the mapped last picture, held. B is never on a picture outside the Range.
func TestScopedAlignmentShortRange(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	const first, last = scopedFirst, scopedFirst + 2 // Three pictures, 125 ms.
	a := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	fa := &timeline.FrameAlignment{FPS: 24000.0 / 1001, Anchors: [2]float64{scopedStart(first), scopedStart(first)}, Range: timeline.Range{scopedStart(first), scopedStart(last)}}
	o := Options{Paths: [2]string{a, a}, IdentityCorrespondence: true, FrameAlignment: fa, IndexDelay: 0}
	runAnchorExercise(t, o, func(r anchorRig) error {
		if ids, e := r.jump(1); e != nil || ids[0] >= first || ids[1] != first {
			return fmt.Errorf("seek before the range: composed %v (%v)", ids, e)
		}
		if e := r.dispatch(32, 0); e != nil {
			return e
		}
		var after int
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) && after < 5 {
			ids, e := r.sample()
			if e != nil {
				return e
			}
			if ids[1] < first || ids[1] > last {
				return fmt.Errorf("B shows %d (A %d), outside the mapped range [%d,%d]", ids[1], ids[0], first, last)
			}
			if ids[0] > last+10 {
				// Past the Range B is on the mapped last picture, or still being sent
				// back to it; it is never anywhere else, and never playing.
				after++
			}
		}
		if after < 5 {
			return fmt.Errorf("A did not get past the range (%d samples)", after)
		}
		if e := r.drive(500 * time.Millisecond); e != nil {
			return e
		}
		if ids := r.ids(); ids[1] != last || ids[0] <= last {
			return fmt.Errorf("past the range: composed %v, want B held on %d", ids, last)
		}
		if b := r.cs[1].get("pause"); b != "yes" {
			return fmt.Errorf("past the range: B pause=%s, want held", b)
		}
		return nil
	})
}

// The delayed-seek case, made deterministic: the re-entry seek is held outstanding
// through the reentryStall seam while A crosses the whole of a short Range and goes
// past it. B must stay paused on a hold picture (the first, or the last when the
// loop never saw A inside the Range) the whole time: never released on an
// unconfirmed landing, never playing against A. Once the seek is allowed
// to finish with A outside again, B goes back to the mapped last picture and stays
// held there.
func TestScopedAlignmentStalledReentry(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	const first, last = scopedFirst, scopedFirst + 2
	a := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	fa := &timeline.FrameAlignment{FPS: 24000.0 / 1001, Anchors: [2]float64{scopedStart(first), scopedStart(first)}, Range: timeline.Range{scopedStart(first), scopedStart(last)}}
	var stalled atomic.Bool
	reentryStall = stalled.Load
	defer func() { reentryStall = nil }()
	o := Options{Paths: [2]string{a, a}, IdentityCorrespondence: true, FrameAlignment: fa, IndexDelay: 0}
	runAnchorExercise(t, o, func(r anchorRig) error {
		if ids, e := r.jump(1); e != nil || ids[0] >= first || ids[1] != first {
			return fmt.Errorf("seek before the range: composed %v (%v)", ids, e)
		}
		stalled.Store(true)
		if e := r.dispatch(32, 0); e != nil {
			return e
		}
		var outside int
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) && outside < 5 {
			ids, e := r.sample()
			if e != nil {
				return e
			}
			// B is on the hold of an endpoint: the first picture while the re-entry is
			// outstanding, or the last one when no service tick saw A inside a Range
			// this short (a slow loop can step over all of it) and the hold was simply
			// re-targeted to A's side. Never any other picture.
			if ids[1] != first && ids[1] != last {
				return fmt.Errorf("stalled re-entry: B shows %d (A %d), want it held on %d or %d", ids[1], ids[0], first, last)
			}
			if b := r.cs[1].get("pause"); b != "yes" {
				return fmt.Errorf("stalled re-entry: B pause=%s with A at %d, B was released on an unconfirmed landing", b, ids[0])
			}
			if ids[0] > last+10 {
				outside++
			}
		}
		if outside < 5 {
			return fmt.Errorf("A did not get past the range while the seek was held (%d samples)", outside)
		}
		stalled.Store(false)
		if e := r.drive(700 * time.Millisecond); e != nil {
			return e
		}
		if ids := r.ids(); ids[1] != last || ids[0] <= last {
			return fmt.Errorf("after the stall: composed %v, want B on the mapped last picture %d", ids, last)
		}
		if b := r.cs[1].get("pause"); b != "yes" {
			return fmt.Errorf("after the stall: B pause=%s, want held (A is outside)", b)
		}
		return nil
	})
}
