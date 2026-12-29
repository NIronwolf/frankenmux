// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// onlyTemporary is a library whose files, and those that it knows, are in the test's own
// directories. This test deletes files, so it must not begin with any other.
func onlyTemporary(t *testing.T, o titles.Options, folders ...titles.Folder) *titles.Library {
	t.Helper()
	paths := []string{o.Config, o.Data, o.Cache}
	for _, f := range folders {
		paths = append(paths, f.Path)
	}
	for _, p := range paths {
		if in, err := filepath.Rel(os.TempDir(), p); err != nil || p == "" || strings.HasPrefix(in, "..") || !strings.Contains(p, t.Name()) {
			t.Fatalf("%q is not a directory of this test", p)
		}
	}
	l := titles.Open(titles.WithCache(nil, o))
	if n := len(l.View().Folders); n != 0 {
		t.Fatalf("the library is not empty: %d folders", n)
	}
	for _, f := range folders {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// Marking, moving and deleting versions, by keys and mouse, on generated files in
// temporary folders. Visible window, about half a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestCleanUp -v -count=1
func TestCleanUp(t *testing.T) {
	guiSampledEnabled(t)
	silent := sampledFFmpeg(t, "window-a", "setsar=4/3")
	small := guiFixture(t, "cleanup-sound", func(dir string) (string, error) {
		out := filepath.Join(dir, "cleanup-sound.mkv")
		if b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", silent, "-f", "lavfi", "-i", "sine=300:r=48000", "-shortest", "-c:v", "copy", "-c:a", "ac3", out).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
	large := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	library, other, state := t.TempDir(), t.TempDir(), t.TempDir()
	put := func(from, dir, name string) string {
		t.Helper()
		b, err := os.ReadFile(from)
		if err != nil {
			t.Fatal(err)
		}
		to := filepath.Join(dir, name)
		if err := os.WriteFile(to, append(b, name...), 0o600); err != nil { // Each is another file.
			t.Fatal(err)
		}
		return to
	}
	const a, b, c = "Amber Road (1999) 1080p.mkv", "Amber Road (1999) 480p.mkv", "Amber Road (1999) 720p.mkv"
	put(large, other, a)
	put(small, other, b)
	put(small, other, c)
	put(large, library, "Cold River (2001) 1080p.mkv")
	cold := put(small, other, "Cold River (2001) 720p.mkv")

	// Moves are renamings, or copies while apart is set; those wait while the gate is shut.
	var apart atomic.Bool
	var gate sync.Mutex
	rename := func(from, to string) error {
		if apart.Load() {
			gate.Lock()
			defer gate.Unlock()
			return cleanup.Apart(from, to)
		}
		return os.Rename(from, to)
	}
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"), Rename: rename},
		titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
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
	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() {
		statusHook, pictureHook, browseHook, placeHook, holdInject = nil, nil, nil, nil, false
	}()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Titles: lib, Duration: 200, AutoSyncOthers: true, AutoSync: true})
	}()
	list := func() browseState { mu.Lock(); defer mu.Unlock(); return shown }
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
				s := list()
				t.Fatalf("%s: not reached: rows %+v, sides %v, bar %+v, strip %q; list: %d titles, line %q, marks %+v, dialog %+v", what, p.rows, p.sides, b, status.last(), len(s.titles), s.line, s.marks, s.deletion)
			}
		}
	}
	press := func(key int) {
		if key == keyMark { // Only for a version that is in sight, not for one that still loads.
			time.Sleep(700 * time.Millisecond)
		}
		injectKey(key, 1, 0)
		injectKey(key, 0, 0)
	}
	click := func(n string) {
		t.Helper()
		var r barRect
		var since time.Time
		mu.Lock()
		delete(places, n)
		delete(places, "list")
		mu.Unlock()
		forceRedraw()
		until("a place for "+n, func() bool { // What has just opened moves in its first frames.
			mu.Lock()
			defer mu.Unlock()
			now, ok := places[n]
			if now != r || !ok {
				r, since = now, time.Now()
			}
			return ok && time.Since(since) > 80*time.Millisecond
		})
		x, y := r.x0+10, (r.y0+r.y1)/2
		mu.Lock()
		if l := places["list"]; l.x0 > r.x0 && l.x0 < r.x1 { // Its card is partly scrolled out at the left.
			x = l.x0 + 10
		}
		mu.Unlock()
		injectMove(x, y)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, true, 0)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, false, 0)
		injectMove(x+5000, y) // Away again.
	}
	there := func(dir, name string, want bool) {
		t.Helper()
		if _, err := os.Lstat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s in %s: %v", name, filepath.Base(dir), err)
		}
	}
	// The releases go by the order they were opened in; row finds them by that.
	sides := func(x, y int) func() bool {
		return func() bool { p, _ := open(); return p.sides == [2]int{x, y} }
	}
	row := func(i int) panelRow {
		p, _ := open()
		if i >= len(p.rows) {
			return panelRow{}
		}
		return p.rows[i]
	}
	marked := func(i int, want bool) func() bool { return func() bool { return row(i).marked == want } }
	message := func(start string) func() bool {
		return func() bool { _, b := open(); return strings.HasPrefix(b.message, start) }
	}
	asking := func(want bool) func() bool {
		return func() bool { _, b := open(); return b.asking == want && ov.typing.Load() == want }
	}
	position := func() (p float64) { fmt.Sscanf(status.last(), "A PTS %f", &p); return }
	jump := func(what string, digit int) {
		t.Helper()
		press(48 + digit)
		until(what, func() bool { return math.Abs(position()-7*float64(digit)) < 1 })
	}
	opened := func(n int) {
		t.Helper()
		until("a title", func() bool {
			p, _ := open()
			return strings.Contains(status.last(), "\nB PTS") && len(p.rows) == n && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
	}
	back := func() {
		t.Helper()
		mu.Lock()
		n := lists
		mu.Unlock()
		press(keyBack)
		until("back in the list", func() bool { mu.Lock(); defer mu.Unlock(); return lists > n })
		status.add("")
	}

	until("the titles", func() bool {
		s := list()
		return len(s.titles) == 2 && len(s.titles[0].Versions) == 3 && !s.folders[0].Looking && !s.folders[1].Looking && lib.View().Reading == 0
	})
	order := versionPaths(&list().titles[0]) // How the releases are numbered below.
	if filepath.Base(order[0]) != a {
		t.Fatalf("opened as %q", order)
	}
	name := func(i int) string { return filepath.Base(order[i]) }
	press(keyEnter)
	opened(3)
	if c := row(0).care; c.main || !c.move || c.off != "" {
		t.Errorf("outside the main folder: %+v", c)
	}

	// Something is kept of the right one: its picture, then a sound track.
	kept := func(i int, start string) func() bool {
		return func() bool { k := row(i).kept; return strings.HasPrefix(k, start) && (k == "") == (start == "") }
	}
	now := func(name string) string { // Where the version is.
		for _, v := range lib.View().Titles {
			for _, f := range v.Versions {
				if filepath.Base(f.Path) == name {
					return f.Path
				}
			}
		}
		return ""
	}
	saved := func(what string, want ...titles.Keep) {
		t.Helper()
		until(what, func() bool { return reflect.DeepEqual(lib.Kept(order), want) })
	}
	press(keyKeep)
	until("picked", kept(1, "Its picture is kept"))
	press(keyMark)
	until("the picked one is not marked", message("Its picture is kept for the final file. Take that back first"))
	click("Mark 1")
	time.Sleep(300 * time.Millisecond)
	there(other, name(1), true)
	saved("the pick is saved", titles.Keep{}, titles.Keep{Picture: true}, titles.Keep{})
	press(keyTab)
	until("the sound panel", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 })
	track := 0
	for i, r := range func() []trackRow { p, _ := open(); return p.tracks }() {
		if r.first && r.release == 1 {
			track = i
		}
	}
	click(fmt.Sprint("track ", track))
	until("its sound", func() bool { p, _ := open(); return p.tracks[track].now })
	press(keyLater)
	press(keyKeep)
	until("both kept", kept(1, "Its picture and sound are kept"))
	click("Picture")
	until("the pictures again", func() bool { p, _ := open(); return !p.sound })
	press(keyMark)
	until("neither is marked", message("Its picture and sound are kept"))
	back()

	// It is as it was when the title is opened again.
	press(keyEnter)
	opened(3)
	until("kept as before", kept(1, "Its picture and sound are kept"))
	saved("and saved", titles.Keep{}, titles.Keep{Picture: true, Sounds: []titles.Sound{{Nudge: 10, Default: true}}}, titles.Keep{})
	press(keyTab)
	until("the kept track", func() bool {
		p, _ := open()
		return p.sound && len(p.tracks) > track && p.tracks[track].kept && p.tracks[track].isFirst && p.tracks[track].nudge == "10 ms later"
	})
	click(fmt.Sprint("Keep ", track))
	until("the sound taken back", kept(1, "Its picture is kept"))
	click("Picture")
	until("the picture panel", func() bool { p, _ := open(); return !p.sound })
	click("Pick 1")
	until("the pick taken back", kept(1, ""))

	// Playing, by the key. The choices were taken back just now.
	was := row(1).number
	press(keyMark)
	until("Del marks the right one", marked(1, true))
	until("and goes on to the next", sides(0, 2))
	there(other, name(1), false)
	there(other, name(1)+cleanup.Suffix, true)
	if r := row(1); r.number != was {
		t.Errorf("the marked one was number %d and is number %d", was, r.number)
	}
	click("Pick 1")
	until("picking takes the mark away", func() bool { p, _ := open(); return p.picked == 1 && !p.rows[1].marked })
	there(other, name(1), true)
	there(other, name(1)+cleanup.Suffix, false)
	if !sides(0, 2)() {
		t.Error("taking a mark away changed the sides")
	}
	click("Pick 1")
	until("the pick taken back again", kept(1, ""))
	press(keyMark)
	until("the third marked", marked(2, true))
	until("back to the second", sides(0, 1))
	press(keyMark)
	until("the second marked too", marked(1, true))
	time.Sleep(300 * time.Millisecond)
	press(keyNextRelease)
	time.Sleep(300 * time.Millisecond)
	if !sides(0, 1)() {
		t.Error("Down went to a marked one")
	}
	press(keySwapSides)
	until("swapped", sides(1, 0))
	press(keyMark)
	until("refused", message("This is the last version left."))
	there(other, name(0), true)
	// The left one has been renamed since it was opened.
	press(32)
	jump("a jump in a renamed file", 5)
	before := position()
	press(keyForward)
	until("a step in it", func() bool { return position() > before })
	injectKey(keySwapSides, 1, 0)
	until("swapped back", sides(0, 1))
	click("Mark 1")
	until("unmarked again", marked(1, false))
	press(keyMark)
	until("marked again", marked(1, true))
	if !sides(0, 1)() {
		t.Error("there was no other one, and the sides changed")
	}
	// Opened by its new name.
	mu.Lock()
	clear(places)
	mu.Unlock()
	injectKey(keyPrevRelease, 1, 0)
	click("Mark 2")
	until("the third unmarked", marked(2, false))
	press(keyNextRelease)
	until("the third on the right", sides(0, 2))
	jump("a jump with it", 3)

	// Into the main library, by renaming.
	click("Move 2")
	until("moved", func() bool { return row(2).care.main })
	until("told", message("Moved to the main folder: "+name(2)))
	there(other, name(2), false)
	if found, _ := filepath.Glob(filepath.Join(library, "*", name(2))); len(found) != 1 {
		there(library, name(2), true)
	}
	jump("a jump in the moved file", 6)

	// By copying: cancelled first, then to the end.
	apart.Store(true)
	gate.Lock()
	click("Move 0")
	until("a move that runs", func() bool { _, b := open(); return strings.HasPrefix(b.moving, "Moving") })
	until("its row says so", func() bool { return row(0).care.moving != "" })
	press(keyQuit)
	until("the question", asking(true))
	press(keyEnter)
	until("Enter goes on", asking(false))
	press(keySwapSides)
	until("the moving one on the right", sides(2, 0))
	press(keyMark)
	until("not marked while it moves", message("It is being moved to the main folder."))
	press(keySwapSides)
	until("and back", sides(0, 2))
	click("Cancel move")
	time.Sleep(300 * time.Millisecond) // The file is small: it would be there first.
	gate.Unlock()
	until("cancelled", message("The move was cancelled."))
	there(other, a, true)
	until("the button again", func() bool { c := row(0).care; return c.move && c.off == "" })
	click("Pick 0")
	until("the moving one picked", kept(0, "Its picture is kept"))
	click("Move 0")
	until("copied", message("Copied to the main folder"))
	until("the open one is that in the main folder", func() bool { r := row(0); return r.care.main && !r.marked })
	there(other, a, false)
	there(other, a+cleanup.Suffix, true)
	jump("a jump after the copy", 2)
	until("the pick went along", kept(0, "Its picture is kept"))
	order[0], order[2] = now(a), now(name(2))
	saved("also where it is saved", titles.Keep{Picture: true}, titles.Keep{}, titles.Keep{})
	back()

	// The marked files.
	until("two marked", func() bool { s := list(); return len(s.marks) == 2 && len(s.titles[0].Marked) == 2 })
	click("Marked files")
	until("the page", func() bool { return list().cleaning })
	click("Unmark " + filepath.Join(other, name(1)+cleanup.Suffix))
	until("one left", func() bool { return len(list().marks) == 1 })
	there(other, name(1), true)
	// Another one is marked while the button is held: the question is not about that.
	mu.Lock()
	r := places["Delete for good"]
	mu.Unlock()
	x, y := r.x0+10, (r.y0+r.y1)/2
	injectMove(x, y)
	time.Sleep(100 * time.Millisecond)
	injectMouse(x, y, true, 0)
	time.Sleep(100 * time.Millisecond)
	found := lib.Places([]string{filepath.Join(other, name(1))})
	late, err := lib.Mark(found[0].File)
	if err != nil {
		t.Fatal(err)
	}
	until("one more in the page", func() bool { return len(list().marks) == 2 })
	time.Sleep(200 * time.Millisecond)
	injectMouse(x, y, false, 0)
	injectMove(x+5000, y)
	until("the question", func() bool { return list().deletion.id != 0 && ov.typing.Load() })
	if got := list().deletion.about(); !slices.Equal(got, [][2]string{{a, other}}) {
		t.Errorf("the question is about %q", got)
	}
	if _, err := lib.Unmark(late); err != nil {
		t.Fatal(err)
	}
	until("one again", func() bool { return len(list().marks) == 1 })
	time.Sleep(100 * time.Millisecond)
	press(keyEnter)
	until("Enter does not delete", func() bool { return list().deletion.id == 0 })
	time.Sleep(200 * time.Millisecond)
	there(other, a+cleanup.Suffix, true)
	click("Delete for good")
	until("the question again", func() bool { return list().deletion.id != 0 })
	click("Delete yes")
	until("deleted", func() bool { return list().deletion.ended })
	if d := list().deletion; len(d.out) != 1 || d.out[0].Err != nil {
		t.Errorf("the result: %+v", d.out)
	}
	there(other, a+cleanup.Suffix, false)
	there(other, name(1), true)
	click("Delete close")
	until("the empty page", func() bool { s := list(); return s.deletion.id == 0 && len(s.marks) == 0 })
	time.Sleep(200 * time.Millisecond)
	press(keyEscape)
	until("the titles again", func() bool { return !list().cleaning })
	if n := len(list().titles[0].Versions); n != 3 {
		t.Errorf("%d versions are left, want 3", n)
	}

	// Quitting during a move, from the list.
	time.Sleep(200 * time.Millisecond)
	press(keyNextRelease)
	until("the other title", func() bool { return list().at == 1 })
	press(keyEnter)
	opened(2)
	gate.Lock()
	outside := 0
	if row(0).care.main {
		outside = 1
	}
	click(fmt.Sprint("Move ", outside))
	until("a move again", func() bool { _, b := open(); return b.moving != "" })
	back()
	until("its line in the list", func() bool { return strings.HasPrefix(list().moving, "Moving") })
	press(keyQuit)
	until("the question in the list", func() bool { return list().asking })
	click("Stop and quit")
	time.Sleep(300 * time.Millisecond) // The file is small: it would be there first.
	gate.Unlock()
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	lib.Close()
	if _, err := os.Lstat(cold); err != nil {
		t.Errorf("the file whose move was stopped: %v", err)
	}
}
