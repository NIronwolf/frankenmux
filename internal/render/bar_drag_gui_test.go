// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// dragPictures is how long the films of dragPair are, 1000 s.
const dragPictures = 24000

// dragPair is one film twice, with a keyframe every 240 pictures (10 s) and every 200. It is
// a shorter one ten times over, which its times do not show.
func dragPair(t *testing.T) [2]string {
	spec := testmedia.Spec{Width: 1920, Height: 1080, FPSNum: 24, FPSDen: 1, Frames: dragPictures / 10, VisualSync: true}
	base := syncGenerate(t, "bar-drag", spec)
	coded := func(gop string) string {
		once := syncTranscode(t, "bar-drag-once-"+gop, "-i", base, "-c:v", "libx264", "-preset", "veryfast", "-crf", "16", "-g", gop, "-keyint_min", gop, "-sc_threshold", "0")
		return syncTranscode(t, "bar-drag-"+gop, "-stream_loop", "9", "-i", once, "-c", "copy")
	}
	return [2]string{coded("240"), coded("200")}
}

// The same by the numbers in the pictures themselves, with a scene that B lacks: a drag, a
// key in the middle of one, and what exact seeks show there. Hidden window, a few seconds.
func TestDragLandsExactly(t *testing.T) {
	guiSampledEnabled(t)
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 24 * 40, VisualSync: true}
	base := syncGenerate(t, "drag-lands", spec)
	coded := func(gop string) string {
		return syncTranscode(t, "drag-lands-"+gop, "-i", base, "-c:v", "libx264", "-preset", "veryfast", "-crf", "12", "-g", gop, "-keyint_min", gop, "-sc_threshold", "0")
	}
	// B's picture 480 belongs to A's 576: from 20 to 24 s it has none.
	m := timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{From: 0, Shift: 0}, {From: 24, Shift: -4}}}
	o := Options{Paths: [2]string{coded("240"), coded("200")}, IdentityCorrespondence: true, FrameAlignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}}
	runAnchorExercise(t, o, func(r anchorRig) error {
		to := func(at float64, rough bool) ([2]int, error) {
			barSeek.Store(&barPlace{at, rough})
			e := r.dispatch(keySeekTo, 0)
			r.present()
			return r.ids(), e
		}
		for _, c := range []struct {
			at    float64
			rough [2]int
		}{
			{8.51, [2]int{0, 200}},
			{18.01, [2]int{240, 400}},
			{22.01, [2]int{480, 400}}, // B has nothing for this and stands still at the cut.
			{38.51, [2]int{720, 800}},
		} {
			want, e := to(c.at, false)
			if e != nil || want[0] != int(c.at*24) || r.cs[1].noMatch != (c.at > 20 && c.at < 24) {
				return fmt.Errorf("an exact seek to %.2f s shows %v, no match %t (%v)", c.at, want, r.cs[1].noMatch, e)
			}
			if _, e := to(1, false); e != nil {
				return e
			}
			for _, near := range []float64{2, c.at} {
				if _, e = to(near, true); e != nil {
					return e
				}
			}
			if got := r.ids(); got != c.rough {
				return fmt.Errorf("dragged to %.2f s: pictures %v, want %v", c.at, got, c.rough)
			}
			if got, e := to(c.at, false); e != nil || got != want {
				return fmt.Errorf("let go at %.2f s: pictures %v, want %v (%v)", c.at, got, want, e)
			}
		}
		if _, e := to(8.51, true); e != nil {
			return e
		}
		e := r.dispatch(keyMute, 0) // It says nothing about the picture.
		if r.present(); e != nil || r.ids() != [2]int{0, 200} {
			return fmt.Errorf("a key for the sound ended the drag: pictures %v (%v)", r.ids(), e)
		}
		e = r.dispatch(keyManualSync, 0)
		if r.present(); e != nil || r.ids() != [2]int{204, 204} {
			return fmt.Errorf("manual sync began in a drag with pictures %v, want 204 and 204 (%v)", r.ids(), e)
		}
		return nil
	})
}

