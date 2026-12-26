// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// subtitledFilm puts these subtitle files into a film with the pictures of video. The
// larger ballast is, the further up in the list it is.
func subtitledFilm(t *testing.T, to, video string, ballast int, tracks ...string) {
	t.Helper()
	heavy := filepath.Join(t.TempDir(), "ballast.bin")
	if err := os.WriteFile(heavy, make([]byte, ballast), 0o600); err != nil {
		t.Fatal(err)
	}
	args, maps := []string{"-v", "error", "-y", "-copyts", "-i", video}, []string{"-map", "0"}
	for i, p := range tracks {
		args, maps = append(args, "-i", p), append(maps, "-map", fmt.Sprint(i+1))
	}
	args = append(append(args, maps...), "-c", "copy", "-attach", heavy, "-metadata:s:t", "mimetype=application/octet-stream", to)
	if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
}

// Which subtitles are over the picture after everything that places them: tracks of the
// picture's own file, of versions that lie to either side of it, of one whose offset changes
// and of separate files, by selecting, jumps, nudges and in playback. Each line of text says
// which track it is of and which second of it. The player is asked for the text it shows; for
// tracks made of pictures its screenshot is looked at. Hidden window, about 15 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestSubtitlesPlacing -v -count=1
func TestSubtitlesPlacing(t *testing.T) {
	guiSampledEnabled(t)
	ctx := context.Background()
	video, err := testmedia.Generate(ctx, testmedia.Spec{Width: 320, Height: 180, FPSNum: 24, FPSDen: 1, Frames: 1440, AudioTracks: 1, VisualSync: true}, guiMediaDir(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	text := func(name string) string { return write("in-"+name+".srt", srt(name, upTo(60)...)) }
	film := func(name string, ballast int, tracks ...string) string {
		p := filepath.Join(dir, name+".mkv")
		subtitledFilm(t, p, video, ballast<<20, tracks...)
		return p
	}
	blocks := write("in-blocks.sup", pgs(30, 40))
	files := []string{
		film("own", 9, text("own"), text("second"), blocks), film("earlier", 8, text("earlier")), film("later", 7, text("later")),
		film("cut", 6, text("cut")), film("speed", 5, text("speed")),
	}
	write("own.en.forced.srt", srt("forced", upTo(60)...))
	write("own.de.sup", pgs(24))
	write("later.fr.srt", srt("french", upTo(60)...))
	// The tracks as they are listed.
	const own, second, picture, separatePicture, separate, earlier, later, laterFile, cutTrack, speed = 0, 1, 2, 3, 4, 5, 6, 7, 8, 9
	const cut = 36.0
	maps := []timeline.TimeMap{{},
		{Scale: 1, Segments: []timeline.Segment{{Shift: -10.5}}}, {Scale: 1, Segments: []timeline.Segment{{Shift: 20.5}}},
		{Scale: 1, Segments: []timeline.Segment{{Shift: 1.25}, {From: cut, Shift: 3.5}}}, {Scale: 1.04, Segments: []timeline.Segment{{}}},
	}
	store := &memStore{}
	for i := 1; i < len(files); i++ {
		if e := savePairSync(ctx, store, [2]string{files[0], files[i]}, maps[i]); e != nil {
			t.Fatal(e)
		}
	}
	soundInTest, holdInject = true, true
	defer func() { soundInTest, holdInject = false, false }()
	runAnchorExercise(t, Options{Paths: [2]string{files[0], files[1]}, More: files[2:], AutoSync: true, Timings: store}, func(r anchorRig) error {
		c := &r.cs[0]
		up := func() string { return strings.TrimSpace(strings.TrimPrefix(c.get("sub-text"), "unavailable")) }
		// shows waits for this text; "" is that there is none for a while.
		shows := func(what, want string) error {
			from := c.framePTS()
			for end := time.Now().Add(5 * time.Second); up() != want; {
				if time.Now().After(end) {
					return fmt.Errorf("%s: at %.3f s it shows %q, want %q (%+v)", what, from, up(), want, c.subs)
				}
				if e := r.drive(5 * time.Millisecond); e != nil {
					return e
				}
			}
			if want == "" {
				if e := r.drive(400 * time.Millisecond); e != nil || up() != "" {
					return fmt.Errorf("%s: it shows %q (%v), want nothing", what, up(), e)
				}
			}
			t.Logf("%-46s picture %7.3f s: %q", what, from, want)
			return nil
		}
		// choose selects a track. The film must stay where it is, and be drawn again.
		choose := func(i int, want string) error {
			was, drawn := c.framePTS(), c.renders
			if e := errFirst(r.dispatch(keyPutTrack+i, 0), shows(fmt.Sprintf("track %d", i), want), r.drive(100*time.Millisecond)); e != nil {
				return e
			}
			if now := c.framePTS(); now != was {
				return fmt.Errorf("choosing track %d moved the film from %.3f to %.3f s", i, was, now)
			}
			if want != "" && c.renders == drawn {
				return fmt.Errorf("track %d is not drawn while paused", i)
			}
			return nil
		}
		// block reports whether the white block of the picture tracks is there.
		block := func(what string, want bool) error {
			shot := filepath.Join(dir, "shot.png")
			for end := time.Now().Add(3 * time.Second); ; {
				if e := errFirst(r.drive(50*time.Millisecond), c.cmd("screenshot-to-file", shot, "subtitles")); e != nil {
					return e
				}
				f, e := os.Open(shot)
				if e != nil {
					return e
				}
				img, e := png.Decode(f)
				f.Close()
				if e != nil {
					return e
				}
				there := true
				for _, x := range []int{90, 160, 230} {
					red, green, blue, _ := img.At(x, 140).RGBA()
					there = there && min(red, green, blue) > 0xe000
				}
				if there == want {
					t.Logf("%-46s block %t", what, want)
					return nil
				}
				if time.Now().After(end) {
					return fmt.Errorf("%s: the block is there: %t, want %t (%+v)", what, there, want, c.subs)
				}
			}
		}
		jump := func(d int) error { _, e := r.jump(d); return e }
		if e := errFirst(jump(5), shows("picture panel", ""),
			r.press(keyTab, 0), r.press(keyTab, 0), r.drive(300*time.Millisecond), shows("nothing is chosen by itself", ""),
			choose(own, "own 30"), choose(second, "second 30"),
			choose(earlier, "earlier 19"), choose(later, "later 50"), choose(laterFile, "french 50"),
			r.press(keyFlip, 0), shows("flipped", "later 50"), r.press(keyFlip, 0), shows("flipped back", "french 50"),
			jump(6), shows("a jump", "french 56"), choose(later, "later 56"), jump(2), shows("a jump back", "later 32"),
			r.press(keyLater, 1), r.press(keyLater, 1), r.press(keyLater, 1), r.press(keyLater, 1), r.press(keyLater, 1), r.press(keyLater, 1), r.press(keyLater, 1), shows("nudged 0.7 s later", "later 31"),
			r.press(keyFlip, 0), shows("flipped: no nudge there", "french 32"), r.press(keyFlip, 0), shows("its nudge is there", "later 31"),
			r.press(keyUndo, 0), shows("nudge removed", "later 32"),
			choose(cutTrack, "cut 13"), jump(5), shows("before the change of offset", "cut 31"), jump(6), shows("after it", "cut 39"), jump(5), shows("before it again", "cut 31"),
			r.press(keyNoSubtitles, 0), shows("O", ""), r.press(keyFlip, 0), shows("T after O", "cut 31"),
			choose(speed, ""), jump(1), choose(earlier, ""), jump(4), shows("where the track is again", "earlier 13"),
			choose(separate, "forced 24"), jump(5), choose(picture, ""), block("pictures in the video", true),
			r.press(keyNoSubtitles, 0), block("off", false), choose(separatePicture, ""), block("nothing at this moment", false),
			jump(2), choose(own, "own 12"), r.dispatch(48, 0), r.drive(100*time.Millisecond), choose(separatePicture, ""),
			block("a separate file of pictures before its time", false), jump(4), choose(separatePicture, ""), block("in it", true),
			r.press(keyNoSubtitles, 0), block("off again", false), r.press(keyFlip, 0), block("on again", true), jump(5), block("after it", false),
			r.press(keyNextRelease, 0), shows("Down", "forced 30")); e != nil {
			return e
		}
		// Played over a change of offset and to the end of what was read: always the right line.
		if e := errFirst(choose(cutTrack, "cut 31"), r.dispatch(32, 0)); e != nil {
			return e
		}
		var seen []string
		for end := time.Now().Add(16 * time.Second); time.Now().Before(end); {
			if e := r.drive(20 * time.Millisecond); e != nil {
				return e
			}
			if s := up(); s != "" && (len(seen) == 0 || seen[len(seen)-1] != s) {
				seen = append(seen, s)
			}
		}
		at := c.framePTS()
		if e := r.dispatch(32, 0); e != nil {
			return e
		}
		t.Logf("played to %.1f s: %v", at, seen)
		if at < 44 || !slices.Contains(seen, "cut 36") || !slices.Contains(seen, "cut 40") || !slices.Contains(seen, "cut 47") {
			return fmt.Errorf("played to %.3f s: %v", at, seen)
		}
		for i, s := range seen[1:] {
			var was, now int
			fmt.Sscanf(seen[i], "cut %d", &was)
			fmt.Sscanf(s, "cut %d", &now)
			if now != was+1 && !(was >= 36 && was <= 37 && now <= 40) {
				return fmt.Errorf("a line is missing or wrong: %v", seen)
			}
		}
		if e := errFirst(r.press(keyTab, 0), r.drive(200*time.Millisecond), shows("none in the picture panel", "")); e != nil {
			return e
		}
		return errFirst(r.press(keyTab, 1), r.drive(200*time.Millisecond), jump(5), shows("Shift+Tab goes back to it", "cut 31"))
	})
}
