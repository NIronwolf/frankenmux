// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

func TestCursor(t *testing.T) {
	frames, _ := New([]float64{0, .04, .10, .14, .22}, .3)
	c := Cursor{PTS: .04, Serial: 12, Drops: 2, Valid: true}
	for _, v := range []struct {
		s, d int
		want float64
	}{{12, 2, .04}, {13, 2, .10}, {13, 3, .14}, {14, 3, .22}} {
		if got, ok := c.At(frames, v.s, v.d); !ok || got != v.want {
			t.Fatalf("%+v: %v %v", v, got, ok)
		}
	}
	if _, ok := c.At(frames, 99, 2); ok {
		t.Fatal("out of coverage")
	}
	if _, ok := (Cursor{}).At(frames, 0, 0); ok {
		t.Fatal("uninitialized cursor")
	}
}

func TestQuantizedLandingAcrossIndexInstallation(t *testing.T) {
	s := Source{FPS: 24000.0 / 1001, End: 1}
	c := Cursor{PTS: .042, Serial: 7, Valid: true}
	p, ok := c.AtSource(s, 8, 0)
	if !ok || math.Abs(p-2/s.FPS) > 1e-7 {
		t.Fatalf("unindexed next identity: %.9f %v", p, ok)
	}
	s.Frames, _ = New([]float64{0, .042, .083, .125}, .167)
	p, ok = c.AtSource(s, 8, 0)
	if !ok || p != .083 {
		t.Fatalf("indexed next identity: %.9f %v", p, ok)
	}
	// The nominal requested seek is just before the quantized boundary and
	// would incorrectly anchor frame zero. A completed .042 landing is frame one.
	p, ok = c.AtSource(s, 7, 0)
	if !ok || p != .042 {
		t.Fatalf("landing identity: %.9f %v", p, ok)
	}
}

func TestIndexedCursorQuantizedLanding(t *testing.T) {
	s := Source{Frames: Timeline{{.001, .043}, {.043, .084}, {.084, .126}, {.126, .168}}}
	c := Cursor{PTS: .083, Serial: 10, Valid: true}
	if p, ok := c.AtSource(s, 10, 0); !ok || p != .084 {
		t.Fatalf("anchor %g %v", p, ok)
	}
	if p, ok := c.AtSource(s, 11, 0); !ok || p != .126 {
		t.Fatalf("advance %g %v", p, ok)
	}
	if p, ok := c.AtSource(s, 9, 0); !ok || p != .043 {
		t.Fatalf("reverse %g %v", p, ok)
	}
	if got, _ := s.Target(.083); got != .043 {
		t.Fatal("arbitrary content request was rounded")
	}
	if matched, _ := s.Matches(.084, .043); matched {
		t.Fatal("adjacent picture accepted")
	}
}

// The preserved HEVC10 startup trace has A serial 1/restart 1/ID 0/PTS 0
// and B serial 2/restart 2/ID 0/PTS 0 after following. A late drop event must
// not manufacture picture 1 when FPS becomes available after initial anchoring.
func TestPausedInitialFollowEventOrder(t *testing.T) {
	for _, fpsFirst := range []bool{false, true} {
		s := Source{End: 10}
		if fpsFirst {
			s.FPS = 24
		}
		a := Landing(0, 1, 0)
		// Startup events can deliver frame-drop-count after the first render and
		// the initial exact read; no new decoded picture has been presented.
		drops := 1
		s.FPS = 24
		if p, ok := a.AtSource(s, 1, drops); !ok || p != 1.0/24 {
			t.Fatalf("counterexample lost: %g %v", p, ok)
		}
		// Follow drains events and reads the unchanged paused reference again.
		a = Landing(0, 1, drops)
		b := Landing(0, 2, 0)
		for _, v := range []struct {
			c             Cursor
			serial, drops int
		}{{a, 1, drops}, {b, 2, 0}} {
			if p, ok := v.c.AtSource(s, v.serial, v.drops); !ok || p != 0 {
				t.Fatalf("initial ID0 mapped to %g", p)
			}
		}
		if p, ok := a.AtSource(s, 2, drops); !ok || p != 1.0/24 {
			t.Fatalf("real next frame lost %g", p)
		}
	}
}