// A jump before the full scan is counted, and mpv takes the first picture less than 5 ms
// before the place it is given. In a file joined from pieces the times can run further
// behind the count than that. Each picture is told by its own number. Hidden window, about 15 seconds.
func TestExactJumpBeforeFullScan(t *testing.T) {
	guiSampledEnabled(t)
	const pictures, late = 24 * 40, 24 * 10
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: pictures, VisualSync: true}
	base := syncGenerate(t, "drag-lands", spec)
	coded := func(gop string) string {
		once := syncTranscode(t, "early-aim-once-"+gop, "-i", base, "-c:v", "libx264", "-preset", "veryfast", "-crf", "12", "-bf", "0", "-g", gop)
		return syncTranscode(t, "early-aim-"+gop, "-i", once, "-c", "copy", "-bsf:v", fmt.Sprintf("setts=ts='TS-if(gte(N,%d),0.007/TB,0)'", late))
	}
	o := Options{Paths: [2]string{coded("240"), coded("200")}, IdentityCorrespondence: true, IndexDelay: 12, AutoSync: true}
	runAnchorExercise(t, o, func(r anchorRig) error {
		shows := func(when string, want int) error {
			for i := range r.cs {
				if at := r.cs[i].framePTS(); r.ids()[i] != want || math.Round(at*24) != float64(want) {
					return fmt.Errorf("%s: pictures %v, side %d is said to be at %.4f s; want picture %d", when, r.ids(), i, at, want)
				}
			}
			return nil
		}
		to := func(picture int) error {
			barSeek.Store(&barPlace{(float64(picture) + .5) / 24, false})
			return errFirst(r.dispatch(keySeekTo, 0), shows("a jump", picture))
		}
		for _, picture := range []int{0, 100, late - 1, late, 528, 700, pictures - 1} {
			if e := to(picture); e != nil {
				return e
			}
			for _, way := range []int{1, 1, -1, -1, -1, 1} {
				if at := r.ids()[0] + way; at >= 0 && at < pictures {
					if e := errFirst(r.dispatch(45+way, 0), shows(fmt.Sprintf("a step by %d", way), at)); e != nil {
						return e
					}
				}
			}
		}
		if e := to(pictures - 1); e != nil {
			return e
		}
		if len(r.cs[0].src.Timeline) > 0 || len(r.cs[1].src.Timeline) > 0 {
			return fmt.Errorf("the full scan was in force already, so the test shows nothing")
		}
		if e := r.waitFor(20*time.Second, "the full scan", func() bool { return len(r.cs[0].src.Timeline) > 0 }); e != nil {
			return e
		}
		return errFirst(shows("the last picture after the scan", pictures-1), r.dispatch(44, 0), shows("a step back from it", pictures-2))
	})
}

