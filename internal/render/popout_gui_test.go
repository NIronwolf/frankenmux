// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// panelRun is the program with two titles in its list, for the tests of the panel's window.
type panelRun struct {
	t               *testing.T
	done            chan error
	status, picture statusLog
	mu              sync.Mutex
	shown           browseState
	places          map[string]barRect
	rows            [2]barRect
}

func startPanelRun(t *testing.T, o Options) *panelRun {
	t.Helper()
	guiSampledEnabled(t)
	dir, state := t.TempDir(), t.TempDir()
	small, large := sampledFFmpeg(t, "window-a", "setsar=4/3"), sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	for name, from := range map[string]string{"Amber Road (1999) 720p.mkv": small, "Amber Road (1999) 1080p.mkv": large, "Winter Lake (2001) 720p.mkv": small, "Winter Lake (2001) 1080p.mkv": large} {
		if err := os.Link(from, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}, titles.Folder{Path: dir, Kind: titles.Movies})
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s }
	placeHook = func(n string, at barRect) { r.mu.Lock(); defer r.mu.Unlock(); r.places[n] = at }
	rowHook = func(i int, at, _ barRect) { r.mu.Lock(); defer r.mu.Unlock(); r.rows[i] = at }
	statusHook, pictureHook = r.status.add, r.picture.add
	t.Cleanup(func() {
		statusHook, pictureHook, browseHook, placeHook, rowHook = nil, nil, nil, nil, nil
		lib.Close()
	})
	o.Titles, o.Duration = lib, 200
	go func() { r.done <- Run(o) }()
	r.until("the list of titles", func() bool { return len(r.list().titles) == 2 })
	return r
}

func (r *panelRun) list() browseState { r.mu.Lock(); defer r.mu.Unlock(); return r.shown }

func (r *panelRun) until(what string, cond func() bool) {
	r.t.Helper()
	for end := time.Now().Add(15 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		select {
		case e := <-r.done:
			r.t.Fatalf("%s: the program ended: %v", what, e)
		default:
		}
		if time.Now().After(end) {
			w, h, percent, full := windowState()
			r.t.Fatalf("%s: not reached: own window %t, window %dx%d, %.1f%%, full=%t, strip %q", what, panelOut(), w, h, percent, full, r.status.last())
		}
	}
}

// place is where something of the panel is, once it stays there.
func (r *panelRun) place(name string) (at barRect) {
	r.t.Helper()
	var since time.Time
	currentRenderer.call(func() { // Drawn again where it is now.
		r.mu.Lock()
		defer r.mu.Unlock()
		clear(r.places)
		r.rows = [2]barRect{}
		ov.settle, pop.o.settle = 4, 4
		forceRedraw()
	})
	r.until("a place for "+name, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		now, ok := r.places[name]
		if i, card := map[string]int{"card 0": 0, "card 1": 1}[name]; card {
			now, ok = r.rows[i], true
		}
		if now != at {
			at, since = now, time.Now()
		}
		return ok && now != barRect{} && time.Since(since) > 150*time.Millisecond
	})
	return
}

// scrolledTo turns the wheel until a thing in the panel's list is in sight, and returns where it is.
func scrolledTo(place func() (at, list barRect)) barRect {
	at, list := place()
	for range 100 {
		up := at.y0 < list.y0
		if !up && at.y1 <= list.y1 {
			break
		}
		injectMove((list.x0+list.x1)/2, (list.y0+list.y1)/2)
		injectWheel(map[bool]float64{true: .5, false: -.5}[up])
		time.Sleep(100 * time.Millisecond)
		at, list = place()
	}
	return at
}

// press clicks on something of the panel, in the window that it is in.
func (r *panelRun) press(name string, mods int) {
	r.t.Helper()
	at, mouse := r.place(name), injectMouse
	if panelOut() {
		mouse = injectPanelMouse
	}
	x, y := at.x0+15, at.y1-6
	mouse(x, y, false, 0)
	time.Sleep(60 * time.Millisecond)
	mouse(x, y, true, mods)
	time.Sleep(60 * time.Millisecond)
	mouse(x, y, false, mods)
	time.Sleep(60 * time.Millisecond)
}

func (r *panelRun) quit() {
	r.t.Helper()
	injectKey(keyQuit, 1, 0)
	select {
	case e := <-r.done:
		if e != nil {
			r.t.Fatal(e)
		}
	case <-time.After(10 * time.Second):
		r.t.Fatal("Q did not quit")
	}
	if panelOut() {
		r.t.Error("the panel's window is still there")
	}
}

