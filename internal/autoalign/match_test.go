// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// T2: the matcher and gates on event lists (design note section 12).

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

const pic = 1.0 / 24

func everywhere(hypothesis, float64, float64) bool { return true }

func run(t testing.TB, a, b Signature, p Params) Result {
	t.Helper()
	res, err := Match(context.Background(), a, b, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pieces) == 0 != (res.Reason != "") {
		t.Fatalf("%d pieces with reason %q", len(res.Pieces), res.Reason)
	}
	for _, v := range res.Pieces {
		checkPiece(t, v)
	}
	return res
}

// checkPiece holds what every proposal must satisfy, whatever produced it.
func checkPiece(t testing.TB, p Piece) {
	t.Helper()
	first, last := p.Pairs[0].A, p.Pairs[len(p.Pairs)-1].A
	if p.Alignment.Range != (timeline.Range{first, last}) || p.Span != [2]float64{first, last} {
		t.Fatalf("range %v is not the hull [%g, %g] of the matched events", p.Alignment.Range, first, last)
	}
	for i := 1; i < len(p.Pairs); i++ {
		if p.Pairs[i].A <= p.Pairs[i-1].A || p.Pairs[i].B <= p.Pairs[i-1].B {
			t.Fatalf("pairs do not increase: %+v %+v", p.Pairs[i-1], p.Pairs[i])
		}
	}
	// The median pair, unless equal rates call for one that keeps the pictures.
	// Elsewhere it moves off the median only when that shows a wrong picture.
	median := p.Alignment
	m := provisional(p.Pairs)
	median.Anchors = [2]float64{m.A, m.B}
	if !p.indexed && p.Alignment.Anchors != median.Anchors && p.ev.selected(median, p.eventPairs(), p.Picture) == nil {
		t.Fatalf("anchor %v is not the median pair %+v", p.Alignment.Anchors, m)
	}
	if _, err := p.Land(p.Alignment.Anchors); err != nil {
		t.Fatalf("proposal fails its own check: %v", err)
	}
	if p.Confidence < 0.5 || p.Confidence > 1 {
		t.Fatalf("confidence %g on a passing piece", p.Confidence)
	}
	covered := length(p.Consistent)
	for _, v := range p.Unverified {
		covered += v.End - v.Start
	}
	// The pictures of the Range, the last one included.
	frames := p.sources[0].Frames
	n, _ := frames.At(last)
	if math.Abs(covered-(frames[n].End-first)) > 1e-4 {
		t.Fatalf("consistent %v and unverified %v do not divide [%g, %g]", p.Consistent, p.Unverified, first, last)
	}
}

func eventTimes(s Signature) []float64 {
	out := make([]float64, len(s.Events))
	for i, e := range s.Events {
		out[i] = e.PTS
	}
	return out
}

// related builds two sides where B's events are f(A's events).
func related(t testing.TB, rateA, rateB media.Rational, seconds float64, a []float64, f func([]float64) []float64) (Signature, Signature) {
	t.Helper()
	sa := signature(t, "a", rateA, seconds, a)
	return sa, signature(t, "b", rateB, seconds*1.2+60, f(eventTimes(sa)))
}

func offsetBy(o float64) func([]float64) []float64 {
	return func(v []float64) []float64 { return shift(v, 1, o) }
}

// one asserts a single proposal of the given kind and offset.
func one(t testing.TB, res Result, kind timeline.Kind, offset float64) Piece {
	t.Helper()
	if len(res.Pieces) != 1 {
		t.Fatalf("%d pieces, reason %q, rejected %v", len(res.Pieces), res.Reason, describe(res.Rejected))
	}
	p := res.Pieces[0]
	if p.Alignment.Kind != kind || math.Abs(p.Offset-offset) > p.Picture {
		t.Fatalf("%v offset %g, want %v %g", p.Alignment.Kind, p.Offset, kind, offset)
	}
	return p
}

func describe(c []Candidate) string {
	s := ""
	for _, v := range c {
		s += fmt.Sprintf("[%.1f-%.1f o=%.3f r=%.5f n=%d", v.Span[0], v.Span[1], v.Offset, v.Ratio, len(v.Pairs))
		for _, g := range v.Gates {
			if !g.Passed {
				s += fmt.Sprintf(" %v(%s)", g.ID, g.Detail)
			}
		}
		s += "]"
	}
	return s
}

func refused(t testing.TB, res Result, gate GateID) {
	t.Helper()
	if len(res.Pieces) != 0 || res.Reason != gate.Message() {
		t.Fatalf("%d pieces, reason %q, want %v %q; rejected %s", len(res.Pieces), res.Reason, gate, gate.Message(), describe(res.Rejected))
	}
}

