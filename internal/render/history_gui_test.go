// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Undo and redo by keys and mouse in the list of titles, View files, the page with the marked files and the comparison, on
// generated files in temporary folders. Visible window, about half a minute. FRANKENMUX_GUI_SHOTS saves some pictures.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestUndoInApp -v -count=1
func TestUndoInApp(t *testing.T) {
	guiSampledEnabled(t)
	library, other, state := t.TempDir(), t.TempDir(), t.TempDir()
	lookFilms(t, other, library)
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}, titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
	defer lib.Close()
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	var panel panelState
	var bar barState
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s }
	placeHook = func(n string, at barRect) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.places[n], panel, bar = at, ov.panel, ov.bar
	}
	statusHook, holdInject = r.status.add, true
	defer func() {
		statusHook, browseHook, placeHook, frameHook, holdInject = nil, nil, nil, nil, false
		loupeNow.Store(&loupeLook{})
	}()
	go func() { r.done <- Run(Options{Titles: lib, Duration: 600, StartPaused: true}) }()
	open := func() (panelState, barState) { r.mu.Lock(); defer r.mu.Unlock(); return panel, bar }
	shots := os.Getenv("FRANKENMUX_GUI_SHOTS")
	var wait sync.WaitGroup
	defer wait.Wait()
	save := func(name string) {
		if shots != "" {
			saveFrame(t, &wait, filepath.Join(shots, name+".png"), &frameHook, &ov)
		}
	}
	const (
		z, y, shift, ctrl = 90, 89, 1, 2
	)
	undo, redo := func() { r.key(z, ctrl) }, func() { r.key(y, ctrl) }
	press := func(name string) { t.Helper(); r.press(name, 0); injectMove(-500, -500) }
	// Neither button may ever be in another place on the same page.
	places := map[string][2]barRect{}
	same := func(page string) {
		t.Helper()
		at := [2]barRect{r.place("Undo"), r.place("Redo")}
		if was, ok := places[page]; ok && was != at {
			t.Errorf("%s: Undo and Redo went from %v to %v", page, was, at)
		}
		places[page] = at
	}

	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 2 && len(s.titles[0].Versions) == 8 && !s.folders[0].Looking && !s.folders[1].Looking && lib.View().Reading == 0
	})
	onMain(maximizeMain)
	time.Sleep(time.Second)
	const amber = "in Amber Road (1999)"
	line := func(want string) {
		t.Helper()
		r.until("the line "+want, func() bool { return r.list().line == want })
	}
	done := func(want bool) {
		t.Helper()
		if got := lib.View().Titles[0].Done; got != want {
			t.Errorf("done is %v", got)
		}
	}
	same("titles")
	undo() // There is nothing.
	r.key(keyDone, 0)
	r.until("done", func() bool { return r.list().offers.back != "" })
	same("titles")
	undo()
	line("Undone: marked as done, " + amber + ".")
	done(false)
	same("titles")
	save("undo-1-titles")
	r.key(z, ctrl|shift)
	line("Done again: marked as done, " + amber + ".")
	done(true)
	press("Undo")
	line("Undone: marked as done, " + amber + ".")
	r.key(keyDone, 0)
	line("") // That is not true any more.
	undo()
	line("Undone: marked as done, " + amber + ".")
	press("Redo")
	line("Done again: marked as done, " + amber + ".")
	done(true)
	// In the search field these keys are the field's.
	r.key(keyFind, 0)
	r.until("the search", func() bool { return ov.typing.Load() })
	injectText("amber")
	r.until("the film", func() bool { return len(r.list().titles) == 1 })
	undo()
	redo()
	time.Sleep(300 * time.Millisecond)
	done(true)
	r.key(keyEscape, 0)
	r.key(keyEscape, 0)
	r.until("no search", func() bool { return !ov.typing.Load() && len(r.list().titles) == 2 })
	undo()
	line("Undone: marked as done, " + amber + ".")
	done(false)

	// View files and the page with the marked files.
	files := lib.View().Titles[0].Versions
	at := slices.IndexFunc(files, func(f titles.File) bool { return filepath.Dir(f.Path) == other }) // In sight without scrolling.
	spare, spareText := files[at], markText(at+1, true)
	marked := func(want bool) {
		t.Helper()
		r.until("the mark", func() bool { return len(r.list().marks) == map[bool]int{true: 1}[want] })
		for path, there := range map[string]bool{spare.Path: !want, spare.Path + cleanup.Suffix: want} {
			if _, err := os.Lstat(path); (err == nil) != there {
				t.Errorf("%s: %v", filepath.Base(path), err)
			}
		}
	}
	r.key(keyView, 0)
	r.until("View files", func() bool { return r.list().files.id != 0 })
	same("View files")
	press("File mark " + spare.Path)
	marked(true)
	undo()
	marked(false)
	line("Undone: " + lowerFirst(spareText) + ", " + amber + ".")
	redo()
	marked(true)
	press("Undo")
	marked(false)
	same("View files")
	save("undo-2-files")
	press("Redo")
	marked(true)
	r.key(keyEscape, 0)
	r.until("the list", func() bool { return r.list().files.id == 0 })
	press("Marked files")
	r.until("the marked files", func() bool { return r.list().cleaning })
	same("marked files")
	press("Undo")
	marked(false)
	same("marked files")
	save("undo-3-marked")
	redo()
	marked(true)
	r.key(keyEscape, 0)
	r.until("the list", func() bool { return !r.list().cleaning })

	// The comparison: it can take back what was done with this title in the list.
	r.key(keyEnter, 0)
	r.until("the title", func() bool {
		p, _ := open()
		return len(p.rows) == 8 && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
	})
	time.Sleep(700 * time.Millisecond)
	said := func(want string) {
		t.Helper()
		r.until("the message "+want, func() bool { _, b := open(); return strings.HasPrefix(b.message, want) })
	}
	state2 := func() panelState { p, _ := open(); return p }
	version := func(i int) int { return state2().rows[i].number }
	marks := func(n int) {
		t.Helper()
		r.until("marked files", func() bool { return state2().marks.n == n })
	}
	same("comparison")
	marks(1)
	undo()
	said("Undone: " + lowerFirst(spareText) + ".")
	marks(0)
	redo()
	said("Done again: " + lowerFirst(spareText) + ".")
	marks(1)
	undo()
	marks(0)
	same("comparison")

	pair := state2().sides
	r.key(keyKeep, 0)
	r.until("picked", func() bool { return state2().picked == pair[1] })
	r.key(keyKeep, shift)
	r.until("the other one", func() bool { return state2().picked == pair[0] })
	same("comparison")
	undo()
	said("Undone: picked version")
	r.until("the first one", func() bool { return state2().picked == pair[1] })
	save("undo-4-picture")
	press("Undo")
	r.until("none", func() bool { return state2().picked < 0 })
	press("Redo")
	r.until("the first one again", func() bool { return state2().picked == pair[1] })
	r.key(keyKeep, shift)
	r.until("the line is gone with a new pick", func() bool { p, b := open(); return p.picked == pair[0] && b.message == "" })
	same("comparison")
	undo()
	said("Undone: picked version")
	r.until("the first one once more", func() bool { return state2().picked == pair[1] })
	r.until("it is saved", func() bool {
		return slices.ContainsFunc(lib.Kept(versionPaths(&lib.View().Titles[0])), func(k titles.Keep) bool { return k.Picture })
	})

	// Through three versions with Down, which one undo takes back, and swapped.
	sides := func(want [2]int) {
		t.Helper()
		r.until("the sides", func() bool { return state2().sides == want })
		time.Sleep(700 * time.Millisecond)
	}
	for range 3 {
		was := state2().sides
		r.key(keyNextRelease, 0)
		r.until("the next version", func() bool { return state2().sides != was })
		time.Sleep(700 * time.Millisecond)
	}
	far := state2().sides
	r.key(keySwapSides, 0)
	sides([2]int{far[1], far[0]})
	undo()
	said("Undone: swapped the sides.")
	sides(far)
	undo()
	said("Undone: went to version")
	sides(pair)
	redo()
	sides(far)
	undo()
	sides(pair)

	// Del marks the right one and shows the next: both go back.
	undo() // It was picked, and would not be marked.
	r.until("none", func() bool { return state2().picked < 0 })
	if state2().rows[pair[1]].care.main { // One that may be marked, then.
		i := slices.IndexFunc(state2().rows, func(r panelRow) bool { return !r.care.main && r.number != version(pair[0]) })
		was := pair
		pair[1] = i
		click(keyPutRelease + i | 1<<16)
		sides(pair)
		undo()
		said("Undone: put version")
		sides(was)
		redo()
		sides(pair)
	}
	number := version(pair[1])
	r.key(keyMark, 0)
	marks(1)
	r.until("the next version", func() bool { return state2().sides != pair })
	undo()
	said("Undone: marked " + versionText(number))
	marks(0)
	sides(pair)
	// Picking a marked one takes the mark away, and one undo brings that back.
	press("Mark " + string(rune('0'+pair[1])))
	marks(1)
	r.until("the next version", func() bool { return state2().sides != pair })
	time.Sleep(700 * time.Millisecond)
	click(keyMarkRelease + pair[1])
	marks(0)
	r.until("picked", func() bool { return state2().picked == pair[1] })
	undo()
	said("Undone: picked " + versionText(number))
	marks(1)
	if p := state2().picked; p >= 0 {
		t.Errorf("%d is still picked", p)
	}
	undo()
	marks(0)

	// The sound panel: a kept track with the default that comes of it.
	r.key(keyTab, 0)
	r.until("the sound", func() bool { return state2().sound })
	time.Sleep(time.Second)
	kept := func() (n, first int) {
		for _, t := range state2().tracks {
			if t.kept {
				n++
			}
			if t.isFirst {
				first++
			}
		}
		return
	}
	is := func(what string, n, first int) {
		t.Helper()
		r.until(what, func() bool { a, b := kept(); return a == n && b == first })
	}
	is("nothing", 0, 0)
	same("comparison") // The row under the picture is the same on every page.
	r.key(keyKeep, 0)
	is("kept", 1, 1)
	undo()
	said("Undone: kept a sound track of version")
	is("let go", 0, 0)
	press("Redo")
	is("kept again", 1, 1)
	same("comparison")
	save("undo-5-sound")
	undo()
	is("let go again", 0, 0)

	// By hand: not then.
	r.key(keyTab, 0)
	r.key(keyTab, 0)
	r.until("the picture", func() bool { return !state2().sound && !state2().subtitles })
	time.Sleep(500 * time.Millisecond)
	r.key(keyDoAgain, 0) // No such key on a keyboard, but it does the same.
	is("still nothing here", 0, 0)
	r.key(keyManualSync, 0)
	r.until("by hand", func() bool { _, b := open(); return b.manual })
	same("comparison")
	undo()
	said("Finish the manual sync first.")
	r.key(keyEscape, 0)
	r.until("not by hand", func() bool { _, b := open(); return !b.manual })

	// Back in the list the rest is there, without the sides.
	r.key(keyBack, 0)
	time.Sleep(time.Second)
	r.until("the list", func() bool { return r.list().offers.back != "" })
	if s := r.list().offers.back; !strings.HasPrefix(s, "kept a sound track of version") || !strings.HasSuffix(s, amber) {
		t.Errorf("Undo says %q", s)
	}
	press("Undo")
	r.until("let go in the list", func() bool { return strings.HasPrefix(r.list().line, "Undone: kept a sound track") })
	for i, k := range lib.Kept(versionPaths(&lib.View().Titles[0])) {
		if k.Reason() != "" {
			t.Errorf("version %d: %s", i+1, k.Reason())
		}
	}
	same("titles")
	r.quit()
}

