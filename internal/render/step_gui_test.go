// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// The step keys with the ordinary main loop: a key held down shows every picture, one
// after the other, and nothing goes on after it is let go; quick taps all count; and the
// arrows with Shift take both films a minute on. Visible window, about 15 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestHeldSteps -v -count=1
func TestHeldSteps(t *testing.T) {
	guiSampledEnabled(t)
	file := guiFixture(t, "held-steps", func(dir string) (string, error) {
		return testmedia.Generate(context.Background(), testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 24 * 100, VisualSync: true}, dir)
	})
	// The pictures shown, by their numbers, left and right.
	var seen struct {
		sync.Mutex
		all  [][2]int
		text string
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
		if n := len(seen.all); n == 0 || seen.all[n-1] != now {
			seen.all = append(seen.all, now)
		}
	}
	holdInject = true
	defer func() { statusHook, holdInject = nil, false }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: [2]string{file, file}, Duration: 120, AutoSync: true}) }()
	history := func() [][2]int { seen.Lock(); defer seen.Unlock(); return append([][2]int(nil), seen.all...) }
	last := func() [2]int {
		if h := history(); len(h) > 0 {
			return h[len(h)-1]
		}
		return [2]int{-1, -1}
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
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
	at := func(a, b int) func() bool { return func() bool { return last() == [2]int{a, b} } }
	rest := func() { time.Sleep(400 * time.Millisecond) }
	// hold keeps a key down for a second and checks each picture shown on the way.
	hold := func(what string, key, mods int, by [2]int, letGo func()) {
		t.Helper()
		rest()
		from := len(history())
		start := last()
		injectKey(key, 1, mods)
		for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			injectKey(key, 2, mods) // The keyboard's own repeat counts for nothing.
		}
		letGo()
		stopped := len(history())
		rest()
		h := history()
		if n := len(h) - from; n < 4 {
			t.Errorf("%s: only %d steps in a second", what, n)
		}
		if n := len(h) - stopped; n > 1 { // The one under way.
			t.Errorf("%s: %d steps after it was let go", what, n)
		}
		for i, got := range h[from:] {
			in := func(p int) int { return max(0, min(2399, p)) } // The film has 2400 pictures.
			if want := [2]int{in(start[0] + (i+1)*by[0]), in(start[1] + (i+1)*by[1])}; got != want {
				t.Fatalf("%s: step %d shows %v, want %v", what, i+1, got, want)
			}
		}
		t.Logf("%s: %d steps", what, len(h)-from)
	}
	release := func(key int) func() { return func() { injectKey(key, 0, 0) } }
	tap := func(key, mods int) { injectKey(key, 1, mods); injectKey(key, 0, mods) }

	until("playing", func() bool { return last()[0] > 5 })
	tap(32, 0)
	rest()
	tap(48, 0)
	until("the start", at(0, 0))
	tap(262, 1)
	until("a minute on", at(1440, 1440))
	tap(262, 0)
	until("five seconds on", at(1560, 1560))
	tap(263, 1)
	until("a minute back", at(120, 120))
	tap(263, 1)
	until("no further back than the start", at(0, 0))
	hold("arrow", 262, 0, [2]int{120, 120}, release(262))
	hold("arrow back", 263, 0, [2]int{-120, -120}, release(263))
	tap(48, 0)
	until("the start again", at(0, 0))
	tap(32, 0) // While it plays, a held arrow goes on too, and stops when it is let go.
	from := last()[0]
	injectKey(262, 1, 0)
	time.Sleep(900 * time.Millisecond)
	injectKey(262, 0, 0)
	rest()
	mid := last()[0]
	rest()
	if d := mid - from; d < 240 {
		t.Errorf("a held arrow took playback only %d pictures on", d)
	}
	if d := last()[0] - mid; d < 1 || d > 24 {
		t.Errorf("after the arrow was let go playback went %d pictures in 0.4 s", d)
	}
	tap(32, 0)
	rest()
	tap(48, 0)
	until("the start once more", at(0, 0))
	tap(262, 1)
	until("on again", at(1440, 1440))

	for range 6 {
		tap(keyStepBack, 0)
	}
	until("six quick taps", at(1434, 1434))
	rest()
	if got := last(); got != [2]int{1434, 1434} {
		t.Errorf("after six quick taps: %v", got)
	}
	hold("step back", keyStepBack, 0, [2]int{-1, -1}, release(keyStepBack))
	hold("step back until the focus goes", keyStepBack, 0, [2]int{-1, -1}, func() { injectFocus(0) })
	injectKey(keyStepBack, 0, 0)
	hold("right film back", keyStepBack, 1, [2]int{0, -1}, release(keyStepBack))

	tap(keyManualSync, 0)
	hold("A", keyLeftBack, 0, [2]int{-1, 0}, release(keyLeftBack))
	hold("D", keyLeftForward, 0, [2]int{1, 0}, release(keyLeftForward))
	hold("J", keyRightBack, 0, [2]int{0, -1}, release(keyRightBack))
	hold("L", keyRightForward, 0, [2]int{0, 1}, release(keyRightForward))
	tap(49, 0) // Room for a second at a time.
	until("10% of the film", func() bool { return last()[0] == 240 })
	hold("Shift+D", keyLeftForward, 1, [2]int{24, 0}, release(keyLeftForward))
	tap(keyEscape, 0)
	rest()

	// Past the end is the last picture.
	tap(262, 1)
	tap(262, 1)
	until("the end", at(2399, 2399))
	tap(keyQuit, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
