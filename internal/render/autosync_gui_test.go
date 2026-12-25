// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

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
	l := suggestShots(24, 1)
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
		if e := errFirst(r.press(keyGoBack, 0), r.drive(100*time.Millisecond)); e != nil {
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