func TestMatchOffsetAndRatios(t *testing.T) {
	events := randomTimes(1, 5, 600, 6)
	t.Run("pure offset", func(t *testing.T) {
		a, b := related(t, film, film, 620, events, offsetBy(12.5))
		p := one(t, run(t, a, b, DefaultParams()), timeline.TimestampOffset, 12.5)
		if len(p.Pairs) != len(a.Events) || p.Ratio != 1 || p.Alignment.Cadences != [2]float64{} {
			t.Fatalf("%d of %d pairs, ratio %g", len(p.Pairs), len(a.Events), p.Ratio)
		}
	})
	t.Run("retimed pair is ordinal cadence", func(t *testing.T) {
		r := ntsc.Float() / 25
		// Picture n of A is picture n+50 of B.
		a, b := related(t, ntsc, pal, 620, events, func(v []float64) []float64 { return shift(v, r, 2) })
		p := one(t, run(t, a, b, DefaultParams()), timeline.OrdinalCadence, 2)
		if p.Ratio != float64(24000*1)/float64(25*1001) || p.Alignment.Cadences != [2]float64{ntsc.Float(), 25} {
			t.Fatalf("ratio %v cadences %v", p.Ratio, p.Alignment.Cadences)
		}
		if math.Abs(p.Alignment.Speed()-p.Ratio) > 1e-12 {
			t.Fatalf("speed %v", p.Alignment.Speed())
		}
	})
	t.Run("different rates at wall time stay a timestamp offset", func(t *testing.T) {
		// Events on picture starts of both grids: whole seconds are not on the
		// 23.976 grid, so take multiples of 1001 A pictures apart.
		rng := rand.New(rand.NewPCG(4, 4))
		var a []float64
		for n := 24; n < 14000; n += 24 + rng.IntN(240) {
			a = append(a, ptsOf(ntsc, n))
		}
		sa := signature(t, "a", ntsc, 600, a)
		sb := signature(t, "b", pal, 700, shift(a, 1, 8))
		one(t, run(t, sa, sb, DefaultParams()), timeline.TimestampOffset, 8)
	})
}

func TestMatchSubsequence(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	content := randomTimes(2, 1, 720, 5)
	thin := func(v []float64) []float64 {
		var out []float64
		for _, x := range v {
			if rng.Float64() >= 0.2 {
				out = append(out, x)
			}
		}
		for range len(v) / 20 {
			out = append(out, v[0]+rng.Float64()*(v[len(v)-1]-v[0]))
		}
		slices.Sort(out)
		return out
	}
	var shared []float64
	for _, v := range content {
		if v >= 60 && v < 660 {
			shared = append(shared, v-60)
		}
	}
	a := signature(t, "a", film, 720, thin(content))
	b := signature(t, "b", film, 600, thin(shared))
	p := one(t, run(t, a, b, DefaultParams()), timeline.TimestampOffset, -60)
	if p.Span[0] < 60-pic || p.Span[1] > 660 {
		t.Fatalf("range %v reaches outside the shared content", p.Span)
	}
}

func TestMatchJitter(t *testing.T) {
	events := randomTimes(3, 5, 600, 6)
	jitter := func(every int) func([]float64) []float64 {
		return func(v []float64) []float64 {
			out := shift(v, 1, 10)
			for i := 0; i < len(out); i += every {
				out[i] += []float64{-pic, 0, pic}[(i/every+1)%3]
			}
			return out
		}
	}
	a, b := related(t, film, film, 620, events, jitter(10))
	one(t, run(t, a, b, DefaultParams()), timeline.TimestampOffset, 10)

	// Every event a picture off: the offset is found and the residual gate
	// still refuses it.
	a, b = related(t, film, film, 620, events, jitter(1))
	res := run(t, a, b, DefaultParams())
	refused(t, res, G4Residual)
	found := false
	for _, c := range res.Rejected {
		found = found || math.Abs(c.Offset-10) <= pic
	}
	if !found {
		t.Fatalf("offset not recovered: %s", describe(res.Rejected))
	}
}

func TestAssignment(t *testing.T) {
	p := func(times ...float64) []point {
		var out []point
		for _, v := range times {
			out = append(out, point{t: v, tol: 1})
		}
		return out
	}
	same := hypothesis{1, 0}
	check := func(name string, a, b []point, h []hypothesis, want []match) {
		t.Helper()
		got, _ := assign(a, b, h, 2, 0.5, everywhere)
		again, _ := assign(a, b, h, 2, 0.5, everywhere)
		if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, again) {
			t.Errorf("%s: %v then %v, want %v", name, got, again, want)
		}
	}
	// All four pairs are eligible; the chain may not cross or reuse.
	check("strictly increasing and one to one", p(10, 10.5), p(10.02, 10.48), []hypothesis{same},
		[]match{{0, 0, 0}, {1, 1, 0}})
	check("no distance limit", p(1, 50000), p(1, 50000), []hypothesis{same}, []match{{0, 0, 0}, {1, 1, 0}})
	check("fewer switches", p(10, 20, 30), p(10, 20, 30), []hypothesis{same, same},
		[]match{{0, 0, 0}, {1, 1, 0}, {2, 2, 0}})
	check("smaller residual", p(10), p(9.8, 10.1), []hypothesis{same}, []match{{0, 1, 0}})
	check("earlier start in A", p(1, 2), p(5), []hypothesis{{1, 4}, {1, 3}}, []match{{0, 0, 0}})
	// Two pairs do not pay for two switches; three do.
	check("switch penalty", p(10, 20, 30, 40, 50), p(10, 20, 35, 40, 50), []hypothesis{same, {1, 5}},
		[]match{{0, 0, 0}, {1, 1, 0}, {3, 3, 0}, {4, 4, 0}})
}

