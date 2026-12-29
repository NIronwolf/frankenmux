// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The final file, built through the form from two versions with an offset: the staging folder
// that is asked for, a refusal left out, wrong names, Cancel, another title meanwhile, and
// what can be marked before and after. Visible window, about a minute.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestBuildForm -v -count=1
func TestBuildForm(t *testing.T) {
	guiSampledEnabled(t)
	var films [2]string // Two edits of one film.
	for i, v := range []testmedia.Variant{testmedia.VariantA, testmedia.VariantB} {
		p, _, err := testmedia.GenerateShots(context.Background(), autoSyncShots(), v, guiMediaDir(t))
		if err != nil {
			t.Fatal(err)
		}
		films[i] = p
	}
	library, other, state, in := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	config, staging, elsewhere := t.TempDir(), t.TempDir(), t.TempDir()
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
	lines := write(filepath.Join(in, "a.srt"), srt("Line", upTo(60)...))
	tone := []string{"-f", "lavfi", "-t", "60", "-i", "sine=300:r=48000"}
	const a, b = "Amber Road (1999) 1080p BluRay-ONE.mkv", "Amber Road (1999) 480p WEB-DL-TWO.mkv"
	run(append(append([]string{"-i", films[0]}, tone...), "-i", lines, "-map", "0:v", "-map", "1", "-map", "2", "-c", "copy", "-c:a", "ac3",
		"-metadata:s:a:0", "language=eng", "-metadata:s:s:0", "language=eng", filepath.Join(other, a))...)
	run(append(append([]string{"-i", films[1]}, tone...), "-map", "0:v", "-map", "1", "-c", "copy", "-c:a", "aac",
		"-metadata:s:a:0", "language=ger", filepath.Join(other, b))...)
	// Not UTF-8, which is refused.
	write(filepath.Join(other, strings.TrimSuffix(b, ".mkv")+".fr.srt"), []byte("1\n00:00:01,000 --> 00:00:02,000\nD\xe9j\xe0\n"))
	run(append(append([]string{"-i", films[0]}, tone...), "-map", "0:v", "-map", "1", "-c", "copy", "-c:a", "ac3", filepath.Join(other, "Dark Hill (2003) 1080p.mkv"))...)
	run(append(append([]string{"-i", films[1]}, tone...), "-i", lines, "-map", "0:v", "-map", "1", "-map", "2", "-c", "copy", "-c:a", "aac", filepath.Join(other, "Dark Hill (2003) 480p.mkv"))...)
	for i, name := range []string{"Cold River (2001) 1080p.mkv", "Cold River (2001) 720p.mkv"} {
		run("-i", films[i], "-map", "0:v", "-c", "copy", "-metadata", "comment="+name, filepath.Join(other, name))
	}

	// What goes to the main library waits at the gate. While apart is set that is a copy then,
	// as to another disk: a mere renaming is over before it can be cancelled.
	var gate sync.Mutex
	var apart atomic.Bool
	rename := func(from, to string) error {
		if strings.HasPrefix(to, library) {
			gate.Lock()
			defer gate.Unlock()
			if apart.Load() {
				return cleanup.Apart(from, to)
			}
		}
		return os.Rename(from, to)
	}
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"), Rename: rename},
		titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
	defer lib.Close()
	store := settings.NewStore(config)
	gone := filepath.Join(in, "gone")
	if _, err := store.Modify(context.Background(), func(s *settings.Settings) error { return s.SetValue("storage.staging_dir", gone) }); err != nil {
		t.Fatal(err)
	}
	realFolder := chooseFolder
	var chosen string
	chooseFolder = func(context.Context, uintptr, string) (string, error) { return chosen, nil }
	defer func() { chooseFolder = realFolder }()

	var mu sync.Mutex
	var shown browseState
	var panel panelState
	var bar barState
	var form buildForm
	var list buildList
	lists, unready := 0, 0
	places := map[string]barRect{}
	browseHook = func(s browseState) { mu.Lock(); defer mu.Unlock(); shown = s; lists++ }
	placeHook = func(n string, r barRect) {
		mu.Lock()
		defer mu.Unlock()
		places[n], panel, bar, form, list = r, ov.panel, ov.bar, buildShown.form, buildShown.list
		if form.id != 0 && slices.ContainsFunc(form.parts, func(p buildPart) bool { return p.note != "" }) {
			unready++
			if form.ready || !strings.HasPrefix(form.state, "Version 2 is being lined up") {
				t.Errorf("not lined up yet: %+v", form)
			}
		}
	}
	var status statusLog
	statusHook, holdInject = status.add, true
	defer func() { statusHook, browseHook, placeHook, holdInject = nil, nil, nil, false }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Titles: lib, Settings: &store, Duration: 250, AutoSyncOthers: true, AutoSync: true})
	}()
	open := func() (panelState, barState) { mu.Lock(); defer mu.Unlock(); return panel, bar }
	formNow := func() buildForm { mu.Lock(); defer mu.Unlock(); return form }
	listNow := func() buildList { mu.Lock(); defer mu.Unlock(); return list }
	until := func(what string, cond func() bool) {
		t.Helper()
		for end := time.Now().Add(25 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
			select {
			case e := <-done:
				t.Fatalf("%s: the program ended: %v", what, e)
			default:
			}
			if time.Now().After(end) {
				p, b := open()
				t.Fatalf("%s: not reached: form %+v, list %+v, bar %+v, build %+v, rows %+v, tracks %+v, strip %q", what, formNow(), listNow(), b, p.build, p.rows, p.tracks, status.last())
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
	enter := func(field, s string) {
		t.Helper()
		click(field)
		injectKey(341, 1, 2) // Ctrl+A
		injectKey(65, 1, 2)
		injectKey(65, 0, 2)
		injectKey(341, 0, 0)
		injectText(s)
	}
	row := func(i int) panelRow {
		if p, _ := open(); i < len(p.rows) {
			return p.rows[i]
		}
		return panelRow{}
	}
	message := func(start string) func() bool {
		return func() bool { _, b := open(); return strings.HasPrefix(b.message, start) }
	}
	opened := func(n int) {
		t.Helper()
		press(keyEnter, 0)
		until("the title", func() bool {
			p, _ := open()
			return strings.Contains(status.last(), "\nB PTS") && len(p.rows) == n && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
	}
	back := func() {
		t.Helper()
		mu.Lock()
		n := lists
		mu.Unlock()
		press(keyBack, 0)
		until("the list", func() bool { mu.Lock(); defer mu.Unlock(); return lists > n })
		status.add("")
	}
	files := func(dir string) (out []string) {
		_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				out = append(out, filepath.Base(p))
			}
			return nil
		})
		return
	}
	until("the titles", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(shown.titles) == 3 && len(shown.titles[0].Versions) == 2 && !shown.folders[0].Looking && !shown.folders[1].Looking && lib.View().Reading == 0
	})
	mu.Lock()
	order := versionPaths(&shown.titles[0])
	mu.Unlock()
	if filepath.Base(order[0]) != a {
		t.Fatalf("opened as %q", order)
	}
	opened(2)
	press(48+4, 4) // The largest that fits: the clicks need tracks in sight.
	time.Sleep(time.Second)

	// The choices: the picture and subtitles of one, sound of both, and the refused subtitles.
	until("no picture yet", func() bool { p, _ := open(); return p.build == buildOffer{true, "Pick a picture first"} })
	click("Build")
	time.Sleep(200 * time.Millisecond)
	if formNow().id != 0 {
		t.Error("the form opened without a picture")
	}
	click("Pick 0")
	until("picked", func() bool { p, _ := open(); return p.picked == 0 && p.build.off == "" })
	press(keyTab, 0)
	until("the sound", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 })
	click("Keep 1")
	until("the German sound is kept first", func() bool { p, _ := open(); return p.tracks[1].kept && p.tracks[1].isFirst })
	click("Keep 0")
	until("the English too", func() bool { p, _ := open(); return p.tracks[0].kept })
	press(keyTab, 0)
	until("the subtitles", func() bool { p, _ := open(); return p.subtitles && len(p.tracks) == 2 })
	click("Keep 0")
	click("Keep 1")
	until("both kept", func() bool { p, _ := open(); return p.tracks[0].kept && p.tracks[1].kept })
	var choices []titles.Keep
	until("saved", func() bool {
		choices = lib.Kept(order)
		return choices[0].Picture && len(choices[0].Subtitles) == 1 && len(choices[1].Sounds) == 1 && len(choices[1].Subtitles) == 1
	})

	// The form.
	click("Build")
	until("it asks for a staging folder", func() bool { f := formNow(); return strings.Contains(f.stagingNo, "is not there") && !f.ready })
	chosen = staging
	click("Browse staging")
	until("the staging folder", func() bool { return formNow().stagingNo == "" })
	if got := store.Load().Settings.Storage.StagingDir; got != staging {
		t.Errorf("the staging folder in the settings is %q", got)
	}
	until("the plan, with a refusal", func() bool {
		f := formNow()
		return len(f.parts) == 5 && strings.Contains(f.parts[4].no, "UTF-8") && f.problem != "" && !f.ready
	})
	f := formNow()
	for i, want := range []struct {
		kind, name, format, group string
		number                    int
		first                     bool
	}{{"Picture", f.parts[0].name, f.parts[0].format, "ONE", 1, false}, {"Sound", "German", "AAC 1.0", "TWO", 2, true},
		{"Sound", "English", "AC3 1.0", "ONE", 1, false}, {"Subtitles", "English", "SRT", "ONE", 1, false}, {"Subtitles", "French", "SRT", "TWO", 2, false}} {
		p := f.parts[i]
		if p.kind != want.kind || p.name != want.name || p.group != want.group || p.number != want.number || p.first != want.first || p.format == "" {
			t.Errorf("part %d: %+v, want %+v", i, p, want)
		}
	}
	proposed, folder := f.name, filepath.Join(library, strings.TrimSuffix(a, ".mkv")) // As Move has it.
	if !strings.HasPrefix(proposed, "Amber Road (1999)") || f.folder != folder {
		t.Errorf("proposed: %q in %q", proposed, f.folder)
	}
	press(keyEnter, 0) // Which must not build it.
	click("Leave out 4")
	until("ready without it", func() bool { f := formNow(); return f.ready && f.parts[4].out })
	if f := formNow(); f.noSound != "" || f.noSubtitles != "" {
		t.Errorf("nothing is missing: %+v", f)
	}
	enter("Name", "a:b.mkv")
	until("a wrong name", func() bool { f := formNow(); return f.name == "a:b.mkv" && f.nameNo != "" && !f.ready })
	click("Proposed")
	until("the proposed one again", func() bool { f := formNow(); return f.name == proposed && f.ready })
	enter("Folder", filepath.Join(elsewhere, "no"))
	until("a folder that is not there", func() bool { f := formNow(); return f.folderNo != "" && !f.ready })
	write(filepath.Join(elsewhere, "Taken.mkv"), []byte("theirs"))
	chosen = elsewhere
	click("Browse folder")
	until("another folder", func() bool { f := formNow(); return f.folder == elsewhere && f.folderNo == "" && f.ready })
	enter("Name", "Taken.mkv")
	until("a taken name", func() bool {
		f := formNow()
		return strings.HasPrefix(f.nameNo, "There is already a file with this name") && !f.ready
	})
	press(keyEscape, 0)
	until("Escape closes it", func() bool { return formNow().id == 0 })

	// A build that waits at the gate, and is cancelled there.
	build := func(name string) {
		t.Helper()
		click("Build")
		until("the form again", func() bool { f := formNow(); return len(f.parts) == 5 && f.parts[4].no != "" })
		click("Leave out 4")
		until("ready", func() bool { return formNow().ready })
		enter("Name", name)
		until("the name", func() bool { f := formNow(); return f.name == name && f.ready })
		press(keyEnter, 0)
		until("it began", func() bool {
			return formNow().id == 0 && listNow().open && len(listNow().rows) >= listNow().at && message("Building the final file")()
		})
		press(keyEscape, 0)
		until("back at the comparison", func() bool { return !listNow().open })
	}
	at := func(i int, s building.State) func() bool {
		return func() bool { l := listNow(); return len(l.rows) > i && l.rows[i].State == s }
	}
	apart.Store(true)
	gate.Lock()
	build("Amber Road (1999) mine.mkv")
	until("not twice at a time", func() bool { p, _ := open(); return p.build.off == "Its final file is being built" })
	until("built and checked", at(0, building.Placing))
	press(keyTab, 0)
	until("the pictures", func() bool { p, _ := open(); return !p.sound && !p.subtitles })
	if _, err := lib.Mark(titles.File{Path: order[1]}); err == nil {
		t.Error("a version was marked while a file is built from it")
	}
	if c := row(1).care; !strings.Contains(c.off, "being built") {
		t.Errorf("its buttons: %+v", c)
	}
	click("Builds")
	until("the list of builds", func() bool { return listNow().open && ov.typing.Load() })
	click("Stop build 1")
	until("whether to stop it", func() bool { return listNow().stopping })
	click("Stop yes")
	time.Sleep(100 * time.Millisecond)
	gate.Unlock()
	until("cancelled", at(0, building.Cancelled))
	press(keyEscape, 0)
	until("the list closed", func() bool { return !listNow().open })
	until("told", message("Cancelled: Amber Road"))
	if got := files(staging); len(got) != 0 {
		t.Errorf("in the staging folder: %q", got)
	}
	if got := files(library); len(got) != 0 {
		t.Errorf("in the main folder: %q", got)
	}
	if got := lib.Kept(order); !reflect.DeepEqual(got, choices) {
		t.Errorf("the choices are %+v, were %+v", got, choices)
	}

	// And one that goes to the end, with another title open meanwhile.
	apart.Store(false)
	gate.Lock()
	until("it can be built again", func() bool { p, _ := open(); return p.build.off == "" })
	const name = "Amber Road (1999) ours.mkv"
	build(name)
	back()
	until("the sign in the list of titles", func() bool {
		mu.Lock()
		defer mu.Unlock()
		_, ok := places["Builds"]
		return ok && shown.builds
	})
	press(keyQuit, 0)
	until("the question", func() bool { mu.Lock(); defer mu.Unlock(); return shown.asking })
	time.Sleep(100 * time.Millisecond)
	press(keyEnter, 0)
	until("Enter goes on", func() bool { mu.Lock(); defer mu.Unlock(); return !shown.asking })
	press(keyNextRelease, 0)
	until("the other title", func() bool { mu.Lock(); defer mu.Unlock(); return shown.at == 1 })
	opened(2)
	until("still being built", func() bool { s := listNow().sign; return strings.Contains(s.title, "Amber Road") && s.percent >= 0 })
	// No version of this one has sound, so it can be built without a word.
	click("Pick 0")
	until("the silent one is picked", func() bool { p, _ := open(); return p.picked == 0 && p.build.off == "" })
	click("Build")
	until("ready without sound", func() bool { return formNow().ready })
	if f := formNow(); f.noSound != "" || f.noSubtitles != "" || len(f.warnings) != 0 {
		t.Errorf("a silent title: %+v", f)
	}
	press(keyEscape, 0)
	until("closed", func() bool { return formNow().id == 0 })
	click("Pick 0")
	until("not picked", func() bool { p, _ := open(); return p.picked < 0 })
	press(keyQuit, 0)
	until("the question here", func() bool { _, b := open(); return b.asking && b.builds })
	time.Sleep(100 * time.Millisecond)
	press(keyEnter, 0)
	until("Enter goes on here too", func() bool { _, b := open(); return !b.asking })
	back()
	press(keyPrevRelease, 0)
	until("the first title", func() bool { mu.Lock(); defer mu.Unlock(); return shown.at == 0 })
	opened(2)
	gate.Unlock()
	until("done", at(1, building.Done))
	until("told", message("Built and checked: "+name))
	until("a version of the title now", func() bool { return len(func() []panelRow { p, _ := open(); return p.rows }()) == 3 })
	until("in the main folder", func() bool { return row(2).care.main })
	until("nothing is kept", func() bool { p, _ := open(); return p.picked < 0 && row(0).kept == "" && row(1).kept == "" })
	if got := lib.Kept(order); !reflect.DeepEqual(got, make([]titles.Keep, 2)) {
		t.Errorf("still kept: %+v", got)
	}
	if got := files(library); !slices.Equal(got, []string{name}) || len(files(staging)) != 0 {
		t.Errorf("in the main folder: %q, in the staging folder: %q", got, files(staging))
	}
	final := filepath.Join(folder, name)
	checkFinal(t, final)
	for _, p := range order {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("an original: %v", err)
		}
	}

	// The originals, each by its own click.
	click("Builds")
	until("the originals", func() bool { l := listNow(); return l.open && l.rows[1].listed && len(l.rows[1].originals) == 2 })
	click("Mark original " + order[1])
	until("marked", func() bool {
		for _, o := range listNow().rows[1].originals {
			if strings.HasPrefix(o.Path, order[1]) {
				return o.marked
			}
		}
		return false
	})
	if _, err := os.Lstat(order[1] + cleanup.Suffix); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(order[0]); err != nil {
		t.Errorf("the other one: %v", err)
	}
	status.add("")
	click("Play 2")
	until("the new file and the version of its picture", func() bool {
		p, _ := open()
		return strings.Contains(status.last(), "\nB PTS") && !listNow().open && len(p.rows) == 3 && p.sides == [2]int{0, 1} && row(0).care.main && !row(1).marked
	})
	// All others at once, with no title open, and the way to the list of marked files from there.
	all := func(row int) string { return fmt.Sprint("Mark all ", listNow().rows[row].all) }
	page := func(cond func(s browseState) bool) func() bool {
		// The dialog that led to it has the keys until it is drawn closed.
		return func() bool { mu.Lock(); defer mu.Unlock(); return shown.cleaning && !ov.typing.Load() && cond(shown) }
	}
	back()
	until("the sign leads to it", func() bool { s := listNow().sign; return s.clean && strings.HasPrefix(s.text, "Built. Click") })
	click("Builds")
	until("one is left to mark", func() bool {
		l := listNow()
		n, _ := countOriginals(l.rows[1].originals, false)
		return l.open && n == 1 && len(l.rows[1].originals) == 2
	})
	click(all(1))
	until("both are marked", func() bool {
		l := listNow()
		n, _ := countOriginals(l.rows[1].originals, true)
		return n == 2 && !l.busy && l.note == ""
	})
	for _, p := range order {
		if _, err := os.Lstat(p + cleanup.Suffix); err != nil {
			t.Error(err)
		}
	}
	click("Delete marked 2")
	until("the page of that title", page(func(s browseState) bool {
		files, _ := s.inPage()
		return len(files) == 2 && strings.HasPrefix(s.only.name, "Amber Road") && !s.compared
	}))
	press(keyEscape, 0)
	until("the titles after it", func() bool { mu.Lock(); defer mu.Unlock(); return !shown.cleaning })
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}

	// Versions that nothing has lined up: the form does it, and waits for it.
	lib.SetKept(map[string]titles.Keep{filepath.Join(other, "Dark Hill (2003) 1080p.mkv"): {Picture: true},
		filepath.Join(other, "Dark Hill (2003) 480p.mkv"): {Sounds: []titles.Sound{{Default: true}}}})
	mu.Lock()
	shown, panel, list, form, unready = browseState{}, panelState{}, buildList{}, buildForm{}, 0
	mu.Unlock()
	status.add("")
	go func() { done <- Run(Options{Titles: lib, Settings: &store, Duration: 90}) }()
	until("the titles again", func() bool { mu.Lock(); defer mu.Unlock(); return len(shown.titles) == 3 })
	press(keyEnd, 0)
	until("the last one", func() bool { mu.Lock(); defer mu.Unlock(); return shown.at == 2 })
	opened(2)
	until("what was kept", func() bool { p, _ := open(); return p.picked == 0 && p.build.off == "" })
	click("Build")
	until("lined up and planned", func() bool { return formNow().ready })
	mu.Lock()
	if unready == 0 {
		t.Error("the form did not say that it waits for the sync")
	}
	mu.Unlock()
	press(keyEscape, 0)
	until("the form closed", func() bool { return formNow().id == 0 })
	// Nothing kept: the track that is heard is kept from the form, paused or not.
	press(keyTab, 0)
	until("the sound tab", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 && p.tracks[1].kept })
	click("Keep 1")
	until("let go", func() bool { p, _ := open(); return !p.tracks[1].kept })
	press(32, 0)
	click("Build")
	// Planned as well: until then the form still changes its height, and the button its place.
	until("no sound", func() bool {
		f := formNow()
		return f.noSound != "" && f.playing != "" && f.size != "" && f.free != "" && !f.ready
	})
	click("Add playing")
	until("kept from the form", func() bool {
		p, _ := open()
		f := formNow()
		return f.ready && len(f.parts) == 2 && f.parts[1].kind == "Sound" && p.tracks[0].kept && p.tracks[0].now
	})
	press(keyEscape, 0)
	until("the form closed again", func() bool { return formNow().id == 0 })
	click("Keep 0")
	click("Keep 1")
	until("saved as before", func() bool {
		k := lib.Kept([]string{filepath.Join(other, "Dark Hill (2003) 1080p.mkv"), filepath.Join(other, "Dark Hill (2003) 480p.mkv")})
		return len(k[0].Sounds) == 0 && len(k[1].Sounds) == 1
	})
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}

	// Lined up by hand at exactly no offset, while another sync of the two is stored from before:
	// what is on the screen counts, in the panels and in the file.
	hill := []string{filepath.Join(other, "Dark Hill (2003) 1080p.mkv"), filepath.Join(other, "Dark Hill (2003) 480p.mkv")}
	older := &memStore{}
	if e := savePairSync(context.Background(), older, [2]string{hill[0], hill[1]}, timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{Shift: 3}}}); e != nil {
		t.Fatal(e)
	}
	mu.Lock()
	shown, panel, list, form = browseState{}, panelState{}, buildList{}, buildForm{}
	mu.Unlock()
	status.add("")
	go func() {
		done <- Run(Options{Titles: lib, Settings: &store, Timings: older, Duration: 150, StartPaused: true})
	}()
	until("the titles once more", func() bool { mu.Lock(); defer mu.Unlock(); return len(shown.titles) == 3 })
	press(keyEnd, 0)
	until("the last one again", func() bool { mu.Lock(); defer mu.Unlock(); return shown.at == 2 })
	opened(2)
	until("kept as before", func() bool { p, _ := open(); return p.picked == 0 && p.build.off == "" })
	// It is paused at first, as in the program.
	playing := func(want bool) {
		t.Helper()
		time.Sleep(200 * time.Millisecond)
		if _, b := open(); b.playing != want {
			press(32, 0)
		}
		until(fmt.Sprint("playing: ", want), func() bool { _, b := open(); return b.playing == want })
	}
	playing(false)
	press(keyForward, 1) // The right one by a picture,
	time.Sleep(300 * time.Millisecond)
	press(keyStepBack, 1) // and back.
	time.Sleep(300 * time.Millisecond)
	playing(true)
	strip := func(want string) func() bool { return func() bool { return strings.Contains(status.last(), want) } }
	press(keyTab, 0)
	until("the sound again", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 })
	click("track 1")
	until("the sound by the sync at zero", strip("SOUND 2 OF 2 FROM VERSION 2 - DELAY 0.000 S"))
	press(keyTab, 0)
	until("the subtitles again", func() bool { p, _ := open(); return p.subtitles && len(p.tracks) == 1 })
	click("track 0")
	until("the subtitles by it", strip("SUBTITLES 1 OF 1 FROM VERSION 2 - DELAY 0.000 S"))
	click("Build")
	until("planned", func() bool { return formNow().ready })
	enter("Name", "Dark Hill (2003) zero.mkv")
	until("its name", func() bool { f := formNow(); return f.name == "Dark Hill (2003) zero.mkv" && f.ready })
	gate.Lock()
	press(keyEnter, 0)
	until("at the gate", at(0, building.Placing))
	press(keyEscape, 0)
	until("the page of it is closed", func() bool { return !listNow().open })

	// Meanwhile a track of the picture's version is kept too. That version stays kept, and the other is let go.
	press(keyTab, 1)
	until("the sound panel", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 })
	click("Keep 0")
	until("kept meanwhile", func() bool { p, _ := open(); return p.tracks[0].kept })
	until("and saved", func() bool { return len(lib.Kept(hill)[0].Sounds) == 1 })
	gate.Unlock()
	until("built", at(0, building.Done))
	until("told that it stays", message("Built and checked: Dark Hill (2003) zero.mkv. What you changed"))
	until("one is let go", func() bool { p, _ := open(); return p.picked == 0 && p.tracks[0].kept && !p.tracks[1].kept })
	until("and saved so", func() bool {
		k := lib.Kept(hill)
		return k[0].Picture && len(k[0].Sounds) == 1 && k[1].Reason() == ""
	})
	built, _ := filepath.Glob(filepath.Join(library, "*", "Dark Hill (2003) zero.mkv"))
	if len(built) != 1 {
		t.Fatalf("built: %q", built)
	}
	// With the stored sync its first three seconds would be missing.
	if got, want := soundPackets(t, built[0]), soundPackets(t, hill[1]); got != want {
		t.Errorf("%d packets of sound in the file, want all %d", got, want)
	}

	// A click on Mark is for its own file, wherever the mouse is when it is taken up.
	click("Builds")
	until("its originals", func() bool { l := listNow(); return l.open && len(l.rows[0].originals) == 2 })
	for _, o := range listNow().rows[0].originals {
		if o.Path == hill[1] {
			mu.Lock()
			r := places["Mark original "+hill[0]]
			mu.Unlock()
			injectMove(r.x0+10, (r.y0+r.y1)/2)
			time.Sleep(100 * time.Millisecond)
			buttonKeys <- keyMarkOriginal + o.id
		}
	}
	until("the clicked one is marked", func() bool { _, err := os.Lstat(hill[1] + cleanup.Suffix); return err == nil })
	if _, err := os.Lstat(hill[0]); err != nil {
		t.Errorf("the one under the mouse: %v", err)
	}

	// All of them by one click, which comes twice: the one that is still kept is named, and the other marked.
	var hidden titles.File
	until("and the list has it so", func() bool { hidden = listedFile(lib, hill[1]+cleanup.Suffix); return hidden.Path != "" })
	if _, err := lib.Unmark(hidden); err != nil {
		t.Fatal(err)
	}
	cold := filepath.Join(other, "Cold River (2001) 720p.mkv")
	if _, err := lib.Mark(listedFile(lib, cold)); err != nil {
		t.Fatal(err)
	}
	press(keyEscape, 0)
	until("the list closed", func() bool { return !listNow().open })
	back() // As the open one did not hear of the unmarking.
	opened(3)
	press(48+5, 0)
	position := func() (p float64) { fmt.Sscanf(status.last(), "A PTS %f", &p); return }
	until("the middle", func() bool { return position() > 25 })
	playing(false)
	click("Builds")
	until("none is marked", func() bool {
		l := listNow()
		n, _ := countOriginals(l.rows[0].originals, false)
		return l.open && n == 2 && l.note == ""
	})
	buttonKeys <- keyMarkOriginal + listNow().rows[0].all
	click(all(0))
	until("one marked, one named", func() bool {
		l := listNow()
		n, _ := countOriginals(l.rows[0].originals, true)
		return n == 1 && !l.busy && strings.HasPrefix(l.note, "Not marked: "+filepath.Base(hill[0])+". Its picture and sound are kept")
	})
	if _, err := os.Lstat(hill[1] + cleanup.Suffix); err != nil {
		t.Error(err)
	}
	if _, err := os.Lstat(hill[0]); err != nil {
		t.Errorf("the kept one: %v", err)
	}
	was, _ := open() // The marked one is not on the right any more.
	at0 := position()
	click("Delete marked 1")
	until("its page", page(func(s browseState) bool {
		files, _ := s.inPage()
		return len(files) == 1 && len(s.marks) == 4 && s.compared && strings.HasPrefix(s.only.name, "Dark Hill")
	}))
	click("Marked all")
	until("those of all titles", page(func(s browseState) bool { files, _ := s.inPage(); return len(files) == 4 && s.compared }))
	status.add("")
	click("Marked back")
	until("the comparison at the same place", func() bool {
		p, b := open()
		return strings.Contains(status.last(), "\nB PTS") && len(p.rows) == 3 && p.sides == was.sides && math.Abs(position()-at0) < .2 && !b.playing
	})
	time.Sleep(time.Second)
	if _, b := open(); b.playing || math.Abs(position()-at0) > .2 {
		t.Errorf("left while paused at %.3f, and it is at %.3f, playing: %t", at0, position(), b.playing)
	}
	// The same while it plays.
	playing(true)
	click("Marked files here")
	until("the page while it played", page(func(s browseState) bool { return s.compared }))
	status.add("")
	click("Marked back")
	until("it plays there", func() bool { _, b := open(); return b.playing && position() > at0 && position() < at0+15 })
	from := position()
	until("and goes on", func() bool { _, b := open(); return b.playing && position() > from+1 })
	playing(false)

	// From the panel, in each of its tabs.
	for i, tab := range []string{"Picture", "Sound", "Subtitles"} {
		click(tab)
		until("the button in "+tab, func() bool {
			p, _ := open()
			return p.marks.n == 1 && p.sound == (i == 1) && p.subtitles == (i == 2)
		})
		mu.Lock()
		delete(places, "Marked files here")
		mu.Unlock()
		forceRedraw()
		until("its place in "+tab, func() bool { mu.Lock(); defer mu.Unlock(); return places["Marked files here"] != barRect{} })
	}
	click("Marked files here")
	until("the page from the panel", page(func(s browseState) bool { files, _ := s.inPage(); return len(files) == 1 && s.compared }))
	click("Delete for good")
	until("the question about one", func() bool { mu.Lock(); defer mu.Unlock(); return len(shown.deletion.files) == 1 })
	time.Sleep(100 * time.Millisecond)
	click("Delete yes")
	until("deleted", func() bool { mu.Lock(); defer mu.Unlock(); return shown.deletion.ended })
	mu.Lock()
	if d := shown.deletion; len(d.out) != 1 || d.out[0].Err != nil || d.out[0].Path != hill[1]+cleanup.Suffix {
		t.Errorf("deleted: %+v", d.out)
	}
	mu.Unlock()
	for _, p := range []string{cold + cleanup.Suffix, order[0] + cleanup.Suffix, order[1] + cleanup.Suffix, hill[0], built[0]} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("not asked for: %v", err)
		}
	}
	if _, err := os.Lstat(hill[1] + cleanup.Suffix); err == nil {
		t.Error("it is still there")
	}
	click("Delete close")
	until("closed after it", func() bool { mu.Lock(); defer mu.Unlock(); return shown.deletion.id == 0 && !ov.typing.Load() })
	status.add("")
	press(keyEscape, 0)
	until("the comparison without it", func() bool {
		p, _ := open()
		return strings.Contains(status.last(), "\nB PTS") && len(p.rows) == 2 && p.marks.n == 0
	})

	// The last original goes too, and Play then opens the new file alone.
	until("what is kept of it", func() bool { p, _ := open(); return p.picked == 0 && row(0).kept != "" })
	click("Pick 0")
	click("Sound")
	until("its sound", func() bool { p, _ := open(); return p.sound && len(p.tracks) == 2 && p.tracks[0].kept })
	click("Keep 0")
	until("nothing is kept of it", func() bool { return row(0).kept == "" })
	until("and saved so too", func() bool { return lib.Kept(hill)[0].Reason() == "" })
	click("Builds")
	until("the last original", func() bool { l := listNow(); return l.open && len(l.rows[0].originals) == 1 })
	click(all(0))
	until("it is marked", func() bool { l := listNow(); return l.rows[0].originals[0].marked && !l.busy })
	click("Delete marked 1")
	until("the page with it", page(func(s browseState) bool { files, _ := s.inPage(); return len(files) == 1 }))
	click("Delete for good")
	until("the question about it", func() bool { mu.Lock(); defer mu.Unlock(); return shown.deletion.id != 0 })
	time.Sleep(100 * time.Millisecond)
	click("Delete yes")
	until("it is deleted", func() bool { mu.Lock(); defer mu.Unlock(); return shown.deletion.ended })
	click("Delete close")
	until("closed again", func() bool { mu.Lock(); defer mu.Unlock(); return shown.deletion.id == 0 && !ov.typing.Load() })
	if _, err := os.Lstat(hill[0] + cleanup.Suffix); err == nil {
		t.Error("the last original is still there")
	}
	alone := func() bool {
		p, _ := open()
		return strings.HasPrefix(status.last(), "A PTS") && p.alone && len(p.rows) == 1 && row(0).care.main && !listNow().open
	}
	status.add("")
	press(keyEscape, 0)
	until("the new file alone", alone)
	click("Builds")
	until("no originals", func() bool { l := listNow(); return l.open && l.rows[0].listed && len(l.rows[0].originals) == 0 })
	status.add("")
	click("Play 1")
	until("Play opens it alone", alone)
	press(keyEscape, 0)
	injectKey(keyQuit, 1, 0)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
}