// panelOut is whether the panel's window is there and drawn.
func panelOut() bool {
	pop.Lock()
	open := pop.window != nil && !pop.closing && !pop.released
	pop.Unlock()
	if open {
		currentRenderer.call(func() { open = pop.ctx != nil && pop.frames > 0 })
	}
	return open
}

// filmMinimizes is whether the main window in full screen minimizes itself when it loses the
// focus, and whether it is minimized now.
func filmMinimizes() (auto, gone bool) {
	onMain(func() { auto, gone = mainMinimizes() })
	return
}

func panelSides() (sides [2]int) {
	currentRenderer.call(func() { sides = ov.panel.sides })
	return
}

// The panel in a window of its own: out and back by its button on each page, by C and by its
// close button, with the main window as large as before all the time; with a dialog open,
// while a title is chosen, and remembered to the next start. Visible windows, about 30 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run 'TestPanelWindow$' -v -count=1
func TestPanelWindow(t *testing.T) {
	holdInject = true
	defer func() { holdInject = false }()
	file := filepath.Join(t.TempDir(), "panel.json")
	r := startPanelRun(t, Options{PanelFile: file, StartPaused: true})
	open := func() {
		t.Helper()
		injectKey(keyEnter, 1, 0)
		injectKey(keyEnter, 0, 0)
		r.until("a title", func() bool { return strings.Contains(r.status.last(), "\nB PTS") })
	}
	open()
	r.until("the panel beside the picture", func() bool { return panelIn() })
	time.Sleep(500 * time.Millisecond)
	w0, h0, small, _ := windowState()
	is := func(what string, out, beside bool) {
		t.Helper()
		r.until(what, func() bool { return panelOut() == out && panelIn() == beside })
		time.Sleep(100 * time.Millisecond)
		w, h, percent, _ := windowState()
		if w != w0 || h != h0 {
			t.Fatalf("%s: the window went from %dx%d to %dx%d", what, w0, h0, w, h)
		}
		if percent < small-.01 || beside && percent > small+.01 {
			t.Fatalf("%s: the picture is at %.1f%%, and was at %.1f%% beside the panel", what, percent, small)
		}
	}
	for _, page := range []string{"Picture", "Sound", "Subtitles"} {
		if page != "Picture" {
			r.press(page, 0)
		}
		r.press("Pull panel out", 0)
		is(page+": pulled out", true, false)
		if page != "Subtitles" {
			r.press("Panel below", 0)
			is(page+": put back", false, true)
		}
	}
	r.press("Picture", 0)
	before := panelSides()
	r.press("card 1", 1) // Shift: on the left.
	r.until("a card put on the left", func() bool { return panelSides() != before })

	injectKey(keyPanel, 1, 0)
	is("hidden by C", false, false)
	injectKey(keyPanel, 1, 0)
	is("shown by C, where it was", true, false)

	// While a dialog is open in the main window, the panel does nothing.
	currentRenderer.call(func() { buildShown.list.open = true; forceRedraw() })
	time.Sleep(200 * time.Millisecond)
	before = panelSides()
	r.press("card 0", 1)
	time.Sleep(200 * time.Millisecond)
	if panelSides() != before {
		t.Error("the panel took a click while a dialog was open")
	}
	currentRenderer.call(func() { buildShown.list.open = false; forceRedraw() })
	time.Sleep(200 * time.Millisecond)

	// The list of titles, and back.
	injectKey(keyBack, 1, 0)
	r.until("the short line", func() bool { on := false; currentRenderer.call(func() { on = pop.o.bar.browse }); return on })
	if !panelOut() {
		t.Error("the panel's window went away with the title")
	}
	open()
	is("another title", true, false)

	// The marked files of the title: from the button in the panel's window to their page in the
	// main one, and back to the comparison.
	r.press("Mark 0", 0)
	r.until("a marked file", func() bool { on := false; currentRenderer.call(func() { on = pop.o.panel.marks.n == 1 }); return on })
	sides := panelSides()
	r.press("Marked files here", 0)
	r.until("the page with the marked file", func() bool {
		l := r.list()
		files, _ := l.inPage()
		away := false
		currentRenderer.call(func() { away = ov.bar.browse && pop.o.bar.browse })
		return away && l.cleaning && l.compared && l.only.key != "" && len(files) == 1
	})
	if !panelOut() {
		t.Error("the panel's window went away with the comparison")
	}
	back := r.place("Marked back")
	for _, down := range []bool{false, true, false} {
		injectMouse(back.x0+15, back.y1-6, down, 0)
		time.Sleep(60 * time.Millisecond)
	}
	r.until("the comparison again", func() bool {
		on := false
		currentRenderer.call(func() { on = !ov.bar.browse && !pop.o.bar.browse && pop.o.panel.marks.n == 1 })
		return on && panelSides() == sides
	})
	is("back in the comparison", true, false)
	r.press("Mark 0", 0)
	r.until("the mark taken away", func() bool { on := false; currentRenderer.call(func() { on = pop.o.panel.marks.n == 0 }); return on })

	// Its close button puts it back.
	onMain(func() { click(keyPutPanel) })
	is("closed", false, true)
	r.press("Pull panel out", 0)
	is("out again", true, false)
	for range 10 { // Without waiting for one to end.
		injectKey(keyPanel, 1, 0)
		time.Sleep(20 * time.Millisecond)
	}
	is("ten times C", true, false)
	r.quit()

	p, err := readPanelPlace(file)
	if err != nil || !p.Out || p.Width != panelWindowWide || p.Height != panelWindowHigh {
		t.Fatalf("remembered: %+v, %v", p, err)
	}
	p.Width, p.Height = 520, 610
	if err := p.write(file); err != nil {
		t.Fatal(err)
	}
	r = startPanelRun(t, Options{PanelFile: file, StartPaused: true})
	r.until("out from the start", panelOut)
	pop.Lock()
	at := pop.state
	pop.Unlock()
	unscaled := func(n float64) int { return int(math.Round(n / float64(at.scale))) }
	if w, h := unscaled(float64(at.fw)), unscaled(float64(at.fh)); w != 520 || h != 610 {
		t.Errorf("the panel's window is %dx%d at 100%%: %+v", w, h, at)
	}
	r.press("Put panel back", 0) // Also from the short line.
	r.until("put back in the list", func() bool { return !panelOut() })
	r.quit()
	if p, err := readPanelPlace(file); err != nil || p.Out || p.Width != 520 {
		t.Errorf("remembered after that: %+v, %v", p, err)
	}

	// Larger than any display. Wayland's desktop decides on its own.
	p = panelPlace{Out: true, Width: 7000, Height: 7000, Placed: true, X: 100, Y: 100}
	if err := p.write(file); err != nil {
		t.Fatal(err)
	}
	r = startPanelRun(t, Options{PanelFile: file, StartPaused: true})
	r.until("out, and too large", panelOut)
	time.Sleep(300 * time.Millisecond)
	pop.Lock()
	s := pop.state
	pop.Unlock()
	if s.placed != 0 {
		var room workArea
		onMain(func() { room = panelDisplays()[0] })
		if x, y, w, h := int(s.x), int(s.y), int(s.w), int(s.h); x < room.x || y < room.y || x+w > room.x+room.w || y+h > room.y+room.h {
			t.Errorf("%dx%d at %d, %d is not on the display: %+v", w, h, x, y, room)
		}
	}
	r.quit()
}

