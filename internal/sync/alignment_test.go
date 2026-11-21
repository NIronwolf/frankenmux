// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

func TestAnchoredQuantizedCadence(t *testing.T) {
	const fps = 24000.0 / 1001
	for _, indexed := range []bool{false, true} {
		s := [2]Source{{Start: 0, End: 2, FPS: fps}, {Start: .001, End: 1.5, FPS: fps}}
		if indexed {
			for i := range s {
				for n := 0; n < 36; n++ {
					p := float64(n) / fps
					if i == 1 {
						p += .001
					}
					s[i].Frames = append(s[i].Frames, Frame{p, p + 1/fps})
				}
			}
		}
		// B has been trimmed by twelve pictures. The two first ordinals differ.
		a := FrameAlignment{FPS: fps, Anchors: [2]float64{12 / fps, .001}}
		if err := a.Validate(s); err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{12, 13, 24, 23, 22, 13, 12} {
			p := float64(n) / fps
			want := .001 + float64(n-12)/fps
			got, ok := a.Target(s, p)
			if !ok || got-want > 1e-7 || want-got > 1e-7 {
				t.Fatalf("indexed=%v n=%d target=%g want=%g", indexed, n, got, want)
			}
			if matched, valid := a.Matches(s, p, want); !matched || !valid {
				t.Fatal("corresponding identity rejected")
			}
			for _, d := range []float64{-1 / fps, 1 / fps} {
				if matched, _ := a.Matches(s, p, want+d); matched {
					t.Fatal("adjacent identity accepted")
				}
			}
		}
		if _, ok := a.Target(s, 11/fps); ok {
			t.Fatal("trimmed content covered")
		}
	}
}

func TestAlignmentRejectsInconsistentTiming(t *testing.T) {
	s := [2]Source{{FPS: 24, Frames: Timeline{{0, .042}, {.042, .083}, {.083, .125}}}, {FPS: 24, Frames: Timeline{{0, .042}, {.042, .083}, {.083, .125}}}}
	a := FrameAlignment{FPS: 24}
	if err := a.Validate(s); err != nil {
		t.Fatal(err)
	}
	s[1].Frames[2].Start = .125
	if err := a.Validate(s); err == nil {
		t.Fatal("missing frame/VFR accepted")
	}
	s[1].Frames = nil
	s[1].FPS = 25
	if err := a.Validate(s); err == nil {
		t.Fatal("mixed cadence accepted")
	}
}

func TestTimestampContainmentIsNotContentCorrespondence(t *testing.T) {
	// Independent content truth: picture twelve in both releases. Mux timestamps
	// differ by 1 ms, so containment deliberately selects picture eleven.
	b := Source{Frames: Timeline{{.459, .501}, {.501, .543}}, End: .543, FPS: 24000.0 / 1001}
	if got, ok := b.Target(.500); !ok || got != .459 {
		t.Fatalf("counterexample changed: %g %v", got, ok)
	}
}

func TestTwoCadenceAnchors(t *testing.T) {
	for _, rates := range [][2]float64{{24000.0 / 1001, 25}, {25, 24000.0 / 1001}, {24, 24}} {
		a := FrameAlignment{Cadences: rates, Anchors: [2]float64{12 / rates[0], 7 / rates[1]}}
		s := [2]Source{{FPS: rates[0], End: 100 / rates[0]}, {FPS: rates[1], End: 100 / rates[1]}}
		for _, indexed := range []bool{false, true} {
			if indexed {
				for i := range s {
					for n := 0; n < 100; n++ {
						s[i].Frames = append(s[i].Frames, Frame{float64(n) / rates[i], float64(n+1) / rates[i]})
					}
				}
			}
			if err := a.Validate(s); err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{12, 13, 80, 79, 99} {
				got, ok := a.Target(s, float64(n)/rates[0])
				want := float64(n-5) / rates[1]
				if !ok || math.Abs(got-want) > 1e-9 {
					t.Fatalf("%v indexed=%v n=%d got=%g want=%g", rates, indexed, n, got, want)
				}
			}
			if _, ok := a.Target(s, 0); ok {
				t.Fatal("missing opening covered")
			}
			if math.Abs(a.Speed()-rates[0]/rates[1]) > 1e-12 {
				t.Fatal("clock ratio")
			}
		}
	}
}

func TestTwoCadenceInvalid(t *testing.T) {
	for _, rates := range [][2]float64{{0, 25}, {24, 0}, {-24, 25}, {math.NaN(), 25}, {24, math.Inf(1)}, {240, 25}, {1e-308, 25}, {25, 1e-308}} {
		if err := (FrameAlignment{Cadences: rates}).Validate([2]Source{}); err == nil {
			t.Fatalf("accepted %v", rates)
		}
	}
	if err := (FrameAlignment{FPS: 24, Cadences: [2]float64{24, 25}}).Validate([2]Source{}); err == nil {
		t.Fatal("mixed shorthand accepted")
	}
}

