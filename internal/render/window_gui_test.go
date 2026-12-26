// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

// The window opens for a picture at 100%, follows the size keys, and full screen
// comes and goes with F alone. Escape does none of that and does not quit. The two
// files show different films, so the automatic sync counts up over the picture and
// its refusal stays there until a key. Visible window, the ordinary main loop, about
// half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestWindowSizes -v -count=1
func TestWindowSizes(t *testing.T) {
	guiSampledEnabled(t)
	// A is shown at 427x180 (its pixels are not square). B is larger and taller, so
	// at 100% the shared frame is 427x240. The panel, where there is one, comes on top.
	a := sampledFFmpeg(t, "window-a", "setsar=4/3")
	b := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	const w, h = 427, 240
	strip := float64(18*stripLines() + min(4, stripLines()))

	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() { statusHook, pictureHook, holdInject = nil, nil, false }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: [2]string{a, b}, AutoSync: true, Duration: 100}) }()

	until := func(what string, d time.Duration, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(d); !cond(); time.Sleep(20 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				gw, gh, percent, full := windowState()
				t.Fatalf("%s: not reached: window %dx%d, %.1f%%, full=%t, strip %q, picture %q", what, gw, gh, percent, full, status.last(), picture.last())
			}
		}
	}
	alt := func(digit int) { injectKey(48+digit, 1, 4) }
	// The window can miss by a pixel under display scaling; the picture must not.
	shows := func(scale float64) func() bool {
		return func() bool {
			gw, gh, percent, full := windowState()
			near := func(got int, want float64) bool { return math.Abs(float64(got)-want) <= 2 }
			return !full && near(gw, w*scale+float64(panelBeside())) && (panelBeside() > 0) == barBuilt && near(gh, h*scale+strip+float64(rowPixels())) && math.Abs(percent-100*scale) < .2 &&
				strings.Contains(status.last(), fmt.Sprintf("\n%.0f%%", 100*scale))
		}
	}
	position := func() (p float64) {
		fmt.Sscanf(status.last(), "A PTS %f", &p)
		return
	}
	until("the first picture", 20*time.Second, func() bool { return status.last() != "" })
	until("100% when opened", 2*time.Second, shows(1))
	until("sync progress", 30*time.Second, func() bool { return strings.HasPrefix(picture.last(), "SYNCING ") })
	const refusal = "NOT SYNCED - THE TWO DO NOT LOOK LIKE THE SAME VIDEO"
	until("the refusal", 60*time.Second, func() bool { return picture.last() == refusal })
	time.Sleep(noticeDuration + time.Second)
	if picture.last() != refusal {
		t.Errorf("the refusal went away by itself: %q", picture.last())
	}
	from := position()
	injectKey(keyEscape, 1, 0)
	until("a key takes the refusal away", 2*time.Second, func() bool { return picture.last() == "" })

	for i, scale := range []float64{.5, 1, 2} {
		alt(i + 1)
		until(fmt.Sprintf("Alt+%d", i+1), 2*time.Second, shows(scale))
		until("the percentage on the picture", time.Second, func() bool { return picture.last() == fmt.Sprintf("%.0f%%", 100*scale) })
	}
	until("the percentage goes away", 3*time.Second, func() bool { return picture.last() == "" })
	alt(4)
	until("Alt+4", 2*time.Second, func() bool { _, _, p, full := windowState(); return p > 201 && !full })
	for _, d := range []int{0, 5, 9} {
		alt(d)
	}
	time.Sleep(300 * time.Millisecond)
	if p := position(); p < from || p > from+20 {
		t.Errorf("Alt+digit jumped: from %.1f to %.1f s", from, p)
	}
	alt(1)
	until("back to 50%", 2*time.Second, shows(.5))

	injectKey(keyFullscreen, 1, 0)
	until("full screen", 3*time.Second, func() bool { gw, _, p, full := windowState(); return full && gw > 2*w && p > 201 })
	injectKey(keyEscape, 1, 0)
	alt(2)
	time.Sleep(500 * time.Millisecond)
	if _, _, _, full := windowState(); !full {
		t.Error("Escape or a size key left full screen")
	}
	injectKey(48+5, 1, 0)
	until("a plain digit jumps, in full screen too", 3*time.Second, func() bool { p := position(); return p >= 34 && p < 40 })
	injectKey(keyFullscreen, 1, 0)
	until("the window as it was", 3*time.Second, shows(.5))
	injectKey(keyEscape, 1, 0)
	time.Sleep(500 * time.Millisecond)
	until("still running after Escape", time.Second, shows(.5))

	injectKey(keyQuit, 1, 0)
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Q did not quit")
	}
}
