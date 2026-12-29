// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func reelParts(sounds, subtitles int) []buildPart {
	out := []buildPart{{id: partID{trackID: noTrack}}}
	for i := range sounds {
		out = append(out, buildPart{id: partID{false, trackID{0, i}}})
	}
	for i := range subtitles {
		out = append(out, buildPart{id: partID{true, trackID{0, i}}})
	}
	return out
}

func TestReelLayout(t *testing.T) {
	const high = 960
	for _, n := range [][2]int{{0, 0}, {1, 1}, {3, 2}, {6, 14}, {12, 40}} {
		parts := reelParts(n[0], n[1])
		r := layReel(parts, high)
		if r.frame > high {
			t.Errorf("%v: a frame is %.0f high and does not fit", n, r.frame)
		}
		if r.pictureX < reelLeft || r.pictureWide < 300 || r.barHigh < reelLeast || r.barHigh > 27 {
			t.Errorf("%v: %+v", n, r)
		}
		if r.pictureX+r.pictureWide != reelRight {
			t.Errorf("%v: the picture ends at %.1f", n, r.pictureX+r.pictureWide)
		}
		// Each part is where the mouse finds it, in every frame.
		for _, frame := range []float32{-3, 0, 7} {
			top := frame * r.frame
			if got := r.at(r.pictureX+5, top+reelTop+5); got != 0 {
				t.Errorf("%v: %d at the picture", n, got)
			}
			for i, p := range r.sounds {
				if got := r.at(reelLeft+float32(i)*(r.soundWide+filmGap)+1, top+3); got != p {
					t.Errorf("%v: %d at sound %d", n, got, p)
				}
			}
			for i, p := range r.subtitles {
				if got := r.at(reelRight-1, top+r.bar(i)+1); got != p {
					t.Errorf("%v: %d at the subtitles %d", n, got, p)
				}
			}
		}
		if got := r.at(20, 40); got != -1 {
			t.Errorf("%v: %d at the holes", n, got)
		}
		// What is left out changes no place.
		parts[len(parts)-1].out = true
		if again := layReel(parts, high); again.frame != r.frame || again.pictureX != r.pictureX {
			t.Errorf("%v: another place with a part left out", n)
		}
		// It begins and ends the same, and a frame is in the middle then.
		first, last := float64(r.offset(0, high)), float64(r.offset(1, high))
		if turns := (last - first) / float64(r.frame) / reelShots; math.Abs(turns-math.Round(turns)) > 1e-3 {
			t.Errorf("%v: %.3f turns", n, turns)
		}
		if middle := (last + high/2) / float64(r.frame); math.Abs(middle-reelMiddle-.5) > 1e-3 {
			t.Errorf("%v: %.3f is in the middle", n, middle)
		}
	}
	if shotOf(-1) != reelShots-1 || shotOf(reelShots+2) != 2 {
		t.Error("shotOf")
	}
}

func stillShots() testmedia.ShotList {
	l := testmedia.ShotList{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1}
	for i := range 6 {
		l.Shots = append(l.Shots, testmedia.Shot{Seconds: 2, Look: i})
	}
	return l
}

func TestReelStills(t *testing.T) {
	path, _, err := testmedia.GenerateShots(t.Context(), stillShots(), testmedia.VariantA, t.TempDir())
	if err != nil {
		t.Skip("no ffmpeg: ", err)
	}
	probed := 0
	r := newReelStills(func(ctx context.Context, p string) (media.Source, error) { probed++; return media.Probe(ctx, p) })
	defer r.end()
	r.want("a", reelShots, filepath.Join(t.TempDir(), "gone.mkv"), path)
	r.want("a", reelShots, r.from...) // Again changes nothing.
	for end := time.Now().Add(20 * time.Second); r.have("a")[5] == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not read: %+v", r.have("a"))
		}
	}
	for i, s := range r.have("a") {
		if s == nil || s.wide != reelStillWide || s.high != reelStillHigh || len(s.rgba) != s.wide*s.high*4 {
			t.Errorf("still %d", i)
		}
	}
	if probed != 1 {
		t.Errorf("probed %d times", probed)
	}
	r.end()
	if r.have("a")[0] == nil {
		t.Error("forgotten when the page is closed")
	}
	for _, of := range []string{"b", "c", "d"} {
		r.want(of, 6, filepath.Join(filepath.Dir(path), "no.mkv"))
	}
	if r.have("a") != (stills{}) {
		t.Error("kept for ever")
	}
	// One is enough while a file is built. The others can come later.
	r.want("e", 1, path)
	r.mu.Lock()
	ended := r.ended
	r.mu.Unlock()
	<-ended
	one := r.have("e")
	if one[reelMiddle] == nil || one[0] != nil || one[5] != nil {
		t.Errorf("not just the one in the middle: %+v", one)
	}
	for i, s := range one.filled() {
		if s != one[reelMiddle] {
			t.Errorf("still %d is not filled in", i)
		}
	}
	// Nothing is left beside the film.
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) > 2 {
		t.Errorf("%v", files)
	}
}