// A picture a few milliseconds off its grid point (mux rounding, a little drift
// over a film) is within a quarter picture and accepted; half a picture is not.
func TestGridToleranceIsInPictures(t *testing.T) {
	a := FrameAlignment{FPS: 24}
	s := [2]Source{{FPS: 24, End: 1}, {FPS: 24, End: 1}}
	for i := range s {
		for n := 0; n < 24; n++ {
			s[i].Frames = append(s[i].Frames, Frame{float64(n) / 24, float64(n+1) / 24})
		}
	}
	original := s[0].Frames[10].Start
	s[0].Frames[10].Start = original + .008
	if err := a.Validate(s); err != nil {
		t.Fatalf("8 ms is under a quarter of a picture at 24 fps: %v", err)
	}
	s[0].Frames[10].Start = original + .0105
	if err := a.Validate(s); err == nil {
		t.Fatal("10.5 ms is over a quarter picture at 24 fps (10.4 ms)")
	}
}

func TestTwoCadenceGridAndReanchor(t *testing.T) {
	a := FrameAlignment{Cadences: [2]float64{24, 25}}
	s := [2]Source{{FPS: 24, End: 1}, {FPS: 25, End: .96}}
	for i := range s {
		for n := 0; n < 24; n++ {
			s[i].Frames = append(s[i].Frames, Frame{float64(n) / a.LocalFPS(i), float64(n+1) / a.LocalFPS(i)})
		}
	}
	for side := range s {
		original := s[side].Frames[10].Start
		for _, bad := range []float64{s[side].Frames[9].Start, original + .02, math.NaN()} {
			s[side].Frames[10].Start = bad
			if err := a.Validate(s); err == nil {
				t.Fatal("bad local grid accepted")
			}
		}
		s[side].Frames[10].Start = original
	}
	a.Anchors = [2]float64{5.0 / 24, 7.0 / 25}
	if err := a.Validate(s); err != nil {
		t.Fatal(err)
	}
	got, ok := a.Target(s, 10.0/24)
	if !ok || math.Abs(got-12.0/25) > 1e-9 {
		t.Fatal("reanchor lost local ordinals")
	}
	if _, ok := a.Target(s, 23.0/24); ok {
		t.Fatal("end coverage silently clamped")
	}
}

// mkGrid builds a millisecond-rounded packet grid as an MKV muxer would.
func mkGrid(n int, fps, origin float64) []Frame {
	r := func(x float64) float64 { return math.Round(x*1000) / 1000 }
	f := make([]Frame, n)
	for i := range f {
		f[i] = Frame{r(origin + float64(i)/fps), r(origin + float64(i+1)/fps)}
	}
	return f
}

func TestLongRoundedGridMappingWithinHalfFrame(t *testing.T) {
	const ntsc = 24000.0 / 1001
	for _, c := range []struct {
		name   string
		fa, fb float64
		equal  bool
	}{{"23.976 to 25", ntsc, 25, false}, {"25 to 23.976", 25, ntsc, false}, {"equal 23.976", ntsc, ntsc, true}} {
		t.Run(c.name, func(t *testing.T) {
			na, nb := int(7200*c.fa), int(7200*c.fb)
			s := [2]Source{{Start: 0, End: float64(na) / c.fa, Frames: mkGrid(na, c.fa, 0)}, {Start: .001, End: float64(nb)/c.fb + .001, Frames: mkGrid(nb, c.fb, .001)}}
			for _, anchors := range [][2]int{{0, 0}, {na / 2, nb / 2}, {na - 50, nb - 50}} {
				a := FrameAlignment{Cadences: [2]float64{c.fa, c.fb}, Anchors: [2]float64{s[0].Frames[anchors[0]].Start, s[1].Frames[anchors[1]].Start}}
				if c.equal {
					a = FrameAlignment{FPS: c.fa, Anchors: a.Anchors}
				}
				if err := a.Validate(s); err != nil {
					t.Fatal(err)
				}
				worst := 0.0
				for n := anchors[0]; n < na && anchors[1]+n-anchors[0] < nb; n += 7 {
					got, valid := a.Target(s, s[0].Frames[n].Start)
					m := anchors[1] + n - anchors[0]
					if !valid {
						t.Fatalf("anchors %v frame %d not covered", anchors, n)
					}
					// Mapping error in B frames: ordinal distance from the true frame.
					worst = math.Max(worst, math.Abs((got-s[1].Frames[m].Start)*c.fb))
				}
				if worst > .5 {
					t.Fatalf("anchors %v mapping error %.3f frames", anchors, worst)
				}
			}
		})
	}
}

func TestUnknownContainerFPSDefersCadenceCheck(t *testing.T) {
	a := FrameAlignment{FPS: 24, Anchors: [2]float64{0, 0}}
	if err := a.Validate([2]Source{{End: 10}, {End: 10}}); err != nil {
		t.Fatal(err)
	}
}

func TestParseRate(t *testing.T) {
	for in, want := range map[string]float64{"23.976": 24000. / 1001, "29.97": 30000. / 1001, "59.94": 60000. / 1001, "24000/1001": 24000. / 1001, "25": 25, "": 0} {
		if got, err := ParseRate(in); err != nil || got != want {
			t.Fatalf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"x", "1/0", "-1", "nan", "5/x"} {
		if _, err := ParseRate(in); err == nil {
			t.Fatalf("%q accepted", in)
		}
	}
}
