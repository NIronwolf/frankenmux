// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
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

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

var pageLanguages = []string{"eng", "fre", "ger", "spa", "ita", "jpn", "por", "dut", "swe", "pol", "cze", "fin"}

// pageFilms makes the versions of three films of made-up names, one of them with very many tracks.
func pageFilms(t *testing.T, dir, library string) {
	t.Helper()
	lines := filepath.Join(t.TempDir(), "a.srt")
	if err := os.WriteFile(lines, srt("Line", upTo(40)...), 0o600); err != nil {
		t.Fatal(err)
	}
	type track struct{ codec, channels, language, title string }
	many, subs := []track{}, []string{}
	for i, l := range pageLanguages {
		many = append(many, track{"ac3", []string{"6", "2", "1"}[i%3], l, ""})
	}
	for i := range 40 {
		subs = append(subs, pageLanguages[i%len(pageLanguages)])
	}
	for _, f := range []struct {
		dir, name, size string
		colors          string
		sounds          []track
		subs            []string
	}{
		{dir, "Amber Road (1999) 1080p BluRay x264 FLAC 5.1-LANTERN.mkv", "1920x1080", "c0=0x20343c:c1=0xc06a20:c2=0x101418", []track{{"flac", "6", "eng", ""}, {"ac3", "2", "eng", "Commentary with the director"}}, []string{"fre"}},
		{library, "Amber Road (1999) 720p WEB-DL-HOLLOW.mkv", "1280x720", "c0=0x202c3c:c1=0x9a5a20:c2=0x101418", []track{{"eac3", "6", "eng", ""}}, []string{"eng", "fre"}},
		{dir, "Amber Road (1999) MULTi 720p BluRay-MOTHWING.mkv", "1280x720", "c0=0x30343c:c1=0x8a4a40:c2=0x101418", []track{{"ac3", "6", "fre", ""}}, []string{"fre"}},
		{dir, "Amber Road (1999) 480p WEBRip-PLINTH.mkv", "854x480", "c0=0x30343c:c1=0x8a4a40:c2=0x101418", []track{{"aac", "2", "eng", ""}}, nil},
		{dir, "Cold Harbor (2004) 1080p BluRay-LANTERN.mkv", "1920x1080", "c0=0x103c5c:c1=0x60a0b0:c2=0x081018", many, subs},
		{dir, "Cold Harbor (2004) 480p WEB-DL-QUILL.mkv", "854x480", "c0=0x103c5c:c1=0x60a0b0:c2=0x081018", []track{{"aac", "2", "eng", ""}}, nil},
		{dir, "Dark Hill (2003) 1080p BluRay-LANTERN.mkv", "1280x720", "c0=0x3c1040:c1=0xb06060:c2=0x181018", []track{{"ac3", "6", "eng", ""}}, nil},
		{dir, "Dark Hill (2003) 480p WEB-DL-QUILL.mkv", "854x480", "c0=0x3c1040:c1=0xb06060:c2=0x181018", []track{{"aac", "2", "eng", ""}}, nil},
	} {
		from := guiFixture(t, "page-"+f.name, func(dir string) (string, error) {
			out := filepath.Join(dir, f.name)
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "gradients=s=" + f.size + ":r=24:" + f.colors + ":n=3:speed=.05:seed=7", "-f", "lavfi", "-i", "sine=300:r=48000",
				"-i", lines, "-t", "40", "-map", "0:v", "-c:v", "libx264", "-preset", "ultrafast", "-crf", "20", "-g", "24", "-pix_fmt", "yuv420p"}
			for i, s := range f.sounds {
				at := fmt.Sprint(":a:", i)
				args = append(args, "-map", "1", "-c"+at, s.codec, "-ac"+at, s.channels, "-metadata:s"+at, "language="+s.language, "-metadata:s"+at, "title="+s.title)
			}
			for i, l := range f.subs {
				args = append(args, "-map", "2", "-metadata:s:s:"+fmt.Sprint(i), "language="+l)
			}
			if b, err := exec.Command("ffmpeg", append(args, "-c:s", "copy", out)...).CombinedOutput(); err != nil {
				return "", fmt.Errorf("%w: %s", err, b)
			}
			return out, nil
		})
		b, err := os.ReadFile(from)
		if err == nil {
			err = os.WriteFile(filepath.Join(f.dir, f.name), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// The build page in every state: the form with something to say and without, a part under the mouse
// and left out, very many tracks, a build that runs, waits, is stopped, and is done, and the marking of
// the others. What is in more than one of them keeps its place and size. With FRANKENMUX_GUI_SHOTS it
// saves a picture of each. Visible window, about 40 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestBuildPage -v -count=1
func TestBuildPage(t *testing.T) {
	guiSampledEnabled(t)
	shots := os.Getenv("FRANKENMUX_GUI_SHOTS")
	library, other, state, config, staging := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	pageFilms(t, other, library)
	var gate sync.Mutex // What is built waits here before it goes to the main folder.
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache"), Rename: func(from, to string) error {
		if strings.HasPrefix(to, library) {
			gate.Lock()
			defer gate.Unlock()
		}
		return os.Rename(from, to)
	}}, titles.Folder{Path: library, Kind: titles.Movies, Main: true}, titles.Folder{Path: other, Kind: titles.Movies})
	defer lib.Close()
	store := settings.NewStore(config)
	if _, err := store.Modify(context.Background(), func(s *settings.Settings) error { return s.SetValue("storage.staging_dir", staging) }); err != nil {
		t.Fatal(err)
	}
	amber := []string{filepath.Join(other, "Amber Road (1999) 1080p BluRay x264 FLAC 5.1-LANTERN.mkv"), filepath.Join(library, "Amber Road (1999) 720p WEB-DL-HOLLOW.mkv"), filepath.Join(other, "Amber Road (1999) MULTi 720p BluRay-MOTHWING.mkv")}
	pairs := &memStore{}
	for i, a := range amber {
		for _, b := range amber[i+1:] {
			if err := savePairSync(context.Background(), pairs, [2]string{a, b}, timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	harbor := titles.Keep{Picture: true}
	for i := range 12 {
		harbor.Sounds = append(harbor.Sounds, titles.Sound{Index: i, Default: i == 0})
	}
	for i := range 40 {
		harbor.Subtitles = append(harbor.Subtitles, titles.Subtitle{Index: i})
	}
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	var panel panelState
	var form buildForm
	var list buildList
	playing, lists, drawn := false, 0, 0
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s; lists++ }
	placeHook = func(n string, at barRect) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if n == "Reel" {
			drawn++
		}
		r.places[n], panel, form, list, playing = at, ov.panel, buildShown.form, buildShown.list, ov.bar.playing
	}
	statusHook, holdInject = r.status.add, true
	defer func() {
		statusHook, browseHook, placeHook, frameHook, holdInject = nil, nil, nil, nil, false
	}()
	films, err := radarr.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		r.done <- Run(Options{Titles: lib, Settings: &store, Radarr: films, Timings: pairs, Duration: 300, StartPaused: true, AutoSyncOthers: false})
	}()
	var wait sync.WaitGroup
	defer wait.Wait()
	save := func(name string) {
		t.Helper()
		time.Sleep(700 * time.Millisecond)
		if shots != "" {
			saveFrame(t, &wait, filepath.Join(shots, name+".png"), &frameHook, &ov)
		}
	}
	panelNow := func() panelState { r.mu.Lock(); defer r.mu.Unlock(); return panel }
	formNow := func() buildForm { r.mu.Lock(); defer r.mu.Unlock(); return form }
	listNow := func() buildList { r.mu.Lock(); defer r.mu.Unlock(); return list }
	key := func(k, mods int) {
		injectKey(k, 1, mods)
		injectKey(k, 0, mods)
		time.Sleep(120 * time.Millisecond)
	}
	away := func() { injectMove(-500, -500) }
	press := func(name string) {
		t.Helper()
		time.Sleep(buildSettles + 100*time.Millisecond) // A click too soon after a change does nothing.
		r.press(name, 0)
		away()
		time.Sleep(150 * time.Millisecond)
	}
	// all is where everything is now.
	all := func() map[string]barRect {
		t.Helper()
		r.place("Reel")
		r.mu.Lock()
		defer r.mu.Unlock()
		out := map[string]barRect{}
		for n, at := range r.places {
			out[n] = at
		}
		return out
	}
	same := func(what string, was, now map[string]barRect, names ...string) {
		t.Helper()
		if len(names) == 0 {
			for n := range was {
				names = append(names, n)
			}
			if len(was) != len(now) {
				t.Errorf("%s: %d things have a place, and %d had", what, len(now), len(was))
			}
		}
		for _, n := range names {
			a, b := was[n], now[n]
			if a == (barRect{}) || math.Abs(a.x0-b.x0)+math.Abs(a.y0-b.y0)+math.Abs(a.x1-b.x1)+math.Abs(a.y1-b.y1) > .5 {
				t.Errorf("%s: %s was at %.1f and is at %.1f", what, n, a, b)
			}
		}
	}
	opened := func(n int) {
		t.Helper()
		r.status.add("")
		key(keyEnter, 0)
		r.until("the title", func() bool {
			p := panelNow()
			return strings.Contains(r.status.last(), "\nB PTS") && len(p.rows) == n && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
	}
	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 3 && len(s.titles[0].Versions) == 4 && !s.folders[0].Looking && !s.folders[1].Looking && lib.View().Reading == 0
	})
	lib.SetKept(map[string]titles.Keep{
		amber[0]: {Picture: true, Sounds: []titles.Sound{{Default: true}, {Index: 1}}, Commentary: map[int]bool{1: true}},
		amber[1]: {Subtitles: []titles.Subtitle{{}}}, amber[2]: {Sounds: []titles.Sound{{}}},
		filepath.Join(other, "Cold Harbor (2004) 1080p BluRay-LANTERN.mkv"): harbor,
		filepath.Join(other, "Dark Hill (2003) 1080p BluRay-LANTERN.mkv"):   {Picture: true},
	})
	onMain(maximizeMain)
	time.Sleep(time.Second)
	opened(4)
	r.until("what was kept", func() bool { p := panelNow(); return p.picked >= 0 && p.build.off == "" })
	key(32, 0)
	r.until("it plays", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return playing })

	// The form. The film waits behind it.
	press("Build")
	r.until("ready", func() bool { return formNow().ready })
	r.until("the film waits", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return !playing })
	f := formNow()
	if len(f.parts) != 5 || f.noSubtitles != "French sound, but no French subtitles. Versions 1, 2 and 3 have them." {
		t.Errorf("%d parts, %q", len(f.parts), f.noSubtitles)
	}
	r.until("the stills", func() bool {
		var n int
		currentRenderer.call(func() {
			for _, s := range buildShown.pictures {
				if s != nil {
					n++
				}
			}
		})
		return n == reelShots
	})
	save("01-form")
	was := all()
	point := func(name string) {
		at := r.place(name)
		injectMove((at.x0+at.x1)/2, (at.y0+at.y1)/2)
		time.Sleep(300 * time.Millisecond)
	}
	hot := func() (n int) { currentRenderer.call(func() { n = buildShown.hot }); return }
	point("Part 2")
	if hot() != 2 {
		t.Errorf("%d is lit up in the list", hot())
	}
	save("02-pointed-at")
	same("pointing at a row", was, all())
	film := was["Reel"]
	x := film.x0 + (film.x1-film.x0)*400/filmWide
	injectMove(x, (film.y0+film.y1)/2)
	time.Sleep(300 * time.Millisecond)
	if hot() != 0 {
		t.Errorf("%d is lit up on the film", hot())
	}
	same("pointing at the film", was, all())
	away()
	press("Leave out 4")
	r.until("without subtitles", func() bool {
		f := formNow()
		return f.ready && f.parts[4].out && strings.HasPrefix(f.noSubtitles, "No subtitles")
	})
	save("03-left-out")
	same("left out", was, all())
	press("Leave out 1")
	press("Leave out 2")
	r.until("without sound", func() bool { return !formNow().ready && formNow().noSound != "" })
	save("04-no-sound")
	now := all()
	delete(now, "Add playing") // The button in the message.
	delete(was, "Go to subtitles")
	delete(now, "Go to subtitles")
	same("no sound", was, now)
	for _, i := range []int{1, 2, 4} {
		press(fmt.Sprint("Leave out ", i))
	}
	r.until("ready again", func() bool { return formNow().ready })
	press("Name")
	injectText("x:")
	r.until("a wrong name", func() bool { return formNow().nameNo != "" })
	save("05-wrong-name")
	now = all()
	delete(now, "Go to subtitles")
	same("a wrong name", was, now)
	// In the form the keys are for the text: no choice goes back.
	key(90, 2) // Ctrl+Z
	time.Sleep(300 * time.Millisecond)
	if p := panelNow(); formNow().id == 0 || p.picked < 0 {
		t.Errorf("undo in the form: %+v", p)
	}
	press("Proposed")
	r.until("the proposed one", func() bool { f := formNow(); return f.ready && f.proposed })
	press("Go to subtitles")
	r.until("the subtitles", func() bool { return formNow().id == 0 && panelNow().subtitles })
	r.until("the film goes on", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return playing })

	// The build. It stays at the gate, and the progress is what the page is told.
	gate.Lock()
	press("Build")
	r.until("ready to build", func() bool { return formNow().ready })
	time.Sleep(buildSettles + 100*time.Millisecond)
	key(keyEnter, 0) // Nothing was clicked in this form.
	at := func(id int, s building.State) func() bool {
		return func() bool { l := listNow(); return len(l.rows) >= id && l.rows[id-1].State == s }
	}
	r.until("built, and at the gate", at(1, building.Placing))
	if l := listNow(); !l.open || l.at != 1 || formNow().id != 0 {
		t.Errorf("the page is not at the build: %+v", l)
	}
	shown := func(change func(b *building.Build)) {
		currentRenderer.call(func() {
			l := buildShown.list
			l.rows = slices.Clone(l.rows)
			change(&l.rows[l.at-1].Build)
			showBuilds(l)
		})
		time.Sleep(1500 * time.Millisecond)
	}
	shown(func(b *building.Build) {
		b.State, b.Percent, b.Done, b.Written, b.Left = building.Building, 1, .01, .02, 0
	})
	save("06-building-begins")
	first := all()
	parts := []string{"Build heading", "Part 0", "Part 1", "Part 2", "Part 3", "Part 4", "Reel"}
	same("building", was, first, parts...)
	shown(func(b *building.Build) {
		b.State, b.Percent, b.Done, b.Written, b.Left = building.Building, 23, .23, .46, 30*time.Second
	})
	save("07-building")
	time.Sleep(time.Second)
	frames := func() int { r.mu.Lock(); defer r.mu.Unlock(); return drawn }
	before := frames()
	time.Sleep(2 * time.Second)
	if n := frames() - before; n < 30 || n > 52 {
		t.Errorf("%d pictures of the running film in 2 s, want about 48", n)
	}
	same("the progress", first, all())
	shown(func(b *building.Build) {
		b.State, b.Percent, b.Done, b.Written, b.Left = building.Checking, 82, .82, 1, 5*time.Second
	})
	save("08-checking")
	same("the checking", first, all())
	press("Stop build 1")
	r.until("the question", func() bool { return listNow().stopping })
	save("09-stop")
	key(keyEnter, 0)
	r.until("Enter goes on", func() bool { return !listNow().stopping })

	// Another title meanwhile, whose build waits.
	r.mu.Lock()
	n := lists
	r.mu.Unlock()
	time.Sleep(buildSettles)
	key(keyBack, 0)
	r.until("the titles again", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return lists > n })
	save("10-titles-meanwhile")
	key(keyNextRelease, 0)
	r.until("the other title", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.shown.at == 1 })
	opened(2)
	r.until("its choices", func() bool { p := panelNow(); return p.picked >= 0 && p.build.off == "" })
	press("Build")
	r.until("very many tracks", func() bool { f := formNow(); return f.ready && len(f.parts) == 53 })
	time.Sleep(3 * time.Second)
	save("11-many-tracks")
	press("Build go")
	r.until("it waits", at(2, building.Waiting))
	save("12-waiting")
	press("Earlier build")
	r.until("the first build", func() bool { return listNow().at == 1 })
	gate.Unlock()
	r.until("built", at(1, building.Done))
	r.until("the others are listed", func() bool { return len(listNow().rows[0].originals) == 4 })
	away()
	time.Sleep(time.Second)
	save("13-built")
	last := all()
	same("built", was, last, "Build heading", "Reel")
	if a, b := was["Build go"], last["Delete marked 1"]; math.Abs(a.y0-b.y0)+math.Abs(a.y1-b.y1) > .5 {
		t.Errorf("the buttons were at %v and are at %v", a, b)
	}
	press("Mark original " + amber[1])
	r.until("one is marked", func() bool {
		n, _ := countOriginals(listNow().rows[0].originals, true)
		return n == 1 && !listNow().busy
	})
	press(fmt.Sprint("Mark all ", listNow().rows[0].all))
	r.until("all are marked", func() bool {
		n, _ := countOriginals(listNow().rows[0].originals, true)
		return n == 4 && !listNow().busy
	})
	time.Sleep(time.Second)
	save("14-all-marked")
	now = all()
	// That was one click, so one undo takes it back, and not the one before it.
	marks := func(want int) {
		t.Helper()
		r.until(fmt.Sprint(want, " are marked"), func() bool {
			l := listNow()
			n, _ := countOriginals(l.rows[0].originals, true)
			return n == want && !l.busy
		})
	}
	says := func(want string) {
		t.Helper()
		r.until(want, func() bool { return strings.HasPrefix(listNow().undone, want) })
	}
	key(90, 2) // Ctrl+Z
	marks(1)
	says("Undone: marked 3 versions for deletion")
	save("14-undone")
	key(89, 2) // Ctrl+Y
	marks(4)
	says("Done again: marked 3 versions for deletion")
	same("undone and done again", now, all())
	for _, m := range []map[string]barRect{last, now} {
		for n := range m {
			if strings.HasPrefix(n, "Mark ") { // Their names go by the files.
				delete(m, n)
			}
		}
	}
	same("marked", last, now)
	shown(func(b *building.Build) {
		b.State, b.Why = building.Failed, "The new file is not the same as the versions it was built from: the sound track 2 (French, AC3 5.1) ends 1.250 s early. Its file may be damaged."
	})
	save("15-not-built")
	same("not built", was, all(), parts...)
	key(keyEscape, 0)
	r.until("the page is closed", func() bool { return !listNow().open })
	time.Sleep(200 * time.Millisecond)
	r.quit()
	for _, dir := range []string{other, library} {
		_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err == nil && !e.IsDir() && !strings.Contains(filepath.Base(p), ".mkv") {
				t.Errorf("left beside the films: %s", p)
			}
			return nil
		})
	}
}
