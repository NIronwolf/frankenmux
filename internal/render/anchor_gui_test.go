// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// anchorRig drives one Run through the real control path: sync keys are injected
// into the native key queue and dispatched like a user's, picture stepping goes
// through dispatchControl.
type anchorRig struct {
	cs       *[2]core
	dispatch func(int, int) error
	service  func() error
	present  func()
}

func (r anchorRig) drive(d time.Duration) error {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if e := r.service(); e != nil {
			return e
		}
		r.present()
	}
	return nil
}

// press injects a key through the native callback and dispatches what comes out.
func (r anchorRig) press(key, mods int) error {
	injectKey(key, 1, mods)
	k, side := takeKey()
	if k != key {
		return fmt.Errorf("key %d came back as %d", key, k)
	}
	return r.dispatch(k, side)
}

// step steps one side n pictures (independent manual control, as the period key does).
func (r anchorRig) step(side, n int) error {
	for range n {
		if e := r.dispatch(46, side); e != nil {
			return e
		}
	}
	return nil
}

// assertPaused checks the players themselves, not the loop's idea of them.
func (r anchorRig) assertPaused(when string) error {
	for i := range r.cs {
		if got := r.cs[i].get("pause"); got != "yes" {
			return fmt.Errorf("%s: core %d pause=%s, want yes", when, i, got)
		}
	}
	return nil
}

// playerSpeed reads a core's speed property from mpv (not the cached observation).
func (r anchorRig) playerSpeed(side int) float64 {
	v, _ := strconv.ParseFloat(r.cs[side].get("speed"), 64)
	return v
}

// ids are the pictures actually composed into the backbuffer.
func (r anchorRig) ids() [2]int {
	r.present()
	return [2]int{int(composedIdentity(0)), int(composedIdentity(1))}
}

// jump seeks A to digit*10% of its duration and returns what is then shown.
func (r anchorRig) jump(digit int) ([2]int, error) {
	if e := r.dispatch(48+digit, 0); e != nil {
		return [2]int{}, e
	}
	if e := r.drive(100 * time.Millisecond); e != nil {
		return [2]int{}, e
	}
	return r.ids(), nil
}

func (r anchorRig) waitSpeed(side int, want float64) error {
	deadline := time.Now().Add(2 * time.Second)
	for !r.cs[side].speedKnown || math.Abs(r.cs[side].speed-want) > 1e-6 {
		if time.Now().After(deadline) {
			return fmt.Errorf("core %d speed %.6f (known=%t), want %.6f", side, r.cs[side].speed, r.cs[side].speedKnown, want)
		}
		if e := r.drive(5 * time.Millisecond); e != nil {
			return e
		}
	}
	return nil
}

// probe is what the sync result is compared on: the pair shown after each seek.
func (r anchorRig) probe(digits ...int) ([][2]int, error) {
	var out [][2]int
	for _, d := range digits {
		got, e := r.jump(d)
		if e != nil {
			return nil, e
		}
		out = append(out, got)
	}
	return out, nil
}

func runAnchorExercise(t *testing.T, o Options, exercise func(anchorRig) error) {
	t.Helper()
	controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
		return exercise(anchorRig{cs, dispatch, service, present})
	}
	defer func() { controlExercise = nil }()
	// Measure enables key injection and readbacks, and waits for the packet index,
	// which the rate detection needs.
	o.Measure, o.Visible = true, guiVisible(false)
	o.VSync = guiVSync()
	o.Width, o.Height, o.CanvasWidth, o.CanvasHeight = 1280, 720, 640, 360
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
}

