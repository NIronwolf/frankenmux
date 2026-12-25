// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// clickButton clicks a manual sync button; nil in a build without buttons.
var clickButton func(r anchorRig, key, mods int) error

// Manual sync mode from end to end, on a pair whose offset changes along the film, by
// the picture numbers on both sides. Hidden window, about a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestManualSync -v -count=1
func TestManualSyncInApp(t *testing.T) {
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
	store := &memStore{}
	stored := func(s *memStore) (m timeline.TimeMap) {
		m, _ = LoadPairSync(context.Background(), s, paths)
		return
	}
	holdInject = true
	defer func() { holdInject = false }()
	const shift = 1
	press := func(r anchorRig, key, mods int) error {
		return errFirst(r.press(key, mods), r.drive(50*time.Millisecond))
	}
	// apart jumps along the film and expects B to be that many pictures ahead of A.
	apart := func(r anchorRig, want int) error {
		for _, d := range []int{2, 4, 8, 9} {
			if got, e := r.jump(d); e != nil || got[1]-got[0] != want {
				return fmt.Errorf("key %d shows pictures %v, want them %d apart (%v)", d, got, want, e)
			}
		}
		return nil
	}

	var auto timeline.TimeMap
	var took time.Duration
	runAnchorExercise(t, Options{Paths: paths, AutoSync: true, Timings: store}, func(r anchorRig) error {
		t0 := time.Now()
		if e := r.waitFor(60*time.Second, "the automatic sync", func() bool { return stored(store).Scale != 0 }); e != nil {
			return e
		}
		took, auto = time.Since(t0), stored(store)
		if e := errFirst(r.drive(200*time.Millisecond), r.dispatch(48+3, 0), r.dispatch(32, 0), r.drive(500*time.Millisecond), press(r, keyManualSync, 0)); e != nil {
			return e
		}
		at := r.ids()
		if e := r.assertPaused("manual sync on"); e != nil || at[0] != at[1] {
			return fmt.Errorf("manual sync turned on at pictures %v (%v)", at, e)
		}
		for _, s := range []struct{ key, mods, a, b int }{
			{keyLeftBack, 0, -1, 0}, {keyLeftForward, 0, 0, 0}, {keyLeftForward, 0, 1, 0},
			{keyRightForward, 0, 1, 1}, {keyRightBack, 0, 1, 0},
			{keyRightForward, shift, 1, 24}, {keyRightForward, 0, 1, 25}, {keyRightBack, shift, 1, 1},
			{keyLeftForward, shift, 25, 1}, {keyLeftBack, shift, 1, 1}, {keyRightForward, 0, 1, 2},
			{keyRightForward, 0, 1, 3},
			{32, 0, 1, 3}, {46, 0, 1, 3}, {keyUndo, 0, 1, 3}, // Not in this mode.
		} {
			if e := press(r, s.key, s.mods); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{at[0] + s.a, at[1] + s.b} {
				return fmt.Errorf("key %d (mods %d): pictures %v, want %d and %d on from %v", s.key, s.mods, got, s.a, s.b, at)
			}
		}
		injectKey(46, 0, 0)
		// Jumps move both sides and keep the correction, across the change of offset too.
		if e := errFirst(apart(r, 2), press(r, keyRightForward, 0), apart(r, 3)); e != nil {
			return fmt.Errorf("in the mode: %w", e)
		}
		// Cancel: the old sync, the old place, playing again.
		if e := r.press(keyEscape, 0); e != nil {
			return e
		}
		if got := r.ids(); got[0] < at[0] || got[0] > at[0]+3 || r.cs[0].get("pause") != "no" || r.cs[1].get("pause") != "no" {
			return fmt.Errorf("cancelled at pictures %v, from %v, pause=%s", got, at, r.cs[0].get("pause"))
		}
		if e := errFirst(r.dispatch(32, 0), r.drive(100*time.Millisecond), apart(r, 0)); e != nil {
			return fmt.Errorf("after cancelling: %w", e)
		}
		if got := stored(store); !reflect.DeepEqual(got, auto) {
			return fmt.Errorf("cancelling changed the stored sync to %+v", got)
		}
		// The same when B had been stepped alone before.
		if e := errFirst(r.step(1, 2), press(r, keyManualSync, 0), press(r, keyRightForward, 0), press(r, keyEscape, 0), apart(r, 0)); e != nil {
			return fmt.Errorf("after stepping B, then cancelling: %w", e)
		}
		// Lock, by the buttons where there are any.
		do := press
		if clickButton != nil {
			do = clickButton
		}
		at = r.ids()
		if e := errFirst(press(r, keyManualSync, 0), r.drive(200*time.Millisecond), do(r, keyLeftBack, 0), do(r, keyLeftForward, 0), do(r, keyRightForward, shift), do(r, keyRightBack, shift), do(r, keyRightForward, 0)); e != nil {
			return e
		}
		if got := r.ids(); got != [2]int{at[0], at[1] + 1} {
			return fmt.Errorf("before the lock: pictures %v, from %v", got, at)
		}
		if e := do(r, keySetAnchor, 0); e != nil {
			return e
		}
		if e := errFirst(r.assertPaused("after the lock"), press(r, keyRightForward, 0), press(r, keyEscape, 0)); e != nil {
			return e
		}
		if got := r.ids(); got != [2]int{at[0], at[1] + 1} {
			return fmt.Errorf("step keys and Escape act after the lock: pictures %v, from %v", got, at)
		}
		if e := apart(r, 1); e != nil {
			return fmt.Errorf("after the lock: %w", e)
		}
		if got := stored(store); len(got.Segments) != len(auto.Segments) || reflect.DeepEqual(got, auto) {
			return fmt.Errorf("stored after the lock: %+v, automatic %+v", got, auto)
		}
		if e := errFirst(press(r, keyUndo, 0), apart(r, 0)); e != nil {
			return fmt.Errorf("after Backspace: %w", e)
		}
		if got := stored(store); !reflect.DeepEqual(got, auto) {
			return fmt.Errorf("stored after Backspace: %+v, want %+v", got, auto)
		}
		return errFirst(press(r, keyManualSync, 0), press(r, keyRightForward, 0), press(r, keyRightForward, 0), press(r, keySetAnchor, 0))
	})
	runAnchorExercise(t, Options{Paths: paths, AutoSync: true, Timings: store}, func(r anchorRig) error {
		if e := r.drive(300 * time.Millisecond); e != nil {
			return e
		}
		if e := apart(r, 2); e != nil {
			return fmt.Errorf("opened again: %w", e)
		}
		return nil
	})
	// A lock while the automatic sync is still being found stays, on screen and stored.
	fresh := &memStore{}
	runAnchorExercise(t, Options{Paths: paths, AutoSync: true, Timings: fresh}, func(r anchorRig) error {
		if e := errFirst(press(r, keyManualSync, 0), press(r, keyRightForward, 0), press(r, keySetAnchor, 0)); e != nil {
			return e
		}
		locked, want := stored(fresh), r.ids()
		if e := r.drive(took*3/2 + 2*time.Second); e != nil {
			return e
		}
		if got := r.ids(); got != want || locked.Scale == 0 || !reflect.DeepEqual(stored(fresh), locked) {
			return fmt.Errorf("the automatic sync replaced the lock: pictures %v, want %v; stored %+v, want %+v", got, want, stored(fresh), locked)
		}
		return nil
	})
}

