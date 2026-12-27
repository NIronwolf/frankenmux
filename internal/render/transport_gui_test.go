// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"maps"
	"math"
	"sync"
	"testing"
	"time"
)

// The row under the film with the ordinary main loop: each button by mouse, the position
// bar by click and drag, the shortcuts by tap and by hold, and full screen, where the row
// comes with the mouse and goes again. The window keeps its size, the film its place and
// the buttons theirs. Visible window, about half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestTransportRow -v -count=1
func TestTransportRow(t *testing.T) {
	guiSampledEnabled(t)
	file := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	var seen struct {
		sync.Mutex
		places map[string]barRect
		bar    barState
		fade   float32
		muted  bool
	}
	seen.places = map[string]barRect{}
	placeHook = func(name string, at barRect) {
		seen.Lock()
		defer seen.Unlock()
		seen.places[name], seen.bar, seen.fade, seen.muted = at, ov.bar, ov.fade, ov.panel.muted
	}
	var status statusLog
	statusHook, holdInject = status.add, true
	defer func() { statusHook, holdInject, placeHook = nil, false, nil }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{file, file}, Duration: 120, AutoSync: true})
	}()

	bar := func() barState { seen.Lock(); defer seen.Unlock(); return seen.bar }
	fade := func() float32 { seen.Lock(); defer seen.Unlock(); return seen.fade }
	place := func(name string) barRect { seen.Lock(); defer seen.Unlock(); return seen.places[name] }
	position := func() (p float64) { fmt.Sscanf(status.last(), "A PTS %f", &p); return }
	near := func(want, off float64) func() bool {
		return func() bool { return math.Abs(position()-want) <= off }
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
				t.Fatalf("%s: not reached: %+v, fade %.2f, %d groups, strip %q", what, bar(), fade(), buttonGroups(), status.last())
			}
		}
	}
	rest := func() { time.Sleep(150 * time.Millisecond) }
	// down puts the pointer on a button and presses it; up lets go.
	var x, y float64
	down := func(name string, mods int) {
		t.Helper()
		r := place(name)
		if r == (barRect{}) {
			t.Fatalf("%s is not there", name)
		}
		x, y = (r.x0+r.x1)/2, (r.y0+r.y1)/2
		injectMouse(x, y, false, 0)
		rest()
		injectMouse(x, y, true, mods)
	}
	up := func() { rest(); injectMouse(x, y, false, 0); rest() }
	click := func(name string) { t.Helper(); down(name, 0); up() }

	until("the row", func() bool { return place("position") != (barRect{}) && bar().playing })
	rest()
	w0, h0, percent0, _ := windowState()
	same := func(what string) {
		t.Helper()
		if w, h, percent, _ := windowState(); w != w0 || h != h0 || percent != percent0 {
			t.Fatalf("%s: the window went from %dx%d (%.1f%%) to %dx%d (%.1f%%)", what, w0, h0, percent0, w, h, percent)
		}
	}
	if math.Abs(percent0-100) > .3 {
		t.Errorf("the film opens at %.1f%%", percent0)
	}

	click("Space")
	until("pause", func() bool { return !bar().playing })
	click("Space")
	until("play", func() bool { return bar().playing && position() > .5 })
	click("Space")
	until("pause again", func() bool { return !bar().playing })
	rest()
	at := position()
	const picture = 1. / 24
	click(".")
	until("one picture on", near(at+picture, .011))
	click(",")
	until("one picture back", near(at, .011))
	down(".", 0)
	until("the step button plays while it is held", func() bool { return position() > at+.5 })
	up()
	until("and then stops", func() bool { return !bar().playing })
	at = position()
	time.Sleep(300 * time.Millisecond)
	if position() != at {
		t.Error("the film goes on after the step button")
	}
	down(",", 0)
	until("the step back button repeats", func() bool { return position() < at-3*picture })
	up()
	at = position()
	time.Sleep(300 * time.Millisecond)
	if position() != at {
		t.Error("the film goes on after the step back button")
	}

	// The bar. The film is longer than what the bar rounds to a pixel by far.
	r := place("position")
	var long float64
	currentRenderer.call(func() { long = ov.pos.long })
	pixel := long / (r.x1 - r.x0)
	along := func(part float64) float64 { return r.x0 + part*(r.x1-r.x0) }
	middle := (r.y0 + r.y1) / 2
	injectMouse(along(.5), middle, true, 0)
	injectMouse(along(.5), middle, false, 0)
	until("a click on the bar", near(long/2, pixel+picture))
	injectMouse(along(.5), middle, true, 0)
	for i := range 200 { // Far faster than the players can follow.
		injectMouse(along(.5+.4*float64(i)/200), middle-60, true, 0)
		time.Sleep(2 * time.Millisecond)
	}
	if p := position(); p < long*.52 {
		t.Errorf("the film did not follow the drag: %.2f s", p)
	}
	injectMouse(along(.25), middle-60, true, 0)
	let := time.Now()
	injectMouse(along(.25), middle-60, false, 0)
	until("the end of the drag", near(long/4, pixel+picture))
	if d := time.Since(let); d > time.Second {
		t.Errorf("the players were %v behind the drag", d)
	}
	rest()
	if !near(long/4, pixel+picture)() {
		t.Errorf("the film moved again after the drag, to %.2f s", position())
	}
	click("Space")
	until("playing", func() bool { return bar().playing })
	injectMouse(along(.6), middle, true, 0)
	injectMouse(along(.6), middle, false, 0)
	until("a click on the bar in playback", func() bool { p := position(); return p > long*.6 && p < long*.6+5 && bar().playing })
	click("Space")
	until("paused", func() bool { return !bar().playing })
	same("the bar")

	click("M")
	until("mute", func() bool { return bar().muted })
	click("M")
	until("not mute", func() bool { return !bar().muted })

	// The faces.
	places := func() map[string]barRect {
		seen.Lock()
		defer seen.Unlock()
		m := maps.Clone(seen.places)
		delete(m, "keys")
		return m
	}
	tap := func() { injectKey(keyHelp, 1, 1); time.Sleep(60 * time.Millisecond); injectKey(keyHelp, 0, 0) }
	before := places()
	tap()
	until("a tap shows the shortcuts", func() bool { return fade() == 1 })
	rest()
	if !maps.Equal(before, places()) {
		t.Errorf("the buttons moved: %v, before %v", places(), before)
	}
	if fade() != 1 {
		t.Error("the shortcuts did not stay after a tap")
	}
	same("the shortcuts")
	click("Space")
	until("a button still works", func() bool { return bar().playing })
	click("Space")
	tap()
	until("a tap takes them away", func() bool { return fade() == 0 })
	injectKey(keyHelp, 1, 0)
	time.Sleep(500 * time.Millisecond)
	if fade() != 1 {
		t.Error("holding the key does not show them")
	}
	injectKey(keyHelp, 0, 0)
	until("they go when it is let go", func() bool { return fade() == 0 })
	click("?")
	until("the ? button shows them", func() bool { return fade() == 1 })
	click("?")
	until("and takes them away", func() bool { return fade() == 0 })
	down("?", 0)
	time.Sleep(400 * time.Millisecond)
	if fade() != 1 {
		t.Error("holding the ? button does not show them")
	}
	up()
	until("the ? button let go", func() bool { return fade() == 0 })

	click("Y")
	until("manual sync", func() bool { return bar().manual })
	if bar().locked {
		t.Error("locked before it was")
	}
	click("Enter")
	until("locked", func() bool { return !bar().manual && bar().locked })
	same("manual sync")

	injectMouse(5, 5, false, 0)
	groups := buttonGroups()
	click("F11")
	until("full screen, and the row goes", func() bool { return bar().full && place("F11").y0 > 0 })
	injectMouse(50, 50, false, 0) // Off the row, which the pointer can be on now.
	from := time.Now()
	until("the row goes", func() bool { return buttonGroups() == 0 })
	if d := time.Since(from); d < rowLinger-300*time.Millisecond || d > rowLinger+time.Second {
		t.Errorf("the row went after %v", d)
	}
	_, _, big, _ := windowState()
	time.Sleep(300 * time.Millisecond)
	if buttonGroups() != 0 {
		t.Error("the row came back by itself")
	}
	injectMouse(60, 60, false, 0)
	until("the mouse brings the row", func() bool { return buttonGroups() == 1 })
	if _, _, p, _ := windowState(); p != big {
		t.Errorf("the film went from %.1f%% to %.1f%%", big, p)
	}
	click("Space")
	until("play in full screen", func() bool { return bar().playing })
	click("Space")
	injectMouse(50, 50, false, 0)
	until("the row goes again", func() bool { return buttonGroups() == 0 })
	injectKey(keyHelp, 1, 0)
	until("the shortcuts bring the row", func() bool { return buttonGroups() == 2 && fade() == 1 })
	time.Sleep(peekTime)
	injectKey(keyHelp, 0, 0)
	until("and take it away", func() bool { return buttonGroups() == 0 })
	injectMouse(60, 60, false, 0)
	until("the row for the way back", func() bool { return buttonGroups() == 1 })
	click("F11")
	until("the window again", func() bool { _, _, _, full := windowState(); return !full && buttonGroups() == groups })
	rest()
	same("full screen and back")

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
