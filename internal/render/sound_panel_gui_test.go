// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// soundPanelFiles are two edits of one film and another film. The first has nine sound
// tracks, more than its panel holds.
func soundPanelFiles(t *testing.T) (files [3]string) {
	l := autoSyncShots()
	var a string
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		p, _, err := testmedia.GenerateShots(context.Background(), l, v, guiMediaDir(t))
		if err != nil {
			t.Fatal(err)
		}
		if files[i] = p; i == 0 {
			a = p
		}
	}
	files[0] = guiFixture(t, "sound-panel-a", func(dir string) (string, error) {
		out := filepath.Join(dir, "sound-panel-a.mkv")
		args := []string{"-v", "error", "-y", "-i", a, "-map", "0:v"}
		for range 9 {
			args = append(args, "-map", "0:a:0")
		}
		args = append(args, "-c", "copy", "-disposition:a", "0", "-disposition:a:1", "default",
			"-metadata:s:a:0", "language=eng", "-metadata:s:a:0", "title=Commentary with the director and the editor", "-metadata:s:a:1", "language=eng",
			"-metadata:s:a:2", "language=fre", out)
		if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
	c := sampledFFmpeg(t, "sound-panel-pictures", "hflip,negate")
	files[2] = guiFixture(t, "sound-panel-c", func(dir string) (string, error) {
		out := filepath.Join(dir, "sound-panel-c.mkv")
		if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", c, "-f", "lavfi", "-i", "sine=300:r=48000", "-shortest", "-c:v", "copy", "-c:a", "ac3", out).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
	return
}

// The sound panel with the ordinary main loop, by keys and by mouse: every track is
// listed, chosen, nudged and marked; the window and the film keep their size through all
// of it; a track of a release whose sync is not known yet gets one, and one of another
// film says that it cannot have one. The picture that is picked is the one shown, and
// the sides are as before afterwards. Visible window, about 40 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestSoundPanel -v -count=1
func TestSoundPanel(t *testing.T) {
	guiSampledEnabled(t)
	files := soundPanelFiles(t)
	var seen struct {
		sync.Mutex
		places map[string]barRect
		panel  panelState
		bar    barState
	}
	seen.places = map[string]barRect{}
	placeHook = func(name string, at barRect) {
		seen.Lock()
		defer seen.Unlock()
		seen.places[name], seen.panel, seen.bar = at, ov.panel, ov.bar
	}
	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() { statusHook, pictureHook, holdInject, placeHook = nil, nil, false, nil }()
	store := &memStore{}
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{files[0], files[2]}, More: []string{files[1]}, Duration: 120, AutoSync: true, Timings: store})
	}()

	panel := func() panelState { seen.Lock(); defer seen.Unlock(); return seen.panel }
	place := func(name string) barRect { seen.Lock(); defer seen.Unlock(); return seen.places[name] }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); !cond(); time.Sleep(20 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached: %+v, strip %q, picture %q", what, panel(), status.last(), picture.last())
			}
		}
	}
	rest := func() { time.Sleep(150 * time.Millisecond) }
	press := func(key, mods int) { injectKey(key, 1, mods); rest(); injectKey(key, 0, mods) }
	click := func(name string, mods int) {
		t.Helper()
		r := place(name)
		if r == (barRect{}) {
			t.Fatalf("%s is not in the panel", name)
		}
		x, y := r.x0+8, (r.y0+r.y1)/2
		for _, down := range []bool{false, true, false} {
			injectMouse(x, y, down, mods)
			rest()
		}
	}
	now := func() int {
		for i, r := range panel().tracks {
			if r.now {
				return i
			}
		}
		return -1
	}
	hears := func(i int) func() bool { return func() bool { return now() == i } }
	row := func(i int) trackRow {
		if rows := panel().tracks; i < len(rows) {
			return rows[i]
		}
		return trackRow{}
	}

	until("the panel", func() bool { return panel().rows != nil && panel().rows[2].facts != "" })
	rest()
	injectKey(48+4, 1, 4) // The largest that fits: the clicks need rows in sight, at 175% too.
	time.Sleep(time.Second)
	w0, h0, percent0, _ := windowState()
	same := func(what string) {
		t.Helper()
		if w, h, percent, _ := windowState(); w != w0 || h != h0 || percent != percent0 {
			t.Fatalf("%s: the window went from %dx%d (%.1f%%) to %dx%d (%.1f%%)", what, w0, h0, percent0, w, h, percent)
		}
	}
	press(32, 0)
	press(keyTab, 0)
	until("the sound panel with every track", func() bool { p := panel(); return p.sound && len(p.tracks) == 11 })
	same("Tab")
	for i, want := range []trackRow{
		{release: "1  ", name: "English - Commentary with the director and the editor"}, {name: "English"}, {name: "French"},
	} {
		if r := row(i); r.name != want.name || !strings.HasPrefix(r.release, want.release) || r.facts == "" {
			t.Errorf("track %d is listed as %+v, want %+v", i, r, want)
		}
	}
	if !strings.HasPrefix(row(9).release, "2  ") || !strings.HasPrefix(row(10).release, "3  ") {
		t.Errorf("the releases are named %q and %q", row(9).release, row(10).release)
	}
	until("the default track of the left release is heard", hears(1))
	press(keyNextRelease, 0)
	until("Down", hears(2))
	click("track 0", 0)
	until("a click", hears(0))
	press(32, 0)
	press(keyFlip, 0)
	until("T", hears(2))
	click("Last two [T]", 0)
	until("its button", hears(0))
	press(keyPrevRelease, 0)
	until("Up goes round to the last, which is in sight", func() bool { return now() == 10 && place("track 10").y1 <= float64(h0) })
	until("the track of another release says it is not lined up yet, and how far that is", func() bool { return strings.HasPrefix(row(10).note, "Not lined up yet") })
	until("then it is", func() bool { return row(10).note == "" })
	if _, ok := LoadPairSync(context.Background(), store, [2]string{files[0], files[1]}); !ok {
		t.Error("the sync found for the sound is not stored")
	}
	press(keyPrevRelease, 0)
	until("a track of another film", func() bool { return now() == 9 && strings.HasPrefix(row(9).note, "Cannot be lined up") })
	until("its explanation is in sight", func() bool { r := place("track 9"); return r.y0 >= 0 && r.y1 <= float64(h0) })
	press(keyFlip, 0)
	until("back", hears(10))

	nudged := func(want string) func() bool { return func() bool { return row(10).nudge == want } }
	press(keyEarlier, 0)
	until("F", nudged("10 ms earlier"))
	press(keyLater, 1)
	until("Shift+H", nudged("90 ms later"))
	press(keyLater, 4)
	until("Alt+H", nudged("91 ms later"))
	click("Earlier [F]", 0)
	until("its button", nudged("81 ms later"))
	click("Later [H]", 1)
	until("Shift and the button", nudged("181 ms later"))
	click("Earlier [F]", 4)
	until("Alt and the button", nudged("180 ms later"))
	until("the strip says where the sound is", func() bool { return strings.Contains(status.last(), "SOUND 11 OF 11 FROM RELEASE 3 - DELAY") })
	press(keyUndo, 0)
	until("Backspace", nudged(""))

	marks := func(i int, kept, first bool) func() bool {
		return func() bool { r := row(i); return r.kept == kept && r.isFirst == first }
	}
	press(keyKeep, 0)
	until("G keeps it, and the first one is the default", marks(10, true, true))
	press(keyKeep, 0)
	until("G lets it go", marks(10, false, false))
	press(keyKeep, 0)
	press(keyFlip, 0)
	press(keyNextRelease, 0) // 9, then 10; so back to the top from there.
	press(keyNextRelease, 0)
	until("Down goes round", hears(0))
	until("the first is in sight", func() bool { return place("track 0").y0 >= 0 })
	press(keyKeep, 0)
	until("another one kept is not the default", marks(0, true, false))
	press(keyKeep, 1)
	until("Shift+G", func() bool { return marks(0, true, true)() && marks(10, true, false)() })
	click("Keep 1", 0)
	until("the Keep button", marks(1, true, false))
	click("Default 1", 0)
	until("the Default button", func() bool { return marks(1, true, true)() && marks(0, true, false)() })
	if now() != 0 {
		t.Error("marking a track selected it")
	}

	press(keyMute, 0)
	until("M", func() bool { return panel().muted })
	click("Is off [M]", 0)
	until("its button", func() bool { return !panel().muted })
	press(keyQuieter, 0)
	press(keyQuieter, 0)
	press(keyLouder, 0)
	until("- and =", func() bool { return panel().volume == 95 })
	same("the sound panel")

	groups := buttonGroups()
	press(keyHelp, 1)
	until("the keys over the picture", func() bool { return buttonGroups() == groups+1 })
	click("Close [?]", 0)
	until("closed", func() bool { return buttonGroups() == groups })
	for _, key := range []int{keyEarlier, keyLater} { // Not full screen, not the keys.
		press(key, 0)
		if _, _, _, full := windowState(); full || buttonGroups() != groups {
			t.Errorf("key %d does more than nudge", key)
		}
	}
	press(keyFullscreen, 0)
	until("F11", func() bool { _, _, _, full := windowState(); return full && buttonGroups() == 0 })
	press(keyHelp, 0)
	until("the keys in full screen", func() bool { return buttonGroups() == 1 })
	press(keyHelp, 0)
	press(keyFullscreen, 0)
	until("the window again", func() bool { _, _, _, full := windowState(); return !full && buttonGroups() == groups })
	rest()
	same("full screen and back")

	click("Picture [Tab]", 0)
	until("the picture panel by mouse", func() bool { return !panel().sound })
	if s := panel().sides; s != [2]int{0, 1} {
		t.Fatalf("back with the sides %v", s)
	}
	press(keyEarlier, 0)
	if _, _, _, full := windowState(); full {
		t.Error("F is full screen in the picture panel")
	}
	press(keyNextRelease, 0)
	until("another release on the right", func() bool { return panel().sides == [2]int{0, 2} })
	press(keyKeep, 0)
	until("G picks the right one", func() bool { return panel().picked == 2 })
	press(keyKeep, 1)
	until("Shift+G picks the left one", func() bool { return panel().picked == 0 })
	press(keyKeep, 0)
	click("Sound [Tab]", 0)
	until("the picked picture in the sound panel", func() bool { p := panel(); return p.sound && p.sides[0] == 2 && now() == 0 })
	until("with the chosen track of the other one", func() bool {
		return row(0).note == "" && strings.Contains(status.last(), "SOUND 1 OF 11 FROM RELEASE 1 - DELAY")
	})
	press(keyTab, 0)
	until("the sides as before", func() bool { p := panel(); return !p.sound && p.sides == [2]int{0, 2} })
	same("the end")

	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
