// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// T1: the detector on synthetic sample streams (design note section 12).

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

type found struct {
	n    int // Picture number.
	kind Kind
}

func foundIn(sig Signature) []found {
	var out []found
	for _, e := range sig.Events {
		n, _ := sig.Source.Frames.At(e.PTS)
		out = append(out, found{n, e.Kind})
	}
	return out
}

const lead = 48 // Pictures before the first event, so none is at a run start.

func TestDetectShapes(t *testing.T) {
	dark, mid, bright := shade(40, 1), shade(120, 2), shade(200, 3)
	flat := func(levels ...float64) []look {
		var out []look
		for _, l := range levels {
			out = append(out, shade(l, 0))
		}
		return out
	}
	// pulse is a level track: a base, the pulse, then the settled level.
	pulse := func(base float64, after float64, track ...float64) []look {
		return cat(repeat(lead, shade(base, 0)), flat(track...), repeat(60, shade(after, 0)))
	}
	cases := []struct {
		name     string
		pictures []look
		want     []found
	}{
		{"hard cut", cat(repeat(lead, dark), repeat(60, mid)), []found{{lead, Cut}}},
		// The first mixed picture is below the threshold and still starts the cut.
		{"blended cut with a weak first picture", pulse(100, 116, 104.8), []found{{lead, Cut}}},
		{"flash of one picture", pulse(60, 60, 220), []found{{lead, Flash}}},
		{"flash of two pictures", pulse(60, 60, 220, 220), []found{{lead, Flash}}},
		{"flash of three pictures", pulse(60, 60, 220, 220, 220), []found{{lead, Flash}}},
		{"large rise, small fall", pulse(40, 60, 190), []found{{lead, Flash}}},
		{"small rise, large fall", pulse(200, 190, 250), []found{{lead, Flash}}},
		{"return edge below the threshold", pulse(100, 100, 140, 135, 130, 125, 120, 115, 110, 105), []found{{lead, Flash}}},
		{"linear decay", pulse(20, 20, 120, 100, 80, 60, 40), []found{{lead, Flash}}},
		{"plateau then decay", pulse(20, 20, 120, 120, 120, 90, 60, 30), []found{{lead, Flash}}},
		{"dark dropout, at its falling edge", pulse(180, 180, 20, 20), []found{{lead, Dropout}}},
		{"cuts three apart that do not return", cat(repeat(lead, dark), repeat(3, mid), repeat(60, bright)),
			[]found{{lead, Cut}, {lead + 3, Cut}}},
		// The documented recall tradeoff: the level returns, so this is one flash.
		{"cuts three apart that return", cat(repeat(lead, dark), repeat(3, bright), repeat(60, dark)), []found{{lead, Flash}}},
		{"cuts two apart merge", cat(repeat(lead, dark), repeat(2, mid), repeat(60, bright)), []found{{lead, Cut}}},
		{"equal cuts one apart merge at the first", cat(repeat(lead, dark), repeat(1, mid), repeat(60, bright)), []found{{lead, Cut}}},
		{"equal-mean hard cut is never a flash", cat(repeat(lead, halves(false)), repeat(3, halves(true)), repeat(60, halves(false))),
			[]found{{lead, Cut}, {lead + 3, Cut}}},
		{"static", repeat(400, mid), nil},
		{"short pan inside a static shot", cat(repeat(200, mid), pan(60), repeat(200, mid)), nil},
		{"long pan", pan(600), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sig := Detect(stream(t, film, c.pictures), DefaultParams())
			got := foundIn(sig)
			var hard []found
			for _, v := range got {
				if v.kind != Gradual {
					hard = append(hard, v)
				}
			}
			if fmt.Sprint(hard) != fmt.Sprint(c.want) {
				t.Fatalf("hard events %v, want %v (all %v)", hard, c.want, got)
			}
			merged := c.name == "cuts two apart merge" || c.name == "equal cuts one apart merge at the first"
			if merged && sig.Merged != 1 {
				t.Errorf("merged count %d", sig.Merged)
			}
		})
	}
}

// pan scrolls a textured picture one block column per picture.
func pan(n int) []look {
	base := shade(120, 9)
	out := make([]look, n)
	for i := range out {
		for k := range out[i] {
			row, col := k/16, k%16
			out[i][k] = base[row*16+(col+i+1)%16]
		}
	}
	return out
}

