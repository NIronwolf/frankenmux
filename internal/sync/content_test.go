// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
	"testing"
)

func TestMixedContentGrids(t *testing.T) {
	for _, a := range []float64{24000.0 / 1001, 24, 25} {
		for _, b := range []float64{24000.0 / 1001, 24, 25} {
			for _, offset := range []float64{0, .5, -.5} {
				var starts []float64
				for i := 0; i < 300; i++ {
					starts = append(starts, float64(i)/b)
				}
				frames, err := New(starts, 300/b)
				if err != nil {
					t.Fatal(err)
				}
				for _, indexed := range []bool{false, true} {
					s := Source{Offset: offset, End: 300 / b, FPS: b}
					if indexed {
						s.Frames = frames
					}
					var repair Repair
					for i := 0; i < 200; i++ {
						content := float64(i) / a
						target, covered := s.Target(content)
						matched, valid := s.Matches(content, target)
						if valid != covered || (covered && !matched) {
							t.Fatalf("a=%g b=%g offset=%g content=%g target=%g", a, b, offset, content, target)
						}
						if got := repair.UpdateMatch(content, matched, valid, false, false, false); got != RepairNone {
							t.Fatalf("healthy mixed grid repaired: %v", got)
						}
						if covered {
							if match, _ := s.Matches(content, target+1/b); match {
								t.Fatal("next frame accepted")
							}
							if match, _ := s.Matches(content, target-1/b); match {
								t.Fatal("previous frame accepted")
							}
						}
					}
				}
			}
		}
	}
}
func TestCoverageAndClamp(t *testing.T) {
	frames, _ := New([]float64{1, 1.04, 1.10}, 1.14)
	s := Source{Frames: frames, Offset: .5}
	for _, tc := range []struct {
		content, want float64
		ok            bool
	}{{0, 1, false}, {1.5, 1, true}, {1.61, 1.10, true}, {1.64, 1.10, false}, {99, 1.10, false}, {math.NaN(), 1, false}, {math.Inf(1), 1, false}} {
		got, ok := s.Target(tc.content)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%+v got %g %v", tc, got, ok)
		}
	}
	for _, p := range []float64{math.NaN(), math.Inf(1)} {
		if _, valid := s.Matches(p, 1); valid {
			t.Fatal("nonfinite valid")
		}
	}
}
func TestRepairRetryBackoff(t *testing.T) {
	var r Repair
	holds := 0
	for i := 0; i < 1000; i++ {
		now := float64(i) / 100
		action := r.UpdateMatch(now, false, true, false, true, false)
		if action == RepairHold {
			holds++
			if holds == 2 && now < 2 {
				t.Fatal("no backoff")
			}
		}
	}
	if holds != 2 {
		t.Fatalf("attempts=%d", holds)
	}
}

func TestCFRBoundsWithoutIndex(t *testing.T) {
	s := Source{Start: 1, End: 2, FPS: 25, Offset: .5}
	for _, tc := range []struct {
		p, want float64
		ok      bool
	}{{0, 1, false}, {1.5, 1, true}, {2.5, 1.96, false}, {9, 1.96, false}, {math.NaN(), 1, false}} {
		got, ok := s.Target(tc.p)
		if math.Abs(got-tc.want) > 1e-8 || ok != tc.ok {
			t.Fatalf("%+v: %g %v", tc, got, ok)
		}
	}
	s.Start = 0
	if _, ok := s.Target(math.NaN()); ok {
		t.Fatal("NaN covered")
	}
}

// Millisecond container timestamps alternate around the nominal CFR grid.
// Normalize observed frame identities, while arbitrary seek/content requests
// retain strict half-open interval semantics.
func TestQuantizedCFRObservation(t *testing.T) {
	s := Source{FPS: 24000.0 / 1001, End: 30}
	for n := 0; n < 700; n++ {
		nominal := float64(n) / s.FPS
		observed := math.Round(nominal*1000) / 1000
		content := s.ObservedStart(observed)
		matched, valid := s.Matches(content, observed)
		if !matched || !valid {
			t.Fatalf("frame %d: %f -> %f", n, observed, content)
		}
		for _, adjacent := range []float64{observed - 1/s.FPS, observed + 1/s.FPS} {
			if matched, _ := s.Matches(content, adjacent); matched {
				t.Fatalf("adjacent frame accepted at %d", n)
			}
		}
	}
	target, _ := s.Target(.125)
	if target >= .125 {
		t.Fatal("arbitrary content request was rounded across a boundary")
	}
}