// Real keys and a real mouse while the panel's window has the focus: they do the same as in the
// main window, and that window stays in front of the film. Only on a hidden Mutter with a D-Bus
// session of its own (docs/validation.md), because the input goes to that whole desktop. Visible
// windows, about 30 seconds.
//
//	FRANKENMUX_GUI_MUTTER_INPUT=1 FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestPanelWindowRealKeys -v -count=1
func TestPanelWindowRealKeys(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_MUTTER_INPUT") != "1" {
		t.Skip("sends input to the whole desktop: only for a hidden one, with FRANKENMUX_GUI_MUTTER_INPUT=1")
	}
	cmd := exec.Command("python3", "testdata/mutter_input.py")
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	answers := bufio.NewScanner(out)
	answers.Scan()
	send := func(format string, args ...any) {
		t.Helper()
		fmt.Fprintf(in, format+"\n", args...)
		if !answers.Scan() {
			t.Fatal("the input helper ended")
		}
		time.Sleep(30 * time.Millisecond)
	}
	// Linux's key codes.
	const enter, space, period, swap, b, c, f11, q, shift = 28, 57, 52, 45, 48, 46, 87, 16, 42
	tap := func(codes ...int) {
		t.Helper()
		for _, code := range codes {
			send("key %d 1", code)
			send("key %d 0", code)
		}
		time.Sleep(150 * time.Millisecond)
	}
	// A hidden desktop has a keyboard only from the first key on, and on X11 GLFW reads it at the start.
	tap(shift)
	r := startPanelRun(t, Options{})
	focus := func() {
		t.Helper()
		r.until("the focus on the panel's window", func() (on bool) { onMain(func() { on = popoutFocused() }); return })
	}
	position := func() (p float64) { fmt.Sscanf(r.status.last(), "A PTS %f", &p); return }
	moves := func() bool { p := position(); time.Sleep(300 * time.Millisecond); return position() != p }

	tap(shift)
	time.Sleep(time.Second) // For the focus.
	tap(enter)
	r.until("a title", func() bool { return strings.Contains(r.status.last(), "\nB PTS") && moves() })
	r.press("Pull panel out", 0)
	r.until("its window", panelOut)
	focus()

	tap(space)
	r.until("a pause", func() bool { return !moves() })
	at := position()
	tap(period)
	r.until("one picture", func() bool { p := position() - at; return p > .03 && p < .06 })
	send("key %d 1", period)
	time.Sleep(time.Second)
	send("key %d 0", period)
	time.Sleep(300 * time.Millisecond)
	if p := position() - at; p < .4 || moves() {
		t.Errorf("period held for a second went on %.3f s, or goes on after it", p)
	}
	before := panelSides()
	tap(swap)
	r.until("the sides swapped", func() bool { return panelSides() != before })
	tap(f11)
	r.until("full screen", func() bool { _, _, _, full := windowState(); return full })
	focus()
	// Or a click on the panel would minimize the film. On Wayland a program is not told that it is minimized.
	if auto, gone := filmMinimizes(); auto || gone {
		t.Errorf("full screen with the panel focused: minimizes by itself %t, minimized %t", auto, gone)
	}
	tap(f11)
	r.until("the window", func() bool { _, _, _, full := windowState(); return !full })

	// The mouse: from the corner over the desktop until it is in the window, then to a card.
	var x, y float64
	walk := func() {
		t.Helper()
		send("move -5000 -5000")
		inside := false
		for i := 1; i <= 250 && !inside; i++ {
			if send("move 100 0"); i%25 == 0 {
				send("move -5000 140")
			}
			onMain(func() { x, y, inside = popoutPointer() })
		}
		if !inside {
			t.Fatal("the mouse never came into the panel's window")
		}
	}
	// In full screen a click on the film leaves the panel in front of it: the mouse still gets to
	// it. So it does after C has made its window anew.
	front := func(what string) {
		t.Helper()
		walk()
		for inside := true; inside; {
			send("move 100 0")
			onMain(func() { _, _, inside = popoutPointer() })
		}
		send("button 1")
		send("button 0")
		r.until(what+": the focus on the film", func() (on bool) { onMain(func() { on = !popoutFocused() }); return })
		time.Sleep(300 * time.Millisecond)
		walk()
	}
	stays := false
	onMain(func() { stays = popoutStaysInFront() })
	if stays {
		tap(f11)
		r.until("full screen again", func() bool { _, _, _, full := windowState(); return full })
		front("full screen")
		tap(c)
		r.until("no panel", func() bool { return !panelOut() })
		tap(c)
		r.until("the panel's window", panelOut)
		front("after C twice")
		tap(f11)
		r.until("the window again", func() bool { _, _, _, full := windowState(); return !full })
	} else {
		t.Log("not checked that the panel stays in front: this GLFW cannot do it on Wayland")
	}

	walk()
	before = panelSides()
	to := r.place([]string{"card 0", "card 1"}[before[1]]) // The card of the version on the right.
	send("move %f %f", to.x0+15-x, to.y1-6-y)
	send("key %d 1", shift)
	send("button 1")
	send("button 0")
	send("key %d 0", shift)
	r.until("Shift+click on a card", func() bool { return panelSides() == [2]int{before[1], before[0]} })

	// Typing goes to the search in the main window.
	tap(b)
	r.until("the list of titles", func() bool { on := false; currentRenderer.call(func() { on = pop.o.bar.browse }); return on })
	focus()
	tap(33) // F.
	r.until("the search has the keys", ov.typing.Load)
	time.Sleep(100 * time.Millisecond)
	tap(17, 23, 49) // w, i, n.
	r.until("the title that was typed", func() bool { s := r.list(); return s.search == "win" && len(s.titles) == 1 })
	send("key 29 1") // Ctrl+A, Backspace.
	tap(30)
	send("key 29 0")
	tap(14)
	r.until("all titles", func() bool { s := r.list(); return s.search == "" && len(s.titles) == 2 })
	tap(enter)
	r.until("a title again", func() bool { on := true; currentRenderer.call(func() { on = pop.o.bar.browse }); return !on && moves() })

	// A key is held in the panel's window when a click puts that away: its release comes to neither window.
	r.press("Picture", 0)
	tap(space)
	r.until("a pause again", func() bool { return !moves() })
	putBack := func() {
		t.Helper()
		put := r.place("Panel below")
		walk()
		send("move %f %f", put.x0+15-x, put.y1-6-y)
	}
	putBack()
	send("key %d 1", period)
	r.until("the film going on while the period is held", moves)
	send("button 1")
	send("button 0")
	r.until("the panel put back", func() bool { return !panelOut() && panelIn() })
	send("key %d 0", period)
	time.Sleep(500 * time.Millisecond)
	if moves() {
		t.Error("the film goes on after the period was let go")
	}
	if auto, _ := filmMinimizes(); !auto {
		t.Error("without the panel's window the film in full screen should make way as before")
	}
	r.press("Pull panel out", 0)
	r.until("its window again", panelOut)
	focus()

	// So is that of the key for the shortcuts.
	const slash = 53
	labels := func() (on bool) { currentRenderer.call(func() { on = ov.fade > 0 }); return }
	putBack()
	send("key %d 1", slash)
	r.until("the shortcuts", labels)
	time.Sleep(2 * peekTime) // A tap would leave them.
	send("button 1")
	send("button 0")
	r.until("the panel put back again", func() bool { return !panelOut() && panelIn() })
	send("key %d 0", slash)
	r.until("the shortcuts gone", func() bool { return !labels() })
	r.press("Pull panel out", 0)
	r.until("its window once more", panelOut)
	focus()
	tap(q)
	select {
	case err := <-r.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Q in the panel's window did not quit")
	}
}

