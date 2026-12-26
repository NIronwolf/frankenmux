// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The outline of what each file covers of the film, with the ordinary main loop: for two
// files of different shapes, one of them without square pixels, and a third one, it comes with a pause and
// goes again, a step does not bring it back, I keeps it there, and the sound panel has
// none. Visible window, about fifteen seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestOutlineOnPause -v -count=1
func TestOutlineOnPause(t *testing.T) {
	guiSampledEnabled(t)
	wide := sampledFFmpeg(t, "window-a", "setsar=4/3") // Shown at 427x180, so with 1/8 of the film above and below.
	full := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	narrow := sampledFFmpeg(t, "outline-c", "hue=s=0,setsar=3/4") // Shown at 240x180.
	var mu sync.Mutex
	places, drawn, playing, sound := map[string]barRect{}, map[string]time.Time{}, false, false
	placeHook = func(name string, at barRect) {
		mu.Lock()
		defer mu.Unlock()
		places[name], drawn[name], playing, sound = at, time.Now(), ov.bar.playing, ov.bar.sound
	}
	holdInject = true
	defer func() { holdInject, placeHook = false, nil }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{wide, full}, More: []string{narrow}, Duration: 120, AutoSync: true})
	}()
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				mu.Lock()
				defer mu.Unlock()
				t.Fatalf("%s: not reached: %v", what, places)
			}
		}
	}
	plays := func(want bool) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return playing == want }
	}
	// there reports which outlines are in a frame drawn now, and where.
	there := func() (l, r barRect, n int) {
		time.Sleep(50 * time.Millisecond)
		from := time.Now()
		currentRenderer.call(forceRedraw)
		time.Sleep(200 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		for i, name := range []string{"outline 0", "outline 1"} {
			if drawn[name].After(from) {
				n++
				*[2]*barRect{&l, &r}[i] = places[name]
			}
		}
		return
	}
	none := func(what string) {
		t.Helper()
		if _, _, n := there(); n != 0 {
			t.Errorf("%s: %d outlines", what, n)
		}
	}
	both := func(what string) {
		t.Helper()
		l, r, n := there()
		var unit float64
		currentRenderer.call(func() { unit = float64(imgui.CurrentIO().DisplayFramebufferScale().X) })
		_, _, percent, _ := windowState()
		w := 427 * percent / 100 / unit // At 100% the left file has its own size.
		h := w * 9 / 16
		if near := func(a, b float64) bool { return math.Abs(a-b) < 2 }; n != 2 || !near(r.x1-r.x0, w) || !near(r.y1-r.y0, h) || !near(l.x0, r.x0) || !near(l.x1, r.x1) ||
			!near(l.y0-r.y0, h/8) || !near(r.y1-l.y1, h/8) {
			t.Errorf("%s: %d outlines at %v and %v, on a film of %.0fx%.0f", what, n, l, r, w, h)
		}
	}
	space := func(want bool) {
		t.Helper()
		injectKey(32, 1, 0)
		injectKey(32, 0, 0)
		until("Space", plays(want))
	}

	until("the panel", func() bool { mu.Lock(); defer mu.Unlock(); return places["position"] != (barRect{}) && playing })
	time.Sleep(400 * time.Millisecond)
	none("playing")
	space(false)
	both("a pause")
	time.Sleep(outlineTime)
	none("a while after it")
	for range 4 {
		injectKey(keyForward, 1, 0)
		injectKey(keyForward, 0, 0)
		time.Sleep(60 * time.Millisecond)
	}
	none("stepping")
	injectKey(keyInfo, 1, 0)
	time.Sleep(200 * time.Millisecond)
	both("I")
	space(true)
	both("I while it plays")
	// Another version on the right: the canvas has the shape of the left one now.
	injectKey(keyNextRelease, 1, 0)
	until("the shape of another version", func() bool {
		l, r, n := there()
		w := l.x1 - l.x0
		return n == 2 && math.Abs(w/(l.y1-l.y0)-427./180) < .02 && math.Abs((r.x0-l.x0)/w-93.5/427) < .01 && math.Abs((l.x1-r.x1)/w-93.5/427) < .01 && math.Abs(r.y0-l.y0) < 2
	})
	injectKey(keyPrevRelease, 1, 0)
	time.Sleep(time.Second)
	both("the first one again")
	injectKey(keyFullscreen, 1, 0)
	until("full screen", func() bool { _, _, _, full := windowState(); return full })
	time.Sleep(400 * time.Millisecond)
	both("I in full screen")
	injectKey(keyInfo, 1, 0)
	time.Sleep(200 * time.Millisecond)
	none("playing in full screen")
	injectKey(32, 1, 0)
	injectKey(32, 0, 0)
	time.Sleep(300 * time.Millisecond)
	both("a pause in full screen")
	injectKey(keyFullscreen, 1, 0)
	until("the window", func() bool { _, _, _, full := windowState(); return !full })
	injectKey(keyInfo, 1, 0)
	injectKey(keyTab, 1, 0)
	until("the sound panel", func() bool { mu.Lock(); defer mu.Unlock(); return sound })
	time.Sleep(200 * time.Millisecond)
	none("the sound panel")

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