func listedFile(lib *titles.Library, path string) titles.File {
	p := lib.Places([]string{path})
	return p[0].File
}

func soundPackets(t *testing.T, path string) int {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "a:0", "-count_packets", "-show_entries", "stream=nb_read_packets", "-of", "csv=p=0", path).Output()
	n, bad := strconv.Atoi(strings.Trim(string(out), ", \r\n"))
	if err != nil || bad != nil {
		t.Fatalf("%s: %q, %v", path, out, err)
	}
	return n
}

// checkFinal checks what ffprobe says of the file that the form built.
func checkFinal(t *testing.T, path string) {
	t.Helper()
	raw, err := exec.Command("ffprobe", "-v", "error", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var in struct {
		Streams []struct {
			Kind        string `json:"codec_type"`
			Codec       string `json:"codec_name"`
			Tags        map[string]string
			Disposition map[string]int
		}
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range in.Streams {
		got = append(got, fmt.Sprint(s.Kind, " ", s.Codec, " ", s.Tags["language"], " ", s.Disposition["default"]))
	}
	want := []string{"audio aac ger 1", "audio ac3 eng 0", "subtitle subrip eng 0"}
	if len(got) != 4 || !strings.HasPrefix(got[0], "video ") || !slices.Equal(got[1:], want) {
		t.Errorf("in the file: %q", got)
	}
}
