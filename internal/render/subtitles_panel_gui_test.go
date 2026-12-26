// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The panel of the subtitles and the group of commentary tracks, by keys and mouse, for a
// title from the list: showing, off, keeping, the default, nudging, a version that something
// is kept of, a marked one, and all of it again when the title is opened again. Visible
// window, about half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestSubtitlesPanel -v -count=1
func TestSubtitlesPanel(t *testing.T) {
	guiSampledEnabled(t)
	var films [2]string // Two edits of one film.
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		p, _, err := testmedia.GenerateShots(context.Background(), autoSyncShots(), v, guiMediaDir(t))
		if err != nil {
			t.Fatal(err)
		}
		films[i] = p
	}
	dir, state, in := t.TempDir(), t.TempDir(), t.TempDir()
	write := func(path string, b []byte) string {
		t.Helper()
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func(args ...string) {
		t.Helper()
		if b, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y", "-copyts"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	lines, blocks := write(filepath.Join(in, "a.srt"), srt("Line", upTo(60)...)), write(filepath.Join(in, "b.sup"), pgs(upTo(60)...))
	tone := []string{"-f", "lavfi", "-t", "60", "-i", "sine=300:r=48000"}
	const a, b = "Amber Road (1999) 1080p BluRay-ONE.mkv", "Amber Road (1999) 480p WEB-DL-TWO.mkv"
	run(append(append([]string{"-i", films[0]}, tone...), "-i", lines, "-i", blocks,
		"-map", "0:v", "-map", "1", "-map", "1", "-map", "2", "-map", "2", "-map", "3", "-metadata", "title=", "-c", "copy", "-c:a", "ac3",
		"-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=eng", "-metadata:s:a:1", "title=The director", "-disposition:a:1", "comment",
		"-metadata:s:s:0", "language=eng", "-metadata:s:s:1", "language=eng", "-disposition:s:1", "hearing_impaired",
		"-metadata:s:s:2", "language=fre", "-disposition:s:2", "forced", filepath.Join(dir, a))...)
	run(append(append([]string{"-i", films[1]}, tone...), "-i", lines, "-map", "0:v", "-map", "1", "-map", "2", "-c", "copy", "-c:a", "aac", "-c:s", "ass",
		"-metadata:s:a:0", "language=eng", "-metadata:s:s:0", "language=ger", "-metadata:s:s:0", "title=Full", filepath.Join(dir, b))...)
	separate := write(filepath.Join(dir, strings.TrimSuffix(b, ".mkv")+".en.forced.srt"), srt("Sign", upTo(60)...))

	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: state}, titles.Folder{Path: dir, Kind: titles.Movies})
	defer lib.Close()
	var mu sync.Mutex
	var shown browseState
	var panel panelState
	var bar barState
	lists := 0
	places := map[string]barRect{}
	browseHook = func(s browseState) { mu.Lock(); defer mu.Unlock(); shown = s; lists++ }
	placeHook = func(n string, r barRect) {
		mu.Lock()
		defer mu.Unlock()
		places[n], panel, bar = r, ov.panel, ov.bar
	}
	var status statusLog
	statusHook, holdInject = status.add, true
	defer func() { statusHook, browseHook, placeHook, holdInject = nil, nil, nil, false }()
	done := make(chan error, 1)
	go func() { done <- Run(Options{Titles: lib, Duration: 200, AutoSyncOthers: true, AutoSync: true}) }()
	open := func() (panelState, barState) { mu.Lock(); defer mu.Unlock(); return panel, bar }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				p, b := open()
				t.Fatalf("%s: not reached: tracks %+v, rows %+v, message %q, strip %q", what, p.tracks, p.rows, b.message, status.last())
			}
		}
	}
	press := func(key, mods int) {
		injectKey(key, 1, mods)
		injectKey(key, 0, mods)
		time.Sleep(50 * time.Millisecond)
	}
	click := func(n string) {
		t.Helper()
		var r barRect
		var since time.Time
		mu.Lock()
		delete(places, n)
		mu.Unlock()
		forceRedraw()
		until("a place for "+n, func() bool {
			mu.Lock()
			defer mu.Unlock()
			now, ok := places[n]
			if now != r || !ok {
				r, since = now, time.Now()
			}
			return ok && time.Since(since) > 80*time.Millisecond
		})
		x, y := r.x0+10, (r.y0+r.y1)/2
		injectMove(x, y)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, true, 0)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, false, 0)
		injectMove(x+5000, y)
	}
	row := func(i int) panelRow {
		if p, _ := open(); i < len(p.rows) {
			return p.rows[i]
		}
		return panelRow{}
	}
	track := func(i int) trackRow {
		if p, _ := open(); i < len(p.tracks) {
			return p.tracks[i]
		}
		return trackRow{}
	}
	in3 := func(sound, subtitles bool) func() bool {
		return func() bool { p, _ := open(); return p.sound == sound && p.subtitles == subtitles }
	}
	message := func(start string) func() bool {
		return func() bool { _, b := open(); return strings.HasPrefix(b.message, start) }
	}
	strip := func(want string) func() bool {
		return func() bool { return strings.Contains(status.last(), want) }
	}
	kept := func(i int, start string) func() bool {
		return func() bool { k := row(i).kept; return strings.HasPrefix(k, start) && (k == "") == (start == "") }
	}
	opened := func() {
		t.Helper()
		press(keyEnter, 0)
		until("the title", func() bool {
			p, _ := open()
			return strings.Contains(status.last(), "\nB PTS") && len(p.rows) == 2 && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
	}
	until("the titles", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(shown.titles) == 1 && len(shown.titles[0].Versions) == 2 && !shown.folders[0].Looking && lib.View().Reading == 0
	})
	mu.Lock()
	order := versionPaths(&shown.titles[0])
	mu.Unlock()
	if filepath.Base(order[0]) != a {
		t.Fatalf("opened as %q", order)
	}
	opened()
	press(48+4, 4) // The largest that fits: the clicks need tracks in sight.
	time.Sleep(time.Second)
	press(48+2, 0)

	// The commentary by the file is in a group below all others.
	click("Sound")
	until("the sound panel", in3(true, false))
	until("its tracks", func() bool { p, _ := open(); return len(p.tracks) == 3 })
	for i, want := range []trackRow{{release: 0, first: true}, {release: 1, first: true}, {release: 0, first: true, commentary: true}} {
		if r := track(i); r.release != want.release || r.first != want.first || r.commentary != want.commentary {
			t.Errorf("sound track %d: %+v", i, r)
		}
	}
	until("the group is below the others", func() bool {
		mu.Lock()
		defer mu.Unlock()
		last, head, first := places["track 1"], places["commentary"], places["track 2"]
		return last != (barRect{}) && last.y1 <= head.y0 && head.y1 <= first.y0
	})
	click("track 2")
	until("it is heard", func() bool { return track(2).now })
	press(keyKeep, 1)
	until("it cannot be the default", message("A commentary can be kept"))
	press(keyKeep, 0)
	until("but it can be kept", func() bool { r := track(2); return r.kept && !r.isFirst })
	click("Commentary 2")
	until("not a commentary by the button", func() bool {
		r := track(1)
		return r.now && r.kept && r.isFirst && !r.commentary && !track(2).commentary
	})
	click("track 2")
	until("the other version's track", func() bool { return track(2).now })
	click("Commentary 2")
	until("a commentary by the button", func() bool { r := track(2); return r.now && r.commentary && r.first })
	press(keyPrevRelease, 0)
	press(keyKeep, 0)
	until("nothing kept", kept(0, ""))

	// The subtitles.
	press(keyTab, 0)
	until("the subtitles panel", in3(false, true))
	until("every track of every version", func() bool { p, _ := open(); return len(p.tracks) == 5 && p.noSubtitles })
	for i, want := range []struct{ name, facts string }{
		{"English", "SRT"}, {"English", "SRT, SDH"}, {"French", "PGS, Forced"}, {"German - Full", "ASS"}, {"English", "SRT, Forced, Separate file"},
	} {
		if r := track(i); r.name != want.name || r.sub.facts() != want.facts || (r.release == 1) != (i >= 3) {
			t.Errorf("track %d: %+v (%s)", i, r, r.sub.facts())
		}
	}
	press(keyNextRelease, 0)
	until("Down shows the first", func() bool { return track(0).now && strip("SUBTITLES 1 OF 5 FROM VERSION 1 - DELAY 0.000 S")() })
	click("track 3")
	until("a click shows one of the other version, lined up by the pictures", func() bool {
		return track(3).now && track(3).note == "" && strip("SUBTITLES 4 OF 5 FROM VERSION 2 - DELAY -3.000 S")()
	})
	click("Off")
	until("Off", func() bool { p, _ := open(); return p.noSubtitles && strip("SUBTITLES OFF")() })
	press(keyFlip, 0)
	until("T", func() bool { return track(3).now })
	press(keyNoSubtitles, 0)
	until("O", func() bool { p, _ := open(); return p.noSubtitles })
	click("T")
	until("its button", func() bool { return track(3).now })
	press(keyLater, 0)
	until("H", func() bool { return track(3).nudge == "10 ms later" && strip("DELAY -2.990 S")() })
	press(keyEarlier, 1)
	until("Shift+F", func() bool { return track(3).nudge == "90 ms earlier" })
	click("Backspace")
	until("no nudge", func() bool { return track(3).nudge == "" })
	press(keyLater, 0)
	press(keyKeep, 0)
	until("G keeps it, and none is the default", func() bool { return track(3).kept && !track(3).isFirst })
	press(keyNextRelease, 0)
	press(keyKeep, 1)
	until("Shift+G", func() bool { return track(4).kept && track(4).isFirst && track(4).now })
	click("track 2")
	until("the picture track", func() bool { return track(2).now && strip("SUBTITLES 3 OF 5 FROM VERSION 1 - DELAY 0.000 S")() })
	click("Keep 2")
	until("kept by the button", func() bool { return track(2).kept })
	press(keyHelp, 0)
	press(keyHelp, 0)
	click("Keep 2")
	until("and let go", kept(0, ""))
	until("the other version is needed", kept(1, "Its subtitles are kept"))

	// Marking.
	press(keyTab, 0)
	until("the picture panel", in3(false, false))
	time.Sleep(700 * time.Millisecond)
	press(keyMark, 0)
	until("a version with kept subtitles is not marked", message("Its subtitles are kept for the final file"))
	click("Mark 0")
	until("the other one is", func() bool { return row(0).marked })
	want := []titles.Keep{{Commentary: map[int]bool{1: false}},
		{Subtitles: []titles.Subtitle{{Index: 0, Nudge: 10}, {File: separate, Default: true}}, Commentary: map[int]bool{0: true}}}
	saved := func() bool { return reflect.DeepEqual(lib.Kept([]string{order[0] + cleanup.Suffix, order[1]}), want) }
	until("all is saved", saved)
	press(keyTab, 1)
	until("Shift+Tab goes back", in3(false, true))
	click("track 0")
	until("one of the marked version", func() bool { return track(0).now && track(0).release == 0 })
	press(keyKeep, 0)
	until("keeping it takes the mark away", func() bool { return !row(0).marked && track(0).kept })
	press(keyKeep, 0)
	until("and it is let go", kept(0, ""))
	until("saved", func() bool { return reflect.DeepEqual(lib.Kept(order), want) })

	// And all of it when the title is opened again.
	mu.Lock()
	n := lists
	mu.Unlock()
	press(keyBack, 0)
	until("the list", func() bool { mu.Lock(); defer mu.Unlock(); return lists > n })
	status.add("")
	opened()
	press(keyTab, 1)
	until("kept as before", func() bool {
		return in3(false, true)() && track(3).kept && track(3).nudge == "10 ms later" && track(4).kept && track(4).isFirst && !track(0).kept
	})
	if p, _ := open(); !p.noSubtitles {
		t.Error("subtitles are shown that nobody chose")
	}
	press(keyTab, 1)
	until("and the commentary", func() bool {
		return in3(true, false)() && track(2).commentary && track(2).release == 1 && !track(1).commentary
	})
	if !reflect.DeepEqual(lib.Kept(order), want) {
		t.Errorf("%+v", lib.Kept(order))
	}
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "frankenmux-subtitles-*")); len(left) != 0 {
		t.Error(fmt.Sprint("left behind: ", left))
	}
}
