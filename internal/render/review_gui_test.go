// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// The whole path of a suggested alignment, with injected keys: watch, ask too
// early, ask, step through the matched cuts, go back, accept, undo. B has three
// seconds more at the start. Burned-in IDs count the content of both files, so two
// pictures correspond exactly when their IDs are equal. Hidden window, about two
// minutes of playback.
//
//	FRANKENMUX_GUI_SUGGEST=1 go test -tags mpvgl ./internal/render -run TestSuggestReview -v -count=1
func TestSuggestReview(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_SUGGEST") == "" {
		t.Skip("requires FRANKENMUX_GUI_SUGGEST=1 on a desktop GUI")
	}
	l := suggestShots(24, 1)
	var paths [2]string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		var err error
		if paths[i], _, err = testmedia.GenerateShots(context.Background(), l, v, guiMediaDir(t)); err != nil {
			t.Fatal(err)
		}
	}
	const opening = 72 // Pictures only B has.
	var log statusLog
	statusHook = log.add
	defer func() { statusHook = nil }()
	line := func(n int) string { return strings.Split(log.last()+"\n\n\n", "\n")[n] }

	runAnchorExercise(t, Options{Paths: paths, SuggestAlignment: true}, func(r anchorRig) error {
		reviewing := func() bool { return strings.HasPrefix(line(2), "SUGGESTED") }
		// suggest presses S and waits for the review, reporting how far A played meanwhile.
		suggest := func() (played float64, err error) {
			before, t0 := r.cs[0].framePTS(), time.Now()
			if err := r.press(keySuggest, 0); err != nil {
				return 0, err
			}
			if d := time.Since(t0); d > 50*time.Millisecond {
				return 0, fmt.Errorf("S blocked the controls for %v", d)
			}
			err = r.waitFor(20*time.Second, "a suggestion", func() bool {
				if !reviewing() {
					played = r.cs[0].framePTS() - before
				}
				return reviewing()
			})
			return played, err
		}
		sameContent := func(when string) error {
			if got := r.ids(); got[0] != got[1] || got[0] < opening {
				return fmt.Errorf("%s: pictures %v do not correspond", when, got)
			}
			return nil
		}
		if e := r.waitFor(30*time.Second, "packet index", func() bool { return len(r.cs[0].src.Timeline) > 0 && len(r.cs[1].src.Timeline) > 0 }); e != nil {
			return e
		}
		if e := errFirst(r.dispatch(48, 0), r.dispatch(32, 0), r.drive(10*time.Second)); e != nil {
			return e
		}
		// Too early: nothing opens and playback goes on.
		if e := errFirst(r.press(keySuggest, 0), r.drive(2*time.Second)); e != nil {
			return e
		}
		if reviewing() || r.cs[0].get("pause") != "no" {
			return fmt.Errorf("asking too early: %q, pause=%s", log.last(), r.cs[0].get("pause"))
		}
		if e := r.drive(78 * time.Second); e != nil {
			return e
		}
		original := line(2)
		played, e := suggest()
		if e != nil {
			return e
		}
		t.Logf("A played on for %.3f s during the search; strip:\n%s", played, log.last())
		if e := errFirst(r.assertPaused("review"), sameContent("first cut")); e != nil {
			return e
		}
		if !strings.Contains(line(2), "B 3.00") {
			return fmt.Errorf("suggestion %q", line(2))
		}
		// Back to playing, as it was.
		if e := errFirst(r.press(keyGoBack, 0), r.drive(500*time.Millisecond)); e != nil {
			return e
		}
		if line(2) != original || r.cs[0].get("pause") != "no" || r.cs[1].get("pause") != "no" {
			return fmt.Errorf("going back while playing: %q, pause=%s/%s", line(2), r.cs[0].get("pause"), r.cs[1].get("pause"))
		}
		// From a pair stepped by hand: going back restores exactly that pair.
		if e := errFirst(r.dispatch(32, 0), r.step(1, 2)); e != nil {
			return e
		}
		stepped, strip := r.ids(), log.last()
		if stepped[1] != stepped[0]-opening+2 || !strings.Contains(strip, "ALIGNING") {
			return fmt.Errorf("stepped pair %v, %q", stepped, strip)
		}
		if _, e := suggest(); e != nil {
			return e
		}
		for i, k := range [][2]int{{keyNextCut, 0}, {keyNextCut, 0}, {keyPrevCut, 0}, {keyNextCut, 1}, {keyPrevCut, 1}} {
			if e := errFirst(r.press(k[0], k[1]), sameContent(fmt.Sprint("step ", i))); e != nil {
				return e
			}
		}
		if e := r.press(keyGoBack, 0); e != nil {
			return e
		}
		if got := r.ids(); got != stepped || log.last() != strip {
			return fmt.Errorf("going back: %v %q, want %v %q", got, log.last(), stepped, strip)
		}
		// Another key ends the review with nothing applied, then does its own work.
		if e := errFirst(r.dispatch(48+3, 0), r.drive(100*time.Millisecond)); e != nil { // Adopts the stepped pair.
			return e
		}
		original = line(2)
		if _, e := suggest(); e != nil {
			return e
		}
		apart, e := r.jump(5)
		if e != nil {
			return e
		}
		if line(2) != original || apart[1] != apart[0]-opening+2 {
			return fmt.Errorf("a seek during the review: %v %q, want the relation %q", apart, line(2), original)
		}
		// Accept. The pair stays on the cut, and seeks and playback follow it.
		if _, e := suggest(); e != nil {
			return e
		}
		if e := errFirst(r.press(keyNextCut, 0), r.press(keySetAnchor, 0), sameContent("accepted"), r.assertPaused("accepted")); e != nil {
			return e
		}
		if got := line(2); !strings.Contains(got, "B OFFSET -3.00") || !strings.Contains(got, "RANGE A") {
			return fmt.Errorf("accepted relation %q", line(2))
		}
		for _, digit := range []int{2, 5} {
			if _, e := r.jump(digit); e != nil {
				return e
			}
			if e := sameContent("seek after accepting"); e != nil {
				return e
			}
		}
		if e := errFirst(r.dispatch(32, 0), r.drive(1500*time.Millisecond), r.dispatch(32, 0), sameContent("played after accepting")); e != nil {
			return e
		}
		// Undo.
		if e := r.press(keyGoBack, 0); e != nil {
			return e
		}
		if got := r.ids(); line(2) != original || got[1] != got[0]-opening+2 {
			return fmt.Errorf("undo: %v %q, want the relation %q", got, line(2), original)
		}
		// A sync change made by hand after accepting is not undone by Backspace.
		if _, e := suggest(); e != nil {
			return e
		}
		if e := errFirst(r.press(keySetAnchor, 0), r.press(keySyncMode, 0)); e != nil {
			return e
		}
		byHand := line(2)
		if e := r.press(keyGoBack, 0); e != nil {
			return e
		}
		if line(2) != byHand {
			return fmt.Errorf("Backspace replaced the relation set by hand: %q, want %q", line(2), byHand)
		}
		return nil
	})
}

