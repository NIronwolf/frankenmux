// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// madeUp fills folders with files that have a name and a size and nothing in them: two or more versions of n
// made-up films. The probe of madeUpLibrary knows them by their names.
func madeUp(t *testing.T, n int, folders ...string) {
	t.Helper()
	first := []string{"Paper", "Silver", "Hollow", "Quiet", "Winter", "Crooked", "Velvet", "Distant", "Iron", "Pale", "Burning", "Lost"}
	second := []string{"Orchard", "Harbor", "Staircase", "Signal", "Meridian", "Lantern", "Parade", "Archive", "Tide", "Ferry"}
	versions := []struct {
		name string
		size int64
	}{
		{"1080p BluRay x264-LANTERN", 12_400_000_000}, {"1080p WEB-DL H264-HOLLOW", 6_100_000_000}, {"720p WEBRip-PLINTH", 2_300_000_000},
		{"2160p WEB-DL HDR10 HEVC-QUILL", 17_800_000_000}, {"576p DVD-TINDER", 3_900_000_000}, {"1080p BluRay Remux-MOTHWING", 24_600_000_000},
	}
	for i := range n {
		name := first[i%len(first)] + " " + second[i/len(first)%len(second)]
		if part := i / (len(first) * len(second)); part > 0 {
			name += fmt.Sprintf(" Part %d", part+1)
		}
		if i%7 == 0 {
			name = "The " + name
		}
		for v := range 2 + i%4/2 {
			is := versions[(i+v*(1+i%3))%len(versions)]
			path := filepath.Join(folders[(i+v)%len(folders)], fmt.Sprintf("%s (%d) %s.mkv", name, 1950+i*7%74, is.name))
			f, err := os.Create(path)
			if err == nil {
				if err = sparse(f); err == nil {
					err = f.Truncate(is.size + int64(i)*3_100_000)
				}
				f.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

func madeUpLibrary(t *testing.T, o titles.Options, folders ...titles.Folder) *titles.Library {
	o = titles.WithCache(nil, o)
	real, look := o.Probe, o.Look
	empty := func(path string) bool { // What is on the disk of such a file is next to nothing.
		f, err := os.Open(path)
		if err != nil {
			return true
		}
		defer f.Close()
		b := make([]byte, 4)
		f.Read(b)
		return b[0] == 0
	}
	o.Probe = func(ctx context.Context, path string) (media.Source, error) {
		if !empty(path) {
			return real(ctx, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return media.Source{}, err
		}
		size, codec, range1 := [2]int{1920, 1080}, "h264", media.KindSDR
		for word, is := range map[string][2]int{"720p": {1280, 536}, "2160p": {3840, 1606}, "576p": {720, 576}} {
			if strings.Contains(path, word) {
				size = is
			}
		}
		if strings.Contains(path, "HDR10") {
			codec, range1 = "hevc", media.KindHDR10
		}
		const long = 6822.
		v := media.VideoStream{StreamBase: media.StreamBase{Codec: media.Some(codec)}, Width: media.Some(size[0]), Height: media.Some(size[1])}
		v.BitRate = media.Fact[int64]{Value: int64(float64(info.Size()) * 7.4 / long), Basis: media.BasisDeclared}
		v.Color.Class.Kind = range1
		a := media.AudioStream{StreamBase: media.StreamBase{Codec: media.Some("ac3"), Language: media.Some("eng")}, Channels: media.Some(6), ChannelLayout: media.Some("5.1(side)")}
		a.BitRate = media.Fact[int64]{Value: 640000, Basis: media.BasisDeclared}
		return media.Source{Container: media.Container{Duration: media.Some(long), BitRate: media.Some(int64(float64(info.Size()) * 8 / long))}, Video: []media.VideoStream{v}, Audio: []media.AudioStream{a}}, nil
	}
	o.Look = func(ctx context.Context, path string) (string, error) {
		if !empty(path) {
			return look(ctx, path)
		}
		return path, nil
	}
	l := titles.Open(o)
	for _, f := range folders {
		if err := l.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// startTitles shows the list of a library, as large as the display.
func startTitles(t *testing.T, lib *titles.Library) *panelRun {
	t.Helper()
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s }
	placeHook = func(n string, at barRect) { r.mu.Lock(); defer r.mu.Unlock(); r.places[n] = at }
	statusHook, holdInject = r.status.add, true
	films, err := radarr.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		statusHook, browseHook, placeHook, frameHook, holdInject = nil, nil, nil, nil, false
		loupeNow.Store(&loupeLook{})
		films.Close()
		lib.Close()
	})
	go func() {
		r.done <- Run(Options{Titles: lib, Radarr: films, Duration: 300, StartPaused: true, AutoSyncOthers: false})
	}()
	r.until("the window", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.places) > 0 })
	onMain(maximizeMain)
	time.Sleep(time.Second)
	return r
}

func (r *panelRun) key(k, mods int) {
	injectKey(k, 1, mods)
	injectKey(k, 0, mods)
	time.Sleep(150 * time.Millisecond)
}

func (r *panelRun) point(name string) {
	r.t.Helper()
	at := r.place(name)
	injectMove((at.x0+at.x1)/2, (at.y0+at.y1)/2)
	time.Sleep(300 * time.Millisecond)
}

// Every state of the list of titles and what opens over it, for a look at them, and that nothing moves from
// one to the next. The pictures are saved if FRANKENMUX_GUI_SHOTS names a folder. Visible window, about a minute.
//
//	FRANKENMUX_GUI_SHOTS=dir FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestLookTitles -v -count=1
func TestLookTitles(t *testing.T) {
	guiSampledEnabled(t)
	root, state := t.TempDir(), t.TempDir()
	var paths []string
	for _, n := range []string{"library", "new", "old", "encodes"} {
		paths = append(paths, filepath.Join(root, "films", n))
		if err := os.MkdirAll(paths[len(paths)-1], 0o700); err != nil {
			t.Fatal(err)
		}
	}
	library, fresh, old, encodes := paths[0], paths[1], paths[2], paths[3]
	lookFilms(t, fresh, library)
	madeUp(t, 56, library, fresh, old)
	clip := sampledFFmpeg(t, "window-a", "setsar=4/3")
	for _, n := range []string{"holiday film crf18.mkv", "holiday film crf23.mkv", "holiday film 4000k.mkv", "test chart crf18.mkv", "test chart crf28.mkv"} {
		if b, err := exec.Command("cp", clip, filepath.Join(encodes, n)).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
	}
	lib := madeUpLibrary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")})
	r := startTitles(t, lib)
	defer func() {
		injectKey(keyQuit, 1, 0)
		if e := <-r.done; e != nil {
			t.Error(e)
		}
	}()
	shots := os.Getenv("FRANKENMUX_GUI_SHOTS")
	var wait sync.WaitGroup
	defer wait.Wait()
	save := func(name string) {
		t.Helper()
		if shots != "" {
			saveFrame(t, &wait, filepath.Join(shots, name+".png"), &frameHook, &ov)
		}
	}
	away := func() { injectMove(-500, -500); time.Sleep(200 * time.Millisecond) }
	press := func(name string) { t.Helper(); r.press(name, 0); away() }
	// where is all that is in the window now.
	where := func() map[string]barRect {
		away()
		currentRenderer.call(func() { r.mu.Lock(); defer r.mu.Unlock(); clear(r.places); ov.settle = 4; forceRedraw() })
		time.Sleep(300 * time.Millisecond)
		r.mu.Lock()
		defer r.mu.Unlock()
		return maps.Clone(r.places)
	}
	still := func(what string, was map[string]barRect) {
		t.Helper()
		now := where()
		for name, at := range was {
			if got, ok := now[name]; ok && got != at {
				t.Errorf("%s moved %q from %v to %v", what, name, at, got)
			}
		}
	}

	save("01-no-folders")
	press("Add folder")
	save("02-add-folder")
	r.key(keyEscape, 0)
	films, err := lib.PutGroup(titles.Group{Name: "Movies", Kind: titles.Movies})
	if err != nil {
		t.Fatal(err)
	}
	tests, err := lib.PutGroup(titles.Group{Name: "Test encodes", Kind: titles.Generic})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []titles.Folder{{Path: library, Kind: titles.Movies, Main: true, Group: films.ID}, {Path: fresh, Kind: titles.Movies, Group: films.ID}, {Path: old, Kind: titles.Movies, Group: films.ID}, {Path: encodes, Kind: titles.Generic, Group: tests.ID}} {
		if err := lib.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	r.until("the titles", func() bool {
		return r.list().several == 60 && lib.View().Reading == 0 && !slices.ContainsFunc(r.list().folders, func(f titles.FolderState) bool { return f.Looking })
	})
	press("group Movies")
	title := func(name string) titles.Title {
		t.Helper()
		for _, f := range lib.View().Titles {
			if strings.HasPrefix(f.Name, name) {
				return f
			}
		}
		t.Fatal("no title " + name)
		return titles.Title{}
	}
	amber := title("Amber Road")
	files := amber.Files()
	lib.SetKept(map[string]titles.Keep{
		files[0].Path: {Picture: true, Sounds: []titles.Sound{{Index: 0, Default: true}, {Index: 1}}},
		files[1].Path: {Sounds: []titles.Sound{{Index: 0}}, Subtitles: []titles.Subtitle{{Index: 0}}},
	})
	other := slices.IndexFunc(files[2:], func(f titles.File) bool { return filepath.Dir(f.Path) != library })
	if _, err := lib.Mark(files[2+other]); err != nil {
		t.Fatal(err)
	}
	for i, f := range lib.View().Titles {
		if f.Group == films.ID && i%9 == 2 && len(f.Marked) == 0 {
			for _, v := range f.Versions {
				if filepath.Dir(v.Path) != library {
					if _, err := lib.Mark(v); err != nil {
						t.Fatal(err)
					}
					break
				}
			}
			lib.ToggleDone(f.Key)
		}
		if i%9 == 5 {
			lib.Seen(f.Key)
		}
	}
	time.Sleep(500 * time.Millisecond)
	r.key(keyFind, 0)
	injectText("amber")
	r.until("the film", func() bool { return len(r.list().titles) == 1 })
	r.until("its still", func() bool { return r.list().aside.frame.still != nil })
	save("03-search")
	r.key(keyEscape, 0) // Empties the field,
	r.key(keyEscape, 0) // and leaves it.
	r.until("all of them", func() bool { return len(r.list().titles) > 50 })
	save("04-titles-explained")
	r.until("nothing goes on", func() bool { return r.list().work == "" })

	was := where()
	r.key(keyDone, 0)
	r.until("done", func() bool { return r.list().aside.key == amber.Key && r.list().titles[r.list().at].Done })
	still("Done", was)
	r.key(keyDone, 0)
	press("Got it")
	r.until("it is gone", func() bool { return r.list().how.Explained })
	still("Got it", was)
	save("05-titles")
	r.point("Sort Status")
	save("06-status-explained")
	r.point("Sort Easy note")
	save("07-easy-explained")
	press("Sort Size")
	press("Sort Size")
	r.until("the largest first", func() bool { return r.list().how.By == titles.BySize && r.list().how.Down })
	save("08-sorted")
	still("sorting", map[string]barRect{"Sort Size": was["Sort Size"], "Sort Title": was["Sort Title"], "Compare": was["Compare"]})
	press("Sort Size")
	press("All groups")
	save("09-all-groups")
	press("group Test encodes")
	still("another group", map[string]barRect{"Show Not looked at": was["Show Not looked at"], "Show Done": was["Show Done"], "Compare": was["Compare"]})
	save("10-encodes")
	press("group Movies")
	press("Show Done")
	save("11-done")
	press("Show All")
	r.until("all again", func() bool { return len(r.list().titles) > 50 })
	injectKey(47, 1, 1)
	time.Sleep(500 * time.Millisecond)
	save("12-shortcuts")
	injectKey(47, 0, 1)
	time.Sleep(400 * time.Millisecond)

	press("Add group")
	save("13-add-group")
	was = where()
	r.key(keyEnter, 0)
	r.until("a refusal", func() bool { return r.list().group.problem != "" })
	still("a refusal", was)
	save("14-group-refused")
	r.key(keyEscape, 0)
	press("Edit group Movies")
	save("15-edit-group")
	r.key(keyEscape, 0)
	press("Edit " + fresh)
	save("16-edit-folder")
	press("Group")
	save("17-choose-group")
	r.key(keyEscape, 0)
	r.key(keyEscape, 0)
	r.until("no form", func() bool { return r.list().form.id == 0 })

	r.key(keyFind, 0)
	injectText("amber")
	r.until("the film", func() bool { return len(r.list().titles) == 1 })
	r.key(keyEscape, 0) // Empties the field,
	r.key(keyEscape, 0) // and leaves it.
	r.until("all of them", func() bool { return len(r.list().titles) > 50 })
	r.key(keyView, 0)
	r.until("the rows", func() bool { return len(r.list().files.rows) == 8 })
	was = where()
	r.until("the files", func() bool {
		return !slices.ContainsFunc(r.list().files.rows, func(f fileRow) bool { return !f.read })
	})
	still("reading the files", was)
	save("18-view-files")
	r.point("File mark " + files[0].Path)
	save("19-view-files-help")
	at := r.place("file " + files[0].Path)
	injectMove(at.x0+(at.x1-at.x0)*.16, at.y0+(at.y1-at.y0)*.47)
	time.Sleep(300 * time.Millisecond)
	save("20-view-files-tag")
	away()
	r.key(keyEscape, 0)

	press("Settings")
	save("21-settings")
	r.key(keyEscape, 0)
	press("Marked files")
	save("22-marked-files")
	press("Delete for good")
	save("23-delete")
	r.key(keyEscape, 0)
	r.key(keyEscape, 0)
	r.until("the titles again", func() bool { return !r.list().cleaning && r.list().deletion.id == 0 })
	time.Sleep(200 * time.Millisecond)
}

// How long a frame and a letter in the search take with 5000 titles. Visible window, about ten seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestManyTitles -v -count=1
func TestManyTitles(t *testing.T) {
	guiSampledEnabled(t)
	dir, state := t.TempDir(), t.TempDir()
	madeUp(t, 5000, dir)
	lib := madeUpLibrary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}, titles.Folder{Path: dir, Kind: titles.Movies})
	r := startTitles(t, lib)
	defer func() {
		injectKey(keyQuit, 1, 0)
		if e := <-r.done; e != nil {
			t.Error(e)
		}
	}()
	for end := time.Now().Add(2 * time.Minute); len(r.list().titles) < 5000 || lib.View().Reading > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d titles, %d files to read", len(r.list().titles), lib.View().Reading)
		}
	}
	time.Sleep(500 * time.Millisecond)
	draw := func() time.Duration {
		const frames = 200
		start := time.Now()
		currentRenderer.call(func() {
			l := layoutFor(frankenmuxOverlayFrame)
			l.w, l.h, l.k = 1920, 1080, 1
			for i := range frames {
				titlesShown.scroll, titlesShown.fresh = float32(i)*1000, true
				frankenmuxOverlayFrame(l)
			}
		})
		return time.Since(start) / frames
	}
	frame := draw()
	worst := time.Duration(0)
	r.key(keyFind, 0)
	time.Sleep(200 * time.Millisecond)
	for i, c := range "paper" {
		start := time.Now()
		injectText(string(c))
		r.until("a letter", func() bool { return len(r.list().search) == i+1 })
		worst = max(worst, time.Since(start))
	}
	found := len(r.list().titles)
	start := time.Now()
	r.key(keyEscape, 0)
	r.until("all again", func() bool { return len(r.list().titles) == 5000 })
	t.Logf("a frame %v, a letter at most %v (%d found), all again %v", frame, worst, found, time.Since(start)-150*time.Millisecond)
	r.key(keyEscape, 0) // Out of the field, so that Q quits.
	r.key(keyEscape, 0)
	if frame > 5*time.Millisecond || worst > 150*time.Millisecond || found == 0 {
		t.Error("too slow")
	}
}

// layoutFor makes what f takes. A test cannot name a type of C.
func layoutFor[T any](func(*T)) *T { return new(T) }