// Two files of one rate, measured a hair apart: every picture of A is the same picture
// of B, to the end of a three-hour film.
func TestFollowingAlmostEqualRates(t *testing.T) {
	const hours = 3 * 3600
	for _, rates := range [][2]float64{{23.9998, 23.999798}, {23.999798, 23.9998}, {24, 24 * (1 - 1e-7)}, {24, 24 * (1 + 1e-7)}} {
		a := Source{End: hours, FPS: rates[0]}
		b := Source{End: hours, FPS: rates[1]}.Following(a)
		for n := range int(hours*rates[0]) - 1 {
			at := float64(n) / a.FPS
			want := float64(n) / b.FPS
			got, ok := b.Target(at)
			if !ok || math.Abs(got-want) > 1e-6 {
				t.Fatalf("rates %v picture %d: %f %v, want %f", rates, n, got, ok, want)
			}
			if matched, valid := b.Matches(at, want); !matched || !valid {
				t.Fatalf("rates %v picture %d does not match", rates, n)
			}
			if matched, _ := b.Matches(at, want-1/b.FPS); matched {
				t.Fatalf("rates %v picture %d: the one before it matches", rates, n)
			}
		}
	}
}

// takesTurns fails unless each next picture of a has the next one of b. Each side has its
// times exact or in whole milliseconds, or is known by its rate alone.
func takesTurns(t *testing.T, what string, a, b Source, from, to int) {
	t.Helper()
	b, last := b.Following(a), -1
	for n := from; n < to; n++ {
		at := float64(n) / a.FPS
		if len(a.Frames) > 0 {
			at = a.Frames[n].Start
		}
		got, ok := b.Target(at + a.Offset)
		k := int(math.Round(got * b.FPS))
		if !ok || last >= 0 && k != last+1 {
			t.Fatalf("%s: picture %d has %d (%v), after %d", what, n, k, ok, last)
		}
		if matched, _ := b.Matches(at+a.Offset, got); !matched {
			t.Fatalf("%s: picture %d does not match its own", what, n)
		}
		last = k
	}
}

func timed(t *testing.T, fps, per float64, pictures int) Source {
	t.Helper()
	starts := make([]float64, pictures)
	for n := range starts {
		starts[n] = math.Round(float64(n)/fps*per) / per
	}
	end := float64(pictures) / fps
	frames, err := New(starts, end)
	if err != nil {
		t.Fatal(err)
	}
	return Source{Frames: frames, End: end, FPS: fps}
}

// A step moves both sides by one picture with an offset too, before the full scan and
// after it: a typed one, and the one left by moving B by hand, which is the difference
// of two pictures' times.
func TestFollowingWithAnOffset(t *testing.T) {
	a := Source{End: 3600, FPS: 24}
	for _, offset := range []float64{.0015, -.0015, .0025, -.0025, .02} {
		b := Source{End: 3600, FPS: 23.99999, Offset: offset}
		takesTurns(t, fmt.Sprintf("by rate, offset %v", offset), a, b, 1, 3600*24-1)
	}
	for _, fps := range []float64{24000. / 1001, 24, 25, 50} {
		exact, rounded := timed(t, fps, 1e6, 2000), timed(t, fps, 1e3, 2000)
		for name, pair := range map[string][2]Source{"exact left": {exact, rounded}, "rounded left": {rounded, exact}, "both rounded": {rounded, rounded}} {
			a, b := pair[0], pair[1]
			for _, b.Offset = range []float64{0, .0003, -.0003, .00115, -.00115, .0015, -.0015, .005} {
				takesTurns(t, fmt.Sprintf("%v fps, %s, offset %v", fps, name, b.Offset), a, b, 1, 1990)
			}
			for _, moved := range []int{0, 1, 7, 40} {
				for n := 200; n < 224; n++ {
					b.Offset = a.Frames[n].Start - b.Frames[n+moved].Start
					takesTurns(t, fmt.Sprintf("%v fps, %s, picture %d on %d", fps, name, n, n+moved), a, b, 1, 1950)
				}
			}
		}
	}
}

