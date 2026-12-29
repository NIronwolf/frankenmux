// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// bestFilms makes two films of made-up names: one with a clear winner in the picture and the sound, and one where the larger
// picture has no HDR and the lossless sound fewer channels.
func bestFilms(t *testing.T, dir string) {
	t.Helper()
	const hdr = "setparams=color_primaries=bt2020:color_trc=smpte2084:colorspace=bt2020nc"
	for _, f := range []struct {
		name, size, vf, rate string
		args                 []string
	}{
		{"Amber Road (1999) 1080p BluRay-MOTHWING.mkv", "1920x1080", "crop=1920:804,pad=1920:1080:0:138", "16300000", []string{"-c:a", "flac", "-ac", "6"}},
		{"Amber Road (1999) 1080p WEB-DL-HOLLOW.mkv", "1920x804", "null", "6700000", []string{"-c:a", "eac3", "-ac", "6"}},
		{"Camphor Season (2004) 1080p BluRay-LANTERN.mkv", "1920x1080", "null", "12000000", []string{"-c:a", "flac", "-ac", "2"}},
		{"Camphor Season (2004) 720p WEB-DL HDR-QUILL.mkv", "1280x720", hdr, "8000000", []string{"-c:a", "eac3", "-ac", "6"}},
	} {
		from := guiFixture(t, "best-"+f.name, func(dir string) (string, error) {
			out := filepath.Join(dir, f.name)
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "gradients=s=" + f.size + ":r=24:c0=0x20343c:c1=0x8a4a20:c2=0x101418:n=3:speed=.004:seed=7", "-f", "lavfi", "-i", "sine=300:r=48000",
				"-t", "20", "-vf", f.vf, "-c:v", "libx264", "-preset", "ultrafast", "-crf", "24", "-g", "24", "-pix_fmt", "yuv420p"}
			args = append(append(args, f.args...), "-metadata:s:a:0", "language=eng", "-metadata:s:v:0", "BPS="+f.rate, out)
			if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				return "", fmt.Errorf("%w: %s", err, b)
			}
			return out, nil
		})
		b, err := os.ReadFile(from)
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, f.name), b, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Pick the best by key and mouse, the line about it, one undo for all of it, a choice that stays, a title where the facts
// disagree, and Ctrl+B. Visible window, about 15 seconds. FRANKENMUX_GUI_SHOTS saves some pictures.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestPickBestInApp -v -count=1
func TestPickBestInApp(t *testing.T) {
	guiSampledEnabled(t)
	films, state := t.TempDir(), t.TempDir()
	bestFilms(t, films)
	lib := onlyTemporary(t, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}, titles.Folder{Path: films, Kind: titles.Movies, Main: true})
	defer lib.Close()
	store := settings.NewStore(t.TempDir())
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
	go func() {
		r.done <- Run(Options{Titles: lib, Settings: &store, Duration: 300, StartPaused: true})
	}()
	now := func() panelState { r.mu.Lock(); defer r.mu.Unlock(); return panel }
	shots := os.Getenv("FRANKENMUX_GUI_SHOTS")
	var wait sync.WaitGroup
	defer wait.Wait()
	save := func(name string) {
		if shots != "" {
			saveFrame(t, &wait, filepath.Join(shots, name+".png"), &frameHook, &ov)
		}
	}
	said := func(want string) {
		t.Helper()
		r.until("the line "+want, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return bar.message == want })
	}
	open := func(group string) {
		t.Helper()
		r.key(keyEnter, 0)
		r.until(group, func() bool {
			p := now()
			return len(p.rows) == 2 && p.rows[0].said.Group == group && !slices.ContainsFunc(p.rows, func(r panelRow) bool { return !r.care.shown || r.facts == "" })
		})
		time.Sleep(2500 * time.Millisecond) // The outline goes.
	}
	// chosen waits until this picture is picked, and these sound tracks are kept with the first as the default.
	chosen := func(picked int, sounds ...int) {
		t.Helper()
		r.until(fmt.Sprint("picked ", picked, " and kept ", sounds), func() bool {
			p := now()
			var kept []int
			for _, s := range p.film.sounds {
				kept = append(kept, s.number)
			}
			return p.picked == picked && slices.Equal(kept, sounds)
		})
	}

	r.until("the titles", func() bool {
		s := r.list()
		return len(s.titles) == 2 && !s.folders[0].Looking && lib.View().Reading == 0
	})
	onMain(maximizeMain)
	time.Sleep(time.Second)
	open("MOTHWING")
	at := slices.IndexFunc(now().rows, func(r panelRow) bool { return r.number == 1 })
	chosen(-1)
	save("1-nothing-chosen")
	r.key(keyPickBest, 0)
	const line = "Picked: picture of 1 (higher bit rate); English sound of 1 (lossless)."
	said(line)
	chosen(at, 1)
	save("2-picked")
	r.key(90, 2) // Ctrl+Z
	said("Undone: picked the best.")
	chosen(-1)
	r.key(89, 2) // Ctrl+Y
	chosen(at, 1)
	r.key(90, 2)
	chosen(-1)

	// The other one stays picked.
	click(keyMarkRelease + 1 - at)
	chosen(1 - at)
	r.press("Pick the best", 0)
	injectMove(-500, -500)
	said("Picked: English sound of 1 (lossless).")
	chosen(1-at, 1)
	r.key(keyPickBest, 0)
	said("Nothing left to pick: the picture and the sound are chosen already.")
	if m := now().marks.n; m != 0 {
		t.Errorf("%d versions are marked", m)
	}
	r.key(66, 2) // Ctrl+B is not B, which would go to the titles.
	r.until("a line or the form", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return strings.HasPrefix(bar.message, "There is no folder for final files") || ov.typing.Load()
	})
	r.key(keyEscape, 0)
	time.Sleep(500 * time.Millisecond)

	r.key(keyBack, 0)
	r.until("the titles again", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return bar.browse })
	r.key(keyNextRelease, 0)
	time.Sleep(300 * time.Millisecond)
	open("LANTERN")
	r.key(keyPickBest, 0)
	said("Nothing is clearly the best. Left open: picture (1 has the higher resolution, 2 has HDR); English sound (1 has lossless sound, 2 has more channels).")
	chosen(-1)
	save("3-left-open")
	click(keyPanelRight)
	time.Sleep(time.Second)
	r.key(keyPickBest, 0)
	time.Sleep(300 * time.Millisecond)
	save("4-panel-right")
	click(keyPanelBelow)
	time.Sleep(500 * time.Millisecond)
	r.quit()
}
