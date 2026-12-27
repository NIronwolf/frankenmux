// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"math"
	"path/filepath"
	"testing"
)

func TestLoupeSettings(t *testing.T) {
	if l := (loupeLook{}).fit(); l != (loupeLook{loupeTimes, loupeSize}) {
		t.Errorf("the usual: %+v", l)
	}
	for _, c := range []struct {
		from  loupeLook
		steps int
		size  bool
		want  loupeLook
	}{
		{loupeLook{}, 1, false, loupeLook{4, 320}},
		{loupeLook{6, 320}, 1, false, loupeLook{8, 320}},
		{loupeLook{8, 320}, -1, false, loupeLook{6, 320}},
		{loupeLook{}, 100, false, loupeLook{16, 320}},
		{loupeLook{}, -100, false, loupeLook{1, 320}},
		{loupeLook{}, 2, true, loupeLook{3, 400}},
		{loupeLook{}, 100, true, loupeLook{3, 1200}},
		{loupeLook{}, -100, true, loupeLook{3, 160}},
		{loupeLook{1 << 40, 1 << 40}, 0, true, loupeLook{16, 1200}}, // A damaged file.
		{loupeLook{7, -5}, 0, true, loupeLook{6, 320}},
	} {
		if got := c.from.turned(c.steps, c.size); got != c.want {
			t.Errorf("%+v by %d, size %t: %+v, want %+v", c.from, c.steps, c.size, got, c.want)
		}
	}
	path := filepath.Join(t.TempDir(), "panel.json")
	want := panelPlace{Loupe: loupeLook{8, 400}}
	if err := want.write(path); err != nil {
		t.Fatal(err)
	}
	if got, err := readPanelPlace(path); err != nil || got != want {
		t.Errorf("read back %+v, %v", got, err)
	}
}

// The pixel under the mouse is the one that the split shows there, and it is in the
// middle of the loupe, in any window size.
func TestLoupePlace(t *testing.T) {
	film := filmPixels{100, 50, 1280, 720}
	canvas := [2]int{3840, 2160}
	for _, c := range []struct {
		x, y float64
		want [2]int
		ok   bool
	}{
		{100, 50, [2]int{1, 1}, true}, // A third of the size: the middle one of three.
		{101.9, 51, [2]int{4, 4}, true},
		{1379, 769, [2]int{3838, 2158}, true},
		{99.9, 400, [2]int{}, false},
		{1380, 400, [2]int{}, false},
		{400, 770, [2]int{}, false},
	} {
		if at, ok := film.canvasPixel(c.x, c.y, canvas); at != c.want || ok != c.ok {
			t.Errorf("%v, %v: %v %t, want %v %t", c.x, c.y, at, ok, c.want, c.ok)
		}
	}
	// At half the size the shader shows every second pixel: 1, 3, 5 across and 0, 2, 4 down.
	for _, c := range []struct {
		film   filmPixels
		canvas [2]int
		x, y   float64
		want   [2]int
	}{
		{filmPixels{0, 0, 640, 360}, [2]int{1280, 720}, 0, 0, [2]int{1, 0}},
		{filmPixels{0, 0, 640, 360}, [2]int{1280, 720}, 300, 160, [2]int{601, 320}},
		{filmPixels{7, 5, 640, 360}, [2]int{1280, 720}, 646, 364, [2]int{1279, 718}},
		{filmPixels{0, 0, 640, 361}, [2]int{1279, 721}, 0, 0, [2]int{0, 0}}, // Not quite half: 1279/1280 across, and from below 720.0014.
		{filmPixels{0, 0, 640, 361}, [2]int{1279, 721}, 639, 360, [2]int{1278, 720}},
		{filmPixels{0, 0, 640, 361}, [2]int{1279, 721}, 320, 180, [2]int{640, 360}},
	} {
		if at, ok := c.film.canvasPixel(c.x, c.y, c.canvas); at != c.want || !ok {
			t.Errorf("%v of %v at %v, %v: %v, want %v", c.film, c.canvas, c.x, c.y, at, c.want)
		}
	}
	if _, ok := (filmPixels{}).canvasPixel(0, 0, canvas); ok {
		t.Error("a place in no picture")
	}
	for _, times := range loupeSteps {
		for _, size := range []int{160, 322, 1200} {
			for _, at := range []int{0, 7, 1000, 1919} {
				from, to, left, right := loupeSpan(at, 1920, times, size)
				if from < 0 || to > 1920 || right-left != (to-from)*times {
					t.Fatalf("%dx in %d at %d: %d to %d in %d to %d", times, size, at, from, to, left, right)
				}
				if x := left + (at-from)*times; x > size/2 || x+times < size/2 {
					t.Errorf("%dx in %d at %d: the pixel begins at %d", times, size, at, x)
				}
				if from > 0 && left > 0 || to < 1920 && right < size {
					t.Errorf("%dx in %d at %d: a gap, %d to %d", times, size, at, left, right)
				}
			}
		}
	}
}

func TestTicketsLow(t *testing.T) {
	upper := [2]area{{10, 10, 40, 40}, {960, 10, 990, 40}}
	lower := [2]area{{10, 560, 40, 590}, {960, 560, 990, 590}}
	loupe := func(x, y, size float64) area { return area{x - size/2, y - size/2, x + size/2, y + size/2} }
	low := false
	for i, c := range []struct {
		l    area
		want bool
	}{
		{loupe(500, 300, 200), false},
		{loupe(130, 130, 160), true},  // 10 to the right of the left one.
		{loupe(170, 130, 160), true},  // Between the two limits.
		{loupe(300, 300, 160), false}, // Away.
		{loupe(170, 130, 160), false}, // Between them again, from the other side.
		{loupe(900, 60, 160), true},   // The right one takes both along.
		{loupe(900, 500, 160), false}, // At the lower ones.
		{loupe(100, 300, 600), false}, // At both: they stay up,
		{loupe(100, 60, 160), true},
		{loupe(100, 300, 600), true}, // or down.
		{area{}, false},              // No loupe in sight.
	} {
		if low = ticketsLow(low, c.l, upper, lower, 1); low != c.want {
			t.Fatalf("%d: low is %t with the loupe at %v", i, low, c.l)
		}
	}
	if g := upper[0].gap(area{43, 44, 50, 50}); g != 5 {
		t.Errorf("the distance is %v, want 5", g)
	}
	if g := upper[0].gap(area{}); !math.IsInf(g, 1) {
		t.Errorf("the distance to nothing is %v", g)
	}
}