func TestDetectGradual(t *testing.T) {
	cases := []struct {
		name     string
		pictures []look
		middle   float64 // Picture number of the midpoint.
	}{
		{"fade", cat(repeat(lead, shade(150, 4)), dissolve(48, shade(150, 4), shade(10, 4)), repeat(60, shade(10, 4))), lead + 23.5},
		{"dissolve", cat(repeat(lead, shade(60, 1)), dissolve(24, shade(60, 1), shade(140, 2)), repeat(60, shade(140, 2))), lead + 11.5},
		{"equal-mean dissolve", cat(repeat(lead, halves(false)), dissolve(24, halves(false), halves(true)), repeat(60, halves(true))), lead + 11.5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sig := Detect(stream(t, film, c.pictures), DefaultParams())
			if len(sig.Events) != 1 || sig.Events[0].Kind != Gradual || sig.Events[0].Approx {
				t.Fatalf("events %+v", sig.Events)
			}
			e := sig.Events[0]
			if math.Abs(e.PTS*24-c.middle) > 1.01 || e.Tolerance <= 0 || e.Hard() {
				t.Fatalf("midpoint at picture %.1f, want %.1f, tolerance %g", e.PTS*24, c.middle, e.Tolerance)
			}
		})
	}
}

func TestDetectNoise(t *testing.T) {
	for _, sigma := range []float64{0.3, 1, 2} {
		rng := rand.New(rand.NewPCG(1, uint64(sigma*10)))
		base := shade(100, 5)
		pictures := make([]look, 1200)
		for i := range pictures {
			pictures[i] = base
			for k := range pictures[i] {
				pictures[i][k] += float32(rng.NormFloat64() * sigma)
			}
		}
		if sig := Detect(stream(t, film, pictures), DefaultParams()); len(sig.Events) != 0 {
			t.Errorf("sigma %g: %v", sigma, foundIn(sig))
		}
	}
}

func TestDetectFlicker(t *testing.T) {
	// The picture alternates eight times a second for 20 s, between quiet
	// stretches.
	var strobe []look
	for i := range 480 {
		strobe = append(strobe, []look{shade(40, 1), shade(200, 2)}[i/3%2])
	}
	sig := Detect(stream(t, film, cat(repeat(240, shade(90, 3)), strobe, repeat(240, shade(90, 3)))), DefaultParams())
	if len(sig.Flicker) != 1 || sig.Flicker[0].Start > 10.1 || sig.Flicker[0].End < 29 {
		t.Fatalf("flicker %v", sig.Flicker)
	}
	for _, e := range sig.Events {
		if spanAt(sig.Flicker, e.PTS, 0) >= 0 {
			t.Fatalf("event inside flicker: %+v", e)
		}
	}
}

// Slowly paced, regular editing is removed too: a deliberate loss of recall.
func TestDetectRegularEditing(t *testing.T) {
	for _, rate := range []media.Rational{ntsc, film, pal} {
		m := makeMovie(2, 60, func(*rand.Rand, int) float64 { return 4 })
		sig := Detect(version{movie: m, rate: rate}.whole(t, "a"), DefaultParams())
		if len(sig.Events) != 0 || length(sig.Flicker) < 45 {
			t.Errorf("%v: events %v, flicker %v", rate, foundIn(sig), sig.Flicker)
		}
	}
}