func TestHypotheses(t *testing.T) {
	// Offsets split between two adjacent bins are one hypothesis.
	var a, b []point
	for i, v := range randomTimes(6, 0, 300, 5) {
		a = append(a, point{t: v, tol: pic})
		b = append(b, point{t: v + 3 + float64(i%2)*0.9*pic, tol: pic})
	}
	var v voter
	near := 0
	h := v.vote(a, b, 1, pic, 0.5, 6, 16)
	for _, x := range h {
		if math.Abs(x.o-3) <= 4*pic {
			near++
		}
	}
	if near != 1 || math.Abs(h[0].o-3) > pic {
		t.Fatalf("hypotheses %v", h)
	}
	// 24 against 23.976 is the same alignment on a short piece and not on a long
	// one, and each piece decides for itself.
	wall, retimed := hypothesis{1, 0}, hypothesis{1000.0 / 1001, 0.03}
	if !equivalent(wall, retimed, 0, 60, pic) || equivalent(wall, retimed, 0, 200, pic) || equivalent(wall, retimed, 3000, 3060, pic) {
		t.Fatal("equivalence is not per interval")
	}
}

// Each piece picks its ratio on its own interval.
func TestRatioChosenPerPiece(t *testing.T) {
	retimed := ntsc.Float() / 24
	for _, c := range []struct {
		seconds float64
		want    float64
	}{{50, 1}, {600, retimed}} {
		times := randomTimes(30, 1, c.seconds, 4)
		a, b := related(t, ntsc, film, c.seconds+20, times, offsetBy(3))
		m, reason := prepare(a, b, DefaultParams())
		if reason != "" {
			t.Fatal(reason)
		}
		pairs := make([]match, len(m.pa))
		for i := range pairs {
			pairs[i] = match{i, i, 0}
		}
		// The chain came from the other ratio's hypothesis.
		h := m.choose(pairs, hypothesis{retimed, 3})
		if h.r != c.want {
			t.Errorf("%g s piece: ratio %v, want %v", c.seconds, h.r, c.want)
		}
	}
}

// A sequence that B holds twice has two equal explanations.
func TestMatchRepeatedSequence(t *testing.T) {
	events := randomTimes(7, 2, 298, 5)
	a := signature(t, "a", film, 300, events)
	b := signature(t, "b", film, 600, append(slices.Clone(events), shift(events, 1, 300)...))
	refused(t, run(t, a, b, DefaultParams()), G6Unique)

	// Both files holding it twice is not ambiguous: offset 0 explains twice as
	// much as any other, which section 7's "at most half" accepts.
	twice := append(slices.Clone(events), shift(events, 1, 300)...)
	a = signature(t, "a", film, 600, twice)
	b = signature(t, "b", film, 600, twice)
	one(t, run(t, a, b, DefaultParams()), timeline.TimestampOffset, 0)
}

// pieces asserts proposals at these offsets, in A order, with disjoint ranges.
func pieces(t testing.TB, res Result, offsets ...float64) []Piece {
	t.Helper()
	if len(res.Pieces) != len(offsets) {
		t.Fatalf("%d pieces, want %d; reason %q, rejected %s", len(res.Pieces), len(offsets), res.Reason, describe(res.Rejected))
	}
	for i, p := range res.Pieces {
		if math.Abs(p.Offset-offsets[i]) > pic {
			t.Fatalf("piece %d offset %g, want %g", i, p.Offset, offsets[i])
		}
		if i > 0 && p.Span[0] <= res.Pieces[i-1].Span[1] {
			t.Fatalf("ranges overlap: %v %v", res.Pieces[i-1].Span, p.Span)
		}
	}
	return res.Pieces
}

func inserted(v []float64, from, before, after float64) []float64 {
	out := make([]float64, len(v))
	for i, x := range v {
		if x < from {
			out[i] = x + before
		} else {
			out[i] = x + after
		}
	}
	return out
}

func why(s []Stretch, w Why) (out []Span) {
	for _, v := range s {
		if v.Why == w {
			out = append(out, v.Span)
		}
	}
	return out
}

func TestMatchEditPieces(t *testing.T) {
	events := randomTimes(8, 2, 600, 5)
	for _, c := range []struct {
		name          string
		before, after float64
	}{{"one second inserted", 4, 5}, {"equal halves at distant offsets", 5, 60}} {
		t.Run(c.name, func(t *testing.T) {
			a, b := related(t, film, film, 600, events, func(v []float64) []float64 { return inserted(v, 300, c.before, c.after) })
			res := run(t, a, b, DefaultParams())
			p := pieces(t, res, c.before, c.after)
			if math.Abs(p[1].EditStep-(c.after-c.before)) > pic || p[0].EditStep != 0 {
				t.Fatalf("edit steps %g %g", p[0].EditStep, p[1].EditStep)
			}
			if len(why(res.Regions, Boundary)) != 1 {
				t.Fatalf("regions %v", res.Regions)
			}
		})
	}
}