// The position bar with the ordinary main loop: while it is dragged each side shows
// keyframes and nothing says that they match, and where it is let go both sides show what a
// click there shows. It logs how fast the picture follows. Visible window, about half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestTransportDrag -v -count=1
func TestTransportDrag(t *testing.T) {
	guiSampledEnabled(t)
	files := dragPair(t)
	type shown struct {
		pictures [2]int
		at       time.Time
	}
	var seen struct {
		sync.Mutex
		all     []shown
		text    string
		claims  []string // Pictures that differ, with nothing said about it.
		bar     barRect
		playing bool
	}
	statusHook = func(s string) {
		var p [2]float64
		lines := strings.Split(s, "\n")
		if len(lines) < 2 {
			return
		}
		for i, form := range []string{"A PTS %f", "B PTS %f"} {
			if _, e := fmt.Sscanf(lines[i], form, &p[i]); e != nil {
				return
			}
		}
		now := [2]int{int(math.Round(p[0] * 24)), int(math.Round(p[1] * 24))}
		seen.Lock()
		defer seen.Unlock()
		seen.text = s
		if now[0] != now[1] && !strings.Contains(s, "MOVING (NOT MATCHED)") {
			seen.claims = append(seen.claims, s)
		}
		if n := len(seen.all); n == 0 || seen.all[n-1].pictures != now {
			seen.all = append(seen.all, shown{now, time.Now()})
		}
	}
	placeHook = func(name string, at barRect) {
		seen.Lock()
		defer seen.Unlock()
		if seen.playing = ov.bar.playing; name == "position" {
			seen.bar = at
		}
	}
	holdInject = true
	defer func() { statusHook, placeHook, holdInject = nil, nil, false }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: files, Duration: 120}) }()
	history := func() []shown { seen.Lock(); defer seen.Unlock(); return slices.Clone(seen.all) }
	last := func() [2]int {
		if h := history(); len(h) > 0 {
			return h[len(h)-1].pictures
		}
		return [2]int{-1, -1}
	}
	playing := func() bool { seen.Lock(); defer seen.Unlock(); return seen.playing }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached, at pictures %v, strip %q", what, last(), seen.text)
			}
		}
	}
	rest := func() { time.Sleep(500 * time.Millisecond) }
	until("playing", func() bool { return last()[0] > 5 && playing() })
	rest()
	seen.Lock()
	r := seen.bar
	seen.Unlock()
	y := (r.y0 + r.y1) / 2
	mouse := func(part float64, down bool) { injectMouse(r.x0+part*(r.x1-r.x0), y, down, 0) }
	near := func(part float64) func() bool {
		return func() bool { p := last(); return p[0] == p[1] && math.Abs(float64(p[0])-part*dragPictures) < 60 }
	}
	// click is one exact jump, and drag ends where one does.
	click := func(part float64) [2]int {
		t.Helper()
		from := len(history())
		mouse(part, true)
		time.Sleep(80 * time.Millisecond)
		mouse(part, false)
		until("a click", near(part))
		rest()
		if n := len(history()) - from; n != 1 {
			t.Errorf("a click changed the picture %d times", n)
		}
		return last()
	}
	// move drags from one place to another in three seconds, and returns what was shown.
	move := func(from, to float64) []shown {
		t.Helper()
		mouse(from, true)
		first := len(history())
		for i := range 300 {
			mouse(from+(to-from)*float64(i+1)/300, true)
			time.Sleep(10 * time.Millisecond)
		}
		return history()[first:]
	}
	injectKey(32, 1, 0)
	injectKey(32, 0, 0)
	until("paused", func() bool { return !playing() })
	rest()

	want := click(.7195)
	click(.05)
	for i, back := range []bool{false, true} {
		from := .05
		if back {
			from = .95
		}
		on := move(from, .7195)
		let := time.Now()
		mouse(.7195, false)
		until("the end of the drag", func() bool { return last() == want })
		landed := time.Since(let)
		rest()
		if got := last(); got != want {
			t.Errorf("drag %d ended at %v; a click there shows %v", i, got, want)
		}
		if len(on) < 6 {
			t.Fatalf("drag %d: the picture changed only %d times", i, len(on))
		}
		var gaps []float64
		for j, s := range on {
			if (s.pictures[0]%240 != 0 || s.pictures[1]%200 != 0) && !t.Failed() {
				t.Errorf("drag %d shows pictures %v, which are not keyframes", i, s.pictures)
			}
			if j > 0 {
				gaps = append(gaps, s.at.Sub(on[j-1].at).Seconds()*1000)
			}
		}
		slices.Sort(gaps)
		t.Logf("drag %d: %d changes in 3 s, %.0f ms between them (median; most %.0f), exact picture %.0f ms after the release", i, len(on), gaps[len(gaps)/2], gaps[len(gaps)-1], landed.Seconds()*1000)
	}

	// The pointer leaves the window in the middle of a drag.
	move(.1, .5)
	rest()
	stays := last()
	injectMove(-math.MaxFloat32, -math.MaxFloat32)
	rest()
	if got := last(); got != stays {
		t.Errorf("outside the window the drag went from pictures %v to %v", stays, got)
	}
	mouse(.5, false)
	until("the end of a drag that left the window", near(.5))
	rest()

	// A key in the middle of a drag starts from a pair that matches.
	move(.1, .3)
	rest() // The last place it asked for would begin the drag again.
	injectKey(32, 1, 0)
	injectKey(32, 0, 0)
	until("the end of the drag by a key", func() bool { return playing() && near(.3)() })
	mouse(.3, false)
	until("the release after it", near(.3))

	// In playback the film goes on from there.
	move(.8, .4)
	if !playing() {
		t.Error("the drag switched playback off")
	}
	mouse(.4, false)
	// A pair of keyframes can still be from the drag: 9600 is one on both sides.
	landed := 0
	until("the end of the drag in playback", func() bool {
		landed = last()[0]
		return near(.4)() && landed%240 != 0 && landed%200 != 0
	})
	rest()
	if p := last(); p[0] != p[1] || p[0] < landed+5 || !playing() {
		t.Errorf("after a drag in playback: pictures %v, half a second after %d, playing %t", p, landed, playing())
	}
	seen.Lock()
	if n := len(seen.claims); n > 0 {
		t.Errorf("%d times two pictures that do not match without a word, such as %q", n, seen.claims[0])
	}
	seen.Unlock()
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