// The same while a file is slow to get its new name: what is picked then does not stay marked, and leaving the
// comparison or the list loses neither a mark nor its undoing. Visible window, about 20 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestUndoSlowShare -v -count=1
func TestUndoSlowShare(t *testing.T) {
	guiSampledEnabled(t)
	library, state := t.TempDir(), t.TempDir()
	lookFilms(t, library, library)
	var slow, late atomic.Bool
	waiting := make(chan struct{}, 8) // A rename has begun,
	gate := make(chan struct{})       // and goes on.
	rename := func(from, to string) error {
		if slow.Load() {
			waiting <- struct{}{}
			<-gate
		}
		return os.Rename(from, to)
	}
	changed := func(string, []string) { // It has its new name, which the window does not know yet.
		if late.Load() {
			waiting <- struct{}{}
			<-gate
		}
	}
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"), Rename: rename, Changed: changed}, titles.Folder{Path: library, Kind: titles.Movies, Main: true})
	defer lib.Close()
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	var panel panelState
	var bar barState
	lists := 0
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s; lists++ }
	placeHook = func(n string, at barRect) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.places[n], panel, bar = at, ov.panel, ov.bar
	}
	statusHook, holdInject = r.status.add, true
	defer func() {
		statusHook, browseHook, placeHook, holdInject = nil, nil, nil, false
		loupeNow.Store(&loupeLook{})
	}()
	go func() { r.done <- Run(Options{Titles: lib, Duration: 600, StartPaused: true}) }()
	open := func() panelState { r.mu.Lock(); defer r.mu.Unlock(); return panel }
	seen := func() int { r.mu.Lock(); defer r.mu.Unlock(); return lists }
	const z, y, ctrl = 90, 89, 2
	begun := func() {
		t.Helper()
		select {
		case <-waiting:
		case <-time.After(10 * time.Second):
			t.Fatal("no rename has begun")
		}
	}
	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 2 && len(s.titles[0].Versions) == 8 && !s.folders[0].Looking && lib.View().Reading == 0
	})
	onMain(maximizeMain)
	time.Sleep(time.Second)
	opened := func() {
		t.Helper()
		r.until("the title", func() bool {
			p := open()
			return len(p.rows) == 8 && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
		time.Sleep(700 * time.Millisecond)
	}
	away := func(n int) {
		t.Helper()
		r.until("the list", func() bool { return seen() > n })
		r.mu.Lock()
		panel = panelState{}
		r.mu.Unlock()
	}
	marks := func(n int) {
		t.Helper()
		r.until("marked files", func() bool { return open().marks.n == n })
	}
	r.key(keyEnter, 0)
	opened()
	const i = 1
	path := lib.View().Titles[0].Versions[open().rows[i].number-1].Path
	disk := func(marked bool) {
		t.Helper()
		if _, err := os.Lstat(path + cleanup.Suffix); (err == nil) != marked {
			t.Errorf("marked on the disk: %v", err)
		}
	}

	// Picked while the mark is made again: before the file has its new name, when the mark is refused, and just after
	// that, when it is taken away again.
	for _, when := range []*atomic.Bool{&slow, &late} {
		click(keyMarkFile + i)
		marks(1)
		r.key(z, ctrl)
		marks(0)
		when.Store(true)
		r.key(y, ctrl)
		begun()
		click(keyMarkRelease + i)
		r.until("picked", func() bool { return open().picked == i })
		when.Store(false)
		gate <- struct{}{}
		time.Sleep(time.Second)
		r.until("no mark on it", func() bool { return open().marks.n == 0 && !open().rows[i].marked && len(lib.View().Marked) == 0 })
		disk(false)
		if open().picked != i {
			t.Error("it is not picked any more")
		}
		r.key(z, ctrl)
		r.until("no pick", func() bool { return open().picked < 0 })
		if when == &late { // The mark that it took away is back with that.
			marks(1)
			disk(true)
			r.key(z, ctrl)
		}
		marks(0)
		disk(false)
	}

	// Marked, taken back, and back to the list before the file has its new name.
	slow.Store(true)
	click(keyMarkFile + i)
	begun()
	r.key(z, ctrl)
	n := seen()
	r.key(keyBack, 0)
	r.until("a word about it", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return strings.HasPrefix(bar.message, "Waiting for a file")
	})
	if seen() != n {
		t.Error("the comparison has closed too early")
	}
	slow.Store(false)
	gate <- struct{}{}
	away(n)
	r.until("the step", func() bool { return strings.HasPrefix(r.list().offers.again, "marked version") })
	disk(false)

	// Only marked: the list can take that back.
	r.key(keyEnter, 0)
	opened()
	slow.Store(true)
	click(keyMarkFile + i)
	begun()
	n = seen()
	r.key(keyBack, 0)
	slow.Store(false)
	gate <- struct{}{}
	away(n)
	r.until("the mark's step", func() bool { return strings.HasPrefix(r.list().offers.back, "marked version") })
	disk(true)

	// Taken back in the list, and the title opened meanwhile.
	slow.Store(true)
	r.key(z, ctrl)
	begun()
	r.key(keyEnter, 0)
	slow.Store(false)
	gate <- struct{}{}
	opened()
	marks(0)
	disk(false)
	r.key(y, ctrl)
	marks(1)
	disk(true)
	r.quit()
}
