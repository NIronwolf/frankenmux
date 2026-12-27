// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

func TestFilmFramePlaces(t *testing.T) {
	tracks := func(n int) []filmTrack { return make([]filmTrack, n) }
	for _, c := range []struct {
		sounds, subs                int
		high                        float32
		soundPlaces, soundMore      int
		subtitlePlaces, subtitleMor int
	}{
		{0, 0, 211, 0, 0, 0, 0}, {3, 1, 211, 3, 0, 1, 0}, {5, 6, 253, 5, 0, 6, 0}, {10, 15, 295, 10, 0, 15, 0}, {12, 40, 295, 10, 3, 15, 26},
	} {
		f := filmFrame{sounds: tracks(c.sounds), subtitles: tracks(c.subs)}
		sounds, subs := f.parts()
		if f.high() != c.high || f.high() > filmRoom || len(sounds) != c.soundPlaces || len(subs) != c.subtitlePlaces {
			t.Fatalf("%+v: high %v, places %d and %d", c, f.high(), len(sounds), len(subs))
		}
		for _, set := range []struct {
			parts               []filmPart
			more                int
			left, right, bottom float32
		}{{sounds, c.soundMore, filmSoundX, filmSoundX + filmSoundWide, f.high() - filmTop}, {subs, c.subtitleMor, filmPictureX, filmPictureX + filmPictureWide, f.high() - filmTop}} {
			for i, p := range set.parts {
				if p.x < set.left-.1 || p.x+p.wide > set.right+.1 || p.y < filmTop || p.y+p.high > set.bottom+.1 {
					t.Errorf("%+v: part %d is outside: %+v", c, i, p)
				}
				if last := i == len(set.parts)-1; (p.more > 0) != (last && set.more > 0) || last && p.more != set.more {
					t.Errorf("%+v: part %d says %d more", c, i, p.more)
				}
			}
		}
	}
}

// The still fills its place, without the black bars, and an HDR one is neither gray nor dark.
func TestReadStill(t *testing.T) {
	if testing.Short() {
		t.Skip("runs ffmpeg")
	}
	for name, vf := range map[string]string{
		"sdr": "drawbox=c=black:h=40:t=fill,drawbox=y=320:c=black:h=40:t=fill",
		"hdr": "zscale=t=linear:npl=203,zscale=p=2020:t=smpte2084:m=2020_ncl:npl=203,format=yuv420p10le",
	} {
		path := filepath.Join(t.TempDir(), name+".mkv")
		args := []string{"-v", "error", "-f", "lavfi", "-i", "color=0xC08040:s=640x360:r=5:d=2,format=yuv420p,setparams=color_primaries=bt709:color_trc=bt709:colorspace=bt709:range=tv", "-vf", vf, "-c:v", "ffv1", path}
		if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			t.Skipf("ffmpeg cannot make the clip: %s", out)
		}
		s, err := media.Probe(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		got, err := readStill(context.Background(), path, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range [][2]int{{0, 0}, {stillWide / 2, stillHigh / 2}, {stillWide - 1, stillHigh - 1}} {
			i := (at[1]*stillWide + at[0]) * 4
			for k, want := range [3]int{0xC0, 0x80, 0x40} {
				if d := int(got.rgba[i+k]) - want; d < -24 || d > 24 {
					t.Errorf("%s: %v is %v", name, at, got.rgba[i:i+3])
					break
				}
			}
		}
	}
}
