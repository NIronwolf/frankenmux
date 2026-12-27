// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

// The panel with the releases, by mouse, in a visible window with the ordinary main
// loop: more releases than fit, clicked, dragged onto the film, let go elsewhere,
// cancelled with Escape, picked and scrolled. The window keeps its size and the film its
// place through all of it. About twenty seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestReleasePanel -v -count=1
func TestReleasePanel(t *testing.T) {
	guiSampledEnabled(t)
	small := sampledFFmpeg(t, "window-a", "setsar=4/3") // Shown at 427x180.
	large := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	files := []string{small, small, large, small, small, small, small, small, small, small}
	first, last := 2, len(files)-1 // In the list, where the largest bit rate comes first; the others are the same.

	var seen struct {
		sync.Mutex
		rows   [10]barRect
		sides  [2]int
		picked int
		read   int
		list   barRect
	}
	rowHook = func(i int, at, list barRect) { // On the render owner, as ov.panel is.
		seen.Lock()
		defer seen.Unlock()
		seen.list = list
		if seen.rows[i], seen.sides, seen.picked = at, ov.panel.sides, ov.panel.picked; ov.panel.rows[i].facts != "" {
			seen.read |= 1 << i
		}
	}
	var top, bottom float64 // Of the list, set below.
	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() { statusHook, pictureHook, holdInject, rowHook = nil, nil, false, nil }()
	panelTo("right") // Where the list is a column.
	defer panelTo("")
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: [2]string{files[0], files[1]}, More: files[2:], Duration: 100}) }()

	row := func(i int) barRect {
		seen.Lock()
		defer seen.Unlock()
		return seen.rows[i]
	}
	state := func() ([2]int, int) {
		seen.Lock()
		defer seen.Unlock()
		return seen.sides, seen.picked
	}
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				sides, picked := state()
				w, h, percent, full := windowState()
				t.Fatalf("%s: not reached: list %.0f-%.0f, rows %v, sides %v, picked %d, window %dx%d, %.1f%%, full=%t, strip %q", what, top, bottom, seen.rows, sides, picked, w, h, percent, full, status.last())
			}
		}
	}
	sides := func(a, b int) func() bool {
		return func() bool { s, _ := state(); return s == [2]int{a, b} }
	}
	rest := func() { time.Sleep(150 * time.Millisecond) }
	mouse := func(x, y float64, down bool, mods int) { injectMouse(x, y, down, mods); rest() }
	middle := func(i int) (x, y float64) { r := row(i); return (r.x0 + r.x1) / 2, (r.y0 + r.y1) / 2 }
	// reach turns the wheel until a release is in sight.
	reach := func(i int) {
		t.Helper()
		mouse((row(first).x0+row(first).x1)/2, top+5, false, 0)
		until(fmt.Sprintf("release %d scrolled into sight", i), func() bool {
			r := row(i)
			if r.y0 < top-1 {
				injectWheel(.5)
			} else if r.y1 > bottom+1 {
				injectWheel(-.5)
			}
			return r.y0 >= top-1 && r.y1 <= bottom+1
		})
		rest()
	}
	// Each press comes after the pointer has been there for a moment, as by hand.
	click := func(i, mods int) {
		t.Helper()
		reach(i)
		x, y := middle(i)
		mouse(x, y, false, 0)
		mouse(x, y, true, mods)
		mouse(x, y, false, mods)
	}
	// drag takes a release to a part of the film's width and holds it there.
	drag := func(i int, to float64) (x, y float64) {
		t.Helper()
		reach(i)
		x, y = middle(i)
		mouse(x, y, false, 0)
		mouse(x, y, true, 0)
		x, y = to*row(i).x0, 60
		mouse(x-20, y, true, 0) // Still down: a move.
		mouse(x, y, true, 0)
		return
	}
	position := func() (p float64) { fmt.Sscanf(status.last(), "A PTS %f", &p); return }

	until("every file's facts", func() bool { seen.Lock(); defer seen.Unlock(); return seen.read == 1<<len(files)-1 })
	until("the largest first", func() bool { return row(first).y0 < row(0).y0 && row(0).y0 < row(1).y0 && row(1).y0 < row(3).y0 })
	if s, _ := state(); s != [2]int{0, 1} {
		t.Fatalf("the order changed the sides to %v", s)
	}
	injectKey(32, 1, 0)
	rest()
	injectKey(48+5, 1, 0)
	until("a jump", func() bool { return position() > 30 })
	rest()
	at := position()
	injectKey(48+3, 1, 4) // Room for a few releases, not for all.
	until("200%", func() bool { _, _, percent, _ := windowState(); return math.Abs(percent-200) < .3 })
	rest()
	mouse((row(0).x0+row(0).x1)/2, 150, false, 0)
	injectWheel(100)
	rest()
	top = row(first).y0
	seen.Lock()
	bottom = seen.list.y1
	seen.Unlock()
	if row(last).y0 < bottom {
		t.Fatalf("the list fits: its last release is at %v, the list ends at %.0f", row(last), bottom)
	}
	w0, h0, _, _ := windowState()
	same := func(what string) {
		t.Helper()
		if w, h, _, _ := windowState(); w != w0 || h != h0 {
			t.Fatalf("%s: the window went from %dx%d to %dx%d", what, w0, h0, w, h)
		}
		if p := position(); math.Abs(p-at) > .05 {
			t.Fatalf("%s: the film went from %.3f to %.3f s", what, at, p)
		}
	}

	click(3, 0)
	until("a click puts it on the right", sides(0, 3))
	same("a click")
	click(2, 1)
	until("Shift+click puts it on the left", sides(2, 3))
	rest()
	same("a larger picture on the left")
	x, y := drag(1, .25)
	mouse(x, y, false, 0)
	until("dragged onto the left half", sides(1, 3))
	x, y = drag(0, .75)
	mouse(x, y, false, 0)
	until("dragged onto the right half", sides(1, 0))
	x, y = drag(0, .25)
	mouse(x, y, false, 0)
	until("the right one dragged to the left: swapped", sides(0, 1))
	same("three drags")

	x, y = drag(2, .25)
	injectKey(keyEscape, 1, 0)
	rest()
	mouse(x, y, false, 0)
	x, y = drag(2, .25)
	_, below := middle(2)
	mouse(row(2).x0+20, below, true, 0)
	mouse(row(2).x0+20, below, false, 0) // Back in the panel.
	rest()
	if s, _ := state(); s != [2]int{0, 1} {
		t.Fatalf("a drag cancelled or let go off the film changed the sides to %v", s)
	}
	click(2, 0)
	until("a click after a cancelled drag", sides(0, 2))

	pick := func(i int) {
		reach(i)
		r := row(i)
		k := (r.y1 - r.y0) / cardColumn
		mouse(r.x0+40*k, r.y1-25*k, true, 0)
		mouse(r.x0+40*k, r.y1-25*k, false, 0)
	}
	picked := func(i int) func() bool { return func() bool { _, p := state(); return p == i } }
	pick(1)
	until("picked by its button", picked(1))
	pick(1)
	until("not picked any more", picked(-1))
	injectKey(keyKeep, 1, 0)
	until("G picks the right one", picked(2))
	if s, _ := state(); s != [2]int{0, 2} {
		t.Fatalf("picking changed the sides to %v", s)
	}

	click(last, 0)
	until("the last one clicked", sides(0, last))
	injectKey(keyNextRelease, 1, 0)
	until("Down goes round", sides(0, first))
	until("and shows it in the list", func() bool { return row(first).y0 >= top-1 && row(first).y1 <= bottom+1 })
	same("scrolling")

	injectKey(keyPanel, 1, 0)
	until("the panel hidden", func() bool { return !panelIn() && buttonGroups() == 1 })
	injectKey(keyNextRelease, 1, 0)
	until("a hidden panel's change is told on the picture", func() bool { return strings.HasPrefix(picture.last(), "RIGHT: 3 OF 10") })
	same("hiding the panel")
	injectKey(keyFullscreen, 1, 0)
	until("full screen", func() bool { _, _, _, full := windowState(); return full && buttonGroups() == 0 })
	injectKey(keyPanel, 1, 0)
	rest()
	if panelIn() {
		t.Error("the panel is there in full screen")
	}
	injectKey(keyFullscreen, 1, 0)
	until("the window with the panel", func() bool { _, _, _, full := windowState(); return !full && panelIn() })
	rest()
	same("full screen and back")

	injectKey(keySwapSides, 1, 0)
	until("swapped", sides(1, 0))
	injectKey(keyPrevRelease, 1, 1) // Past 2, which is on the right.
	until("a new left side", sides(first, 0))
	same("before Alt+2")
	injectKey(48+2, 1, 4)
	until("Alt+2 goes by the new left picture", func() bool {
		w, _, percent, _ := windowState()
		return math.Abs(percent-100) < .3 && math.Abs(float64(w-beside()-640)) <= 2
	})

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