// take is two groups of irregular events with an event-free stretch of the given
// length between them, under one offset.
func take(t testing.TB, stretch float64) Result {
	t.Helper()
	first := randomTimes(9, 1, 101, 5)
	second := randomTimes(10, first[len(first)-1]+stretch, first[len(first)-1]+stretch+100, 5)
	second[0] = first[len(first)-1] + stretch
	all := append(slices.Clone(first), second...)
	a, b := related(t, film, film, second[len(second)-1]+5, all, offsetBy(9))
	return run(t, a, b, DefaultParams())
}

func TestMatchLongGaps(t *testing.T) {
	for _, seconds := range []float64{45, 100} {
		res := take(t, seconds)
		p := pieces(t, res, 9)[0]
		quiet := why(p.Unverified, Quiet)
		if len(quiet) != 1 || math.Abs(length(quiet)-seconds) > 1 || len(why(p.Unverified, Hole)) != 0 {
			t.Fatalf("%g s: unverified %v", seconds, p.Unverified)
		}
	}
	for _, seconds := range []float64{150, 180} {
		res := take(t, seconds)
		p := pieces(t, res, 9, 9)
		gap := why(res.Regions, LongGap)
		if len(gap) != 1 || length(gap) < seconds-1 || p[1].Span[0]-p[0].Span[1] < seconds-0.1 || p[1].EditStep != 0 {
			t.Fatalf("%g s: ranges %v %v regions %v", seconds, p[0].Span, p[1].Span, res.Regions)
		}
	}
}

func TestMatchResegmentsOnce(t *testing.T) {
	first := randomTimes(11, 1, 200, 5)
	second := randomTimes(12, 300, 500, 5)
	a, b := related(t, film, film, 520, append(slices.Clone(first), second...), func(v []float64) []float64 {
		out := shift(v, 1, 9)
		for i := range out {
			if v[i] >= 290 {
				out[i] += []float64{-pic, pic}[i%2]
			}
		}
		return out
	})
	res := run(t, a, b, DefaultParams())
	p := pieces(t, res, 9)[0]
	if p.Span[1] > 201 || len(res.Rejected) != 1 || res.Rejected[0].Span[0] < 290 {
		t.Fatalf("range %v, rejected %s", p.Span, describe(res.Rejected))
	}
}

// A coincidence beyond events that contradict the alignment is a piece of its
// own, refused and listed: it neither stretches the Range nor disappears.
func TestMatchIsolatesStrayEndPairs(t *testing.T) {
	events := randomTimes(13, 1, 300, 5)
	a := append(slices.Clone(events), randomTimes(14, 310, 360, 4)...)
	b := append(shift(events, 1, 9), randomTimes(15, 320, 368, 4)...)
	// One coincidence, beyond events that match nothing on either side.
	a, b = append(a, 370), append(b, 379)
	res := run(t, signature(t, "a", film, 400, a), signature(t, "b", film, 400, b), DefaultParams())
	p := pieces(t, res, 9)[0]
	if p.Span[1] > 301 {
		t.Fatalf("range %v reaches the coincidence", p.Span)
	}
	if len(why(res.Regions, Unmatched)) == 0 {
		t.Fatalf("regions %v", res.Regions)
	}
	if !slices.ContainsFunc(res.Rejected, func(c Candidate) bool {
		return len(c.Pairs) == 1 && math.Abs(c.Pairs[0].A-370) < pic
	}) {
		t.Fatalf("the coincidence is not listed: %s", describe(res.Rejected))
	}
}

// windows limits a fully measured signature to the given stretches.
func windows(s Signature, spans ...Span) Signature {
	s.Measured = spans
	s.Events = slices.DeleteFunc(slices.Clone(s.Events), func(e Event) bool { return spanAt(spans, e.PTS, 0) < 0 })
	return s
}

func shiftSpans(s []Span, o float64) []Span { return mapSpans(s, 1, -o) }

func TestMatchCoverage(t *testing.T) {
	seen := []Span{{0, 200}, {300, 400}, {500, 600}}
	a, b := related(t, film, film, 620, randomTimes(16, 2, 600, 5), offsetBy(9))
	a, b = windows(a, seen...), windows(b, shiftSpans(seen, 9)...)
	res := run(t, a, b, DefaultParams())
	p := pieces(t, res, 9)[0]
	holes := why(p.Unverified, Hole)
	if len(holes) != 2 || math.Abs(length(holes)-200) > 1 || len(why(p.Unverified, Quiet)) != 0 {
		t.Fatalf("unverified %v", p.Unverified)
	}
	for _, v := range p.Consistent {
		if len(intersect([]Span{v}, []Span{{200, 300}, {400, 500}})) != 0 {
			t.Fatalf("consistent %v covers a hole", v)
		}
	}

	// Pictures that played and were not measured are not holes: they count
	// against the clean gate.
	refused(t, run(t, lossy(a), b, DefaultParams()), G8Clean)

	unresolved := a
	unresolved.Unresolved = 1000
	refused(t, run(t, unresolved, b, DefaultParams()), G8Clean)
	incomplete := a
	incomplete.Source.IncompleteTiming = true
	refused(t, run(t, incomplete, b, DefaultParams()), G8Clean)
}

