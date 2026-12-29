// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// lookFilms makes two films of made-up names in dir: one with eight versions that have every kind
// of tag, and a small one.
func lookFilms(t *testing.T, dir, library string) {
	t.Helper()
	lines := filepath.Join(t.TempDir(), "a.srt")
	if err := os.WriteFile(lines, srt("Line", upTo(40)...), 0o600); err != nil {
		t.Fatal(err)
	}
	blocks := filepath.Join(filepath.Dir(lines), "b.sup")
	if err := os.WriteFile(blocks, pgs(upTo(40)...), 0o600); err != nil {
		t.Fatal(err)
	}
	const hdr = "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc"
	for _, f := range []struct {
		dir, name, size, vf string
		quality             int
		args                []string
	}{
		{dir, "Amber Road (1999) Extended 1080p BluRay Remux HDR TrueHD Atmos-LANTERN.mkv", "1920x1080", hdr, 14, []string{"-c:a:0", "truehd", "-strict", "-2", "-ac:a:0", "6", "-c:a:1", "ac3", "-ac:a:1", "2", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 1080p BluRay x264 DTS-HD MA-MOTHWING.mkv", "1920x1080", "crop=1920:804,pad=1920:1080:0:138", 20, []string{"-c:a:0", "flac", "-ac:a:0", "6", "-c:a:1", "ac3", "-c:s", "copy"}},
		{library, "Amber Road (1999) 1080p WEB-DL-HOLLOW.mkv", "1920x804", "null", 24, []string{"-c:a:0", "eac3", "-ac:a:0", "6", "-c:a:1", "eac3", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 720p WEBRip-PLINTH.mkv", "1280x536", "null", 28, []string{"-c:a", "aac", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 720p WEB Theatrical-CINDER.mkv", "1280x720", "null", 30, []string{"-c:a", "opus", "-strict", "-2", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 720p HDTV-QUILL.mkv", "1280x720", "null", 33, []string{"-c:a", "mp3", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 480p DVDRip-SPINDLE.mkv", "720x480", "null", 30, []string{"-c:a", "mp2", "-c:s", "copy"}},
		{dir, "Amber Road (1999) 480p-TALLOW.mkv", "640x360", "null", 34, []string{"-c:a", "libvorbis", "-c:s", "copy"}},
		{dir, "Dvořákův Říjen (2008) 1080p BluRay-LANTERN.mkv", "1280x720", "null", 24, []string{"-c:a", "aac", "-c:s", "copy"}},
		{dir, "Dvořákův Říjen (2008) 720p WEB-DL-QUILL.mkv", "640x360", "null", 30, []string{"-c:a", "aac", "-c:s", "copy"}},
	} {
		from := guiFixture(t, "look-2-"+f.name, func(dir string) (string, error) {
			out := filepath.Join(dir, f.name)
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "gradients=s=" + f.size + ":r=24:c0=0x20343c:c1=0x8a4a20:c2=0x101418:n=3:speed=.004:seed=7", "-f", "lavfi", "-i", "sine=300:r=48000",
				"-i", lines, "-i", blocks, "-t", "40", "-map", "0:v", "-map", "1", "-map", "1", "-map", "2", "-map", "3", "-vf", f.vf,
				"-c:v", "libx264", "-preset", "ultrafast", "-crf", fmt.Sprint(f.quality), "-g", "24", "-pix_fmt", "yuv420p"}
			args = append(append(args, f.args...), "-metadata:s:a:0", "language=eng", "-metadata:s:a:1", "language=fre", "-metadata:s:a:1", "title=Commentary with the director and the crew",
				"-metadata:s:s:0", "language=eng", "-disposition:s:0", "hearing_impaired", "-metadata:s:s:1", "language=fre", "-metadata:s:s:1", "title=Français (forcés)", "-disposition:s:1", "forced", out)
			if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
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

// saveFrame has the next frame of a window saved as a picture.
func saveFrame(t *testing.T, wait *sync.WaitGroup, path string, hook *func(w, h int, rgba []byte), o *overlay) {
	t.Helper()
	time.Sleep(400 * time.Millisecond)
	frames := make(chan *image.RGBA, 1)
	currentRenderer.call(func() {
		*hook = func(w, h int, rgba []byte) {
			*hook = nil
			f := image.NewRGBA(image.Rect(0, 0, w, h))
			for y := range h {
				copy(f.Pix[y*f.Stride:(y+1)*f.Stride], rgba[(h-1-y)*w*4:])
			}
			for i := 3; i < len(f.Pix); i += 4 {
				f.Pix[i] = 255
			}
			frames <- f
		}
		o.settle = 4
		forceRedraw()
	})
	select {
	case f := <-frames:
		wait.Add(1)
		go func() {
			defer wait.Done()
			out, err := os.Create(path)
			if err == nil {
				err = png.Encode(out, f)
				out.Close()
			}
			if err != nil {
				t.Error(err)
			}
		}()
	case <-time.After(5 * time.Second):
		t.Fatal("no frame for " + path)
	}
}

// Pictures of every screen of the program, for a look at them: as large as the display, with made-up
// files. It checks little by itself. Visible window, about a minute.
//
//	FRANKENMUX_GUI_SHOTS=dir FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestLook$ -v -count=1
func TestLook(t *testing.T) {
	guiSampledEnabled(t)
	shots := os.Getenv("FRANKENMUX_GUI_SHOTS")
	if shots == "" {
		t.Skip("requires FRANKENMUX_GUI_SHOTS, a folder for the pictures")
	}
	library, other, state, config, staging := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	lookFilms(t, other, library)
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")})
	defer lib.Close()
	store := settings.NewStore(config)
	if _, err := store.Modify(context.Background(), func(s *settings.Settings) error { return s.SetValue("storage.staging_dir", staging) }); err != nil {
		t.Fatal(err)
	}
	r := &panelRun{t: t, done: make(chan error, 1), places: map[string]barRect{}}
	var panel panelState
	cards := map[int]barRect{}
	rowHook = func(i int, at, _ barRect) { r.mu.Lock(); defer r.mu.Unlock(); cards[i] = at }
	browseHook = func(s browseState) { r.mu.Lock(); defer r.mu.Unlock(); r.shown = s }
	placeHook = func(n string, at barRect) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.places[n], panel = at, ov.panel
	}
	statusHook, holdInject = r.status.add, true
	defer func() {
		statusHook, browseHook, placeHook, rowHook, frameHook, popoutHook, holdInject = nil, nil, nil, nil, nil, nil, false
		loupeNow.Store(&loupeLook{})
	}()
	films, err := radarr.Open(config)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		r.done <- Run(Options{Titles: lib, Settings: &store, Radarr: films, Duration: 300, StartPaused: true, AutoSyncOthers: false})
	}()

	var wait sync.WaitGroup
	saveOf := func(name string, hook *func(w, h int, rgba []byte), o *overlay) {
		t.Helper()
		saveFrame(t, &wait, filepath.Join(shots, name+".png"), hook, o)
	}
	defer wait.Wait()
	save := func(name string) { t.Helper(); saveOf(name, &frameHook, &ov) }
	now := func() panelState { r.mu.Lock(); defer r.mu.Unlock(); return panel }
	key := func(k, mods int) {
		injectKey(k, 1, mods)
		injectKey(k, 0, mods)
		time.Sleep(120 * time.Millisecond)
	}
	point := func(name string) {
		at := r.place(name)
		injectMove((at.x0+at.x1)/2, (at.y0+at.y1)/2)
		time.Sleep(700 * time.Millisecond)
	}
	away := func() { injectMove(-500, -500) }
	press := func(name string) {
		t.Helper()
		r.press(name, 0)
		away()
		time.Sleep(150 * time.Millisecond)
	}

	r.until("the empty list", func() bool { _, ok := r.places["Add folder"]; return ok })
	onMain(maximizeMain)
	time.Sleep(time.Second)
	save("01-no-folders")
	press("Add folder")
	save("02-folder-form")
	key(keyEscape, 0)
	for _, f := range []titles.Folder{{Path: library, Kind: titles.Movies, Main: true}, {Path: other, Kind: titles.Movies}} {
		if err := lib.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 2 && len(s.titles[0].Versions) == 8 && !s.folders[0].Looking && !s.folders[1].Looking && lib.View().Reading == 0
	})
	save("03-titles")
	press("Settings")
	save("04-settings")
	key(keyEscape, 0)
	key(keyEnter, 0)
	r.until("the title", func() bool {
		p := now()
		return strings.Contains(r.status.last(), "\nB PTS") && len(p.rows) == 8 && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
	})
	time.Sleep(2 * time.Second) // The outline goes.
	key(keyKeep, 1)
	for i := range 2 {
		key(keyNextRelease, 0) // Not one that is in the main library.
		time.Sleep(time.Second)
		if now().rows[now().sides[1]].care.main {
			key(keyNextRelease, 0)
			time.Sleep(time.Second)
		}
		key(keyMark, 0)
		r.until("marked", func() bool { return now().marks.n == i+1 })
		time.Sleep(time.Second)
	}
	r.until("picked", func() bool { return now().picked == now().sides[0] })
	key(32, 0)
	time.Sleep(2 * time.Second)
	save("04b-playing")
	at := r.place("film")
	injectMove((at.x0+at.x1)/2, (at.y0+at.y1)/2)
	time.Sleep(1200 * time.Millisecond)
	save("04c-playing-panel")
	key(32, 0)
	away()
	time.Sleep(time.Second)
	save("05-picture")
	right := now().sides[1]
	point(fmt.Sprint("Mark ", right))
	save("06-tip")
	r.mu.Lock()
	card := cards[right]
	r.mu.Unlock()
	k := float64(layoutNow().k) / float64(look.unit)
	injectMove(card.x0+20*k, card.y0+62*k)
	time.Sleep(700 * time.Millisecond)
	save("06b-tag")
	away()
	injectKey(47, 1, 1)
	time.Sleep(500 * time.Millisecond)
	save("07-shortcuts")
	injectKey(47, 0, 1)
	time.Sleep(500 * time.Millisecond)
	key(keyInfo, 0)
	time.Sleep(3 * time.Second) // The bars are looked for.
	save("08-info")
	key(keyInfo, 0)
	was := now().sides[1]
	click(keyPutRelease + slices.IndexFunc(now().rows, func(r panelRow) bool { return r.said.Group == "MOTHWING" }) | 1<<16)
	time.Sleep(time.Second)
	key(keyInfo, 0)
	time.Sleep(4 * time.Second)
	save("08b-hatched")
	key(keyInfo, 0)
	click(keyPutRelease + was | 1<<16)
	time.Sleep(time.Second)
	for i, side := range panelNames[1:] {
		click(keyPanelBelow + i)
		time.Sleep(1200 * time.Millisecond)
		save("16-" + side)
		injectKey(47, 1, 1)
		time.Sleep(500 * time.Millisecond)
		save("17-" + side + "-shortcuts")
		injectKey(47, 0, 1)
		time.Sleep(300 * time.Millisecond)
		key(keyInfo, 0)
		time.Sleep(700 * time.Millisecond)
		save("18-" + side + "-info")
		key(keyInfo, 0)
	}
	panelMoved("")
	time.Sleep(500 * time.Millisecond)
	key(keyLoupe, 0)
	at = r.place("ticket 0")
	injectMove(at.x1+700, at.y1+250)
	time.Sleep(300 * time.Millisecond)
	save("09-loupe")
	key(keyLoupe, 0)
	away()
	key(keyManualSync, 0)
	time.Sleep(500 * time.Millisecond)
	save("10-by-hand")
	key(keyEscape, 0)
	time.Sleep(500 * time.Millisecond)
	press("Pull panel out")
	time.Sleep(2 * time.Second)
	saveOf("10b-own-window", &popoutHook, &pop.o)
	click(keyPutPanel)
	time.Sleep(time.Second)
	key(keyTab, 0)
	r.until("the sound", func() bool { return now().sound && len(now().tracks) == 16 })
	press("Keep 0")
	press("Keep 2")
	save("11-sound")
	key(keyTab, 0)
	r.until("the subtitles", func() bool { return now().subtitles && len(now().tracks) == 16 })
	press("track 0")
	press("Keep 0")
	press("Keep 1")
	time.Sleep(time.Second)
	save("12-subtitles")
	press("Build")
	time.Sleep(1500 * time.Millisecond)
	save("13-build-form")
	key(keyEscape, 0)
	press("Marked files here")
	time.Sleep(500 * time.Millisecond)
	save("14-marked")
	press("Delete for good")
	save("15-delete")
	key(keyEscape, 0)
	injectKey(keyQuit, 1, 0)
	if e := <-r.done; e != nil {
		t.Fatal(e)
	}
}
