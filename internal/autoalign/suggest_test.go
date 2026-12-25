// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// From sample streams to the result: the positive cases, sparse passive
// coverage, and the pure part of T4 (design note section 12).

import (
	"context"
	"math"
	"math/rand/v2"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func suggest(t testing.TB, a, b Side) Result {
	t.Helper()
	res, err := Suggest(context.Background(), a, b, DefaultParams())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range res.Pieces {
		checkPiece(t, p)
	}
	return res
}

func TestSuggestGradeAndRate(t *testing.T) {
	m := makeMovie(31, 420, irregular)
	a := version{movie: m, rate: ntsc}
	for _, c := range []struct {
		name    string
		b       version
		kind    timeline.Kind
		offset  float64
		perfect bool // Picture-for-picture: no residual at all.
	}{
		// B omits the first 240 pictures of A.
		{"same rate, graded", version{movie: m, rate: ntsc, start: ptsOf(ntsc, 240), gamma: 0.8}, timeline.TimestampOffset, -ptsOf(ntsc, 240), true},
		{"retimed to 25", version{movie: m, rate: pal, start: ptsOf(ntsc, 240), speed: 25 / ntsc.Float(), gamma: 0.8}, timeline.OrdinalCadence, -240.0 / 25, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := suggest(t, a.whole(t, "a"), c.b.whole(t, "b"))
			p := one(t, res, c.kind, c.offset)
			if c.perfect && (math.Abs(p.Offset-c.offset) > 1e-6 || math.Abs(p.DriftPPM) > 1) {
				t.Fatalf("offset %.6f drift %g", p.Offset, p.DriftPPM)
			}
		})
	}
}

// Passive measurement: whatever the user happened to play, in any order.
func TestSuggestSparsePassiveCoverage(t *testing.T) {
	m := makeMovie(32, 900, irregular)
	a, b := version{movie: m, rate: film}, version{movie: m, rate: film, start: 8}
	sa, sb := a.side(t, "a"), b.side(t, "b")
	// Three visits, out of order; B is watched at the matching places.
	for i, w := range [][2]int{{600, 700}, {0, 130}, {300, 400}, {350, 390}} {
		sa.play(w[0]*24, w[1]*24, uint64(i+1), a.picture)
		sb.play((w[0]-8)*24, (w[1]-8)*24, uint64(i+1), b.picture)
	}
	res := suggest(t, sa, sb)
	// Scanned gaps over two minutes do not occur: the holes are bridged, shown
	// as holes and never as consistent.
	p := one(t, res, timeline.TimestampOffset, -8)
	holes := why(p.Unverified, Hole)
	if length(holes) < 370 {
		t.Fatalf("unverified %v", p.Unverified)
	}
	for _, v := range p.Consistent {
		if len(intersect([]Span{v}, subtract([]Span{{0, 900}}, res.A.Measured))) != 0 {
			t.Fatalf("consistent %v includes unmeasured time", v)
		}
	}
	for _, w := range res.A.Measured {
		for _, e := range res.A.Events {
			if e.Hard() && math.Abs(e.PTS-w.Start) < 1.0/48 {
				t.Fatalf("an event at the start of a window: %+v", e)
			}
		}
	}

	// Too little to say anything.
	sa, sb = a.side(t, "a"), b.side(t, "b")
	sa.play(0, 20*24, 1, a.picture)
	sb.play(0, 20*24, 1, b.picture)
	refused(t, suggest(t, sa, sb), G1Events)
	// Watching different places shares nothing.
	sa, sb = a.side(t, "a"), b.side(t, "b")
	sa.play(0, 200*24, 1, a.picture)
	sb.play(500*24, 700*24, 1, b.picture)
	if res := suggest(t, sa, sb); len(res.Pieces) != 0 || res.Reason == "" {
		t.Fatalf("disjoint places proposed: %+v", res.Pieces[0].Candidate)
	}
}

func TestSuggestRefusesUnusableInput(t *testing.T) {
	m := makeMovie(33, 120, irregular)
	v := version{movie: m, rate: film}
	a := v.whole(t, "a")
	noIndex := a
	noIndex.Source.Frames = nil
	if res := suggest(t, noIndex, a); res.Reason != "no packet index" {
		t.Fatalf("%q", res.Reason)
	}
	noRate := a
	noRate.Rate.Num = 0
	if res := suggest(t, a, noRate); res.Reason != "unknown picture rate" {
		t.Fatalf("%q", res.Reason)
	}
	if res := suggest(t, a, v.side(t, "b")); res.Reason != G1Events.Message() {
		t.Fatalf("nothing played on B: %q", res.Reason)
	}
}