// lossy loses four percent of the scanned pictures, all through the file.
func lossy(s Signature) Signature {
	var lost []Span
	for at := 2.0; at < s.Source.End; at += 5 {
		lost = append(lost, Span{at, at + 0.2})
	}
	s.Lost = intersect(lost, s.Measured)
	s.Measured = subtract(s.Measured, s.Lost)
	s.Events = slices.DeleteFunc(slices.Clone(s.Events), func(e Event) bool { return spanAt(s.Lost, e.PTS, 0) >= 0 })
	return s
}

func TestContinuityBreaksAtLongLossOnly(t *testing.T) {
	s := Signature{Measured: []Span{{0, 10}, {10.5, 20}, {25, 30}}, Lost: []Span{{10, 10.5}, {20, 25}}}
	got := s.continuous(DefaultParams().Detect)
	if fmt.Sprint(got) != "[{0 20} {25 30}]" {
		t.Fatalf("continuous %v", got)
	}
}

// Spacing across unmeasured time is unknown, so it cannot make evenly spaced
// events look irregular.
func TestSpreadIgnoresGapsAcrossHoles(t *testing.T) {
	var events []float64
	for _, start := range []float64{0, 500, 900} {
		for i := range 8 {
			events = append(events, start+float64(i)*4+1)
		}
	}
	seen := []Span{{0, 40}, {500, 540}, {900, 940}}
	if cv, n := gapCVWithin(events, events, seen, seen); cv != 0 || n != 21 {
		t.Fatalf("cv %g over %d gaps", cv, n)
	}
	a, b := related(t, film, film, 960, events, offsetBy(9))
	a, b = windows(a, seen...), windows(b, shiftSpans(seen, 9)...)
	res := run(t, a, b, DefaultParams())
	if len(res.Pieces) != 0 {
		t.Fatalf("metronome in three windows proposed: %+v", res.Pieces[0].Candidate)
	}
}

