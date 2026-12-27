// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// B starts two seconds later; at 100 s it skips one second ahead, and at 200 s A
// has a scene of three seconds that B lacks.
var changing = TimeMap{Scale: 1, Segments: []Segment{{0, 2}, {100, 3}, {200, 0}}}

func TestTimeMap(t *testing.T) {
	for _, c := range []struct {
		a, b float64
		ok   bool
	}{{0, 2, true}, {99.9, 101.9, true}, {100, 103, true}, {196.9, 199.9, true}, {197, 200, false}, {199.9, 200, false}, {200, 200, true}, {300, 300, true}} {
		if b, ok := changing.At(c.a); math.Abs(b-c.b) > 1e-9 || ok != c.ok {
			t.Errorf("At(%g) = %g, %t; want %g, %t", c.a, b, ok, c.b, c.ok)
		}
	}
	if r, shift := changing.Span(150); r != (Range{100, 197}) || shift != 3 {
		t.Errorf("span %v, shift %g", r, shift)
	}
	if changing.Brief(198) {
		t.Error("three seconds are not brief")
	}
	short := TimeMap{Scale: 1, Segments: []Segment{{0, 0}, {10, -.1}}}
	if !short.Brief(9.95) || short.Brief(9.5) || short.Brief(10) {
		t.Error("only the tenth of a second before the change is brief")
	}
	if b, _ := changing.Shifted(-.5).At(150); b != 152.5 {
		t.Errorf("shifted: %g", b)
	}
	for _, bad := range []TimeMap{{}, {Scale: 1}, {Scale: 0, Segments: []Segment{{0, 0}}}, {Scale: 1, Segments: []Segment{{0, math.NaN()}}}, {Scale: 1, Segments: []Segment{{5, 0}, {5, 1}}}} {
		if bad.Validate() == nil {
			t.Errorf("%+v is accepted", bad)
		}
	}
	if err := changing.Validate(); err != nil {
		t.Error(err)
	}
}

// Every picture of A gets the picture of B with the same number, although B runs
// at another rate and timestamps are rounded to milliseconds as in Matroska.
func TestWholeFilmPictures(t *testing.T) {
	fps := [2]float64{24000. / 1001, 25}
	round := func(x float64) float64 { return math.Round(x*1000) / 1000 }
	var s [2]Source
	for i := range s {
		s[i].FPS = fps[i]
		for n := range 5000 {
			s[i].Frames = append(s[i].Frames, Frame{round(float64(n) / fps[i]), round(float64(n+1) / fps[i])})
		}
	}
	// From A's picture 2000 on, B is two pictures further along.
	m := TimeMap{Scale: fps[0] / fps[1], Segments: []Segment{{0, 0}, {round(2000 / fps[0]), 2 / fps[1]}}}
	a := FrameAlignment{Kind: WholeFilm, Map: &m}
	if err := a.Validate(s); err != nil {
		t.Fatal(err)
	}
	for n := range 4990 {
		want := n
		if n >= 2000 {
			want += 2
		}
		pts := s[0].Frames[n].Start
		if same, ok := a.Matches(s, pts, s[1].Frames[want].Start); !same || !ok {
			t.Fatalf("picture %d does not match B's %d", n, want)
		}
		if same, _ := a.Matches(s, pts, s[1].Frames[want+1].Start); same {
			t.Fatalf("picture %d also matches B's %d", n, want+1)
		}
	}
	// A correction by hand moves the whole film by as much.
	c := a.Through(s, [2]float64{s[0].Frames[100].Start, s[1].Frames[101].Start})
	for _, n := range []int{10, 100, 1900} {
		if same, ok := c.Matches(s, s[0].Frames[n].Start, s[1].Frames[n+1].Start); !same || !ok {
			t.Errorf("corrected: picture %d does not match B's %d", n, n+1)
		}
	}
	if same, _ := c.Matches(s, s[0].Frames[3000].Start, s[1].Frames[3003].Start); !same {
		t.Error("corrected: the later stretch did not move along")
	}
	if m.Segments[0].Shift != 0 {
		t.Error("the map in force was changed in place")
	}
}

// In a scene that B lacks, B holds its last picture before the cut, not the first after it.
func TestWholeFilmHoldsBeforeCut(t *testing.T) {
	a := FrameAlignment{Kind: WholeFilm, Map: &TimeMap{Scale: 1, Segments: []Segment{{0, 0}, {24, -4}}}}
	var frames Timeline
	for n := range 960 {
		frames = append(frames, Frame{float64(n) / 24, float64(n+1) / 24})
	}
	for _, f := range []Timeline{nil, frames} {
		s := Source{Frames: f, End: 40, FPS: 24}
		for _, at := range []float64{20, 22, 23.95} {
			if b, ok := a.Target([2]Source{s, s}, at); ok || math.Abs(b-479./24) > 1e-6 {
				t.Errorf("A %g: B at %g, %t; want picture 479 and no match", at, b*24, ok)
			}
		}
	}
}

// The inverse names, for every moment both files have, the moment it came from.
func TestTimeMapInverse(t *testing.T) {
	for _, m := range []TimeMap{
		{Scale: 1, Segments: []Segment{{0, 3}}},
		{Scale: 1, Segments: []Segment{{0, 0}, {8, -4}}},                 // Only A has 4 to 8.
		{Scale: 24. / 25, Segments: []Segment{{0, 2}, {10, 5}, {20, 4}}}, // Then only B has something, then A.
	} {
		inverse := m.Inverse()
		if e := inverse.Validate(); e != nil {
			t.Fatal(e)
		}
		for a := .05; a < 30; a += .1 {
			b, ok := m.At(a)
			if !ok {
				continue
			}
			if back, ok := inverse.At(b); !ok || math.Abs(back-a) > 1e-9 {
				t.Errorf("%+v: A %.2f is B %.2f, and that is A %.2f (%t)", m, a, b, back, ok)
			}
		}
	}
}
