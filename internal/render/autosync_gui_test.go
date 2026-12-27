// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// A pair that is opened syncs by itself, with no key pressed. B has three seconds
// more at the start and lacks part of a shot in the middle, so the offset changes
// along the way. Burned-in IDs count the content of both files, so both sides show
// the same picture exactly when their IDs are equal. Hidden window, about a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestAutoSync -v -count=1
func TestAutoSyncInApp(t *testing.T) {
	guiSampledEnabled(t)
	l := autoSyncShots()
	l.Shots[len(l.Shots)/2].TrimB = 1.5
	var paths [2]string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		var err error
		if paths[i], _, err = testmedia.GenerateShots(context.Background(), l, v, guiMediaDir(t)); err != nil {
			t.Fatal(err)
		}
	}
	var log statusLog
	statusHook = log.add
	defer func() { statusHook = nil }()
	store := &memStore{}
	o := Options{Paths: paths, AutoSync: true, Timings: store}
	stored := func() bool { _, ok := LoadPairSync(context.Background(), store, paths); return ok }
	synced := func() bool { return strings.Contains(log.last(), "\nSYNCED ") }

	// same jumps to every tenth of A and expects the same picture on both sides.
	same := func(r anchorRig) error {
		for d := range 10 {
			got, e := r.jump(d)
			if e != nil {
				return e
			}
			if got[0] != got[1] || got[0] < 0 {
				return fmt.Errorf("key %d shows pictures %v", d, got)
			}
		}
		return nil
	}
	runAnchorExercise(t, o, func(r anchorRig) error {
		if r.ids()[0] == r.ids()[1] {
			return fmt.Errorf("the pair starts in sync, so the test shows nothing")
		}
		if e := r.waitFor(60*time.Second, "the whole sync", stored); e != nil {
			return e
		}
		if e := errFirst(r.drive(200*time.Millisecond), same(r)); e != nil {
			return e
		}
		if !synced() {
			return fmt.Errorf("strip: %q", log.last())
		}
		// The plain keys move both sides; a correction by hand moves B alone and holds
		// everywhere else too.
		for _, k := range []int{262, 46, 46, 44, 263} {
			if e := errFirst(r.dispatch(k, 0), r.drive(100*time.Millisecond)); e != nil {
				return e
			}
			if got := r.ids(); got[0] != got[1] {
				return fmt.Errorf("key %d shows pictures %v", k, got)
			}
		}
		if e := r.step(1, 1); e != nil {
			return e
		}
		if got, e := r.jump(3); e != nil || got[1] != got[0]+1 {
			return fmt.Errorf("after moving B on by one picture: %v %v", got, e)
		}
		return nil
	})
	// The second time it is there at once, and Backspace undoes it.
	holdInject = true
	defer func() { holdInject = false }()
	runAnchorExercise(t, o, func(r anchorRig) error {
		t0 := time.Now()
		if e := r.waitFor(time.Second, "the stored sync", synced); e != nil {
			return e
		}
		t.Logf("stored sync in force after %v", time.Since(t0))
		if e := same(r); e != nil {
			return e
		}
		// Holding the forward key plays both sides, and releasing it stops them.
		from := r.ids()
		injectKey(46, 1, 0)
		k, side := takeKey()
		if e := errFirst(r.dispatch(k, side), r.drive(1200*time.Millisecond)); e != nil {
			return e
		}
		if r.cs[0].get("pause") != "no" || r.cs[1].get("pause") != "no" {
			return fmt.Errorf("holding the forward key does not play the pair")
		}
		injectKey(46, 0, 0)
		if e := errFirst(r.drive(500*time.Millisecond), r.assertPaused("after the hold")); e != nil {
			return e
		}
		if got := r.ids(); got[0] != got[1] || got[0] < from[0]+8 {
			return fmt.Errorf("a hold went from pictures %v to %v", from, got)
		}
		if e := errFirst(r.press(keyUndo, 0), r.drive(100*time.Millisecond)); e != nil {
			return e
		}
		if got := r.ids(); got[0] == got[1] || synced() {
			return fmt.Errorf("after undoing: pictures %v, %q", got, log.last())
		}
		return nil
	})
	// Playback follows the change of offset.
	runAnchorExercise(t, o, func(r anchorRig) error {
		if e := errFirst(r.waitFor(time.Second, "the stored sync", synced), r.dispatch(48+4, 0), r.dispatch(32, 0)); e != nil {
			return e
		}
		apart, n := 0, 0
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); n++ {
			if e := r.drive(20 * time.Millisecond); e != nil {
				return e
			}
			if got := r.ids(); got[0] != got[1] && !strings.Contains(log.last(), "NO MATCH") {
				apart++
			}
		}
		t.Logf("%d of %d samples showed different pictures", apart, n)
		if apart > n/50 {
			return fmt.Errorf("%d of %d samples showed different pictures", apart, n)
		}
		return nil
	})
}