// T4, pure part: none of these may produce a suggestion.
func TestSuggestNegatives(t *testing.T) {
	whole := func(t testing.TB, m movie, id string, start float64) Side {
		return version{movie: m, rate: film, start: start}.whole(t, id)
	}
	// The same list against itself, six seconds in.
	self := func(m movie, want GateID) func(t *testing.T) {
		return func(t *testing.T) { refused(t, suggest(t, whole(t, m, "a", 0), whole(t, m, "b", 6)), want) }
	}
	// Equal gaps: every cut is removed as regular montage.
	t.Run("metronome", self(makeMovie(41, 600, func(*rand.Rand, int) float64 { return 5 }), G8Clean))
	t.Run("slow regular editing", func(t *testing.T) {
		m := makeMovie(42, 600, func(*rand.Rand, int) float64 { return 4 })
		refused(t, suggest(t, whole(t, m, "a", 0), version{movie: m, rate: pal}.whole(t, "b")), G8Clean)
	})
	t.Run("sparse", self(makeMovie(43, 600, func(rng *rand.Rand, _ int) float64 { return 140 + rng.Float64()*40 }), G1Events))
	t.Run("static", self(movie{shots: []shot{{v: shade(90, 1)}, {at: 200, v: shade(180, 2)}, {at: 450, v: shade(60, 3)}}, length: 600}, G1Events))
	t.Run("strobe", func(t *testing.T) {
		m := movie{length: 120}
		for i := 0; float64(i)*0.125 < m.length; i++ {
			m.shots = append(m.shots, shot{at: float64(i) * 0.125, v: []look{shade(40, 1), shade(200, 2)}[i%2]})
		}
		refused(t, suggest(t, whole(t, m, "a", 0), whole(t, m, "b", 6)), G8Clean)
	})
	t.Run("repeated", func(t *testing.T) {
		once := makeMovie(44, 300, irregular)
		twice := movie{length: 600, shots: once.shots}
		for _, s := range once.shots {
			s.at += 300
			twice.shots = append(twice.shots, s)
		}
		refused(t, suggest(t, whole(t, once, "a", 0), whole(t, twice, "b", 0)), G6Unique)
	})
	t.Run("unrelated", func(t *testing.T) {
		for seed := range uint64(5) {
			a := whole(t, makeMovie(100+seed, 600, irregular), "a", 0)
			b := whole(t, makeMovie(200+seed, 600, irregular), "b", 0)
			if res := suggest(t, a, b); len(res.Pieces) != 0 || res.Reason == "" {
				t.Fatalf("seed %d proposed %+v", seed, res.Pieces[0].Candidate)
			}
		}
	})
}

// A known limit of the starting values, recorded rather than tuned away. Two
// releases at different rates and wall time (25 against 23.976) put each cut on
// the next picture of its own grid. The difference of the two has an RMS of
// about 0.4 picture, which is where gate G4 sits, so a related pair is often
// refused. What is proposed must still be right.
func TestSuggestWallTimeMixedRate(t *testing.T) {
	proposed := 0
	const trials = 20
	reasons := map[string]int{}
	for seed := range uint64(trials) {
		m := makeMovie(500+seed, 420, irregular)
		a := version{movie: m, rate: ntsc}
		skip := 250 + int(seed)*7
		b := version{movie: m, rate: pal, start: ptsOf(pal, skip)}
		res := suggest(t, a.whole(t, "a"), b.whole(t, "b"))
		if len(res.Pieces) == 0 {
			reasons[res.Reason]++
			continue
		}
		proposed++
		sources := [2]timeline.Source{res.A.Source, res.B.Source}
		for _, p := range res.Pieces {
			if p.Alignment.Kind != timeline.TimestampOffset || math.Abs(p.Offset+b.start) > p.Picture {
				t.Fatalf("seed %d: wrong proposal %s", seed, describe([]Candidate{p.Candidate}))
			}
			// The offset is not what is shown: check the B picture the applied
			// alignment names for every A picture it calls consistent.
			checked := 0
			for _, f := range res.A.Source.Frames {
				if !inside(p.Consistent, f.Start) {
					continue
				}
				truth := int(math.Floor((f.Start-b.start)*25 + 1e-6))
				u, ok := p.Alignment.Target(sources, f.Start)
				got, found := res.B.Source.Frames.At(u)
				if !ok || !found || got < truth-1 || got > truth+1 {
					t.Fatalf("seed %d: consistent A %.3f shows B picture %d, truth %d", seed, f.Start, got, truth)
				}
				checked++
			}
			if checked == 0 {
				t.Fatalf("seed %d: proposal with nothing consistent: %v", seed, p.Unverified)
			}
		}
	}
	if proposed == 0 {
		t.Fatalf("no proposal in %d trials: %v", trials, reasons)
	}
	t.Logf("proposed %d of %d; refused: %v", proposed, trials, reasons)
}
