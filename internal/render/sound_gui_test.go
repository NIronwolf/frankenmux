// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// codedSound is a sound track that says in every sample which one it is: the left
// channel has the low 14 bits of its number, plus one, and the right channel the rest,
// plus one, and 1024 for each track before it. So what comes out names its track and its
// time to the sample, and silence is 0.
func codedSound(track, seconds int) []byte {
	b := make([]byte, 0, seconds*48000*4)
	for n := range seconds * 48000 {
		b = binary.LittleEndian.AppendUint16(b, uint16(n&0x3fff+1))
		b = binary.LittleEndian.AppendUint16(b, uint16(n>>14+1+1024*track))
	}
	return b
}

// soundRelease is a film with the pictures of video and these coded tracks.
func soundRelease(t *testing.T, name, video string, tracks ...int) string {
	return guiFixture(t, name, func(dir string) (string, error) {
		out := filepath.Join(dir, name+".mkv")
		args := []string{"-v", "error", "-y", "-i", video}
		maps := []string{"-map", "0:v"}
		for i, track := range tracks {
			raw := filepath.Join(t.TempDir(), fmt.Sprint(track))
			if err := os.WriteFile(raw, codedSound(track, 90), 0o600); err != nil {
				return "", err
			}
			args = append(args, "-f", "s16le", "-ar", "48000", "-ac", "2", "-i", raw)
			maps = append(maps, "-map", fmt.Sprint(i+1))
		}
		args = append(append(args, maps...), "-c", "copy", "-c:a", "pcm_s16le", out)
		if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
}

// soundRun is a stretch of one track without a break in it.
type soundRun struct{ at, track, first, length int }

// soundOutput is what each player gave out, silence left out.
type soundOutput [2]string

func (o soundOutput) runs(t *testing.T) (out [2][]soundRun) {
	for p, path := range o {
		b, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for i := range len(b) / 4 {
			l, h := int(binary.LittleEndian.Uint16(b[i*4:])), int(binary.LittleEndian.Uint16(b[i*4+2:]))
			if l == 0 && h == 0 {
				continue
			}
			track, n := (h-1)/1024, (h-1)%1024<<14+l-1
			if k := len(out[p]) - 1; k >= 0 && out[p][k].at+out[p][k].length == i && out[p][k].track == track && out[p][k].first+out[p][k].length == n {
				out[p][k].length++
				continue
			}
			out[p] = append(out[p], soundRun{i, track, n, 1})
		}
	}
	return
}

// Which track is heard, and from which of its samples on, after everything that places
// it: the own track, tracks of releases that lie 20.5 s to either side of the picture and
// one whose offset changes, by selecting, jumps, nudges and in both panels. The sound
// goes to files. mpv does not wait for these, so this has the exact place of the sound
// at each start, not how it goes on in real time. Hidden window, about 20 seconds.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestSoundPlacing -v -count=1
func TestSoundPlacing(t *testing.T) {
	guiSampledEnabled(t)
	ctx := context.Background()
	video, err := testmedia.Generate(ctx, testmedia.Spec{Width: 320, Height: 180, FPSNum: 24, FPSDen: 1, Frames: 1440, VisualSync: true}, guiMediaDir(t))
	if err != nil {
		t.Fatal(err)
	}
	files := []string{
		soundRelease(t, "sound-own", video, 0, 1), soundRelease(t, "sound-earlier", video, 2), soundRelease(t, "sound-later", video, 3),
		soundRelease(t, "sound-cut", video, 4), soundRelease(t, "sound-speed", video, 5),
	}
	const cut = 36.0 // The files last 90 s by their sound, so this is where key 4 jumps to.
	maps := []timeline.TimeMap{{},
		{Scale: 1, Segments: []timeline.Segment{{Shift: -20.5}}}, {Scale: 1, Segments: []timeline.Segment{{Shift: 20.5}}},
		{Scale: 1, Segments: []timeline.Segment{{Shift: 1.25}, {From: cut, Shift: 3}}}, {Scale: 1.04, Segments: []timeline.Segment{{}}},
	}
	store := &memStore{}
	for i := 1; i < len(files); i++ {
		if e := savePairSync(ctx, store, [2]string{files[0], files[i]}, maps[i]); e != nil {
			t.Fatal(e)
		}
	}
	dir := t.TempDir()
	out := soundOutput{filepath.Join(dir, "0.pcm"), filepath.Join(dir, "1.pcm")}
	was := testPlayer
	testPlayer = func(i int) [][2]string {
		return [][2]string{{"ao", "pcm"}, {"ao-pcm-file", out[i]}, {"ao-pcm-waveheader", "no"}}
	}
	soundInTest, holdInject = true, true
	defer func() { testPlayer, soundInTest, holdInject = was, false, false }()
	worst := 0.0
	runAnchorExercise(t, Options{Paths: [2]string{files[0], files[1]}, More: files[2:], AutoSync: true, Timings: store}, func(r anchorRig) error {
		// heard plays for a moment and returns the stretches that began meanwhile.
		heard := func(d time.Duration) ([]soundRun, error) {
			before := out.runs(t)
			if e := errFirst(r.dispatch(32, 0), r.drive(d), r.dispatch(32, 0), r.drive(100*time.Millisecond)); e != nil {
				return nil, e
			}
			after := out.runs(t)
			var fresh []soundRun
			for p := range after {
				if len(after[p]) > len(before[p]) {
					if fresh != nil {
						return nil, fmt.Errorf("both players were heard")
					}
					fresh = after[p][len(before[p]):]
				}
			}
			return fresh, nil
		}
		at := func(shift float64) func() bool {
			return func() bool { return !r.cs[0].sound.silent && math.Abs(r.cs[0].sound.delay+shift) < 1e-6 }
		}
		// check has this track heard from the picture shown on, moved by shift.
		check := func(what string, track int, shift float64) error {
			if e := r.waitFor(5*time.Second, what, at(shift)); e != nil {
				return fmt.Errorf("%w: %+v", e, r.cs[0].sound)
			}
			from := r.cs[0].framePTS()
			got, e := heard(400 * time.Millisecond)
			if e != nil || len(got) != 1 || got[0].track != track {
				return fmt.Errorf("%s: heard %+v (%v), want one stretch of track %d", what, got, e, track)
			}
			off := (float64(got[0].first)/48000 - from - shift) * 1000
			t.Logf("%-46s picture %9.4f s, sound off by %+.3f ms", what, from, off)
			worst = max(worst, math.Abs(off))
			if math.Abs(off) > 1 {
				return fmt.Errorf("%s: the sound is off by %.3f ms", what, off)
			}
			return nil
		}
		silent := func(what string) error {
			got, e := heard(400 * time.Millisecond)
			if e != nil || len(got) != 0 {
				return fmt.Errorf("%s: heard %+v (%v), want nothing", what, got, e)
			}
			return nil
		}
		// choose selects a track. The film must stay where it is.
		choose := func(i int) error {
			was := r.cs[0].framePTS()
			e := errFirst(r.dispatch(keyPutTrack+i, 0), r.drive(300*time.Millisecond))
			if now := r.cs[0].framePTS(); e == nil && now != was {
				e = fmt.Errorf("choosing track %d moved the film from %.3f to %.3f s", i, was, now)
			}
			return e
		}
		jump := func(d int) error { _, e := r.jump(d); return e }

		if e := errFirst(jump(5), r.drive(300*time.Millisecond), jump(5), check("picture panel, own track", 0, 0),
			r.dispatch(keyTab, 0), jump(5), check("sound panel, own track", 0, 0),
			choose(1), check("the other own track", 1, 0),
			choose(0), check("and the first again", 0, 0), choose(1), choose(0), choose(1), check("back and forth", 1, 0),
			choose(2), check("20.5 s earlier", 2, -20.5),
			jump(6), check("a jump", 2, -20.5),
			choose(3), check("20.5 s later", 3, 20.5),
			r.press(keyLater, 0), check("nudged 10 ms later", 3, 20.5-.01),
			r.press(keyLater, 1), check("and 100 ms", 3, 20.5-.11),
			r.dispatch(keyEarlierFine, 0), check("and 1 ms back", 3, 20.5-.109),
			r.press(keyFlip, 0), check("flipped: no nudge there", 2, -20.5),
			r.press(keyFlip, 0), check("flipped back: its nudge is there", 3, 20.5-.109),
			r.press(keyUndo, 0), check("nudge removed", 3, 20.5),
			choose(4), jump(3), check("before the change of offset", 4, 1.25),
			jump(5), check("after it", 4, 3),
			jump(2), check("before it again", 4, 1.25)); e != nil {
			return e
		}
		// Played across the change: it comes in time, and nothing of a wrong place is heard.
		if e := errFirst(jump(4), r.press(44, 0), r.press(44, 0), r.press(44, 0), r.press(44, 0), r.press(44, 0), r.press(44, 0), r.drive(100*time.Millisecond)); e != nil {
			return e
		}
		// The file has a second or more of silence there, which mpv makes at once.
		got, e := heard(3500 * time.Millisecond)
		if e != nil {
			return e
		}
		t.Logf("across the change of offset at %.0f s: %+v", cut, got)
		if len(got) != 2 || got[1].track != 4 {
			return fmt.Errorf("across the change of offset: heard %+v, want two stretches", got)
		}
		if n := got[1].first - got[0].first - got[0].length; n < 48000*175/100 {
			return fmt.Errorf("across the change of offset the sound skipped %d samples, want 1.75 s or more", n)
		}
		if e := errFirst(choose(5), silent("another speed"), jump(4), silent("another speed after a jump"),
			choose(2), jump(1), silent("before the track begins"),
			choose(3), jump(5), check("back from silence", 3, 20.5),
			r.dispatch(keyMute, 0), r.drive(50*time.Millisecond), jump(5), silent("sound off"),
			r.dispatch(keyMute, 0), r.drive(50*time.Millisecond), jump(5), check("sound on", 3, 20.5),
			r.dispatch(keyTab, 0), r.drive(100*time.Millisecond), jump(5), check("picture panel, chosen track", 3, 20.5)); e != nil {
			return e
		}
		if d := r.cs[1].framePTS() - r.cs[0].framePTS() + 20.5; math.Abs(d) > .03 {
			return fmt.Errorf("back in the picture panel the right picture is off by %.3f s", d)
		}
		// Switched in playback: the old track ends, the new one begins, and that is all.
		before := len(out.runs(t)[0])
		if e := errFirst(r.dispatch(keyTab, 0), r.dispatch(32, 0), r.drive(500*time.Millisecond), r.dispatch(keyPutTrack+2, 0), r.drive(2500*time.Millisecond), r.dispatch(32, 0)); e != nil {
			return e
		}
		var tracks []string
		for _, s := range out.runs(t)[0][before:] {
			tracks = append(tracks, fmt.Sprint(s.track))
		}
		if got := strings.Join(tracks, " "); strings.TrimPrefix(got, "3 ") != "2" {
			return fmt.Errorf("switched in playback from track 3 to 2: heard %s", got)
		}
		return nil
	})
	t.Logf("worst place of the sound: %.3f ms", worst)
}
