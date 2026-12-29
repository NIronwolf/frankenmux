// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr/radarrtest"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The settings form for Radarr, and what the panel and the list of final files say, against a
// Radarr made up for tests. Visible window, about 15 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestRadarr -v -count=1
func TestRadarr(t *testing.T) {
	guiSampledEnabled(t)
	library, other, state, config, staging := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	const one, two = "Amber Road (1999) [WEBDL-1080p]-ONE.mkv", "Amber Road (1999) [Bluray-1080p]-TWO.mkv"
	for to, from := range map[string]string{filepath.Join(library, one): sampledFFmpeg(t, "window-a", "setsar=4/3"),
		filepath.Join(other, two): sampledFFmpeg(t, "window-b", "hflip,negate,scale=640:360,setsar=1")} {
		b, err := os.ReadFile(from)
		if err == nil {
			err = os.WriteFile(to, b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	const key = "made-up-key-0123456789"
	fake := radarrtest.NewFake(key)
	defer fake.Close()
	fake.Reads = map[string]radarrtest.FakeRead{
		"-ONE":    {ID: 3, Quality: "WEBDL-1080p", Group: "ONE", Score: 50},
		"-TWO":    {ID: 7, Quality: "Bluray-1080p", Group: "TWO", Score: 20},
		"-MERGED": {ID: 3, Quality: "WEBDL-1080p", Group: "MERGED", Score: 1050},
	}
	films, err := radarr.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	defer films.Close()
	store := settings.NewStore(config)
	if _, err := store.Modify(t.Context(), func(s *settings.Settings) error { return s.SetValue("storage.staging_dir", staging) }); err != nil {
		t.Fatal(err)
	}
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"), Changed: films.Changed},
		titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
	defer lib.Close()

	var mu sync.Mutex
	var shown browseState
	var panel panelState
	var form buildForm
	var list buildList
	places := map[string]barRect{}
	lists, message := 0, ""
	browseHook = func(s browseState) { mu.Lock(); defer mu.Unlock(); shown = s; lists++ }
	placeHook = func(n string, r barRect) {
		mu.Lock()
		defer mu.Unlock()
		places[n], panel, form, list, message = r, ov.panel, buildShown.form, buildShown.list, ov.bar.message
	}
	var status statusLog
	statusHook, holdInject = status.add, true
	defer func() { statusHook, browseHook, placeHook, holdInject = nil, nil, nil, false }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Titles: lib, Settings: &store, Radarr: films, Duration: 120, StartPaused: true, AutoSyncOthers: true, AutoSync: true})
	}()
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			mu.Lock()
			ok := cond()
			mu.Unlock()
			if ok {
				return
			}
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				t.Fatalf("%s: not reached: settings %+v, panel %+v, build %+v, form %+v, list %+v", what, shown.connect, panel.radarr, panel.build, form, list)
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
		currentRenderer.call(func() {
			buildShown.seen.since = time.Time{} // No wait after a change of the page.
		})
		var r barRect
		var since time.Time
		mu.Lock()
		delete(places, n)
		mu.Unlock()
		forceRedraw()
		until("a place for "+n, func() bool {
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
		time.Sleep(50 * time.Millisecond)
	}
	enter := func(field, s string) {
		t.Helper()
		click(field)
		injectKey(341, 1, 2) // Ctrl+A
		injectKey(65, 1, 2)
		injectKey(65, 0, 2)
		injectKey(341, 0, 0)
		injectText(s)
		time.Sleep(100 * time.Millisecond)
	}
	open := func() {
		t.Helper()
		status.add("")
		press(keyEnter, 0)
		until("the title", func() bool {
			return strings.Contains(status.last(), "\nB PTS") && len(panel.rows) > 1 && !slices.ContainsFunc(panel.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
	}
	back := func() {
		t.Helper()
		mu.Lock()
		n := lists
		mu.Unlock()
		press(keyBack, 0)
		until("the list", func() bool { return lists > n })
	}

	// Off: nothing of it is shown.
	until("the titles", func() bool { return len(shown.titles) == 1 && lib.View().Reading == 0 })
	press(48+4, 4)
	open()
	time.Sleep(400 * time.Millisecond)
	until("nothing about it", func() bool { return panel.radarr.State == radarr.Off })
	if n := fake.Requests(); len(n) != 0 {
		t.Errorf("asked while it is off: %q", n)
	}
	back()

	// The loupe's part of the form, without an address for Radarr.
	defer loupeNow.Store(&loupeLook{})
	loupeNow.Store(&loupeLook{Times: 5})
	for _, c := range []struct {
		pick, button string
		raw          bool
	}{{"Raw pixels, while paused", "Settings cancel", false}, {"Raw pixels, while paused", "Settings save", true}, {"As in the picture", "Settings save", false}} {
		click("Settings")
		until("the form for the loupe", func() bool { return shown.connect.id != 0 })
		click(c.pick)
		click(c.button)
		until("the form is closed", func() bool { return shown.connect.id == 0 })
		if got := *loupeNow.Load(); got != (loupeLook{Times: 5, Raw: c.raw}) || films.Config() != (radarr.Config{}) {
			t.Errorf("%s, %s: %+v, %+v", c.pick, c.button, got, films.Config())
		}
	}

	// Radarr's.
	click("Settings")
	until("the form with the loupe", func() bool { return shown.connect.id != 0 })
	click("Settings save")
	until("no address", func() bool { return strings.Contains(shown.connect.said, "address first") && shown.connect.bad })
	click("Raw pixels, while paused")
	enter("Address", fake.URL)
	enter("API key", "wrong")
	click("Settings test")
	until("a wrong key", func() bool { return strings.Contains(shown.connect.said, "does not accept this API key") })
	enter("API key", key)
	click("Show key")
	click("Settings test")
	until("it works", func() bool { return strings.HasPrefix(shown.connect.said, "It works") && !shown.connect.bad })
	click("Show key")
	press(keyEscape, 0)
	until("Escape closes it", func() bool { return shown.connect.id == 0 })
	if films.Config() != (radarr.Config{}) || loupeNow.Load().Raw {
		t.Error("saved by Escape")
	}
	set := func() {
		t.Helper()
		click("Settings")
		until("the form again", func() bool { return shown.connect.id != 0 })
		enter("Address", fake.URL)
		enter("API key", key)
		press(keyEnter, 0)
		until("saved", func() bool { return shown.connect.id == 0 })
	}
	set()
	if films.Config() != (radarr.Config{On: true, Address: fake.URL, Key: key}) {
		t.Errorf("saved: %+v", films.Config())
	}

	// The panel: the one in the main library against the other.
	open()
	until("the verdict", func() bool { return panel.radarr.State == radarr.Replaces })
	mu.Lock()
	if v := panel.radarr; !panel.rows[v.number-1].care.main && len(panel.rows) != 2 || !strings.Contains(v.Text, "Bluray-1080p ranks above WEBDL-1080p") {
		t.Errorf("%+v", v)
	}
	mu.Unlock()

	// A final file. Its verdict and the button in the list of builds.
	mu.Lock()
	main := inMainLibrary(panel.rows)
	mu.Unlock()
	click(fmt.Sprint("Pick ", main))
	until("picked", func() bool { return panel.picked == main && panel.build.off == "" })
	click("Build")
	until("ready", func() bool { return form.ready })
	press(keyEnter, 0)
	until("built", func() bool { return len(list.rows) == 1 && list.rows[0].State == building.Done })
	until("its verdict", func() bool {
		a := list.rows[0].radarr
		return a.State == radarr.Replaces && len(a.Details) == 3 && strings.Contains(a.Details[0], "score 1050 (MERGED +1000)")
	})
	time.Sleep(300 * time.Millisecond)
	if dir := os.Getenv("FRANKENMUX_GUI_SHOTS"); dir != "" {
		var saved sync.WaitGroup
		saveFrame(t, &saved, filepath.Join(dir, "16-built-radarr.png"), &frameHook, &ov)
		saved.Wait()
	}
	const put, post = `PUT /api/v3/movie/editor {"movieIds":[7],"monitored":false}`, `POST /api/v3/command {"name":"RescanMovie","movieId":7}`
	changes := func() (out []string) {
		for _, r := range fake.Requests() {
			if !strings.HasPrefix(r, "GET ") {
				out = append(out, r)
			}
		}
		return
	}
	until("a rescan for the new file", func() bool { return slices.Contains(changes(), post) })
	if got := changes(); !slices.Equal(got, []string{post}) {
		t.Fatalf("changed by itself: %q", got)
	}
	click("Stop Radarr")
	until("unmonitored", func() bool { return list.rows[0].radarr.State == radarr.Unmonitored })
	time.Sleep(300 * time.Millisecond)
	press(keyEscape, 0)
	until("the panel knows it too", func() bool { return !list.open && panel.radarr.State == radarr.Unmonitored })

	// And from the panel, after somebody has monitored it again. Saving forgets the answers.
	fake.Do(func() { fake.Monitored = true })
	back()
	set()
	open()
	until("the verdict again", func() bool { return panel.radarr.State == radarr.Replaces })
	click("Stop Radarr")
	until("unmonitored from here", func() bool { return panel.radarr.State == radarr.Unmonitored })
	if got := changes(); !slices.Equal(got, []string{post, put, put}) {
		t.Errorf("changes: %q", got)
	}

	// A rescan that fails is said over the picture, and in the list of titles.
	fake.Do(func() { fake.Refuse = true })
	const failed = "Radarr will find the changed files at its daily rescan."
	films.Changed(filepath.Join(library, one), nil)
	until("the failure over the picture", func() bool { return strings.HasSuffix(message, failed) })
	back()
	films.Changed(filepath.Join(library, one), nil)
	until("the failure in the list", func() bool { return strings.HasSuffix(shown.line, failed) })
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}
