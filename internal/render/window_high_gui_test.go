// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// A picture exactly as high as the display is shown at 100% in a window, with the panel
// beside it: the row lies over it, comes with the mouse and goes again. It needs a
// display of 2560x1440 with nothing on it, such as mutter's virtual one.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestWindowSizesAllOfTheHeight -v -count=1
func TestWindowSizesAllOfTheHeight(t *testing.T) {
	guiSampledEnabled(t)
	var mu sync.Mutex
	var bar barState
	rowHigh := 0.
	placeHook = func(name string, at barRect) {
		mu.Lock()
		defer mu.Unlock()
		if bar = ov.bar; name == "F11" {
			rowHigh = at.y1
		}
	}
	panelTo("right")
	defer panelTo("")
	holdInject = true
	defer func() { placeHook, holdInject = nil, false }()
	const high = 1440
	file := sampledFFmpeg(t, "window-high", fmt.Sprintf("scale=1920:%d,setsar=1", high))
	done := make(chan error, 1)
	go func() { done <- Run(Options{Paths: [2]string{file, file}, Duration: 60}) }()
	shown := func() barState { mu.Lock(); defer mu.Unlock(); return bar }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				w, h, percent, full := windowState()
				t.Fatalf("%s: not reached: window %dx%d, %.1f%%, full=%t, panel %t, bar %+v", what, w, h, percent, full, panelIn(), shown())
			}
		}
	}
	all := func() bool {
		w, h, percent, full := windowState()
		return !full && percent == 100 && h == high && panelIn() && w == 1920+beside() && rowOver()
	}
	move := func(x, y float64) { injectMove(x, y); time.Sleep(50 * time.Millisecond) }
	until("the first picture", func() bool { return shown().over || shown().row })
	time.Sleep(500 * time.Millisecond)
	if _, h, _, _ := windowState(); h != high {
		injectKey(keyQuit, 1, 0)
		<-done
		t.Skipf("this display is not %d high", high)
	}
	until("100% when opened", func() bool { // The desktop may maximize a window this large.
		_, _, percent, full := windowState()
		return !full && percent == 100 && rowOver()
	})
	injectKey(48+1, 1, 4)
	until("Alt+1 has the row below", func() bool {
		_, h, percent, _ := windowState()
		return percent == 50 && h == high/2+under() && !rowOver() && shown().row
	})
	injectKey(257, 1, 4)
	until("Alt+Enter", all)
	until("the row goes", func() bool { return !shown().row })
	move(500, 500)
	until("the row comes with the mouse", func() bool { return shown().row })
	mu.Lock()
	if rowHigh > high || rowHigh < high-90 {
		t.Errorf("the row ends at %.0f of %d", rowHigh, high)
	}
	mu.Unlock()
	until("and goes when it rests", func() bool { return !shown().row })
	move(2000, 500)
	move(2010, 500)
	time.Sleep(300 * time.Millisecond)
	if shown().row {
		t.Error("the row came for the mouse in the panel")
	}
	injectKey(keyFullscreen, 1, 0)
	until("full screen", func() bool { _, _, _, full := windowState(); return full })
	injectKey(keyFullscreen, 1, 0)
	until("the window as it was", all)
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