// Shift+Y finds the automatic sync again although one was set by hand and stored, and
// Backspace goes back to that one, in the store too. Hidden window, about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestAutoSyncAgain -v -count=1
func TestAutoSyncAgain(t *testing.T) {
	guiSampledEnabled(t)
	var paths [2]string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		var err error
		if paths[i], _, err = testmedia.GenerateShots(context.Background(), autoSyncShots(), v, guiMediaDir(t)); err != nil {
			t.Fatal(err)
		}
	}
	store := &memStore{}
	stored := func() float64 {
		m, ok := LoadPairSync(context.Background(), store, paths)
		if !ok {
			return -1000
		}
		return m.Segments[0].Shift
	}
	holdInject = true
	defer func() { holdInject = false }()
	runAnchorExercise(t, Options{Paths: paths, AutoSync: true, Timings: store}, func(r anchorRig) error {
		// lead is how many pictures the right side is ahead, everywhere.
		lead := func(what string, want int) error {
			for _, d := range []int{2, 7} {
				if got, e := r.jump(d); e != nil || got[1]-got[0] != want {
					return fmt.Errorf("%s: pictures %v (%v), want the right one %d ahead", what, got, e, want)
				}
			}
			return nil
		}
		if e := errFirst(r.waitFor(60*time.Second, "the sync", func() bool { return stored() > -1000 }), r.drive(300*time.Millisecond), lead("synced", 0)); e != nil {
			return e
		}
		auto := stored()
		if e := errFirst(r.press(keyManualSync, 0), r.press(keyRightForward, 0), r.press(keyRightForward, 0), r.press(keySetAnchor, 0), lead("by hand", 2)); e != nil {
			return e
		}
		hand := stored()
		if hand == auto {
			return fmt.Errorf("the hand sync is not stored")
		}
		if e := errFirst(r.press(keyManualSync, 1), r.waitFor(60*time.Second, "the sync again", func() bool { return stored() == auto }), r.drive(300*time.Millisecond), lead("found again", 0)); e != nil {
			return e
		}
		if e := errFirst(r.press(keyUndo, 0), r.drive(100*time.Millisecond), lead("Backspace", 2)); e != nil {
			return e
		}
		if stored() != hand {
			return fmt.Errorf("Backspace left shift %f in the store, want %f", stored(), hand)
		}
		return nil
	})
}

// autoSyncShots is about 140 seconds of irregular cuts, with an opening only B has.
func autoSyncShots() testmedia.ShotList {
	l := testmedia.ShotList{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Audio: true}
	l.Shots = append(l.Shots, testmedia.Shot{Seconds: 3, Look: 7, Only: 2})
	rng := rand.New(rand.NewPCG(88, 1))
	for i := range 36 {
		l.Shots = append(l.Shots, testmedia.Shot{Seconds: 1.5 + min(8, 2.5*rng.ExpFloat64()), Look: i % 8})
	}
	return l
}

// A has four seconds (4 to 8 s) that B lacks. B holds its last picture before them
// while A plays on. The seek that brings B back is kept unfinished through the
// reentryStall seam: B must stay paused, also with A past the gap, and go on with the right picture once the seek may finish. Hidden window,
// about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestAutoSyncHold -v -count=1
func TestAutoSyncHoldsWhereBHasNothing(t *testing.T) {
	guiSampledEnabled(t)
	const held, apart = 95, 96 // B's last picture before the gap; A's lead after it.
	path := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	m := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{From: 0, Shift: 0}, {From: 8, Shift: -4}}}
	var stalled atomic.Bool
	reentryStall = stalled.Load
	defer func() { reentryStall = nil }()
	o := Options{Paths: [2]string{path, path}, IdentityCorrespondence: true, FrameAlignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}}
	runAnchorExercise(t, o, func(r anchorRig) error {
		if ids, e := r.jump(1); e != nil || ids[0] != ids[1] || ids[0] >= held {
			return fmt.Errorf("before the gap: pictures %v (%v)", ids, e)
		}
		stalled.Store(true)
		if e := r.dispatch(32, 0); e != nil {
			return e
		}
		holding := 0
		// Not up to 9 s: a second after the gap the stalled seek is sent once more, and
		// B rightly shows a later picture.
		for end := time.Now().Add(15 * time.Second); r.cs[0].framePTS() < 8.7; {
			if time.Now().After(end) {
				return fmt.Errorf("A did not get past the gap, it is at %.3f s", r.cs[0].framePTS())
			}
			if e := r.drive(10 * time.Millisecond); e != nil {
				return e
			}
			if at := r.cs[0].framePTS(); at < 4.5 {
				continue
			}
			holding++
			// Past the gap the seek has really landed, on the first picture after it.
			if ids := r.ids(); ids[1] != held && (ids[1] != held+1 || r.cs[0].framePTS() < 8) || r.cs[1].get("pause") != "yes" {
				return fmt.Errorf("A at %.3f s: B shows %d, pause=%s; want it held on %d", r.cs[0].framePTS(), ids[1], r.cs[1].get("pause"), held)
			}
		}
		if holding < 5 {
			return fmt.Errorf("only %d samples while B was held", holding)
		}
		stalled.Store(false)
		if e := r.waitFor(3*time.Second, "B to play again", func() bool { return r.cs[1].get("pause") == "no" }); e != nil {
			return e
		}
		if e := errFirst(r.drive(1500*time.Millisecond), r.dispatch(32, 0), r.drive(100*time.Millisecond)); e != nil {
			return e
		}
		if ids := r.ids(); ids[0]-ids[1] != apart {
			return fmt.Errorf("after the gap: pictures %v, want them %d apart", ids, apart)
		}
		return nil
	})
}