// judged runs the gates on exactly these matched pairs, bypassing the search,
// so that pairs the search would leave out reach the envelope.
func judged(t testing.TB, rateA, rateB media.Rational, r float64, a, b []float64) Candidate {
	t.Helper()
	side := func(id string, rate media.Rational, v []float64) Signature {
		end := v[len(v)-1] + 10
		s := Signature{ID: id, Rate: rate, Source: blank(t, id, rate, int(end*rate.Float())).Source, Measured: []Span{{0, end}}}
		for _, x := range v {
			// Snap rounding noise only; real deviations stay off the grid.
			if n, ok := s.Source.Frames.At(s.Source.ObservedStart(x)); ok && math.Abs(s.Source.Frames[n].Start-x) <= frameSnap {
				x = s.Source.Frames[n].Start
			}
			s.Events = append(s.Events, Event{PTS: x, Kind: Cut})
		}
		return s
	}
	m, reason := prepare(side("a", rateA, a), side("b", rateB, b), DefaultParams())
	if reason != "" {
		t.Fatal(reason)
	}
	matches := make([]match, len(a))
	for i := range matches {
		matches[i] = match{i, i, 0}
	}
	times, others := m.times(matches)
	offset, _ := fit(times, others, r)
	c, err := m.judge(context.Background(), matches, hypothesis{r, offset})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func failed(c Candidate) []GateID {
	var out []GateID
	for _, g := range c.Gates {
		if !g.Passed && !g.Skipped {
			out = append(out, g.ID)
		}
	}
	return out
}

// pictures24 are irregular picture-exact times on the 24 fps grid.
func pictures24(seed uint64, seconds float64) []float64 {
	var out []float64
	for _, v := range randomTimes(seed, 2, seconds, 5) {
		out = append(out, math.Round(v*24)/24)
	}
	return slices.Compact(out)
}

// drifted is a B side whose timestamps run at 1+d: picture n of A is picture
// n+k of B.
func drifted(t testing.TB, events []float64, rate media.Rational, k int, d float64) Signature {
	t.Helper()
	n := int((events[len(events)-1]+30)*rate.Float()) + k
	starts := make([]float64, n)
	for i := range starts {
		starts[i] = ptsOf(rate, i) * (1 + d)
	}
	tl, err := timeline.New(starts, ptsOf(rate, n)*(1+d))
	if err != nil {
		t.Fatal(err)
	}
	s := Signature{ID: "b", Rate: rate, Source: timeline.Source{Frames: tl, End: tl[n-1].End, FPS: rate.Float()}, Measured: []Span{{0, tl[n-1].End}}}
	for _, v := range events {
		s.Events = append(s.Events, Event{PTS: starts[int(math.Round(v*24))+k], Kind: Cut})
	}
	return s
}

func TestEnvelopeTimestamp(t *testing.T) {
	const ppm = 200e-6
	short := pictures24(17, 160)
	a := signature(t, "a", film, short[len(short)-1]+30, short)
	p := one(t, run(t, a, drifted(t, eventTimes(a), film, 120, ppm), DefaultParams()), timeline.TimestampOffset, 5.02)
	if math.Abs(p.DriftPPM-200) > 40 || p.DriftErrorPPM <= 0 {
		t.Fatalf("drift estimate %g ± %g ppm", p.DriftPPM, p.DriftErrorPPM)
	}
	if first, last := a.Events[0].PTS, a.Events[len(a.Events)-1].PTS; p.Span != [2]float64{first, last} {
		t.Fatalf("range %v, matched hull [%g, %g]", p.Span, first, last)
	}

	long := pictures24(17, 600)
	a = signature(t, "a", film, long[len(long)-1]+30, long)
	b := drifted(t, eventTimes(a), film, 120, ppm)
	c := judged(t, film, film, 1, eventTimes(a), eventTimes(b))
	if f := failed(c); len(f) == 0 || f[0] != G4Residual {
		t.Fatalf("600 s hull: failed %v", f)
	}
	// The search may only propose stretches that stay inside the envelope.
	for _, p := range run(t, a, b, DefaultParams()).Pieces {
		if (p.Span[1]-p.Span[0])*ppm > 2*pic {
			t.Fatalf("proposed %v s of %g drift", p.Span, ppm)
		}
	}

	if res := run(t, a, drifted(t, eventTimes(a), film, 120, 0.002), DefaultParams()); len(res.Pieces) != 0 {
		t.Fatalf("0.2%% drift proposed: %+v", res.Pieces[0].Candidate)
	}
}

func TestEnvelopeExcursions(t *testing.T) {
	a := pictures24(18, 300)
	n := len(a)
	excursion := func(f func(i int) float64) Candidate {
		b := shift(a, 1, 10)
		for i := range b {
			b[i] += f(i) * pic
		}
		return judged(t, film, film, 1, a, b)
	}
	if c := excursion(func(int) float64 { return 0 }); len(failed(c)) != 0 {
		t.Fatalf("clean pairs failed: %s", describe([]Candidate{c}))
	}
	// Symmetric about the middle, so a fitted slope would show nothing.
	smooth := excursion(func(i int) float64 { return 1.6 * math.Exp(-math.Pow(float64(i-n/2)/float64(n/6), 2)) })
	if !slices.Contains(failed(smooth), G4Residual) || !slices.Contains(failed(smooth), G9Stable) {
		t.Fatalf("smooth excursion: %v", failed(smooth))
	}
	for _, size := range []float64{1.5, 0.7} {
		c := excursion(func(i int) float64 {
			if i >= 3 && i < 8 {
				return size
			}
			return 0
		})
		want := G9Stable
		if size > 1 {
			want = G4Residual
		}
		if f := failed(c); len(f) == 0 || f[0] != want {
			t.Fatalf("local excursion of %g pictures: failed %v", size, f)
		}
	}
}

func TestEnvelopeOrdinal(t *testing.T) {
	r := ntsc.Float() / 25
	events := randomTimes(19, 2, 300, 5)
	a := signature(t, "a", ntsc, 320, events)
	b := shift(eventTimes(a), r, 2)
	if c := judged(t, ntsc, pal, r, eventTimes(a), b); len(failed(c)) != 0 {
		t.Fatalf("clean retimed pairs: %s", describe([]Candidate{c}))
	}
	b[4] += 0.7 / ntsc.Float()
	c := judged(t, ntsc, pal, r, eventTimes(a), b)
	if f := failed(c); len(f) == 0 || f[0] != G9Stable {
		t.Fatalf("0.7 picture residual on a cadence assertion: failed %v", f)
	}
	// The same 200 ppm drift that a timestamp offset tolerates over 160 s.
	drift := shift(eventTimes(a), r*(1+200e-6), 2)
	res := run(t, a, signature(t, "b", pal, 400, drift), DefaultParams())
	if len(res.Pieces) != 0 {
		t.Fatalf("drifting cadence proposed: %+v", res.Pieces[0].Candidate)
	}
}

func TestAnchorOrder(t *testing.T) {
	events := pictures24(20, 300)
	a := signature(t, "a", film, 320, events)
	b := shift(eventTimes(a), 1, 10)
	// The first pair sits one picture low and another one picture high: both are
	// inside the envelope of the median anchor, but not of the first pair's.
	b[0] -= pic
	b[7] += pic
	res := run(t, a, signature(t, "b", film, 330, b), DefaultParams())
	p := pieces(t, res, 10)[0]
	median := p.Pairs[(len(p.Pairs)-1)/2]
	if p.Alignment.Anchors != [2]float64{median.A, median.B} {
		t.Fatalf("provisional anchor %v, median pair %v", p.Alignment.Anchors, median)
	}
	last := p.Pairs[len(p.Pairs)-1]
	if got, fellBack := p.LandingAnchor(last.A + 3); fellBack != nil || got.Alignment.Anchors != [2]float64{last.A, last.B} {
		t.Fatalf("near the end: %v fell back %v", got.Alignment.Anchors, fellBack)
	}
	// At one rate a pair a picture off the others is not an anchor at all.
	if got, fellBack := p.LandingAnchor(0); fellBack != nil || got.Alignment.Anchors != [2]float64{p.Pairs[1].A, p.Pairs[1].B} {
		t.Fatalf("near the start: %v fell back %v", got.Alignment.Anchors, fellBack)
	}
	landed := p.Alignment.Anchors
	landed[1] += 2 * pic
	before := p.Alignment
	if _, err := p.Land(landed); err == nil || p.Alignment != before {
		t.Fatal("anchors that landed off the envelope must be refused without changing the piece")
	}
}

// At different rates the nearest pair is tried, and when the envelope fails
// against it the provisional anchor is used and reported.
func TestAnchorFallsBackAtMixedRates(t *testing.T) {
	var events []float64 // Whole seconds are on both grids.
	for _, v := range pictures24(20, 300) {
		events = append(events, math.Round(v))
	}
	a := signature(t, "a", film, 320, events)
	b := shift(eventTimes(a), 1, 10)
	b[0] -= .04
	b[7] += .04
	p := pieces(t, run(t, a, signature(t, "b", pal, 330, b), DefaultParams()), 10)[0]
	if got, fellBack := p.LandingAnchor(0); fellBack == nil || got.Alignment.Anchors != p.Alignment.Anchors {
		t.Fatalf("near the start: %v fell back %v", got.Alignment.Anchors, fellBack)
	}
}

func TestGateTable(t *testing.T) {
	events := randomTimes(21, 2, 300, 5)
	pair := func(t *testing.T, a []float64, f func([]float64) []float64) (Signature, Signature) {
		return related(t, film, film, 320, a, f)
	}
	t.Run("G1", func(t *testing.T) {
		a, b := pair(t, events[:7], offsetBy(9))
		refused(t, run(t, a, b, DefaultParams()), G1Events)
	})
	t.Run("G2", func(t *testing.T) {
		a := signature(t, "a", film, 320, events[:12])
		b := signature(t, "b", film, 320, append(shift(events[:5], 1, 9), randomTimes(22, 150, 300, 14)...))
		refused(t, run(t, a, b, DefaultParams()), G2Matches)
	})
	t.Run("G3", func(t *testing.T) {
		a := append(slices.Clone(events), randomTimes(23, 2, 300, 3.5)...)
		b := append(shift(events, 1, 9), randomTimes(24, 11, 309, 3.5)...)
		slices.Sort(a)
		slices.Sort(b)
		refused(t, run(t, signature(t, "a", film, 320, a), signature(t, "b", film, 320, b), DefaultParams()), G3Inliers)
	})
	t.Run("G4", func(t *testing.T) {
		c := judged(t, film, film, 1, pictures24(25, 300), func() []float64 {
			b := shift(pictures24(25, 300), 1, 10)
			for i := range b {
				b[i] += []float64{-pic, 0, pic}[i%3]
			}
			return b
		}())
		if f := failed(c); len(f) == 0 || f[0] != G4Residual || c.Confidence >= 0.5 {
			t.Fatalf("failed %v confidence %g", f, c.Confidence)
		}
	})
	t.Run("G5 span", func(t *testing.T) {
		a, b := pair(t, randomTimes(26, 2, 50, 2), offsetBy(9))
		refused(t, run(t, a, b, DefaultParams()), G5Spread)
	})
	t.Run("G5 spacing", func(t *testing.T) {
		var even []float64
		for i, at := 0, 2.0; at < 300; i++ {
			even = append(even, at)
			at += []float64{5, 7}[i%2]
		}
		a, b := pair(t, even, offsetBy(9))
		refused(t, run(t, a, b, DefaultParams()), G5Spread)
	})
	t.Run("G6", func(t *testing.T) {
		a := signature(t, "a", film, 300, events)
		b := signature(t, "b", film, 640, append(shift(events, 1, 9), shift(events, 1, 320)...))
		refused(t, run(t, a, b, DefaultParams()), G6Unique)
	})
	t.Run("G7", func(t *testing.T) {
		// A real match beats chance by far; raise the bar to see the refusal.
		p := DefaultParams()
		p.Gates.MinOverNull = 1000
		a, b := pair(t, events, offsetBy(9))
		refused(t, run(t, a, b, p), G7Null)
	})
	t.Run("G8", func(t *testing.T) {
		a, b := pair(t, events, offsetBy(9))
		refused(t, run(t, lossy(a), b, DefaultParams()), G8Clean)
		a.Flicker = []Span{{0, 0.4 * a.Source.End}}
		refused(t, run(t, a, b, DefaultParams()), G8Clean)
	})
	t.Run("G9", func(t *testing.T) {
		a := pictures24(27, 300)
		b := shift(a, 1, 10)
		for i := 3; i < 8; i++ {
			b[i] += 0.7 * pic
		}
		if f := failed(judged(t, film, film, 1, a, b)); len(f) == 0 || f[0] != G9Stable {
			t.Fatalf("failed %v", f)
		}
	})
	t.Run("G10", func(t *testing.T) {
		// B pictures without events sit off their grid: the matched events are
		// exact, but the cadence cannot be asserted over the range.
		r := ntsc.Float() / 25
		a := signature(t, "a", ntsc, 320, events)
		b := signature(t, "b", pal, 400, shift(eventTimes(a), r, 2))
		b.Source.Frames = slices.Clone(b.Source.Frames)
		for n := 110; n < len(b.Source.Frames); n += 100 {
			if slices.Contains(eventTimes(b), b.Source.Frames[n].Start) {
				continue
			}
			b.Source.Frames[n].Start += 0.3 / 25
			b.Source.Frames[n-1].End += 0.3 / 25
		}
		refused(t, run(t, a, b, DefaultParams()), G10Valid)
	})
}

func TestConfidenceMargins(t *testing.T) {
	if lowerMargin(8, 8) != 0.5 || lowerMargin(100, 8) != 1 || upperMargin(0.4, 0.4) != 0.5 || upperMargin(0, 0.4) != 1 || upperMargin(0.8, 0.4) != 0.25 {
		t.Fatal("margins")
	}
	if gate(G1Events, false, 0.5, "").Margin >= 0.5 || gate(G1Events, true, 0.4999999, "").Margin != 0.5 {
		t.Fatal("a margin must agree with its verdict")
	}
}

// A metronome shuffles to itself, so chance does as well as the alignment.
func TestNull(t *testing.T) {
	var even []float64
	for i := range 40 {
		even = append(even, float64(i)*5+2)
	}
	a, b := related(t, film, film, 220, even, offsetBy(9))
	m, reason := prepare(a, b, DefaultParams())
	if reason != "" {
		t.Fatal(reason)
	}
	h := hypothesis{1, 9}
	chance := func(m *matcher) (score, best float64, err error) {
		t0, t1 := m.pa[0].t, m.pa[len(m.pa)-1].t
		a, b := m.eligiblePoints(m.pa, h, t0, t1)
		score = weigh(a, b, h, 0.5, m.covered)
		best, err = m.null(context.Background(), a, b, h, t0, t1, score)
		return score, best, err
	}
	score, best, err := chance(m)
	if err != nil || best != score {
		t.Fatalf("null %g score %g err %v", best, score, err)
	}
	a, b = related(t, film, film, 320, randomTimes(28, 2, 300, 5), offsetBy(9))
	m, _ = prepare(a, b, DefaultParams())
	score, first, _ := chance(m)
	_, again, _ := chance(m)
	if first != again || first <= 0 || 2*first > score {
		t.Fatalf("null %g then %g, score %g", first, again, score)
	}
}

func TestMatchIsDeterministicAndCancels(t *testing.T) {
	a, b := related(t, film, film, 600, randomTimes(29, 2, 600, 5), func(v []float64) []float64 { return inserted(v, 300, 4, 9) })
	first, second := run(t, a, b, DefaultParams()), run(t, a, b, DefaultParams())
	if !reflect.DeepEqual(first.Pieces, second.Pieces) || !reflect.DeepEqual(first.Regions, second.Regions) {
		t.Fatal("two runs differ")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Match(ctx, a, b, DefaultParams()); err == nil {
		t.Fatal("canceled search returned a result")
	}
	bad := DefaultParams()
	bad.Gates.MinMatches = 0
	if _, err := Match(context.Background(), a, b, bad); err == nil {
		t.Fatal("a disabled gate was accepted")
	}
}

// Rule of three: no false proposal in 1000 trials bounds the rate only to about
// 0.3 %, on synthetic event lists, and says nothing about real releases.
func TestUnrelatedPairs1000NoProposalBoundsRateToAbout0Point3Percent(t *testing.T) {
	trials := 1000
	if testing.Short() {
		trials = 100
	}
	for i := range trials {
		seed := uint64(1000 + 2*i)
		mean := 4.0 + float64(i%5)*2
		if i%20 == 0 {
			mean = 1.5 // Dense enough that chance offsets collect support.
		}
		a := signature(t, "a", film, 620, randomTimes(seed, 2, 600, mean))
		rate := []media.Rational{film, pal, ntsc}[i%3]
		b := signature(t, "b", rate, 620, randomTimes(seed+1, 2, 600, mean))
		if res := run(t, a, b, DefaultParams()); len(res.Pieces) != 0 {
			t.Fatalf("trial %d proposed %+v", i, res.Pieces[0].Candidate)
		}
	}
}