// The same film at 23.976 and at 25 pictures a second, with no automatic sync: the mode
// starts with both picture for picture, S and K choose the rate, and a lock holds over
// the whole film. Hidden window, about ten seconds.
func TestManualSyncTwoRates(t *testing.T) {
	guiSampledEnabled(t)
	l := autoSyncShots()
	l.FPSNum, l.FPSDen = 24000, 1001
	l.Shots = l.Shots[1:] // Same start in both.
	a, _, err := testmedia.GenerateShots(context.Background(), l, testmedia.VariantA, guiMediaDir(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := testmedia.CadenceVariant(context.Background(), a, guiMediaDir(t), true)
	if err != nil {
		t.Fatal(err)
	}
	holdInject = true
	defer func() { holdInject = false }()
	const ratio = 24000. / 1001 / 25
	press := func(r anchorRig, key int) error {
		return errFirst(r.press(key, 0), r.drive(50*time.Millisecond))
	}
	choose := press
	if clickButton != nil {
		choose = func(r anchorRig, key int) error { return clickButton(r, key, 0) }
	}
	speeds := func(r anchorRig, a, b float64) error { return errFirst(r.waitSpeed(0, a), r.waitSpeed(1, b)) }
	// apart is the check of the whole film: B that many pictures ahead of A everywhere.
	apart := func(r anchorRig, want int) error {
		for d := range 10 {
			if got, e := r.jump(d); e != nil || got[1]-got[0] != want {
				return fmt.Errorf("key %d shows pictures %v, want them %d apart (%v)", d, got, want, e)
			}
		}
		return nil
	}
	// plays runs the pair for a while and expects it to stay together.
	plays := func(r anchorRig, want int) error {
		from := r.ids()
		if e := errFirst(r.dispatch(32, 0), r.drive(3*time.Second), r.dispatch(32, 0), r.drive(200*time.Millisecond)); e != nil {
			return e
		}
		if got := r.ids(); got[0] < from[0]+48 || got[1]-got[0] != want {
			return fmt.Errorf("played from pictures %v to %v, want them %d apart", from, got, want)
		}
		return nil
	}
	store := &memStore{}
	o := Options{Paths: [2]string{a, b}, Timings: store, IdentityCorrespondence: true}
	runAnchorExercise(t, o, func(r anchorRig) error {
		// Not synced: at half of A, B is at the same time and so at another picture.
		before, e := r.jump(5)
		if e != nil || before[0] == before[1] {
			return fmt.Errorf("before the mode: pictures %v (%v)", before, e)
		}
		if e := errFirst(press(r, keyLeftRate), press(r, keyRightRate), speeds(r, 1, 1)); e != nil {
			return fmt.Errorf("S and K outside the mode: %w", e)
		}
		// On entry the running times choose picture for picture; that alone fits here.
		if e := errFirst(press(r, keyManualSync), r.drive(200*time.Millisecond), speeds(r, 1, ratio), apart(r, 0)); e != nil {
			return fmt.Errorf("on entry: %w", e)
		}
		if e := errFirst(press(r, keyEscape), speeds(r, 1, 1)); e != nil {
			return e
		}
		if got := r.ids(); got != before {
			return fmt.Errorf("cancelled at pictures %v, from %v", got, before)
		}
		// The choices keep the pair on screen, here one picture apart.
		if e := errFirst(press(r, keyManualSync), press(r, keyRightForward), r.drive(200*time.Millisecond)); e != nil {
			return e
		}
		pair := r.ids()
		if pair[1] != pair[0]+1 {
			return fmt.Errorf("one step from the entry: pictures %v", pair)
		}
		for i, s := range []struct {
			key  int
			a, b float64
		}{
			{keyRightRate, 1 / ratio, 1}, {keyRightRate, 1, 1}, {keyRightRate, 1 / ratio, 1},
			{keyLeftRate, 1, ratio}, {keyLeftRate, 1, 1}, {keyLeftRate, 1, ratio},
		} {
			if e := errFirst(choose(r, s.key), speeds(r, s.a, s.b)); e != nil {
				return fmt.Errorf("choice %d: %w", i, e)
			}
			if got := r.ids(); got != pair {
				return fmt.Errorf("choice %d moved the pair from %v to %v", i, pair, got)
			}
		}
		// Each at its own speed drifts apart, from the same pair.
		if e := choose(r, keyLeftRate); e != nil {
			return e
		}
		if got, e := r.jump(9); e != nil || got[1]-got[0] < 20 {
			return fmt.Errorf("each at its own speed: pictures %v at 90%% (%v)", got, e)
		}
		if e := errFirst(press(r, keyEscape), speeds(r, 1, 1)); e != nil {
			return e
		}
		if got := r.ids(); got != before {
			return fmt.Errorf("cancelled again at pictures %v, from %v", got, before)
		}
		// Lock at B's rate.
		if e := errFirst(press(r, keyManualSync), press(r, keyRightForward), choose(r, keyRightRate), press(r, keySetAnchor)); e != nil {
			return e
		}
		if e := errFirst(speeds(r, 1/ratio, 1), apart(r, 1)); e != nil {
			return fmt.Errorf("locked at B's rate: %w", e)
		}
		_, e = r.jump(2)
		return errFirst(e, plays(r, 1), press(r, keyUndo), speeds(r, 1, 1),
			press(r, keyManualSync), press(r, keyRightForward), choose(r, keyRightRate), press(r, keySetAnchor))
	})
	// Opened again: B's rate, the same pairs; then locked at A's rate.
	o.AutoSync = true
	runAnchorExercise(t, o, func(r anchorRig) error {
		if e := errFirst(r.drive(300*time.Millisecond), speeds(r, 1/ratio, 1), apart(r, 1)); e != nil {
			return fmt.Errorf("opened again: %w", e)
		}
		return errFirst(press(r, keyManualSync), r.drive(100*time.Millisecond), choose(r, keyLeftRate), press(r, keySetAnchor), speeds(r, 1, ratio), apart(r, 1))
	})
	runAnchorExercise(t, o, func(r anchorRig) error {
		if e := errFirst(r.drive(300*time.Millisecond), speeds(r, 1, ratio), apart(r, 1)); e != nil {
			return fmt.Errorf("opened a third time: %w", e)
		}
		_, e := r.jump(2)
		return errFirst(e, plays(r, 1))
	})
}

// The ordinary main loop and a visible window: manual sync mode in full screen and out
// of it, by keys. About ten seconds.
func TestManualSyncFullScreen(t *testing.T) {
	guiSampledEnabled(t)
	a := sampledFFmpeg(t, "window-a", "setsar=4/3")
	var status statusLog
	statusHook, holdInject = status.add, true
	defer func() { statusHook, holdInject = nil, false }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: [2]string{a, a}, Duration: 60}) }()
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached: %d button groups, strip %q", what, buttonGroups(), status.last())
			}
		}
	}
	groups := func(n int) func() bool {
		return func() bool { return clickButton == nil || buttonGroups() == n }
	}
	full := func(want bool) func() bool {
		return func() bool { _, _, _, f := windowState(); return f == want }
	}
	moved := func() bool { return strings.Contains(status.last(), "ALIGNING") }
	until("the first picture", func() bool { return status.last() != "" })
	until("the panel and the button that offers the mode", groups(2))
	injectKey(keyFullscreen, 1, 0)
	until("full screen", full(true))
	until("no button in full screen", groups(0))
	injectKey(keyManualSync, 1, 0)
	injectKey(keyRightForward, 1, 0)
	until("a step in full screen", moved)
	until("the mode's buttons", groups(3))
	injectKey(keyEscape, 1, 0)
	until("cancelled", func() bool { return !moved() })
	until("no buttons again", groups(0))
	injectKey(keyFullscreen, 1, 0)
	until("the window again", full(false))
	until("the offer again", groups(2))
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
