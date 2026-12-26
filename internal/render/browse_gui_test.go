// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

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
	lib := titles.Open(titles.WithCache(nil, titles.Options{Config: state, Data: state, Cache: state}))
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
				t.Fatalf("%s: not reached: %d titles, at %d, search %q, line %q, strip %q", what, len(s.titles), s.at, s.search, s.line, status.last())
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
		until("a place for "+n, func() bool { mu.Lock(); defer mu.Unlock(); var ok bool; r, ok = places[n]; return ok })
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
	typeText := func(s string) {
		for _, r := range s {
			typedText <- r
		}
	}

	until("the empty list", func() bool { return strings.HasPrefix(list().middle, "Drop a folder") })
	injectDrop(10, 10, dir)
	until("the titles", func() bool { s := list(); return len(s.titles) == 62 && strings.HasSuffix(s.line, "of 62 titles") })
	w, h, _, _ := windowState()

	press(keyEnd)
	until("the last one", func() bool { return list().at == 61 })
	press(keyPageUp)
	until("a page up", func() bool { a := list().at; return a < 58 && a > 30 })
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
	until("the search", func() bool { return list().typing == typeSearch })
	press(keyQuit, keyDone)
	typeText("BUCK")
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
	until("the search", func() bool { return list().typing == typeSearch })
	typeText("broken")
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
	click("title " + list().titles[2].Key)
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

// list0 is the key of the selected title.
func list0(s browseState) string {
	if s.at >= len(s.titles) {
		return ""
	}
	return s.titles[s.at].Key
}
