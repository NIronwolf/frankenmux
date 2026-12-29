// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/chooser"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// usage is what the process has open now: threads, child processes, goroutines, open
// files and resident memory in MB. Only on Linux.
func usage() (threads, children, routines, files, memory int) {
	debug.FreeOSMemory()
	tasks, _ := os.ReadDir("/proc/self/task")
	for _, t := range tasks {
		b, _ := os.ReadFile("/proc/self/task/" + t.Name() + "/children")
		children += len(strings.Fields(string(b)))
	}
	fds, _ := os.ReadDir("/proc/self/fd")
	b, _ := os.ReadFile("/proc/self/statm")
	var all, resident int
	fmt.Sscan(string(b), &all, &resident)
	return len(tasks), children, runtime.NumGoroutine(), len(fds), resident * os.Getpagesize() >> 20
}

// The list of titles: from nothing to a folder, by keys and mouse, a title opened from it
// and back to the same place, and that twenty times over without anything left behind.
// Visible window, about a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestBrowseTitles -v -count=1
func TestBrowseTitles(t *testing.T) {
	guiSampledEnabled(t)
	small := sampledFFmpeg(t, "window-a", "setsar=4/3")
	large := sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")
	dir, state := t.TempDir(), t.TempDir()
	link := func(from, name string) {
		t.Helper()
		if err := os.Link(from, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 60 {
		link(large, fmt.Sprintf("Long Winter %02d (19%02d) 1080p.mkv", i, i+20))
		link(small, fmt.Sprintf("Long Winter %02d (19%02d) 720p.mkv", i, i+20))
	}
	for _, n := range []string{"big_buck_bunny_crf18.mkv", "Big Buck Bunny 4000k.mkv"} {
		link(small, n)
	}
	link(large, "big_buck_bunny_crf23.mkv")
	for _, n := range []string{"Broken (2001) a.mkv", "Broken (2001) b.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("no video, "+n), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var shown browseState
	count := 0
	places := map[string]barRect{}
	browseHook = func(s browseState) { mu.Lock(); defer mu.Unlock(); shown = s; count++ }
	placeHook = func(n string, r barRect) { mu.Lock(); defer mu.Unlock(); places[n] = r }
	var status, picture statusLog
	statusHook, pictureHook, holdInject = status.add, picture.add, true
	defer func() { statusHook, pictureHook, browseHook, placeHook, holdInject = nil, nil, nil, nil, false }()
	lib := titles.Open(titles.WithCache(nil, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}))
	defer lib.Close()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Titles: lib, Duration: 400, StartPaused: true, AutoSyncOthers: true, AutoSync: true})
	}()
	list := func() browseState { mu.Lock(); defer mu.Unlock(); return shown }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				s := list()
				t.Fatalf("%s: not reached: %d titles, at %d, search %q, line %q, form %+v, strip %q", what, len(s.titles), s.at, s.search, s.line, s.form, status.last())
			}
		}
	}
	name := func() string {
		s := list()
		if s.at < 0 || s.at >= len(s.titles) {
			return ""
		}
		return s.titles[s.at].Name
	}
	press := func(keys ...int) {
		for _, k := range keys {
			injectKey(k, 1, 0)
			injectKey(k, 0, 0)
		}
	}
	click := func(n string) {
		t.Helper()
		var r barRect
		var since time.Time
		until("a place for "+n, func() bool { // What has just opened moves in its first frames.
			mu.Lock()
			defer mu.Unlock()
			now, ok := places[n]
			if now != r || !ok {
				r, since = now, time.Now()
			}
			return ok && time.Since(since) > 80*time.Millisecond
		})
		x, y := r.x0+20, (r.y0+r.y1)/2
		injectMove(x, y)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, true, 0)
		time.Sleep(50 * time.Millisecond)
		injectMouse(x, y, false, 0)
		injectMove(x+5000, y) // Away again.
	}
	opened := func(what string) {
		t.Helper()
		until(what, func() bool { return strings.Contains(status.last(), "\nB PTS") })
	}
	back := func() {
		t.Helper()
		mu.Lock()
		n := count
		mu.Unlock()
		press(keyBack)
		until("back in the list", func() bool { mu.Lock(); defer mu.Unlock(); return count > n })
		status.add("")
	}
	typing := func() bool { // The field has the keys two frames after it asked for them.
		on := ov.typing.Load()
		time.Sleep(60 * time.Millisecond)
		return on
	}
	// control presses a key with Ctrl.
	control := func(key int) {
		injectKey(341, 1, 2)
		injectKey(key, 1, 2)
		injectKey(key, 0, 2)
		injectKey(341, 0, 0)
		time.Sleep(100 * time.Millisecond) // The clipboard is set a little later.
	}
	form := func() folderForm { return list().form }
	folders := func() []titles.FolderState { return list().folders }

	// The system's choosers are replaced: these wait until they are told what was chosen.
	type chosen struct {
		paths []string
		err   error
	}
	answers, opens := make(chan chosen), make(chan string, 8)
	wait := func(ctx context.Context, what string) (c chosen) {
		opens <- what
		select {
		case c = <-answers:
		case <-ctx.Done():
			opens <- "closed"
			c.err = ctx.Err()
		}
		return
	}
	realFolder, realFiles := chooseFolder, chooseFiles
	chooseFolder = func(ctx context.Context, _ uintptr, from string) (string, error) {
		c := wait(ctx, "folder "+from)
		return strings.Join(c.paths, ""), c.err
	}
	chooseFiles = func(ctx context.Context, _ uintptr) ([]string, error) {
		c := wait(ctx, "files")
		return c.paths, c.err
	}
	defer func() { chooseFolder, chooseFiles = realFolder, realFiles }()
	chooserIs := func(want string) {
		t.Helper()
		select {
		case got := <-opens:
			if got != want {
				t.Fatalf("the chooser: %q, want %q", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no chooser: want %q", want)
		}
	}

	until("the empty list", func() bool { return strings.HasPrefix(list().middle, "No folders yet") })
	forceRedraw()
	press(65, keyFind) // A does nothing any more, and there is nothing to find.
	click("Open files")
	chooserIs("files")
	answers <- chosen{err: chooser.ErrMissing}
	until("no chooser for files", func() bool { return strings.Contains(list().line, "zenity") })
	click("Open files")
	chooserIs("files")
	answers <- chosen{paths: []string{small, large}}
	opened("two files")
	back()

	// The form, with the mouse alone.
	click("Add folder")
	until("the form", func() bool { return form().id != 0 })
	click("Form add")
	until("nothing chosen", func() bool { return form().problem != "" })
	click("Browse")
	chooserIs("folder ")
	until("one chooser", func() bool { return list().choosing })
	click("Browse") // No second one: the next to come is that of the next click.
	answers <- chosen{err: chooser.ErrMissing}
	until("no chooser", func() bool { return strings.Contains(form().problem, "zenity") })
	click("Browse")
	chooserIs("folder ")
	click("Form cancel")
	chooserIs("closed")
	until("no form", func() bool { return form().id == 0 && !list().choosing })
	if len(folders()) != 0 {
		t.Errorf("cancelled: %+v", folders())
	}
	click("Add folder")
	until("the form again", func() bool { return form().id != 0 })
	click("Browse")
	chooserIs("folder ")
	answers <- chosen{paths: []string{state}}
	until("the path", func() bool { return form().Path == state })
	click("Group")
	click("Group: Generic")
	click("Main folder")
	click("Form add")
	until("the folder", func() bool {
		f := folders()
		return form().id == 0 && len(f) == 1 && f[0].Folder == titles.Folder{Path: state, Kind: titles.Generic, Main: true, Group: "generic"}
	})

	// Changed with the keys: the text, Tab, and Enter.
	click("Edit " + state)
	until("the form for a change", func() bool { return form().was == state })
	time.Sleep(200 * time.Millisecond)
	control(65) // Ctrl+A, C, V twice: the path twice, which is none.
	control(67)
	control(86)
	control(86)
	press(keyEnter)
	until("no such folder", func() bool { f := form(); return f.Path == state+state && f.problem != "" })
	click("Path")
	control(65)
	injectText(dir + "x")
	press(259)      // Backspace.
	press(258, 258) // Tab to Browse and to the group.
	press(258)      // To the box.
	press(32)       // Not the main folder any more.
	press(keyEnter)
	until("changed", func() bool {
		f := folders()
		return form().id == 0 && len(f) == 1 && f[0].Folder == titles.Folder{Path: dir, Kind: titles.Generic, Group: "generic"}
	})
	click("Edit " + dir)
	until("the form once more", func() bool { return form().id != 0 })
	time.Sleep(200 * time.Millisecond)
	injectText("q")
	press(keyEscape)
	until("Escape cancels", func() bool { return form().id == 0 })
	click("Edit " + dir)
	until("the form to remove it", func() bool { return form().id != 0 })
	click("Form remove")
	until("removed", func() bool { return len(folders()) == 0 && strings.Contains(list().line, "Its files stay") })

	// A group: its form, by keys and by mouse, and what is refused.
	click("Add group")
	until("the form for a group", func() bool { return list().group.id != 0 })
	time.Sleep(200 * time.Millisecond)
	press(keyEnter)
	until("a name is needed", func() bool { return list().group.problem != "" })
	time.Sleep(200 * time.Millisecond)
	injectText("Generic")
	press(keyEnter)
	until("the name is taken", func() bool { return strings.Contains(list().group.problem, "Generic already") })
	click("Name")
	control(65)
	injectText("Encodes")
	click("Type")
	click("Type: Generic")
	click("Group save")
	until("the group", func() bool {
		s := list()
		return s.group.id == 0 && len(s.groups) == 2 && s.groups[1].Name == "Encodes" && s.groups[1].Kind == titles.Generic && s.how.Group == s.groups[1].ID
	})
	click("Edit group Encodes")
	until("its form", func() bool { return list().group.ID != "" })
	click("Group remove")
	until("no such group", func() bool { s := list(); return s.group.id == 0 && len(s.groups) == 1 && s.how.Group == "" })
	click("group Generic")
	until("one group", func() bool { s := list(); return s.how.Group == s.groups[0].ID })
	click("fold Generic")
	until("folded", func() bool { return list().groups[0].folded })
	click("fold Generic")
	until("open again", func() bool { return !list().groups[0].folded })
	click("All groups")
	until("all groups", func() bool { return list().how.Group == "" })
	click("Edit group Generic")
	until("its form", func() bool { return list().group.ID != "" })
	click("Group remove")
	until("nothing is left", func() bool { return strings.HasPrefix(list().middle, "No folders yet") })

	injectDrop(10, 10, dir)
	until("the form for a dropped folder", func() bool { return form().Path == dir })
	time.Sleep(200 * time.Millisecond)
	press(keyEnter)
	until("the titles", func() bool { s := list(); return len(s.titles) == 62 && s.counts[titles.All] == 62 })
	w, h, _, _ := windowState()

	click("Got it")
	until("the explanation is gone", func() bool { return list().how.Explained })
	click("Sort Versions")
	click("Sort Versions")
	until("sorted", func() bool {
		s := list()
		return s.how.By == titles.ByVersions && s.how.Down && len(s.titles[0].Versions) == 3
	})
	click("Sort Versions")
	until("sorted back", func() bool { return list().how.By == titles.Unsorted })
	click("Show Done")
	until("the done ones", func() bool { return len(list().titles) == 0 })
	click("Show All")
	until("all titles", func() bool { return len(list().titles) == 62 })

	// The files of a title, and one of them on the right.
	press(keyEnd, keyView)
	until("the files", func() bool {
		f := list().files
		return f.id != 0 && len(f.rows) == 2 && f.rows[0].read && f.rows[1].read
	})
	last := list().files.rows[0]
	click("File mark " + last.Path)
	until("marked there", func() bool { r := list().files.rows; return len(r) == 2 && r[0].marked && r[1].last })
	click("File mark " + r0(list()).Path)
	until("unmarked there", func() bool { r := list().files.rows; return !r[0].marked && !r[1].last })
	shownRight := make(chan string, 1)
	real := revealFile
	revealFile = func(_ context.Context, path string) error { shownRight <- path; return nil }
	click("File reveal " + last.Path)
	select {
	case got := <-shownRight:
		if got != last.Path {
			t.Errorf("shown in the file manager: %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("nothing was shown in the file manager")
	}
	revealFile = real
	click("File right " + last.Path)
	opened("a title with one version on the right")
	currentRenderer.call(func() {
		if p := ov.panel; p.rows[p.sides[1]].file != filepath.Base(last.Path) {
			t.Errorf("on the right: %+v", p.rows[p.sides[1]])
		}
	})
	back()
	press(keyEnter)
	opened("the title as usual")
	back()

	press(keyEnd)
	until("the last one", func() bool { return list().at == 61 })
	press(keyPageUp)
	until("a page up", func() bool { a := list().at; return a < 58 && a > 20 })
	at, title := list().at, name()
	press(keyEnter)
	opened("a title by Enter")
	if nw, nh, _, _ := windowState(); nw != w || nh != h {
		t.Errorf("the window went from %dx%d to %dx%d", w, h, nw, nh)
	}
	press(keyMute)
	until("sound off", func() bool { return picture.last() == "SOUND OFF" })
	mu.Lock()
	place := places["title "+list0(shown)]
	clear(places)
	mu.Unlock()
	back()
	if s := list(); s.at != at || name() != title || !s.titles[at].Seen {
		t.Errorf("back at %d %q, want %d %q", s.at, name(), at, title)
	}
	until("the same place on the screen", func() bool { mu.Lock(); defer mu.Unlock(); return places["title "+list0(shown)] == place })

	// Letters are text while something is typed, also those that are keys.
	press(keyFind)
	until("the search", typing)
	press(keyQuit, keyDone)
	injectText("BUCK")
	until("one found", func() bool { s := list(); return len(s.titles) == 1 && len(s.titles[0].Versions) == 3 })
	press(keyEnter)
	opened("the encodes")
	back()
	if s := list(); s.search != "BUCK" || len(s.titles) != 1 || s.titles[0].Done {
		t.Errorf("the search is gone: %+v", s)
	}
	press(keyDone)
	until("done", func() bool { return list().titles[0].Done })
	press(keyEscape)
	until("all again", func() bool { return len(list().titles) == 62 })

	// What cannot be opened is said, and the list goes on.
	press(keyFind)
	until("the search", typing)
	injectText("broken")
	until("the broken one", func() bool { return len(list().titles) == 1 })
	press(keyEnter)
	until("a word about it", func() bool { return strings.HasPrefix(list().line, "This title could not be opened") })
	press(keyEscape, keyHome)
	until("the first one", func() bool { s := list(); return len(s.titles) == 62 && s.at == 0 })
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	clear(places)
	mu.Unlock()
	forceRedraw()
	third := "title " + list().titles[2].Key
	click(third)
	until("one click selects", func() bool { return list().at == 2 })
	time.Sleep(500 * time.Millisecond)
	if currentRenderer.shows() {
		t.Error("one click opened it")
	}
	click(third)
	click(third)
	opened("a title by mouse")
	mu.Lock()
	clear(places)
	mu.Unlock()
	click("B")
	until("back by mouse", func() bool { return list().at == 2 && currentRenderer != nil && !currentRenderer.shows() })

	// Twenty times there and back. The first few fill caches.
	status.add("")
	var before [5]int
	var there, home time.Duration
	const rounds, warm = 25, 5
	for i := range rounds {
		if i == warm {
			time.Sleep(500 * time.Millisecond)
			before[0], before[1], before[2], before[3], before[4] = usage()
			there, home = 0, 0
		}
		start := time.Now()
		press(keyEnter)
		opened("a round")
		there += time.Since(start)
		if i%2 == 0 { // Some while it still syncs, some later.
			time.Sleep(700 * time.Millisecond)
		}
		start = time.Now()
		back()
		home += time.Since(start)
	}
	time.Sleep(500 * time.Millisecond)
	var after [5]int
	after[0], after[1], after[2], after[3], after[4] = usage()
	t.Logf("threads, processes, goroutines, files, MB: %v before, %v after %d rounds; %v there and %v back on average", before, after, rounds-warm, there/(rounds-warm), home/(rounds-warm))
	// Over 160 rounds the threads stay at the same number, and so does the memory with
	// MALLOC_ARENA_MAX=1; without it the C library's arenas grow for a while.
	if runtime.GOOS == "linux" {
		for i, spare := range []int{8, 0, 3, 3, 120} {
			if after[i] > before[i]+spare {
				t.Errorf("left behind: %v, before %v", after, before)
			}
		}
	}

	press(keyQuit)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

// r0 is the first row of View files.
func r0(s browseState) fileRow { return s.files.rows[0] }

// list0 is the key of the selected title.
func list0(s browseState) string {
	if s.at >= len(s.titles) {
		return ""
	}
	return s.titles[s.at].Key
}