// B stays on the picture at the edge while A is where B has none, also when the film goes
// on there after a pause or a jump, and plays on once A is where B has pictures again: with a B that
// starts 20 s later, and with one that lacks a scene. Hidden window, about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestAutoSyncHeldSideStays -v -count=1
func TestAutoSyncHeldSideStays(t *testing.T) {
	guiSampledEnabled(t)
	path := syncGenerate(t, "drag-lands", testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 24 * 40, VisualSync: true})
	for _, c := range []struct {
		name        string
		segments    []timeline.Segment
		at, jump    float64 // Two places where B has nothing,
		end         float64 // where that ends,
		edge, apart int     // B's picture meanwhile, and A's lead afterwards.
	}{
		{"starts later", []timeline.Segment{{From: 0, Shift: -20}}, 5, 12, 20, 0, 480},
		{"lacks a scene", []timeline.Segment{{From: 0, Shift: 0}, {From: 24, Shift: -4}}, 20.5, 22, 24, 479, 96},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := timeline.TimeMap{Scale: 1, Segments: c.segments}
			o := Options{Paths: [2]string{path, path}, IdentityCorrespondence: true, FrameAlignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}}
			runAnchorExercise(t, o, func(r anchorRig) error {
				to := func(at float64) error {
					barSeek.Store(&barPlace{at, false})
					return r.dispatch(keySeekTo, 0)
				}
				// still plays for half a second and expects A to move and B not to.
				still := func(what string) error {
					from := r.ids()
					for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); {
						if ids := r.ids(); ids[1] != c.edge || r.cs[1].get("pause") != "yes" {
							return fmt.Errorf("%s: A at %.3f s, pictures %v, B pause=%s; want B held on %d", what, r.cs[0].framePTS(), ids, r.cs[1].get("pause"), c.edge)
						}
						if e := r.drive(5 * time.Millisecond); e != nil {
							return e
						}
					}
					if ids := r.ids(); ids[0] <= from[0] {
						return fmt.Errorf("%s: A does not play, pictures %v", what, ids)
					}
					return nil
				}
				if e := to(c.at); e != nil {
					return e
				}
				if ids := r.ids(); ids[1] != c.edge {
					return fmt.Errorf("a jump to %.1f s shows pictures %v, want B on %d", c.at, ids, c.edge)
				}
				if e := errFirst(r.dispatch(32, 0), still("playing")); e != nil {
					return e
				}
				if e := errFirst(r.dispatch(32, 0), r.assertPaused("while B is held"), r.dispatch(32, 0), still("resumed")); e != nil {
					return e
				}
				if e := errFirst(to(c.jump), still("after a jump in playback")); e != nil {
					return e
				}
				if e := errFirst(to(c.end-.5), r.waitFor(3*time.Second, "B to play again", func() bool { return r.cs[1].get("pause") == "no" })); e != nil {
					return e
				}
				if e := errFirst(r.drive(500*time.Millisecond), r.dispatch(32, 0), r.drive(100*time.Millisecond)); e != nil {
					return e
				}
				if ids := r.ids(); ids[0]-ids[1] != c.apart || ids[0] <= int(c.end*24) {
					return fmt.Errorf("afterwards: pictures %v, want them %d apart", ids, c.apart)
				}
				return nil
			})
		})
	}
}

// statusLog collects the status strip's text through the statusHook seam.
type statusLog struct {
	mu   sync.Mutex
	text string
}

func (l *statusLog) add(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.text = s
}

// last is the status text on the strip now: the hook fires only when it changes.
func (l *statusLog) last() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text
}