// suggestShots is about 140 seconds of irregular cuts, with an opening only B has.
func suggestShots(num, den int) testmedia.ShotList {
	l := testmedia.ShotList{Width: 640, Height: 360, FPSNum: num, FPSDen: den, Audio: true}
	l.Shots = append(l.Shots, testmedia.Shot{Seconds: 3, Look: 7, Only: 2})
	rng := rand.New(rand.NewPCG(88, 1))
	for i := range 36 {
		l.Shots = append(l.Shots, testmedia.Shot{Seconds: 1.5 + min(8, 2.5*rng.ExpFloat64()), Look: i % 8})
	}
	return l
}

// A PAL speed-up: the same pictures at 23.976 and 25 a second. Accepting must also
// set B's speed, and going back must reset it. About 100 seconds, hidden window.
//
//	FRANKENMUX_GUI_SUGGEST=1 go test -tags mpvgl ./internal/render -run TestSuggestSpeedup -v -count=1
func TestSuggestSpeedup(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_SUGGEST") == "" {
		t.Skip("requires FRANKENMUX_GUI_SUGGEST=1 on a desktop GUI")
	}
	dir := guiMediaDir(t)
	a, _, err := testmedia.GenerateShots(context.Background(), suggestShots(24000, 1001), testmedia.VariantB, dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := testmedia.CadenceVariant(context.Background(), a, dir, true)
	if err != nil {
		t.Fatal(err)
	}
	var log statusLog
	statusHook = log.add
	defer func() { statusHook = nil }()
	line := func(n int) string { return strings.Split(log.last()+"\n\n\n", "\n")[n] }
	runAnchorExercise(t, Options{Paths: [2]string{a, b}, SuggestAlignment: true}, func(r anchorRig) error {
		same := func(when string) error {
			if got := r.ids(); got[0] != got[1] {
				return fmt.Errorf("%s: pictures %v do not correspond, strip %q", when, got, log.last())
			}
			return nil
		}
		if e := r.waitFor(30*time.Second, "packet index", func() bool { return len(r.cs[0].src.Timeline) > 0 && len(r.cs[1].src.Timeline) > 0 }); e != nil {
			return e
		}
		if e := errFirst(r.dispatch(48, 0), r.dispatch(32, 0), r.drive(90*time.Second), r.dispatch(32, 0)); e != nil {
			return e
		}
		original := line(2)
		if e := errFirst(r.press(keySuggest, 0), r.waitFor(20*time.Second, "a suggestion", func() bool { return strings.HasPrefix(line(2), "SUGGESTED: B AT 0.959x SPEED") })); e != nil {
			return e
		}
		t.Logf("strip:\n%s", log.last())
		if e := errFirst(same("first cut"), r.press(keyPrevCut, 0), same("previous cut")); e != nil {
			return e
		}
		if r.playerSpeed(1) != 1 {
			return fmt.Errorf("the review changed B's speed to %v", r.playerSpeed(1))
		}
		if e := errFirst(r.press(keySetAnchor, 0), same("accepted"), r.waitSpeed(1, ntsc/25)); e != nil {
			return e
		}
		if _, e := r.jump(3); e != nil {
			return e
		}
		if e := errFirst(same("seek"), r.dispatch(32, 0), r.drive(1500*time.Millisecond), r.dispatch(32, 0), same("played")); e != nil {
			return e
		}
		if e := errFirst(r.press(keyGoBack, 0), r.waitSpeed(1, 1), r.drive(50*time.Millisecond)); e != nil {
			return e
		}
		if line(2) != original {
			return fmt.Errorf("undo: %q, want %q", line(2), original)
		}
		return nil
	})
}