// How evenly the pictures come while the panel is drawn all the time, as under a moving
// mouse: beside the picture, and in its own window. It logs both and fails only when the
// panel's window costs pictures that the other does not. Visible windows, 1920x1080 at 24
// pictures a second, about a minute.
//
//	FRANKENMUX_GUI_SYNC=all go test -tags 'mpvgl imgui' ./internal/render -run TestPanelWindowPace -v -count=1
func TestPanelWindowPace(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	clip := guiFixture(t, "panel-pace", func(dir string) (string, error) {
		out := filepath.Join(dir, "panel-pace.mkv")
		b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=24", "-t", "70", "-c:v", "libx264", "-preset", "ultrafast", "-g", "48", out).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
	holdInject = true
	r := &panelRun{t: t, done: make(chan error, 1)}
	statusHook = r.status.add
	defer func() { holdInject, statusHook, ownerTick = false, nil, nil }()
	go func() {
		r.done <- Run(Options{Paths: [2]string{clip, clip}, Duration: 100, VSync: guiVSync()})
	}()
	r.until("the picture", func() bool { return r.status.last() != "" })
	var at []time.Time // The new pictures of A, on the render owner.
	last := currentRenderer.panels[0].front_revision
	currentRenderer.call(func() {
		ownerTick = func() {
			if now := currentRenderer.panels[0].front_revision; now != last {
				last, at = now, append(at, time.Now())
			}
		}
	})
	late := map[bool]int{}
	for round := range 4 {
		out := round%2 == 1
		click(map[bool]int{false: keyPutPanel, true: keyPullPanel}[out])
		r.until("the panel's place", func() bool { return panelOut() == out && panelIn() != out })
		time.Sleep(time.Second)
		drawn := 0
		currentRenderer.call(func() {
			at = nil
			if drawn = -pop.frames; out {
				pop.o.settle = 1 << 30
			} else {
				ov.settle = 1 << 30
				forceRedraw()
			}
		})
		time.Sleep(12 * time.Second)
		var gaps []float64
		cost := 0.
		currentRenderer.call(func() {
			ov.settle, pop.o.settle = 4, 4
			drawn, cost = drawn+pop.frames, pop.cost*1000
			for i := 1; i < len(at); i++ {
				gaps = append(gaps, at[i].Sub(at[i-1]).Seconds()*1000)
			}
		})
		if len(gaps) < 200 || out && drawn < 300 {
			t.Fatalf("round %d: %d pictures, the panel's window drawn %d times", round, len(gaps), drawn)
		}
		n := 0
		for _, g := range gaps {
			if g > 1.5*1000/24 {
				n++
			}
		}
		late[out] += n
		slices.Sort(gaps)
		t.Logf("own window %-5t pictures=%d of 288, gaps ms p50=%.1f p99=%.1f max=%.1f, late=%d; its window drawn %d times, %.2f ms each", out, len(gaps)+1, gaps[len(gaps)/2], gaps[len(gaps)*99/100], gaps[len(gaps)-1], n, drawn, cost)
	}
	if late[true] > late[false]+10 {
		t.Errorf("%d pictures were late with the panel in its own window, %d without", late[true], late[false])
	}
	r.quit()
}
