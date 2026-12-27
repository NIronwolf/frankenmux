// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBarCount(t *testing.T) {
	const wide, high = 100, 100
	// picture is gray, black for so many rows at the top and at the bottom.
	picture := func(top, bottom int) []byte {
		p := make([]byte, wide*high)
		for y := top; y < high-bottom; y++ {
			for x := range wide {
				p[y*wide+x] = 128
			}
		}
		return p
	}
	for _, c := range []struct {
		name     string
		pictures [][2]int
		want     float64
	}{
		{"none", [][2]int{{0, 0}, {0, 0}, {0, 0}}, 0},
		{"bars", [][2]int{{12, 12}, {12, 12}, {12, 12}}, .12},
		{"a dark ceiling in one picture", [][2]int{{12, 12}, {40, 12}, {12, 12}}, .12},
		{"a dark floor in all", [][2]int{{12, 30}, {12, 30}, {12, 30}}, .12},
		{"dark pictures tell nothing", [][2]int{{12, 12}, {50, 50}, {12, 12}, {12, 12}}, .12},
		{"too few pictures", [][2]int{{12, 12}, {12, 12}}, 0},
	} {
		var count barCount
		for _, p := range c.pictures {
			count.add(picture(p[0], p[1]), wide, high)
		}
		if got := count.bars(); got != (blackBars{top: c.want, bottom: c.want}) {
			t.Errorf("%s: %+v, want %v at the top and the bottom", c.name, got, c.want)
		}
	}
}

// Bars in a real file, found by ffmpeg.
func TestFindBars(t *testing.T) {
	if testing.Short() {
		t.Skip("runs ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "bars.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=0x808080:s=320x130:r=10:d=4", "-vf", "pad=320:180:0:25:black",
		"-c:v", "ffv1", path).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make the clip: %s", out)
	}
	got, err := findBars(context.Background(), path, [2]int{320, 180}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if want := 25. / 180; math.Abs(got.top-want) > .01 || math.Abs(got.bottom-want) > .01 || got.left != 0 || got.right != 0 {
		t.Errorf("%+v, want %.3f at the top and the bottom", got, want)
	}
	if _, err := findBars(context.Background(), path, [2]int{320, 180}, math.NaN()); err == nil {
		t.Error("a file of unknown length was searched")
	}
}