// What the ordinary window says when S has nothing to offer: measurement runs do
// not draw the message line. Visible window, a few seconds.
//
//	FRANKENMUX_GUI_SUGGEST=1 go test -tags mpvgl ./internal/render -run TestSuggestTooEarly -v -count=1
func TestSuggestTooEarly(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_SUGGEST") == "" {
		t.Skip("requires FRANKENMUX_GUI_SUGGEST=1 on a desktop GUI")
	}
	path, _, err := testmedia.GenerateShots(context.Background(), suggestShots(24, 1), testmedia.VariantA, guiMediaDir(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		var log statusLog
		statusHook = log.add
		controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
			r := anchorRig{cs, dispatch, service, present}
			want := "SUGGESTIONS ARE OFF"
			if on {
				want = "WATCH MORE OF BOTH FILES"
			}
			return errFirst(
				r.waitFor(30*time.Second, "packet index", func() bool { return len(cs[0].src.Timeline) > 0 && len(cs[1].src.Timeline) > 0 }),
				r.dispatch(32, 0), r.drive(3*time.Second), r.dispatch(keySuggest, 0),
				r.waitFor(5*time.Second, want, func() bool { return strings.Contains(log.last(), want) }))
		}
		err := Run(Options{Paths: [2]string{path, path}, Width: 1280, Height: 720, CanvasWidth: 640, CanvasHeight: 360, VSync: guiVSync(), SuggestAlignment: on})
		controlExercise, statusHook = nil, nil
		if err != nil {
			t.Fatalf("on=%t: %v; strip %q", on, err, log.last())
		}
	}
}