// One film with exact times, as in MP4, and in whole milliseconds, as in MKV: the same
// picture on both sides, whichever is followed, with an automatic sync too.
func TestFollowingExactAndRoundedTimes(t *testing.T) {
	for _, fps := range []float64{24000. / 1001, 24, 25, 60} {
		const seconds = 3 * 3600
		var starts [2][]float64
		for n := range int(seconds * fps) {
			at := float64(n) / fps
			starts[0] = append(starts[0], math.Round(at*1e6)/1e6)
			starts[1] = append(starts[1], math.Round(at*1e3)/1e3)
		}
		var s [2]Source
		for i := range s {
			frames, err := New(starts[i], seconds)
			if err != nil {
				t.Fatal(err)
			}
			s[i] = Source{Frames: frames, End: seconds, FPS: fps}
		}
		film := FrameAlignment{Kind: WholeFilm, Map: &TimeMap{Scale: 1, Segments: []Segment{{}}}}
		for i := range s {
			a, b := s[i], s[1-i].Following(s[i])
			for n := range a.Frames {
				at := a.Frames[n].Start
				if got, ok := film.Target([2]Source{a, b}, at); !ok || got != b.Frames[n].Start {
					t.Fatalf("%v fps, B %d, picture %d with an automatic sync: %v %v", fps, 1-i, n, got, ok)
				}
				if got, ok := b.Target(at); !ok || got != b.Frames[n].Start {
					t.Fatalf("%v fps, B %d, picture %d: %v %v, want %v", fps, 1-i, n, got, ok, b.Frames[n].Start)
				}
				if matched, valid := b.Matches(at, b.Frames[n].Start); !matched || !valid {
					t.Fatalf("%v fps, B %d, picture %d does not match", fps, 1-i, n)
				}
				if n > 0 {
					if matched, _ := b.Matches(at, b.Frames[n-1].Start); matched {
						t.Fatalf("%v fps, B %d, picture %d: the one before it matches", fps, 1-i, n)
					}
				}
			}
		}
	}
}

// Rates that really differ, and a file of variable rate on either side whatever its
// label says, are mapped as without Following, with and without packet intervals.
func TestFollowingLeavesOthersAlone(t *testing.T) {
	const ntsc = 24000. / 1001
	var starts []float64
	for n := range 2400 {
		starts = append(starts, float64(n)/24)
	}
	frames, err := New(starts, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ a, b Source }{
		{Source{End: 100, FPS: ntsc}, Source{End: 100, FPS: 24}},
		{Source{End: 100, FPS: 24}, Source{End: 100, FPS: ntsc}},
		{Source{End: 100, FPS: 25}, Source{End: 100, FPS: 24}},
		{Source{End: 100, FPS: ntsc}, Source{End: 100, FPS: 24, Frames: frames}},
		{Source{End: 100, FPS: 25}, Source{End: 100, FPS: 24, Frames: frames}},
		{Source{End: 100, FPS: 24, Variable: true}, Source{End: 100, FPS: 24, Frames: frames}},
		{Source{End: 100, FPS: 24}, Source{End: 100, FPS: 24, Frames: frames, Variable: true}},
		{Source{End: 100, FPS: 24}, Source{End: 100, FPS: 24, Variable: true}},
	} {
		for i := range 99000 {
			at := float64(i) / 1000
			got, ok := c.b.Following(c.a).Target(at)
			if want, wantOK := c.b.Target(at); got != want || ok != wantOK {
				t.Fatalf("%v against %v at %v: %v, want %v", c.b.FPS, c.a.FPS, at, got, want)
			}
		}
	}
}
