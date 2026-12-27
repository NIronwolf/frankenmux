// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"
	"testing"
	"time"
)

// The split and the mouse, with the ordinary main loop: it follows over the film, stays
// where it is everywhere else, and a click in place holds it. The line comes with the
// mouse and fades. Visible window, about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestSplitFollows -v -count=1
func TestSplitFollows(t *testing.T) {
	guiSampledEnabled(t)
	file := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	var status statusLog
	places := make(chan map[string]barRect, 1)
	seen := map[string]barRect{} // On the render owner.
	placeHook = func(name string, at barRect) {
		seen[name] = at
		select {
		case <-places:
		default:
		}
		now := map[string]barRect{}
		for k, v := range seen {
			now[k] = v
		}
		places <- now
	}
	panelTo("right") // Where the list is a column.
	defer panelTo("")
	statusHook, holdInject = status.add, true
	defer func() { statusHook, holdInject, placeHook = nil, false, nil }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{file, file}, Duration: 120, AutoSync: true})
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
				at, held, line := splitState()
				t.Fatalf("%s: not reached: split %.3f, held %t, line %.2f, strip %q", what, at, held, line, status.last())
			}
		}
	}
	rest := func() { time.Sleep(150 * time.Millisecond) }
	var wide, high float64
	until("the film with its panel", func() bool {
		if status.last() == "" || !panelIn() || buttonGroups() != 2 {
			return false
		}
		w, _, percent, _ := windowState()
		wide, high = float64(w)-float64(layoutNow().panel.w), 360*percent/100
		return true
	})
	rest()
	// The mouse is in window units, which are more than a pixel on a scaled Wayland display.
	var unit float64
	currentRenderer.call(func() { unit = float64(look.unit) })
	w0, _, _, _ := windowState()
	wide, high = wide/unit, high/unit
	// The film fills the room beside the panel, or lies in its middle.
	film := 640 * high / 360
	x := func(part float64) float64 { return (wide-film)/2 + part*film }
	room := layoutNow().room
	y := (float64(room.y) + float64(room.h)/2) / unit
	split := func(what string, want float64, wantHeld bool) {
		t.Helper()
		if at, held, _ := splitState(); math.Abs(at-want) > .01 || held != wantHeld {
			t.Fatalf("%s: the split is at %.3f, held %t; want %.3f, %t", what, at, held, want, wantHeld)
		}
	}
	line := func() float64 { _, _, l := splitState(); return l }
	move := func(px, py float64) { injectMove(px, py) }

	split("at the start", .5, true)
	if line() != 0 {
		t.Error("a line before the mouse has moved")
	}
	move(x(.8), y)
	split("the mouse on the film at the start", .5, true)
	injectMouse(x(.8), y, true, 0)
	injectMouse(x(.8), y, false, 0)
	split("let go", .5, false)
	move(x(.3), y)
	split("the mouse on the film", .3, false)
	if line() != 1 {
		t.Error("no line at the split")
	}
	time.Sleep(700 * time.Millisecond)
	if line() != 1 {
		t.Error("the line went too soon")
	}
	time.Sleep(700 * time.Millisecond)
	if line() != 0 {
		t.Error("the line did not fade")
	}
	move(x(.7), y)
	split("moved on", .7, false)

	// The row, the position bar, a button and the panel leave it alone.
	at := <-places
	for _, name := range []string{"position", "M"} {
		r := at[name]
		px, py := (r.x0+r.x1)/2, (r.y0+r.y1)/2
		injectMouse(px, py, false, 0)
		rest()
		injectMouse(px, py, true, 0)
		injectMove(px, y) // Off it, onto the film, still pressed.
		split(name+" dragged onto the film", .7, false)
		injectMouse(px, py, false, 0)
		split(name, .7, false)
	}
	panel := wide + 40
	injectMouse(panel, y, false, 0)
	split("the panel", .7, false)
	injectMouse(panel, y, true, 0)
	injectMove(x(.2), y)
	split("a release dragged onto the film", .7, false)
	injectKey(keyEscape, 1, 0)
	rest()
	injectMouse(x(.2), y, false, 0)
	move(x(.4), y)
	split("the film again", .4, false)

	// A click holds, with a little movement too; a drag is no click.
	injectMouse(x(.4), y, true, 0)
	move(x(.4)+2, y)
	split("pressed", .4, false)
	injectMouse(x(.4)+2, y, false, 0)
	split("a click", .4+2/film, true)
	move(x(.9), y)
	split("held", .4+2/film, true)
	if line() != 1 {
		t.Error("the line does not show where the held split is")
	}
	injectMouse(x(.9), y, true, 0)
	move(x(.8), y)
	move(x(.9), y)
	injectMouse(x(.9), y, false, 0)
	split("a drag, back to where it began", .4+2/film, true)
	injectMouse(x(.9), y, true, 0)
	injectMouse(x(.9), y, false, 0)
	split("another click, and the split waits for the mouse", .4+2/film, false)
	move(x(.93), y)
	split("the mouse moves on", .93, false)
	move(x(.9), y)
	injectMouse(x(.9), y, true, 0)
	move(x(.5), y)
	split("still during a drag", .9, false)
	injectMouse(x(.5), y, false, 0)
	split("after the drag", .9, false)
	move(x(.9), y)

	// A double click maximizes and restores, and does not move the split, held or not.
	click := func(px, py float64) {
		injectMouse(px, py, true, 0)
		injectMouse(px, py, false, 0)
	}
	full := func(want bool) func() bool {
		return func() bool {
			w, _, _, _ := windowState()
			return (w == w0) != want
		}
	}
	time.Sleep(500 * time.Millisecond)
	click(x(.9), y)
	move(x(.2), y)
	split("held", .9, true)
	click(x(.2), y)
	split("the first of two clicks", .9, false)
	move(x(.2)+1, y)
	split("a little movement between them", .9, false)
	click(x(.2)+1, y)
	split("a double click on the film", .9, true)
	until("maximized", full(true))
	time.Sleep(500 * time.Millisecond)
	click(10, 10)
	click(10, 10)
	split("another double click", .9, true)
	until("restored", full(false))
	time.Sleep(500 * time.Millisecond)
	click(x(.6), y)
	move(x(.6)+10, y)
	split("following again", .6+10/film, false)
	// The margin left of the cards of the panel. A single click there does nothing.
	open := wide + 3
	click(open, y)
	time.Sleep(500 * time.Millisecond)
	split("a click on an open area", .6+10/film, false)
	click(open, y)
	click(open, y)
	until("maximized from the panel", full(true))
	time.Sleep(500 * time.Millisecond)
	click(open, y)
	click(open, y)
	until("restored again", full(false))
	time.Sleep(500 * time.Millisecond)
	move(x(.9), y)

	// One picture: no split and no line.
	time.Sleep(1400 * time.Millisecond)
	injectKey(keyTab, 1, 0)
	rest()
	rest()
	move(x(.1), y)
	injectMouse(x(.1), y, true, 0)
	injectMouse(x(.1), y, false, 0)
	split("the sound panel", .9, false)
	if line() != 0 {
		t.Error("a line in the sound panel")
	}
	injectKey(keyTab, 1, 1)
	rest()
	rest()
	move(x(.6), y)
	split("the picture panel again", .6, false)

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