// Step both sides to a matching picture, set the anchor with the keys, and
// compare the resulting sync with what the equivalent command-line flags give.
// Modes: retimed (same pictures at 23.976 and 25 fps: anchored, unequal cadence)
// and mixed (24 and 25 fps over one timeline: timestamp policy with an offset).
// This checks submitted-and-composed identities, not display or color.
//
// Tiers (gui_tiers_test.go): FRANKENMUX_GUI_SYNC=smoke runs only the "retimed"
// case; =all or =anchors runs every case; any other value (a single
// TestComposedSync mode) skips this test. The legacy value 1 still runs every case.
//
// Hidden window: the exercise drives stepping and keys through Measure's input
// injection and compares composed-backbuffer identities after each landing. No
// case measures swap timing, resize, fullscreen or on-screen color.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestAnchorsInApp -v -count=1
func TestAnchorsInApp(t *testing.T) {
	setting := guiSyncSetting()
	if setting == "" {
		t.Skip("requires opt-in desktop GUI")
	}
	smoke := setting == "smoke"
	if !smoke && setting != "all" && setting != "anchors" && setting != "1" {
		t.Skip("FRANKENMUX_GUI_SYNC selects a single TestComposedSync mode")
	}
	// A case outside the tier is skipped, not removed: -run still reaches it.
	enabled := func(name string) bool { return !smoke || name == "retimed" }
	ctx := context.Background()
	dir := guiMediaDir(t)
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24000, FPSDen: 1001, Frames: 240, AudioTracks: 1, VisualSync: true}
	a, err := testmedia.Generate(ctx, spec, dir)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("retimed", func(t *testing.T) {
		if !enabled("retimed") {
			t.Skip("not in the smoke tier")
		}
		b, err := testmedia.CadenceVariant(ctx, a, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		const ntsc = 24000.0 / 1001
		var anchors [2]float64
		var inApp [][2]int
		runAnchorExercise(t, Options{Paths: [2]string{a, b}, IdentityCorrespondence: true}, func(r anchorRig) error {
			// Start of the file, timestamp mode, B at 25 fps unsynchronized by anchors.
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			// 1. Step both sides to the same picture (ID 7).
			if e := errFirst(r.step(0, 7), r.step(1, 7)); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{7, 7} {
				return fmt.Errorf("stepping did not reach the matching picture: %v", got)
			}
			// 2. M leaves timestamp mode. Same-cadence is refused (23.976 vs 25), so the
			// next usable mode is unequal-cadence, with the shown pair as its anchors.
			if e := r.press(keySyncMode, 0); e != nil {
				return e
			}
			if e := r.drive(50 * time.Millisecond); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{7, 7} {
				return fmt.Errorf("mode switch moved the pair: %v", got)
			}
			if math.Abs(r.cs[0].alignedFPS-ntsc) > 1e-9 || r.cs[1].alignedFPS != 25 {
				return fmt.Errorf("rates from the packet index: A %.6f B %.6f", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
			}
			if e := errFirst(r.waitSpeed(0, 1), r.waitSpeed(1, ntsc/25)); e != nil {
				return e
			}
			// Shift+R walks B's rate: 23.976 and 24 do not fit its 25 fps packets and are
			// skipped, 25 does. The player must end up at B speed 23.976/25 with the pair kept.
			if e := r.press(keyRateChoice, 1); e != nil {
				return e
			}
			if r.cs[1].alignedFPS != 25 || math.Abs(r.playerSpeed(1)-ntsc/25) > 1e-6 || r.playerSpeed(0) != 1 {
				return fmt.Errorf("Shift+R: B declared %v, player speeds A %.6f B %.6f", r.cs[1].alignedFPS, r.playerSpeed(0), r.playerSpeed(1))
			}
			// R on A picks 23.976 (a fit). Declared rates are unchanged and nothing moved.
			if e := r.press(keyRateChoice, 0); e != nil {
				return e
			}
			if math.Abs(r.cs[0].alignedFPS-ntsc) > 1e-9 || r.cs[1].alignedFPS != 25 || math.Abs(r.playerSpeed(1)-ntsc/25) > 1e-6 {
				return fmt.Errorf("R: declared A %v B %v, B player speed %.6f", r.cs[0].alignedFPS, r.cs[1].alignedFPS, r.playerSpeed(1))
			}
			// Another Shift+R skips every remaining preset (none fits 25 fps but 25 itself,
			// already passed) and returns to the rate from the index: still 25.
			if e := r.press(keyRateChoice, 1); e != nil {
				return e
			}
			if r.cs[1].alignedFPS != 25 || math.Abs(r.playerSpeed(1)-ntsc/25) > 1e-6 {
				return fmt.Errorf("Shift+R cycle end: B declared %v, speed %.6f", r.cs[1].alignedFPS, r.playerSpeed(1))
			}
			if got := r.ids(); got != [2]int{7, 7} {
				return fmt.Errorf("rate keys moved the pair: %v", got)
			}
			// 3. The reviewer now calls A's ID 7 and B's ID 10 the same moment. Step B on
			// three pictures (manual, unvalidated), then Enter sets that pair as the anchor.
			// The pictures differ, so only an anchor that took effect can show it.
			if e := r.step(1, 3); e != nil {
				return e
			}
			anchors = [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()}
			if e := r.press(keySetAnchor, 0); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{7, 10} {
				return fmt.Errorf("setting the anchor moved the pair: %v", got)
			}
			// 4. Seeks follow B through the new anchors: always three pictures ahead.
			if inApp, err = r.probe(2, 5, 8); err != nil {
				return err
			}
			// 5. Playing keeps the pair.
			if e := r.dispatch(32, 0); e != nil {
				return e
			}
			if e := r.drive(1200 * time.Millisecond); e != nil {
				return e
			}
			if e := r.dispatch(32, 0); e != nil {
				return e
			}
			if got := r.ids(); got[1]-got[0] != 3 || got[0] < 150 {
				return fmt.Errorf("after playing, B is not three pictures ahead of A, or A did not advance: %v", got)
			}
			// 6. Mode switch at EOF: play A's last 10% to the end, then M re-follows B.
			if e := r.dispatch(57, 0); e != nil {
				return e
			}
			if e := r.dispatch(32, 0); e != nil {
				return e
			}
			deadline := time.Now().Add(8 * time.Second)
			for !r.cs[0].eof {
				if time.Now().After(deadline) {
					return fmt.Errorf("A never reached EOF")
				}
				if e := r.drive(10 * time.Millisecond); e != nil {
					return e
				}
			}
			if e := r.drive(300 * time.Millisecond); e != nil { // the loop holds the pair at EOF
				return e
			}
			if got := r.ids(); got != [2]int{239, 239} {
				return fmt.Errorf("pair at EOF: %v", got)
			}
			if e := r.assertPaused("held at EOF"); e != nil {
				return e
			}
			if e := r.press(keySyncMode, 0); e != nil { // unequal -> timestamp
				return e
			}
			if r.cs[1].alignedFPS != 0 || r.cs[0].alignedFPS != 0 {
				return fmt.Errorf("timestamp mode kept declared rates: %v %v", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
			}
			if got := r.ids(); got != [2]int{239, 239} {
				return fmt.Errorf("switch to timestamp at EOF lost the pair: %v", got)
			}
			if e := r.assertPaused("timestamp switch at EOF"); e != nil {
				return e
			}
			if e := r.press(keySyncMode, 0); e != nil { // timestamp -> (same refused) unequal
				return e
			}
			if r.cs[1].alignedFPS != 25 {
				return fmt.Errorf("switch back at EOF: B declared %.6f", r.cs[1].alignedFPS)
			}
			if got := r.ids(); got != [2]int{239, 239} {
				return fmt.Errorf("switch to anchored at EOF lost the pair: %v", got)
			}
			if e := r.assertPaused("anchored switch at EOF"); e != nil {
				return e
			}
			// 7. Mode switch while playing: it resumes playing under the new mode.
			if e := r.dispatch(48+3, 0); e != nil {
				return e
			}
			if e := r.dispatch(32, 0); e != nil {
				return e
			}
			if e := r.drive(400 * time.Millisecond); e != nil {
				return e
			}
			if e := r.press(keySyncMode, 0); e != nil {
				return e
			}
			if r.cs[0].get("pause") != "no" || r.cs[1].get("pause") != "no" {
				return fmt.Errorf("mode switch during playback did not resume")
			}
			if r.cs[1].alignedFPS != 0 {
				return fmt.Errorf("playing switch to timestamp kept declared rate %v", r.cs[1].alignedFPS)
			}
			if e := r.waitSpeed(1, 1); e != nil {
				return e
			}
			return nil
		})
		for i, p := range inApp {
			if p[1]-p[0] != 3 {
				t.Fatalf("in-app probe %d: A %d, B %d, want B three pictures ahead", i, p[0], p[1])
			}
		}

		// The same relation from the command line.
		var flags [][2]int
		o := Options{Paths: [2]string{a, b}, IdentityCorrespondence: true, FrameAlignment: &timeline.FrameAlignment{Cadences: [2]float64{ntsc, 25}, Anchors: anchors}}
		runAnchorExercise(t, o, func(r anchorRig) (err error) {
			flags, err = r.probe(2, 5, 8)
			return
		})
		if !slices.Equal(inApp, flags) {
			t.Fatalf("anchors set in the app give %v, the flags give %v", inApp, flags)
		}
		t.Logf("anchors %v; probes in app == flags: %v", anchors, inApp)
	})

	// Enter alone, with nothing after it to adopt the pair implicitly (a seek or a
	// resume does too): launched anchored from flags, whose struct the run edits in
	// place, the stored anchors must be the pair on screen, and only while paused.
	t.Run("enter-alone", func(t *testing.T) {
		if !enabled("enter-alone") {
			t.Skip("not in the smoke tier")
		}
		b, err := testmedia.CadenceVariant(ctx, a, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		fa := &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
		runAnchorExercise(t, Options{Paths: [2]string{a, b}, IdentityCorrespondence: true, FrameAlignment: fa}, func(r anchorRig) error {
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			if e := errFirst(r.step(0, 7), r.step(1, 10)); e != nil {
				return e
			}
			if fa.Anchors == [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()} {
				return fmt.Errorf("anchors were adopted by stepping alone")
			}
			if e := r.press(keySetAnchor, 0); e != nil {
				return e
			}
			shown := [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()}
			if fa.Anchors != shown || shown == [2]float64{} {
				return fmt.Errorf("Enter stored anchors %v, the pair shown is %v", fa.Anchors, shown)
			}
			if got := r.ids(); got != [2]int{7, 10} {
				return fmt.Errorf("Enter moved the pair: %v", got)
			}
			// During playback it refuses and leaves the anchors alone.
			if e := r.dispatch(32, 0); e != nil {
				return e
			}
			if e := r.drive(300 * time.Millisecond); e != nil {
				return e
			}
			before := fa.Anchors
			if e := r.press(keySetAnchor, 0); e != nil {
				return e
			}
			if fa.Anchors != before {
				return fmt.Errorf("Enter during playback changed the anchors: %v -> %v", before, fa.Anchors)
			}
			return nil
		})
	})

	// Same-cadence: two encodes at one rate, B trimmed (its first picture is A's ID 12),
	// so the anchors are not the starts. M finds same-cadence usable here.
	t.Run("same-cadence", func(t *testing.T) {
		if !enabled("same-cadence") {
			t.Skip("not in the smoke tier")
		}
		const ntsc = 24000.0 / 1001
		trim := spec
		trim.StartOffset = 12
		b, err := testmedia.Generate(ctx, trim, dir)
		if err != nil {
			t.Fatal(err)
		}
		var anchors [2]float64
		var inApp [][2]int
		o := Options{Paths: [2]string{a, b}, IdentityCorrespondence: true}
		o.IdentityOrigins[1] = 12
		runAnchorExercise(t, o, func(r anchorRig) error {
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			// A ID 20 and B ID 20 (its ninth picture) are the matching picture.
			if e := errFirst(r.step(0, 20), r.step(1, 8)); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{20, 20} {
				return fmt.Errorf("stepping: %v", got)
			}
			anchors = [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()}
			if e := r.press(keySyncMode, 0); e != nil {
				return e
			}
			if e := errFirst(r.waitSpeed(0, 1), r.waitSpeed(1, 1)); e != nil {
				return e
			}
			if math.Abs(r.cs[0].alignedFPS-ntsc) > 1e-9 || math.Abs(r.cs[1].alignedFPS-ntsc) > 1e-9 {
				return fmt.Errorf("same-cadence rates: A %v B %v", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
			}
			if got := r.ids(); got != [2]int{20, 20} {
				return fmt.Errorf("mode switch moved the pair: %v", got)
			}
			// R in same-cadence mode moves both sides together; Shift+R does the same.
			// The first press goes to 23.976. Rates fit within a quarter picture over
			// the whole clip, and over this 10 s clip 24 does (it drifts 10 ms, under
			// the 10.4 ms limit), so the second press lands on 24; nothing above fits,
			// so the third ends back on the index rate.
			for i, want := range []struct {
				mods int
				rate float64
			}{{0, ntsc}, {1, 24}, {0, ntsc}} {
				if e := r.press(keyRateChoice, want.mods); e != nil {
					return e
				}
				if math.Abs(r.cs[0].alignedFPS-want.rate) > 1e-9 || math.Abs(r.cs[1].alignedFPS-want.rate) > 1e-9 || r.playerSpeed(1) != 1 {
					return fmt.Errorf("rate key press %d (mods=%d): A %v B %v, want %v, B speed %v", i+1, want.mods, r.cs[0].alignedFPS, r.cs[1].alignedFPS, want.rate, r.playerSpeed(1))
				}
			}
			if got := r.ids(); got != [2]int{20, 20} {
				return fmt.Errorf("rate keys moved the pair: %v", got)
			}
			var err error
			inApp, err = r.probe(2, 5, 8)
			return err
		})
		for i, p := range inApp {
			if p[0] != p[1] {
				t.Fatalf("in-app probe %d: A %d, B %d", i, p[0], p[1])
			}
		}
		var flags [][2]int
		o.FrameAlignment = &timeline.FrameAlignment{FPS: ntsc, Anchors: anchors}
		runAnchorExercise(t, o, func(r anchorRig) (err error) {
			flags, err = r.probe(2, 5, 8)
			return
		})
		if !slices.Equal(inApp, flags) {
			t.Fatalf("same-cadence anchors set in the app give %v, --aligned-fps gives %v", inApp, flags)
		}
	})

	// A control the relation cannot support must leave both the anchors and the
	// manual-alignment state as they were. Packet timing is flagged incomplete in the
	// test (an internal seam), which every anchored validation refuses.
	t.Run("rollback", func(t *testing.T) {
		if !enabled("rollback") {
			t.Skip("not in the smoke tier")
		}
		b, err := testmedia.CadenceVariant(ctx, a, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		fa := &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
		runAnchorExercise(t, Options{Paths: [2]string{a, b}, IdentityCorrespondence: true, FrameAlignment: fa}, func(r anchorRig) error {
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			if e := errFirst(r.step(0, 7), r.step(1, 10)); e != nil { // manual alignment in progress
				return e
			}
			before := fa.Anchors
			r.cs[1].src.IncompleteTiming = true
			// Enter is refused and keeps the old anchors.
			if e := r.press(keySetAnchor, 0); e == nil {
				return fmt.Errorf("Enter accepted a pair the cadence validation refuses")
			}
			if fa.Anchors != before {
				return fmt.Errorf("refused Enter changed anchors %v -> %v", before, fa.Anchors)
			}
			// A rate key finds no usable rate: refused, relation unchanged.
			if e := r.press(keyRateChoice, 1); e == nil {
				return fmt.Errorf("Shift+R found a usable rate with unusable packet timing")
			}
			if fa.Anchors != before || r.cs[1].alignedFPS != 25 || math.Abs(r.playerSpeed(1)-24000.0/1001/25) > 1e-6 {
				return fmt.Errorf("refused Shift+R changed the relation: anchors %v, B declared %v, speed %.6f", fa.Anchors, r.cs[1].alignedFPS, r.playerSpeed(1))
			}
			// The manual-alignment state survived both: a seek must still try to adopt the
			// pair (and be refused), rather than treat the pair as already aligned.
			if e := r.dispatch(48+5, 0); e == nil {
				return fmt.Errorf("seek ignored the pending manual alignment")
			}
			if fa.Anchors != before {
				return fmt.Errorf("refused seek changed anchors %v -> %v", before, fa.Anchors)
			}
			// With valid timing again the same pending pair is adopted.
			r.cs[1].src.IncompleteTiming = false
			shown := [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()}
			if e := r.dispatch(48+5, 0); e != nil {
				return e
			}
			if fa.Anchors != shown {
				return fmt.Errorf("pending pair was not adopted afterwards: anchors %v, pair %v", fa.Anchors, shown)
			}
			return nil
		})
	})

	// A forward hold released a moment ago leaves its last picture in flight (the
	// Windows quiesce case). Enter right after must anchor the pair that ends up on
	// screen, not the one read before that picture landed. pauseQuiesce is switched
	// on so the wait runs here; the picture in flight is A still running.
	t.Run("enter-after-hold", func(t *testing.T) {
		if !enabled("enter-after-hold") {
			t.Skip("not in the smoke tier")
		}
		b, err := testmedia.CadenceVariant(ctx, a, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		defer func(v bool) { pauseQuiesce = v }(pauseQuiesce)
		pauseQuiesce = true
		fa := &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
		holdInject = true
		defer func() { holdInject = false }()
		runAnchorExercise(t, Options{Paths: [2]string{a, b}, IdentityCorrespondence: true, FrameAlignment: fa}, func(r anchorRig) error {
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			if e := errFirst(r.step(0, 7), r.step(1, 7)); e != nil {
				return e
			}
			// Press and hold period for A: the tap steps, then the hold plays A alone.
			injectKey(46, 1, 0)
			k, side := takeKey()
			if e := r.dispatch(k, side); e != nil {
				return e
			}
			if e := r.drive(400 * time.Millisecond); e != nil {
				return e
			}
			if r.cs[0].get("pause") != "no" {
				return fmt.Errorf("hold did not play A")
			}
			// Release (the native side pauses A at once) and put a picture in flight. The
			// loop has not serviced the release yet: Enter arrives first, as it can in the
			// main loop, which reads input before it services holds.
			injectKey(46, 0, 0)
			deadline := time.Now().Add(time.Second)
			for r.cs[0].get("pause") != "yes" {
				if time.Now().After(deadline) {
					return fmt.Errorf("hold never released")
				}
				time.Sleep(time.Millisecond)
			}
			// A is running again by the time the release is looked at, without the loop
			// having noted it (cs.playing stays false): pictures are still coming.
			if e := r.cs[0].cmd("set", "pause", "no"); e != nil {
				return e
			}
			runs := quiesceRuns
			if e := r.press(keySetAnchor, 0); e != nil {
				return e
			}
			if quiesceRuns == runs {
				return fmt.Errorf("Enter after a released hold did not wait for the last picture")
			}
			stored := fa.Anchors
			// Whatever lands later, the anchors must be the pair that stays on screen.
			if e := r.drive(500 * time.Millisecond); e != nil {
				return e
			}
			shown := [2]float64{r.cs[0].framePTS(), r.cs[1].framePTS()}
			if stored != shown {
				return fmt.Errorf("anchors %v, but the pair on screen is %v", stored, shown)
			}
			return r.assertPaused("after Enter")
		})
	})

	t.Run("mixed", func(t *testing.T) {
		if !enabled("mixed") {
			t.Skip("not in the smoke tier")
		}
		pal := spec
		pal.FPSNum, pal.FPSDen = 25, 1
		b, err := testmedia.Generate(ctx, pal, dir)
		if err != nil {
			t.Fatal(err)
		}
		var truth [2]source
		for i, p := range []string{a, b} {
			if truth[i], err = probe(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		// Default timestamp relation, for contrast: B at A's presentation time.
		defaultB := func(aID int) int {
			n, _ := truth[1].Timeline.At(truth[0].Timeline[aID].Start)
			return n
		}
		var offset float64
		var inApp [][2]int
		runAnchorExercise(t, Options{Paths: [2]string{a, b}}, func(r anchorRig) error {
			if e := r.dispatch(48, 0); e != nil {
				return e
			}
			// The pictures the reviewer calls the same moment: ID 24 of A (1.001 s) and ID 30
			// of B (1.2 s). Timestamp mode keeps its mode; Enter adopts them as the offset.
			if e := errFirst(r.step(0, 24), r.step(1, 30)); e != nil {
				return e
			}
			if got := r.ids(); got != [2]int{24, 30} {
				return fmt.Errorf("stepping: %v", got)
			}
			if e := r.press(keySetAnchor, 0); e != nil {
				return e
			}
			offset = r.cs[1].offset
			if want := truth[0].Timeline[24].Start - truth[1].Timeline[30].Start; math.Abs(offset-want) > .0015 {
				return fmt.Errorf("offset %.6f, want %.6f", offset, want)
			}
			var err error
			inApp, err = r.probe(2, 5, 8)
			return err
		})
		shifted := false
		for i, p := range inApp {
			// B must be at A's time shifted by the adopted offset, not at the default mapping.
			want, _ := truth[1].Timeline.At(truth[0].Timeline[p[0]].Start - offset)
			if p[1] != want {
				t.Fatalf("in-app probe %d: A %d, B %d, want B %d", i, p[0], p[1], want)
			}
			shifted = shifted || p[1] != defaultB(p[0])
		}
		if !shifted {
			t.Fatal("the anchor changed nothing against the default timestamp mapping")
		}

		var flags [][2]int
		o := Options{Paths: [2]string{a, b}}
		o.ContentOffsets[1] = offset
		runAnchorExercise(t, o, func(r anchorRig) (err error) {
			flags, err = r.probe(2, 5, 8)
			return
		})
		if !slices.Equal(inApp, flags) {
			t.Fatalf("anchor set in the app gives %v, --offset-b gives %v", inApp, flags)
		}
		t.Logf("offset %.6f; probes in app == flags: %v", offset, inApp)
	})
}

func errFirst(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
