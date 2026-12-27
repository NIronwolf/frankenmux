// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Files dropped on the window, from an empty window to four releases, with the ordinary
// main loop: what is no video, a file alone, the second one, a third while two play, a
// folder, one side, one that is there already, and the sound panel. Visible window,
// about fifteen seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestDropFiles -v -count=1
func TestDropFiles(t *testing.T) {
	guiSampledEnabled(t)
	small := sampledFFmpeg(t, "window-a", "setsar=4/3")
	large := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	dir := t.TempDir()
	link := func(from, name string) string {
		t.Helper()
		to := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(from, to); err != nil {
			t.Fatal(err)
		}
		return to
	}
	first, second := link(small, "Film [1978] 'a b'.mkv"), link(large, "Film '映画' é.mkv")
	third := link(small, "third.mkv")
	link(large, "folder/five.mkv")
	link(small, "folder/four.mkv")
	link(small, "folder/notes.txt")
	text := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(text, []byte("no film"), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var panel panelState
	rowHook = func(int, barRect, barRect) { mu.Lock(); defer mu.Unlock(); panel = ov.panel }
	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() { statusHook, pictureHook, holdInject, rowHook = nil, nil, false, nil }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Duration: 120, StartPaused: true, AutoSyncOthers: true, AutoSync: true}) }()
	shown := func() panelState { mu.Lock(); defer mu.Unlock(); return panel }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached: %+v, strip %q, picture %q", what, shown(), status.last(), picture.last())
			}
		}
	}
	list := func(n, left, right int) func() bool {
		return func() bool { p := shown(); return len(p.rows) == n && p.sides == [2]int{left, right} }
	}
	position := func() (p float64) { fmt.Sscanf(status.last(), "A PTS %f", &p); return }

	until("the empty window", func() bool { w, h, _, _ := windowState(); return w == 1280 && h == 720 && currentRenderer != nil })
	injectDrop(10, 10, text)
	until("no video", func() bool { return picture.last() == "NOT A VIDEO: NOTES.TXT" })
	injectDrop(10, 10, first)
	until("one file", list(1, 0, 0))
	until("its picture and the hint", func() bool { return strings.Contains(status.last(), dropAnother) })
	until("a window for it", func() bool {
		w, _, percent, _ := windowState()
		return math.Abs(percent-100) < .3 && math.Abs(float64(w-beside()-427)) <= 2
	})
	until("its facts", func() bool { return shown().rows[0].facts != "" })
	if p := shown(); !p.alone || p.rows[0].name != "Film [1978] 'a b'" {
		t.Errorf("the panel with one file: %+v", p)
	}
	for _, key := range []int{keyManualSync, keySwapSides, keyNextRelease, keyPrevRelease, keySetAnchor} {
		injectKey(key, 1, 0)
	}
	until("keys for two", func() bool { return picture.last() == dropAnother })
	injectKey(48+5, 1, 0)
	until("a jump", func() bool { return position() > 30 })
	at := position()
	injectKey(keyForward, 1, 1)
	injectKey(keyForward, 0, 1)
	until("a step", func() bool { return position() > at+.01 })
	injectKey(keyTab, 1, 0)
	until("the sound panel", func() bool { return strings.Contains(status.last(), "SOUND") })
	injectKey(keyTab, 1, 1)
	until("back", func() bool { return strings.Contains(status.last(), dropAnother) })
	at = position()

	injectDrop(-1, -1, second)
	until("the second on the right", list(2, 0, 1))
	until("the pair", func() bool {
		return !strings.Contains(status.last(), dropAnother) && strings.Contains(status.last(), "\nB PTS")
	})
	if p := position(); math.Abs(p-at) > .05 {
		t.Errorf("the film went from %.3f to %.3f s", at, p)
	}
	injectDrop(-1, -1, second)
	until("there already", func() bool { return picture.last() == "ALREADY IN THE LIST" })

	injectKey(32, 1, 0)
	until("playing", func() bool { return position() > at+.5 })
	until("the end of the sync", func() bool {
		p := picture.last()
		return p != "" && !strings.HasPrefix(p, "SYNCING") && p != "ALREADY IN THE LIST"
	})
	// Nothing stops while a third one comes.
	before, start, largest, last := position(), time.Now(), time.Duration(0), time.Now()
	injectDrop(-1, -1, third)
	for p := before; time.Since(start) < 2*time.Second; time.Sleep(time.Millisecond) {
		if q := position(); q != p {
			p, largest, last = q, max(largest, time.Since(last)), time.Now()
		}
	}
	if !list(3, 0, 1)() || position() < before+1.6 || largest > 250*time.Millisecond {
		t.Errorf("a third file: from %.3f to %.3f s in 2 s, still for %v at most, %+v", before, position(), largest, shown())
	}
	injectKey(32, 1, 0)

	injectDrop(-1, -1, filepath.Join(dir, "folder"))
	until("a folder", list(5, 0, 1))
	var names []string
	for _, r := range shown().rows[3:] {
		names = append(names, r.name)
	}
	if !slices.Equal(names, []string{"five", "four"}) {
		t.Errorf("the folder gave %q", names)
	}
	injectDrop(120, 60, third)
	until("one that is there, on the left half", list(5, 2, 1))
	injectDrop(120, 60, second)
	until("the right one on the left half: swapped", list(5, 1, 2))
	injectKey(keyFullscreen, 1, 0)
	until("full screen", func() bool { _, _, _, full := windowState(); return full })
	time.Sleep(300 * time.Millisecond)
	w, _, _, _ := windowState()
	var unit float64
	currentRenderer.call(func() { unit = float64(look.unit) })
	injectDrop(.6*float64(w)/unit, 300, first)
	injectKey(keyFullscreen, 1, 0)
	until("on the right half in full screen", func() bool { return list(5, 1, 0)() })

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}

	// Of files that come together the largest is on the left.
	go func() { done <- Run(Options{Duration: 20, StartPaused: true}) }()
	time.Sleep(time.Second)
	injectDrop(10, 10, third, first, second)
	until("three at once", func() bool {
		p := shown()
		return list(3, 0, 1)() && p.rows[0].facts != "" && p.rows[0].name == shortNames([]string{second, first, third})[0]
	})
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}

	// An empty window can be closed again.
	go func() { done <- Run(Options{Duration: 20}) }()
	time.Sleep(time.Second)
	from := time.Now()
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil || time.Since(from) > 5*time.Second {
		t.Fatalf("closing an empty window: %v after %v", e, time.Since(from))
	}
}