func TestDetectLostSpan(t *testing.T) {
	dark, mid, bright := shade(40, 1), shade(120, 2), shade(200, 3)
	pictures := cat(repeat(100, dark), repeat(100, mid), repeat(100, bright))
	side := blank(t, "a", film, len(pictures))
	// The second cut (picture 200) falls inside a lost span.
	for n, v := range pictures {
		if n >= 196 && n < 205 {
			side.Lost = append(side.Lost, side.Source.Frames[n].Start)
			continue
		}
		side.Samples = append(side.Samples, Sample{PTS: side.Source.Frames[n].Start, Gen: 1, Luma: v})
	}
	sig := Detect(side, DefaultParams())
	if got := foundIn(sig); fmt.Sprint(got) != fmt.Sprint([]found{{100, Cut}}) || sig.Events[0].Approx {
		t.Fatalf("events %v: nothing may be differenced across the lost span", got)
	}
	if len(sig.Lost) != 1 || math.Abs(length(sig.Lost)-9.0/24) > 1e-6 || length(sig.Scanned()) < 299.0/24 {
		t.Fatalf("lost %v measured %v", sig.Lost, sig.Measured)
	}

	// An event within one picture of a lost picture is approximate on either side.
	for _, lost := range []int{99, 101} {
		side := blank(t, "a", film, len(pictures))
		for n, v := range pictures[:200] {
			if n != lost {
				side.Samples = append(side.Samples, Sample{PTS: side.Source.Frames[n].Start, Gen: 1, Luma: v})
			}
		}
		sig := Detect(side, DefaultParams())
		for _, e := range sig.Events {
			if e.Hard() {
				t.Errorf("lost picture %d: event %+v should be approximate", lost, e)
			}
		}
		if lost == 101 && len(sig.Events) != 1 {
			t.Errorf("lost picture %d: events %+v", lost, sig.Events)
		}
	}
}

func TestDetectRelaxes(t *testing.T) {
	// One weak cut of 5 codes: below T_min 6, above the relaxed 4.
	weak := Detect(stream(t, film, cat(repeat(100, shade(100, 0)), repeat(100, shade(105, 0)))), DefaultParams())
	if !weak.Relaxed || len(weak.Events) != 1 {
		t.Fatalf("relaxed %v events %v", weak.Relaxed, foundIn(weak))
	}
	strong := makeMovie(3, 120, irregular)
	sig := Detect(version{movie: strong, rate: film}.whole(t, "a"), DefaultParams())
	if sig.Relaxed || len(sig.Events) < 12 {
		t.Fatalf("relaxed %v with %d events", sig.Relaxed, len(sig.Events))
	}
}

func TestDetectCoverageAndGenerations(t *testing.T) {
	dark, mid := shade(40, 1), shade(120, 2)
	picture := func(n int) look {
		if n < 100 {
			return dark
		}
		return mid
	}
	want := func(name string, s Side, events, runs int, scanned float64) {
		t.Helper()
		sig := Detect(s, DefaultParams())
		if len(sig.Events) != events || len(buildCoverage(s).runs()) != runs || math.Abs(length(sig.Scanned())*24-scanned) > 1e-6 {
			t.Errorf("%s: events %v runs %v scanned %v", name, foundIn(sig), buildCoverage(s).runs(), sig.Scanned())
		}
	}
	// Disjoint, out of order and repeated: one stretch, one cut.
	s := blank(t, "a", film, 300)
	s.play(90, 200, 7, picture)
	s.play(0, 91, 3, picture)
	s.play(50, 120, 9, picture)
	want("out of order", s, 1, 1, 200)

	// Two generations that only abut: the change between them is unknown, so
	// the cut there is not seen and the two stay apart.
	s = blank(t, "a", film, 300)
	s.play(0, 100, 1, picture)
	s.play(100, 200, 2, picture)
	want("abutting generations", s, 0, 2, 200)

	// A gap inside one generation is loss; between generations it is a hole.
	s = blank(t, "a", film, 300)
	s.play(0, 40, 1, picture)
	s.play(60, 80, 1, picture)
	s.play(150, 200, 2, picture)
	want("gap inside a generation", s, 0, 3, 130)
	sig := Detect(s, DefaultParams())
	if math.Abs(length(sig.Lost)*24-20) > 1e-6 || math.Abs(length(sig.Measured)*24-110) > 1e-6 {
		t.Errorf("lost %v measured %v", sig.Lost, sig.Measured)
	}

	// Measurements that match no packet-index picture are counted, not placed.
	s = blank(t, "a", film, 300)
	s.Samples = []Sample{{PTS: 0.02}, {PTS: math.NaN()}, {PTS: 500}}
	s.Unresolved = 2
	if sig := Detect(s, DefaultParams()); sig.Unresolved != 5 || len(sig.Measured) != 0 {
		t.Errorf("unresolved %d measured %v", sig.Unresolved, sig.Measured)
	}
}

func TestLumaWeights(t *testing.T) {
	if Luma(255, 255, 255) != 255 || math.Abs(float64(Luma(0, 255, 0))-0.7152*255) > 1e-3 {
		t.Fatal("luma weights")
	}
}
