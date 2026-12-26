// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// What I shows over the film, with the ordinary main loop: both sides apart from each
// other and on the film in every window size, one side in the sound panel, and the mouse
// going through. Visible window, about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestInfoOverFilm -v -count=1
func TestInfoOverFilm(t *testing.T) {
	guiSampledEnabled(t)
	plain := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	long := filepath.Join(t.TempDir(), "A.Film.With.A.Long.Name."+strings.Repeat("And.Longer.", 8)+"mkv")
	if b, err := exec.Command("ffmpeg", "-v", "error", "-i", plain, "-f", "lavfi", "-i", "sine", "-shortest", "-c:v", "copy", "-c:a", "ac3",
		"-metadata", "title=A Film (100% %s)", "-metadata:s:a:0", "language=fre", long).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	var mu sync.Mutex
	places, info := map[string]barRect{}, [2]releaseInfo{}
	placeHook = func(name string, at barRect) {
		mu.Lock()
		defer mu.Unlock()
		places[name], info = at, ov.bar.info
	}
	holdInject = true
	defer func() { holdInject, placeHook = false, nil }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{long, plain}, Duration: 120, AutoSync: true})
	}()
	shown := func() [2]releaseInfo { mu.Lock(); defer mu.Unlock(); return info }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached: %+v", what, shown())
			}
		}
	}
	rest := func() { time.Sleep(400 * time.Millisecond) }
	// where is the place of both sides in the frames from now on.
	where := func() (l, r barRect) {
		mu.Lock()
		delete(places, "info 0")
		delete(places, "info 1")
		mu.Unlock()
		currentRenderer.call(forceRedraw)
		rest()
		mu.Lock()
		defer mu.Unlock()
		return places["info 0"], places["info 1"]
	}
	// apart checks a frame with both sides, each in its corner and at most 40% of the film wide.
	apart := func(what string) (l, r barRect) {
		t.Helper()
		l, r = where()
		var unit float64
		currentRenderer.call(func() { unit = float64(imgui.CurrentIO().DisplayFramebufferScale().X) })
		_, _, percent, _ := windowState()
		film := 640 * percent / 100 / unit
		if l.x1 <= l.x0 || r.x1 <= r.x0 || l.x1 >= r.x0 || l.y0 != r.y0 || math.Abs(r.x1-l.x0-film) > 1.5 || max(l.y1, r.y1)-l.y0 > film*9/16 || max(l.x1-l.x0, r.x1-r.x0) > .4*film+1 {
			t.Errorf("%s: left %v, right %v, on a film %.0f wide", what, l, r, film)
		}
		return
	}

	until("the panel", func() bool { mu.Lock(); defer mu.Unlock(); return places["position"] != (barRect{}) })
	rest()
	w0, h0, percent0, _ := windowState()
	injectKey(keyInfo, 1, 0)
	until("the facts and the sound", func() bool {
		i := shown()
		return i[0].title == "A Film (100% %s)" && strings.HasPrefix(i[0].facts, "640x360, H.264, 24 fps\nSDR") &&
			i[0].file == filepath.Base(long) && i[0].folder == filepath.Dir(long) &&
			strings.HasPrefix(i[0].sound, "Sound: French, AC-3") && strings.HasSuffix(i[0].sound, "from version 1") &&
			i[1].file == filepath.Base(plain) && i[1].title == "" && i[1].sound == "" && strings.HasPrefix(i[1].facts, "640x360")
	})
	l, r := apart("the window")
	// Where they are, in the lower corners, and nothing below the row.
	if i := shown(); !strings.HasSuffix(i[0].place, "Shown at 100%") || !strings.Contains(i[0].place, "picture ") || !strings.Contains(i[1].place, "ynced") {
		t.Errorf("the places: %q, %q", i[0].place, i[1].place)
	}
	mu.Lock()
	below := [2]barRect{places["place 0"], places["place 1"]}
	mu.Unlock()
	if below[0].x0 != l.x0 || math.Abs(below[1].x1-r.x1) > 1 || below[0].y0 < l.y1 || below[1].y0 < r.y1 || math.Abs(below[0].y1-below[1].y1) > 1 {
		t.Errorf("the lower corners are at %v, under %v and %v", below, l, r)
	}
	x, y := (l.x0+l.x1)/2, (l.y0+l.y1)/2
	injectMouse(x-30, y, true, 0) // Lets the split go.
	injectMouse(x-30, y, false, 0)
	injectMove(x, y)
	rest()
	if at, _, _ := splitState(); math.Abs(at-(x-l.x0)/(r.x1-l.x0)) > .01 {
		t.Errorf("the split is at %.3f with the mouse at %.0f of %v and %v", at, x, l, r)
	}
	if w, h, p, _ := windowState(); w != w0 || h != h0 || p != percent0 {
		t.Errorf("the window went from %dx%d to %dx%d", w0, h0, w, h)
	}
	injectKey(keyManualSync, 1, 0)
	rest()
	apart("manual sync")
	injectKey(keyEscape, 1, 0)
	rest()

	for digit, percent := range map[int]float64{1: 50, 3: 200, 2: 100} {
		injectKey(48+digit, 1, 4)
		until("the window's size", func() bool { _, _, p, _ := windowState(); return math.Abs(p-percent) < .5 })
		apart("another size")
	}
	injectKey(keyTab, 1, 0)
	until("one side in the sound panel", func() bool { i := shown(); return i[0].file != "" && i[1].file == "" })
	if l, r := where(); l == (barRect{}) || r != (barRect{}) {
		t.Errorf("the sound panel: left %v, right %v", l, r)
	}
	injectKey(keyTab, 1, 0)
	until("both again", func() bool { return shown()[1].file != "" })
	injectKey(keyFullscreen, 1, 0)
	until("full screen", func() bool { _, _, _, full := windowState(); return full })
	time.Sleep(rowLinger) // The row goes, and what is shown stays.
	apart("full screen")
	injectKey(keyInfo, 1, 0)
	rest()
	if l, r := where(); l != (barRect{}) || r != (barRect{}) {
		t.Errorf("still there after another I: %v, %v", l, r)
	}

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
