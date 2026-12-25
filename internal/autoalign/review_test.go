// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// Regression tests for the cross-family review of the first version (PR 92).
// Each one once produced a wrong proposal, a false Consistent label or a panic.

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

// reviewMovie is the reviewer's fixture: 420 s of irregular cuts.
func reviewMovie() movie { return makeMovie(31, 420, irregular) }

func second(n int) int { return n * 24 }

// mapped is the B picture the piece's alignment shows for A picture m.
func mapped(res Result, p Piece, m int) (int, bool) {
	sources := [2]timeline.Source{res.A.Source, res.B.Source}
	got, ok := p.Alignment.Target(sources, res.A.Source.Frames[m].Start)
	if !ok {
		return 0, false
	}
	n, ok := res.B.Source.Frames.At(got)
	return n, ok
}

func inside(spans []Span, t float64) bool {
	return spanAt(spans, t, 0) >= 0 && spanAt(spans, t+1e-4, 0) >= 0
}

// checkTruth fails when an A picture inside a Range (or only inside Consistent
// time) is shown against anything but the true B picture.
func checkTruth(t *testing.T, res Result, verifiedOnly bool, truth func(m int) (int, bool)) {
	t.Helper()
	for _, p := range res.Pieces {
		for m, f := range res.A.Source.Frames {
			if !p.Alignment.Range.Contains(f.Start) || verifiedOnly && !inside(p.Consistent, f.Start) {
				continue
			}
			want, exists := truth(m)
			got, ok := mapped(res, p, m)
			if !exists || !ok || got != want {
				t.Fatalf("A picture %d (%.3f s) in range %v maps to B %d (ok %v), truth %d (exists %v), consistent %v",
					m, f.Start, p.Span, got, ok, want, exists, inside(p.Consistent, f.Start))
			}
		}
	}
}

// Finding 1: B is one second off between 140 and 160 s.
func TestReviewOffsetExcursionIsNotBridged(t *testing.T) {
	m := reviewMovie()
	a := version{movie: m, rate: film}.whole(t, "A")
	b := blank(t, "B", film, len(a.Source.Frames))
	b.play(0, len(b.Source.Frames), 1, func(n int) look {
		if n >= second(140) && n < second(160) {
			n -= 24
		}
		return m.at(ptsOf(film, n) + 1e-7)
	})
	res := suggest(t, a, b)
	checkTruth(t, res, false, func(n int) (int, bool) {
		switch {
		case n >= second(139) && n < second(159):
			return n + 24, true
		case n >= second(159) && n < second(160):
			return 0, false
		}
		return n, true
	})
	if len(res.Pieces) == 0 {
		t.Log("refused:", res.Reason)
	}
}

// Finding 2: a one-picture slip at 60 fps is under half a 24 fps picture, but an
// ordinal cadence asserts picture identity.
func TestReviewOrdinalPictureSlip(t *testing.T) {
	m := reviewMovie()
	a := version{movie: m, rate: film}.whole(t, "A")
	b := blank(t, "B", media.Rational{Num: 60, Den: 1}, len(a.Source.Frames))
	b.play(0, len(b.Source.Frames), 1, func(n int) look {
		if n >= second(140) && n < second(160) {
			n--
		}
		return m.at(ptsOf(film, n) + 1e-7)
	})
	res := suggest(t, a, b)
	checkTruth(t, res, false, func(n int) (int, bool) {
		if n >= second(140)-1 && n < second(160)-1 {
			return n + 1, true
		}
		return n, true
	})
}

// measuredPictures are the frame indices a side has a sample for.
func measuredPictures(s Side) map[int]bool {
	out := map[int]bool{}
	for _, v := range s.Samples {
		if n, ok := s.resolve(v.PTS); ok {
			out[n] = true
		}
	}
	return out
}

// Finding 3: verification must follow the applied anchor, not the fitted offset.
func TestReviewVerifiedFollowsAppliedAlignment(t *testing.T) {
	m := reviewMovie()
	a, b := version{movie: m, rate: film}.whole(t, "A"), version{movie: m, rate: film}.whole(t, "B")
	sig := Detect(a, DefaultParams())
	anchor := int(math.Round(sig.Events[(len(sig.Events)-1)/2].PTS * 24))
	b.Source.Frames = slices.Clone(b.Source.Frames)
	b.Source.Frames[anchor].Start -= .01
	b.Source.Frames[anchor-1].End -= .01
	b.Samples[anchor].PTS -= .01
	lost := b.Source.Frames[second(50)].Start
	b.Samples = slices.DeleteFunc(b.Samples, func(s Sample) bool { return s.PTS == lost })
	res := suggest(t, a, b)
	if len(res.Pieces) == 0 {
		t.Fatalf("one picture of 10 ms jitter refused the pair: %q %s", res.Reason, describe(res.Rejected))
	}
	seen := measuredPictures(b)
	checkVerifiedMeasured := func(p Piece) {
		t.Helper()
		for k, f := range a.Source.Frames {
			if n, ok := mapped(res, p, k); inside(p.Consistent, f.Start) && (!ok || !seen[n]) {
				t.Fatalf("consistent A=%.6f maps to unmeasured B picture %d", f.Start, n)
			}
		}
	}
	for _, p := range res.Pieces {
		checkVerifiedMeasured(p)
		// The same holds for whatever anchor the user lands on.
		for _, at := range []float64{0, 100, 200, 300, 420} {
			landed, _ := p.LandingAnchor(at)
			checkVerifiedMeasured(landed)
		}
		lostLabel := false
		for _, v := range p.Unverified {
			lostLabel = lostLabel || v.Why.String() == "lost" && v.Start < 50.1 && v.End > 49.9
		}
		if p.Alignment.Range.Contains(50) && !lostLabel {
			t.Fatalf("the lost picture at 50 s is not labelled as lost: %v", p.Unverified)
		}
	}
}

// Finding 4: single-picture visits sample every level and no transition.
func TestReviewSeamsAreNotVerified(t *testing.T) {
	m := reviewMovie()
	a, b := version{movie: m, rate: film}.whole(t, "A"), version{movie: m, rate: film}.whole(t, "B")
	for i := second(140); i < second(160); i++ {
		b.Samples[i].Gen = uint64(i + 2)
		b.Samples[i].Luma = shade(255-float64(i%2)*215, 0)
	}
	slices.Reverse(b.Samples)
	res := suggest(t, a, b)
	labelled := false
	for _, p := range res.Pieces {
		labelled = labelled || len(why(p.Unverified, Seam)) > 0
		for k := second(140) + 1; k < second(160); k++ {
			if inside(p.Consistent, a.Source.Frames[k].Start) {
				t.Fatalf("A picture %d consistent without any observed transition on B", k)
			}
		}
	}
	if len(res.Pieces) > 0 && !labelled {
		t.Fatal("the unobserved transitions are not labelled")
	}
}

// Finding 5: G8 counts loss over the projected overlap, not the whole hull.
func TestReviewLossIsMeasuredOverTheOverlap(t *testing.T) {
	m := reviewMovie()
	a := version{movie: m, rate: film}.whole(t, "A")
	b := blank(t, "B", film, len(a.Source.Frames))
	for i, w := range [][2]int{{0, 65}, {180, 230}, {350, 420}} {
		b.play(second(w[0]), second(w[1]), uint64(i+1), version{movie: m, rate: film}.picture)
	}
	a.Samples = slices.DeleteFunc(a.Samples, func(s Sample) bool { return s.PTS >= 9 && s.PTS < 14 })
	res := suggest(t, a, b)
	for _, p := range res.Pieces {
		if p.Span[0] < 9 && p.Span[1] > 14 {
			t.Fatalf("2.8 %% loss in the overlap passed: %v %+v", p.Span, p.Gates)
		}
	}
	found := false
	for _, c := range res.Rejected {
		for _, g := range c.Gates {
			found = found || g.ID == G8Clean && !g.Passed && c.Span[0] < 9
		}
	}
	if !found {
		t.Fatalf("no G8 refusal of the lossy hull: %q %s", res.Reason, describe(res.Rejected))
	}
}

// Unresolved measurements have no position: they are judged once per file, not
// added to every piece.
func TestReviewUnresolvedIsNotChargedPerPiece(t *testing.T) {
	a, b := related(t, film, film, 600, randomTimes(8, 2, 600, 5), func(v []float64) []float64 { return inserted(v, 300, 4, 5) })
	// 1.4 % of the file's pictures, and 2.8 % of either piece's.
	a.Unresolved = 200
	pieces(t, run(t, a, b, DefaultParams()), 4, 5)
}

// Finding 6: two observations of one picture that disagree must not be settled
// by delivery order.
func TestReviewConflictingDuplicates(t *testing.T) {
	m := reviewMovie()
	a, b := version{movie: m, rate: film}.whole(t, "A"), version{movie: m, rate: film}.whole(t, "B")
	for _, e := range Detect(a, DefaultParams()).Events {
		n := int(math.Round(e.PTS * 24))
		original := b.Samples[n]
		b.Samples[n].Luma = b.Samples[n-1].Luma
		b.Samples = append(b.Samples, original)
	}
	first := suggest(t, a, b)
	for _, p := range first.Pieces {
		if math.Abs(p.Offset) > 1e-9 {
			t.Fatalf("offset %g from conflicting samples", p.Offset)
		}
	}
	slices.Reverse(b.Samples)
	assertSameResult(t, first, suggest(t, a, b))
}

func assertSameResult(t *testing.T, x, y Result) {
	t.Helper()
	candidates := func(r Result) (out []Candidate) {
		for _, p := range r.Pieces {
			out = append(out, p.Candidate)
		}
		return append(out, r.Rejected...)
	}
	if x.Reason != y.Reason || !reflect.DeepEqual(candidates(x), candidates(y)) || !reflect.DeepEqual(x.A.Events, y.A.Events) || !reflect.DeepEqual(x.B.Events, y.B.Events) || !reflect.DeepEqual(x.Regions, y.Regions) {
		t.Fatalf("results differ: %q %s / %q %s", x.Reason, describe(candidates(x)), y.Reason, describe(candidates(y)))
	}
	for i := range x.Pieces {
		if !reflect.DeepEqual(x.Pieces[i].Consistent, y.Pieces[i].Consistent) || !reflect.DeepEqual(x.Pieces[i].Unverified, y.Pieces[i].Unverified) {
			t.Fatal("coverage differs")
		}
	}
}

// Delivery order carries no information: identical and conflicting duplicates,
// several generations and lost pictures, in any order.
func TestSampleOrderDoesNotMatter(t *testing.T) {
	m := makeMovie(61, 300, irregular)
	v := version{movie: m, rate: film}
	a := v.whole(t, "A")
	b := v.side(t, "B")
	n := len(b.Source.Frames)
	b.play(0, n, 1, v.picture)
	b.play(second(40), second(90), 2, v.picture)
	for i := 100; i < n; i += 997 {
		extra := b.Samples[i]
		b.Samples = append(b.Samples, extra)
		extra.Luma[0] += 30
		b.Samples = append(b.Samples, extra)
	}
	b.Lost = []float64{b.Source.Frames[50].Start, b.Source.Frames[60].Start}
	for _, e := range Detect(a, DefaultParams()).Events {
		k := int(math.Round(e.PTS * 24))
		extra := b.Samples[k]
		extra.Luma = b.Samples[k-1].Luma
		b.Samples = append(b.Samples, extra)
	}
	want := suggest(t, a, b)
	rng := rand.New(rand.NewPCG(9, 9))
	for range 8 {
		rng.Shuffle(len(a.Samples), func(i, j int) { a.Samples[i], a.Samples[j] = a.Samples[j], a.Samples[i] })
		rng.Shuffle(len(b.Samples), func(i, j int) { b.Samples[i], b.Samples[j] = b.Samples[j], b.Samples[i] })
		slices.Reverse(b.Lost)
		assertSameResult(t, want, suggest(t, a, b))
	}
}

// Finding 7: large exact rationals must neither overflow nor panic.
func TestReviewRationalOverflow(t *testing.T) {
	rateA := media.Rational{Num: 23 * (1 << 25), Den: 1 << 25}
	rateB := media.Rational{Num: 25 * (1 << 35), Den: 1 << 35}
	a := signature(t, "A", rateA, 420, randomTimes(31, 2, 414, 5))
	b := signature(t, "B", rateB, 110, randomTimes(13, 2, 104, 5))
	run(t, a, b, DefaultParams())
	m, reason := prepare(a, b, DefaultParams())
	if reason != "" || len(m.ratios) != 2 || math.Abs(m.ratios[1]-23.0/25) > 1e-15 {
		t.Fatalf("ratios %v reason %q", m.ratios, reason)
	}
}

// Ruling 4: matched pairs are never dropped without appearing somewhere.
func TestReviewNoPairIsDroppedSilently(t *testing.T) {
	// Ten matched pairs, each pair of neighbours separated by four events per
	// side that correspond to nothing.
	rng := rand.New(rand.NewPCG(4, 40))
	var a, b, planted []float64
	at := 2.0
	for range 10 {
		planted = append(planted, at)
		a, b = append(a, at), append(b, at)
		x, y := at, at
		for range 4 {
			x, y = x+0.5+rng.Float64()*2, y+0.5+rng.Float64()*2
			a, b = append(a, x), append(b, y)
		}
		at = math.Max(x, y) + 0.5 + rng.Float64()*5
	}
	res := run(t, signature(t, "a", film, at, a), signature(t, "b", film, at, b), DefaultParams())
	var pairs []Pair
	for _, p := range res.Pieces {
		pairs = append(pairs, p.Pairs...)
	}
	for _, c := range res.Rejected {
		pairs = append(pairs, c.Pairs...)
	}
	for _, want := range planted {
		if !slices.ContainsFunc(pairs, func(p Pair) bool { return math.Abs(p.A-want) < pic && p.A == p.B }) {
			t.Errorf("the match at %.3f s is nowhere in the result: %s", want, describe(res.Rejected))
		}
	}
}

// Ruling 5: a gap counts only with transitions observed on both sides. Inside
// each of B's visits the events are evenly spaced; only A's playback across B's
// holes makes the spacing look irregular.
func TestReviewGapsNeedBothSides(t *testing.T) {
	a, b := related(t, film, film, 305, []float64{4, 6, 8, 24, 26, 28, 120, 122, 124, 225, 227, 229}, offsetBy(0))
	b = windows(b, Span{3, 9}, Span{23, 29}, Span{119, 125}, Span{224, 230})
	res := run(t, a, b, DefaultParams())
	judged := false
	for _, c := range res.Rejected {
		for _, g := range c.Gates {
			if g.ID == G5Spread {
				judged = true
				if g.Passed {
					t.Fatalf("spacing judged across B's holes: %s", g.Detail)
				}
			}
		}
	}
	if !judged || len(res.Pieces) != 0 {
		t.Fatalf("judged %v, %d pieces", judged, len(res.Pieces))
	}
}

// Ruling 6: an event outside the projected coverage is not eligible, in the
// assignment as in the null search.
func TestReviewAssignmentStaysInCoverage(t *testing.T) {
	a, b := related(t, film, film, 620, randomTimes(16, 2, 600, 5), offsetBy(9))
	b.Measured = []Span{{0, 200}, {300, b.Source.End}}
	for _, p := range run(t, a, b, DefaultParams()).Pieces {
		for _, v := range p.Pairs {
			if v.B > 200.1 && v.B < 299.9 {
				t.Fatalf("matched B event %g in unscanned time", v.B)
			}
		}
	}
}

// Ruling 11: a change on most pictures raises the local median to its own level.
func TestReviewDenseStrobe(t *testing.T) {
	m := makeMovie(31, 240, irregular)
	strobed := func(from, to, hold int) (Side, Side) {
		a := version{movie: m, rate: film}.whole(t, "A")
		b := blank(t, "B", film, len(a.Source.Frames))
		b.play(0, len(b.Source.Frames), 1, func(n int) look {
			if n >= second(from) && n < second(to) {
				return shade(float64(n/hold%2)*200+25, 0)
			}
			return m.at(ptsOf(film, n) + 1e-7)
		})
		return a, b
	}
	for _, hold := range []int{1, 2} {
		a, b := strobed(80, 160, hold)
		res := suggest(t, a, b)
		if length(res.B.Flicker) < 79 || len(res.Pieces) != 0 || res.Reason != G8Clean.Message() {
			t.Fatalf("hold %d: flicker %v, %d pieces, reason %q", hold, res.B.Flicker, len(res.Pieces), res.Reason)
		}
	}
	// Under the flicker limit it must at least never be consistent.
	a, b := strobed(80, 120, 1)
	res := suggest(t, a, b)
	if length(res.B.Flicker) < 39 {
		t.Fatalf("flicker %v", res.B.Flicker)
	}
	for _, p := range res.Pieces {
		if v := clip(p.Consistent, 80.1, 119.9); len(v) != 0 {
			t.Fatalf("strobe consistent: %v", v)
		}
	}
}

func FuzzRatesNeverPanic(f *testing.F) {
	f.Add(int64(24), int64(1), int64(25), int64(1), 0.0)
	f.Add(int64(23<<25), int64(1<<25), int64(25<<35), int64(1<<35), 0.0)
	f.Add(int64(math.MaxInt64), int64(1), int64(1), int64(math.MaxInt64), 1e300)
	f.Add(int64(math.MaxInt64), int64(math.MaxInt64-1), int64(math.MaxInt64-2), int64(math.MaxInt64-3), -5.0)
	f.Add(int64(0), int64(0), int64(-1), int64(-1), math.Inf(1))
	f.Add(int64(1), int64(1), int64(1000), int64(1), math.NaN())
	a := signature(f, "a", film, 320, randomTimes(21, 2, 300, 5))
	b := signature(f, "b", film, 340, shift(eventTimes(a), 1, 9))
	f.Fuzz(func(t *testing.T, an, ad, bn, bd int64, stray float64) {
		x, y := a, b
		x.Rate, y.Rate = media.Rational{Num: an, Den: ad}, media.Rational{Num: bn, Den: bd}
		y.Events = append(slices.Clone(b.Events), Event{PTS: stray, Kind: Cut})
		if _, err := Match(context.Background(), x, y, DefaultParams()); err != nil {
			t.Fatal(err)
		}
	})
}

// Degenerate input: random timelines, timestamps, rates and coverage.
func TestDegenerateInputNeverPanics(t *testing.T) {
	odd := []float64{0, -1, 1, 1e-12, 5, 1e9, 1e300, -1e300, math.NaN(), math.Inf(1), math.Inf(-1)}
	rates := []int64{-1, 0, 1, 24, 1000, 1001, math.MaxInt64}
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 77))
		value := func() float64 {
			if rng.IntN(3) == 0 {
				return odd[rng.IntN(len(odd))]
			}
			return rng.Float64() * 50
		}
		side := func() Side {
			s := Side{Rate: media.Rational{Num: rates[rng.IntN(len(rates))], Den: rates[rng.IntN(len(rates))]}, Unresolved: rng.IntN(3)}
			if rng.IntN(2) == 0 {
				s.Rate = film
			}
			var tl timeline.Timeline
			at := value()
			for range rng.IntN(400) {
				step := 1.0 / 24
				if rng.IntN(100) == 0 {
					step = value()
				}
				tl = append(tl, timeline.Frame{Start: at, End: at + step})
				at += step
			}
			s.Source = timeline.Source{Frames: tl, IncompleteTiming: rng.IntN(10) == 0}
			for range rng.IntN(600) {
				v := Sample{PTS: value(), Gen: uint64(rng.IntN(4)), Luma: shade(float64(rng.IntN(256)), 0)}
				if len(tl) > 0 && rng.IntN(5) != 0 {
					v.PTS = tl[rng.IntN(len(tl))].Start
				}
				s.Samples = append(s.Samples, v)
			}
			for range rng.IntN(5) {
				s.Lost = append(s.Lost, value())
			}
			return s
		}
		res, err := Suggest(context.Background(), side(), side(), DefaultParams())
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Pieces) != 0 {
			t.Fatalf("seed %d: noise proposed %v", seed, res.Pieces[0].Span)
		}
	}
}

// The split rule on contrary events: what splits and what is only strays.
func TestContraryEventsSplit(t *testing.T) {
	a, b := related(t, film, film, 620, randomTimes(16, 2, 600, 5), offsetBy(0))
	m, reason := prepare(a, b, DefaultParams())
	if reason != "" {
		t.Fatal(reason)
	}
	for _, c := range []struct {
		name    string
		a, b    []float64
		bridged bool
	}{
		{"none", nil, nil, true},
		{"one shifted event", []float64{10}, []float64{11}, true},
		{"two shifted alike", []float64{10, 14}, []float64{11, 15}, false},
		{"unrelated", []float64{10, 14, 21}, []float64{12, 17, 22.5}, true},
		{"many on both sides", []float64{10, 14, 21, 30}, []float64{12, 19, 22.5, 33}, false},
		{"four on one side", []float64{10, 14, 21, 30}, nil, true},
		{"five on one side", []float64{10, 14, 21, 30, 32}, nil, false},
	} {
		if got := m.bridged(hypothesis{1, 0}, c.a, c.b); got != c.bridged {
			t.Errorf("%s: bridged %v", c.name, got)
		}
	}
}

// Too few strays to split still keep their stretch from being consistent.
func TestContradictedStretchIsNotVerified(t *testing.T) {
	a, b := related(t, film, film, 620, randomTimes(16, 2, 600, 5), offsetBy(0))
	k := len(b.Events) / 2
	at := b.Events[k].PTS
	b.Events = slices.Clone(b.Events)
	b.Events[k].PTS += 12 * pic
	p := pieces(t, run(t, a, b, DefaultParams()), 0)[0]
	if inside(p.Consistent, at) || len(why(p.Unverified, Contradicted)) == 0 || Contradicted.String() != "contradicted" {
		t.Fatalf("event moved at %.3f: unverified %v", at, p.Unverified)
	}
}

// Each thing that refuses a file as a whole says so.
func TestUnusableInputIsRefused(t *testing.T) {
	a, b := related(t, film, film, 620, randomTimes(16, 2, 600, 5), offsetBy(0))
	refuses := func(reason string, change func(s *Signature)) {
		t.Helper()
		x := a
		x.Events = slices.Clone(a.Events)
		x.Source.Frames = slices.Clone(a.Source.Frames)
		change(&x)
		if res := run(t, x, b, DefaultParams()); res.Reason != reason {
			t.Errorf("reason %q, want %q", res.Reason, reason)
		}
	}
	refuses("unusable picture rate", func(s *Signature) { s.Rate = media.Rational{Num: 2000, Den: 1} })
	refuses("unusable picture rate", func(s *Signature) { s.Rate = media.Rational{Num: 1, Den: 2} })
	refuses("unusable packet index", func(s *Signature) { s.Source.Frames[7].Start = math.NaN() })
	refuses("unusable packet index", func(s *Signature) { s.Source.Frames[7] = s.Source.Frames[3] })
	refuses(tooWide, func(s *Signature) { s.Events = append(s.Events, Event{PTS: 1e9, Kind: Cut}) })
}

func TestConflictingPicturesAreCounted(t *testing.T) {
	s := stream(t, film, repeat(48, shade(80, 0)))
	other := s.Samples[10]
	other.Luma = shade(90, 0)
	broken := s.Samples[20]
	broken.Luma[0] = float32(math.NaN())
	s.Samples[20] = broken
	s.Samples = append(s.Samples, other)
	sig := Detect(s, DefaultParams())
	if sig.Conflicts != 1 || sig.Unresolved != 1 || spanAt(sig.Lost, ptsOf(film, 10), 0) < 0 || spanAt(sig.Lost, ptsOf(film, 20), 0) < 0 {
		t.Fatalf("conflicts %d, unresolved %d, lost %v", sig.Conflicts, sig.Unresolved, sig.Lost)
	}
}

// muxed is a side with millisecond packet timestamps, as Matroska writes them,
// showing the movie from picture skip on. A rebased trim keeps the source's
// rounding; the other kind rounds the trimmed file's own times.
func muxed(t testing.TB, m movie, id string, r media.Rational, skip int, rebased bool) Side {
	t.Helper()
	ms := func(k int) float64 { return math.Round(ptsOf(r, k)*1000) / 1000 }
	n := int(m.length*r.Float()) - skip
	starts := make([]float64, n+1)
	for k := range starts {
		starts[k] = ms(k)
		if rebased {
			starts[k] = math.Round((ms(k+skip)-ms(skip))*1000) / 1000
		}
	}
	tl, err := timeline.New(starts[:n], starts[n])
	if err != nil {
		t.Fatal(err)
	}
	s := Side{ID: id, Rate: r, Source: timeline.Source{Frames: tl, End: starts[n], FPS: r.Float()}}
	s.play(0, n, 1, func(k int) look { return m.at(ptsOf(r, k+skip) + 1e-7) })
	return s
}

// Rereview 1: millisecond rounding puts matched pairs on either side of a
// picture boundary. Whichever anchor is applied, a consistent picture is the right
// one.
func TestReviewMuxRoundedTrims(t *testing.T) {
	for _, rate := range []media.Rational{ntsc, film, pal} {
		t.Run(fmt.Sprint(rate.Num, "-", rate.Den), func(t *testing.T) {
			t.Parallel()
			for seed := range uint64(6) {
				m := makeMovie(31+seed, 420, irregular)
				a := muxed(t, m, "A", rate, 0, false)
				for i, skip := range []int{1, 2, 3, 7, 11, 15} {
					res := suggest(t, a, muxed(t, m, "B", rate, skip, (int(seed)+i)%2 == 1))
					if len(res.Pieces) == 0 {
						t.Fatalf("seed %d trim %d: %q", seed, skip, res.Reason)
					}
					for _, p := range res.Pieces {
						right := func(q Piece, what string) {
							t.Helper()
							for n, f := range a.Source.Frames {
								if !inside(q.Consistent, f.Start) {
									continue
								}
								if got, ok := mapped(res, q, n); !ok || got != n-skip {
									t.Fatalf("seed %d trim %d, %s anchor %v: consistent A picture %d shows B %d, truth %d", seed, skip, what, q.Alignment.Anchors, n, got, n-skip)
								}
							}
						}
						right(p, "provisional")
						tried := map[float64]bool{}
						for _, pair := range p.Pairs {
							shift := math.Round((pair.B - pair.A) * 1e6)
							if tried[shift] {
								continue
							}
							tried[shift] = true
							if q, err := p.Land([2]float64{pair.A, pair.B}); err == nil {
								right(q, "landed")
							}
							q, _ := p.LandingAnchor(pair.A)
							right(q, "chosen landing")
						}
					}
				}
			}
		})
	}
}

// At different rates there is no constant picture offset to keep. The envelope
// on the applied anchor holds every consistent picture within one slower-grid
// picture (and the millisecond rounding) of the truth.
func TestReviewMuxRoundedMixedRates(t *testing.T) {
	proposed := 0
	for _, rates := range [][2]media.Rational{{ntsc, film}, {ntsc, pal}, {film, pal}, {pal, ntsc}} {
		for seed := range uint64(8) {
			m := makeMovie(31+seed, 420, irregular)
			a := muxed(t, m, "A", rates[0], 0, false)
			const skip = 7
			b := muxed(t, m, "B", rates[1], skip, false)
			res := suggest(t, a, b)
			for _, p := range res.Pieces {
				proposed++
				if p.Alignment.Kind != timeline.TimestampOffset {
					continue
				}
				slack := p.Picture + .002
				for n, f := range a.Source.Frames {
					if !inside(p.Consistent, f.Start) {
						continue
					}
					got, ok := mapped(res, p, n)
					// The wall time of A's picture, as B's own times have it.
					want := ptsOf(rates[0], n) - ptsOf(rates[1], skip)
					if !ok || got < 0 || b.Source.Frames[got].Start > want+slack || b.Source.Frames[got].End < want-slack {
						t.Fatalf("%v seed %d: consistent A %.3f shows B picture %d, content time %.3f", rates, seed, f.Start, got, want)
					}
				}
			}
		}
	}
	if proposed == 0 {
		t.Fatal("nothing proposed at all")
	}
}

// layouts are n pictures of equal mean, each with its own half of the blocks
// bright.
func layouts(seed uint64, n int) []look {
	rng := rand.New(rand.NewPCG(seed, 5))
	out := make([]look, n)
	for i := range out {
		for k, at := range rng.Perm(Blocks) {
			out[i][at] = 30
			if k < Blocks/2 {
				out[i][at] = 210
			}
		}
	}
	return out
}

// chase is the reviewer's pattern: one bright run of blocks stepping round.
func chase(period int) []look {
	out := make([]look, period)
	width := 120 / period
	for i := range out {
		out[i] = shade(30, 0)
		for k := i * width; k < (i+1)*width; k++ {
			out[i][k] = 210
		}
	}
	return out
}

// A packet index no anchor can follow: two pictures whose times are moved
// apart too far for one time offset to suit both.
func TestUnfollowablePicturesAreUnverified(t *testing.T) {
	m := reviewMovie()
	a, b := version{movie: m, rate: film}.whole(t, "A"), version{movie: m, rate: film}.whole(t, "B")
	b.Source.Frames = slices.Clone(b.Source.Frames)
	for n, d := range map[int]float64{second(100) + 7: .025, second(200) + 7: -.025} {
		b.Source.Frames[n].Start += d
		b.Source.Frames[n-1].End += d
		b.Samples[n].PTS += d
	}
	res := suggest(t, a, b)
	if len(res.Pieces) != 1 {
		t.Fatalf("%q %s", res.Reason, describe(res.Rejected))
	}
	p := res.Pieces[0]
	if len(why(p.Unverified, OtherPicture)) == 0 || OtherPicture.String() != "another picture" {
		t.Fatalf("unverified %v", p.Unverified)
	}
	for n, f := range a.Source.Frames {
		if got, ok := mapped(res, p, n); inside(p.Consistent, f.Start) && (!ok || got != n) {
			t.Fatalf("consistent A picture %d shows B %d", n, got)
		}
	}
}

// Rereview 2: strong strobes of periods 2 to 12, and ones that never repeat, are
// flicker.
func TestReviewDenseCycles(t *testing.T) {
	const still, strobe = 240, 240
	cases := map[string]func(n int) look{}
	for period := 2; period <= 12; period++ {
		random, run := layouts(uint64(period), period), chase(period)
		cases[fmt.Sprintf("layouts period %d", period)] = func(n int) look { return random[n%period] }
		cases[fmt.Sprintf("chase period %d", period)] = func(n int) look { return run[n%period] }
	}
	never := layouts(99, strobe)
	cases["layouts that never repeat"] = func(n int) look { return never[n] }
	held := layouts(98, strobe)
	cases["layouts held two pictures"] = func(n int) look { return held[n/2] }
	rng := rand.New(rand.NewPCG(8, 8))
	levels := make([]look, strobe)
	for i := range levels {
		levels[i] = shade(20+rng.Float64()*210, 0)
	}
	cases["random levels"] = func(n int) look { return levels[n] }
	for name, picture := range cases {
		var pictures []look
		pictures = append(pictures, repeat(still, shade(90, 3))...)
		for n := range strobe {
			pictures = append(pictures, picture(n))
		}
		pictures = append(pictures, repeat(still, shade(90, 3))...)
		sig := Detect(stream(t, film, pictures), DefaultParams())
		if got := length(intersect(sig.Flicker, []Span{{10, 20}})); got < 9.5 {
			t.Errorf("%s: %.1f of 10 s flagged: %v", name, got, sig.Flicker)
		}
	}
	// A single repeated picture is not a strobe.
	sig := Detect(stream(t, film, repeat(720, layouts(1, 1)[0])), DefaultParams())
	if len(sig.Flicker) != 0 {
		t.Errorf("period 1: %v", sig.Flicker)
	}
}

// texture is a smooth picture moved dx, dy blocks: its features are several
// blocks wide, as block means of real pictures are.
func texture(dx, dy float64) look {
	var v look
	for k := range v {
		var sum float64
		for i := range 4 {
			for j := range 4 {
				x, y := float64(k%16)+(float64(i)+.5)/4-dx, float64(k/16)+(float64(j)+.5)/4-dy
				sum += 128 + 50*math.Sin(2*math.Pi*x/13+1) + 40*math.Sin(2*math.Pi*(x/29+y/17)) + 25*math.Sin(2*math.Pi*y/11+2)
			}
		}
		v[k] = float32(sum / 16)
	}
	return v
}

// Rereview 2: pans, shake and fast objects are motion, not flicker.
func TestReviewMotionIsNotFlicker(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 3))
	cases := map[string]func(n int) look{
		"white texture one block a picture": func(n int) look { return pan(720)[n] },
		"shake":                             func(int) look { return texture(rng.Float64()*.6-.3, rng.Float64()*.6-.3) },
		"vertical pan":                      func(n int) look { return texture(0, float64(n)*.8) },
		"object crossing": func(n int) look {
			v := texture(0, 0)
			for k := range v {
				if x := float64(k % 16); math.Abs(x-math.Mod(float64(n)*.9, 22)+3) < 3 && k/16 > 1 && k/16 < 7 {
					v[k] = 240
				}
			}
			return v
		},
	}
	for _, speed := range []float64{.1, .25, .5, 1, 1.5, 2} {
		cases[fmt.Sprintf("pan %g blocks a picture", speed)] = func(n int) look { return texture(float64(n)*speed, 0) }
		cases[fmt.Sprintf("diagonal pan %g", speed)] = func(n int) look { return texture(float64(n)*speed, float64(n)*speed/3) }
	}
	for name, picture := range cases {
		pictures := make([]look, 720)
		for n := range pictures {
			pictures[n] = picture(n)
		}
		if sig := Detect(stream(t, film, pictures), DefaultParams()); len(sig.Flicker) != 0 {
			t.Errorf("%s flagged: %v", name, sig.Flicker)
		}
	}
}

// Rereview 3: flicker is a share of time. The strobing block runs at 8 pictures
// a second between pieces at 24.
func TestReviewFlickerIsMeasuredInTime(t *testing.T) {
	var starts []float64
	for i := range 420 * 24 {
		if i < 80*24 || i >= 180*24 || i%3 == 0 {
			starts = append(starts, float64(i)/24)
		}
	}
	tl, err := timeline.New(starts, 420)
	if err != nil {
		t.Fatal(err)
	}
	cuts := append(randomTimes(31, 2, 77, 3), randomTimes(100, 182, 250, 3)...)
	side := func(id string) Signature {
		s := Signature{ID: id, Source: timeline.Source{Frames: tl, End: 420, FPS: 24}, Rate: film, Measured: []Span{{0, 420}}}
		for _, v := range cuts {
			s.Events = append(s.Events, Event{PTS: math.Round(v*24) / 24, Kind: Cut})
		}
		return s
	}
	a, b := side("a"), side("b")
	b.Flicker = []Span{{80, 180}}
	for _, p := range run(t, a, b, DefaultParams()).Pieces {
		if p.Span[0] < 80 && p.Span[1] > 180 {
			t.Fatalf("flicker over 40 %% of the piece's time passed: %+v", p.Gates)
		}
	}
	// A half of the refused piece may pass on its retry, so the share across the
	// strobe is read directly: 100 s of the 246 s from the first cut to the last,
	// though only 19 % of the pictures.
	m, reason := prepare(a, b, DefaultParams())
	if reason != "" {
		t.Fatal(reason)
	}
	first, last := a.Events[0].PTS, a.Events[len(a.Events)-1].PTS
	aligned := m.alignment(hypothesis{1, 0}, Pair{A: first, B: first}, [2]float64{first, last})
	if _, flicker := m.ev.unclean(aligned, first, last); math.Abs(flicker-100/(last-first)) > .005 {
		t.Fatalf("flicker share %.3f, %.3f of the time is strobing", flicker, 100/(last-first))
	}
}

// The last matched picture is in the Range and so in one of the two lists.
func TestReviewLastPictureIsCovered(t *testing.T) {
	a, b := related(t, film, film, 420, randomTimes(31, 2, 415, 5), offsetBy(0))
	p := run(t, a, b, DefaultParams()).Pieces[0]
	if last := p.Span[1]; !inside(p.Consistent, last) && !slices.ContainsFunc(p.Unverified, func(v Stretch) bool { return v.Start <= last && v.End > last }) {
		t.Fatalf("picture at %g is in the Range and in neither list", last)
	}
}

const tooWide = "offset search over the histogram limit"

// The histogram limit is on its width: where the timestamps start does not
// count, event tolerances do, and hitting it is reported as such.
func TestReviewHistogramLimit(t *testing.T) {
	a, b := related(t, film, film, 420, randomTimes(31, 2, 415, 5), offsetBy(0))
	moved := func(s Signature, o float64) Signature {
		s.Events, s.Source.Frames = slices.Clone(s.Events), slices.Clone(s.Source.Frames)
		for i := range s.Events {
			s.Events[i].PTS += o
		}
		for i := range s.Source.Frames {
			s.Source.Frames[i].Start += o
			s.Source.Frames[i].End += o
		}
		s.Source.Start += o
		s.Source.End += o
		s.Measured = shiftSpans(s.Measured, o)
		return s
	}
	for _, o := range []float64{44000, 1e6} {
		if res := run(t, moved(a, o), moved(b, o), DefaultParams()); len(res.Pieces) != 1 {
			t.Errorf("origin %g: %q", o, res.Reason)
		}
	}
	wide := a
	wide.Events = append(slices.Clone(a.Events), Event{PTS: 80, Kind: Gradual, Tolerance: 1e8})
	if res := run(t, wide, b, DefaultParams()); res.Reason != tooWide {
		t.Errorf("reason %q", res.Reason)
	}
}

// matchedPictures fails unless, at every landmark, the B picture the mapping
// selects starts within one slower-grid picture of the B time matched there.
func matchedPictures(t *testing.T, res Result, p Piece, what string) {
	t.Helper()
	for _, v := range p.Pairs {
		n, ok := res.A.Source.Frames.At(res.A.Source.ObservedStart(v.A))
		got, mappedOK := mapped(res, p, n)
		if !ok || !mappedOK || math.Abs(res.B.Source.Frames[got].Start-v.B) > p.Picture+frameSnap {
			t.Fatalf("%s anchor %v: the cut at A %.6f / B %.6f shows B %.6f", what, p.Alignment.Anchors, v.A, v.B, res.B.Source.Frames[got].Start)
		}
	}
}

// landings applies matchedPictures, and check, to the provisional anchor and to
// every landing that is accepted.
func landings(t *testing.T, res Result, p Piece, what string, check func(q Piece, what string)) {
	t.Helper()
	all := func(q Piece, how string) {
		t.Helper()
		matchedPictures(t, res, q, what+" "+how)
		if check != nil {
			check(q, what+" "+how)
		}
	}
	all(p, "provisional")
	tried := map[float64]bool{}
	for _, v := range p.Pairs {
		shift := math.Round((v.B - v.A) * 1e6)
		if tried[shift] {
			continue
		}
		tried[shift] = true
		if q, err := p.Land([2]float64{v.A, v.B}); err == nil {
			all(q, "landed")
		}
		q, _ := p.LandingAnchor(v.A)
		all(q, "chosen landing")
	}
}

// Rereview 3: the residual envelope bounds the calculated time, not the picture
// playback then selects, so a landing could show a matched cut two B pictures
// early. Every cut here starts a 25 fps picture just before a 23.976 one, except
// one that falls a whole B picture before the A picture that shows it.
func TestReviewMixedRateLandingAtACut(t *testing.T) {
	m := reviewMovie()
	fa := ntsc.Float()
	odd := 1
	for i := range m.shots {
		if math.Abs(m.shots[i].at-47.86) < math.Abs(m.shots[odd].at-47.86) {
			odd = i
		}
	}
	for i := 1; i < len(m.shots); i++ {
		low, high := 0.0, .003
		if i == odd {
			low, high = .039, .042
		}
		k := int(math.Round(m.shots[i].at * 25))
		for ; ; k++ {
			at := float64(k) / 25
			if wait := math.Ceil(at*fa-1e-9)/fa - at; wait >= low && wait <= high {
				m.shots[i].at = at - 1e-9
				break
			}
		}
	}
	res := suggest(t, version{movie: m, rate: ntsc}.whole(t, "A"), version{movie: m, rate: pal}.whole(t, "B"))
	if len(res.Pieces) != 1 {
		t.Fatalf("%q %s", res.Reason, describe(res.Rejected))
	}
	p := res.Pieces[0]
	at := slices.IndexFunc(p.Pairs, func(v Pair) bool { return math.Abs(v.A-m.shots[odd].at) < .1 })
	if at < 0 {
		t.Fatalf("the odd cut at %.3f is not matched", m.shots[odd].at)
	}
	v := p.Pairs[at]
	if _, err := p.Land([2]float64{v.A, v.B}); err == nil {
		t.Errorf("landing on the odd cut %v is accepted", v)
	}
	landings(t, res, p, "odd cut", nil)
}

// Rereview 3: at any phase of the two grids, exact or millisecond-rounded, every
// accepted anchor shows every matched cut within one slower-grid picture.
func TestReviewMixedRateLandings(t *testing.T) {
	for _, rates := range [][2]media.Rational{{ntsc, film}, {ntsc, pal}, {film, pal}, {film, ntsc}, {pal, ntsc}, {pal, film}} {
		t.Run(fmt.Sprint(rates[0].Num, "-", rates[0].Den, " ", rates[1].Num, "-", rates[1].Den), func(t *testing.T) {
			t.Parallel()
			proposed := 0
			for i := range 8 {
				m := makeMovie(31+uint64(i), 420, irregular)
				// The B side starts at a different phase each time.
				start := 7*ptsOf(rates[1], 1) + float64(i)*.0053
				sides := map[string][2]Side{
					"exact": {
						version{movie: m, rate: rates[0]}.whole(t, "A"),
						version{movie: m, rate: rates[1], start: start}.whole(t, "B"),
					},
					"rounded": {
						muxed(t, m, "A", rates[0], 0, false),
						muxed(t, m, "B", rates[1], 1+3*i, i%2 == 1),
					},
				}
				begins := map[string]float64{"exact": start, "rounded": ptsOf(rates[1], 1+3*i)}
				for kind, s := range sides {
					res := suggest(t, s[0], s[1])
					for _, p := range res.Pieces {
						if p.Alignment.Kind != timeline.TimestampOffset {
							continue
						}
						proposed++
						slack := p.Picture + .002
						landings(t, res, p, fmt.Sprint(kind, " ", i), func(q Piece, what string) {
							for n, f := range res.A.Source.Frames {
								if !inside(q.Consistent, f.Start) {
									continue
								}
								got, ok := mapped(res, q, n)
								want := f.Start - begins[kind]
								if !ok || res.B.Source.Frames[got].Start > want+slack || res.B.Source.Frames[got].End < want-slack {
									t.Fatalf("%s: consistent A %.3f shows B %.3f, content time %.3f", what, f.Start, res.B.Source.Frames[got].Start, want)
								}
							}
						})
					}
				}
			}
			if proposed == 0 {
				t.Fatal("nothing proposed at all")
			}
			t.Logf("%d pieces checked", proposed)
		})
	}
}

// typicalCut is the median strength of the cuts of a plain synthetic movie.
func typicalCut(t *testing.T, side Side) float64 {
	t.Helper()
	var v []float64
	for _, e := range Detect(side, DefaultParams()).Events {
		if e.Kind == Cut {
			v = append(v, e.Strength)
		}
	}
	slices.Sort(v)
	return v[len(v)/2]
}

// plant is the side with an ordinary cut at picture p: from there on, for two
// seconds, every block differs from what was there by size, the same way up in
// every picture.
func plant(side Side, p int, size float64) Side {
	side.Samples = slices.Clone(side.Samples)
	first := side.Samples[p].Luma
	for n := p; n < min(p+48, len(side.Samples)); n++ {
		for k := range first {
			if first[k] < 128 {
				side.Samples[n].Luma[k] += float32(size)
			} else {
				side.Samples[n].Luma[k] -= float32(size)
			}
		}
	}
	return side
}

// lamps are four lamps in quadrature, the reviewer's
// chasing stage lights: each quarter of the picture at its own brightness.
func lamps(n, k int) float64 {
	return math.Max(0, math.Cos(2*math.Pi*float64(n)/8+math.Pi*float64(k%16/4)/2+.22))
}

// Rereview 3: Consistent is only claimed where an ordinary cut would have been
// found, whatever the pictures are doing there.
func TestReviewConsistentOnlyWhereACutWouldShow(t *testing.T) {
	during := func(n int) bool { return n >= 4522 && n < 4740 }
	replaced := func(f func(n, k int) float64) func(int, int, look) look {
		return func(n, _ int, v look) look {
			if !during(n) {
				return v
			}
			for k := range v {
				v[k] = float32(f(n, k))
			}
			return v
		}
	}
	onAlternateShots := func(amp float64) func(int, int, look) look {
		return func(n, shot int, v look) look {
			if shot%2 == 1 {
				for k := range v {
					v[k] = float32(math.Min(255, float64(v[k])+amp*lamps(n, k)))
				}
			}
			return v
		}
	}
	disjoint := func(period int) func(int, int, look) look {
		return replaced(func(n, k int) float64 {
			if k/24 == n%period {
				return 84
			}
			return 30
		})
	}
	noise := rand.New(rand.NewPCG(12, 12))
	for name, c := range map[string]struct {
		seed    uint64
		picture func(n, shot int, v look) look
		hidden  bool // Some of the altered time must lose the claim.
		label   Why  // And be given this reason, when not Hole.
	}{
		"four lamps":                 {31, replaced(func(n, k int) float64 { return 45 + 200*lamps(n, k) }), true, Busy},
		"faint lamps on every shot":  {95, onAlternateShots(20), false, Hole},
		"weaker lamps on every shot": {95, onAlternateShots(28), true, Hole},
		"five disjoint sets":         {31, disjoint(5), false, Hole},
		"six disjoint sets":          {31, disjoint(6), false, Hole},
		"noise":                      {31, replaced(func(int, int) float64 { return 40 + noise.Float64()*170 }), true, Hole},
		"very fast pan":              {31, replaced(func(n, k int) float64 { return float64(texture(float64(n)*2, 0)[k]) }), true, Busy},
	} {
		t.Run(name, func(t *testing.T) {
			m := makeMovie(c.seed, 420, irregular)
			a := version{movie: m, rate: film}.whole(t, "A")
			size := typicalCut(t, a)
			b := blank(t, "B", film, len(a.Source.Frames))
			b.play(0, len(b.Source.Frames), 1, func(n int) look {
				x := ptsOf(film, n) + 1e-7
				shot := 0
				for shot+1 < len(m.shots) && m.shots[shot+1].at <= x {
					shot++
				}
				return c.picture(n, shot, m.at(x))
			})
			res := suggest(t, a, b)
			altered, unclaimed, planted, missed := 0, 0, 0, 0
			for n, f := range a.Source.Frames {
				if b.Samples[n].Luma == a.Samples[n].Luma {
					continue
				}
				altered++
				claimed := slices.ContainsFunc(res.Pieces, func(p Piece) bool { return inside(p.Consistent, f.Start) })
				if !claimed {
					unclaimed++
					continue
				}
				if altered%37 != 0 {
					continue
				}
				found := func(s Side) bool {
					sig := Detect(plant(s, n, size), DefaultParams())
					return slices.ContainsFunc(sig.Events, func(e Event) bool { return math.Abs(e.PTS-f.Start) <= 2.5/24 })
				}
				// A cut the plain film would not show either says nothing about
				// what was done to the picture.
				if !found(a) {
					continue
				}
				planted++
				if !found(b) {
					missed++
				}
			}
			t.Logf("altered %.1f s, not Consistent %.1f s, pieces %d %q; planted %d cuts in Consistent time, missed %d",
				float64(altered)/24, float64(unclaimed)/24, len(res.Pieces), res.Reason, planted, missed)
			if missed > 0 {
				t.Errorf("%d of %d cuts planted in Consistent time were not found", missed, planted)
			}
			if c.label != Hole && !slices.ContainsFunc(res.Pieces, func(p Piece) bool { return len(why(p.Unverified, c.label)) > 0 }) {
				t.Errorf("nothing is labelled %s", c.label)
			}
			if c.hidden && unclaimed == 0 {
				t.Error("nothing lost the claim")
			}
		})
	}
}

// Rereview 3: fast motion costs a label, never a refusal, and slow motion costs
// nothing. The shares are logged for tuning.
func TestReviewFastMotionCostsALabel(t *testing.T) {
	m := reviewMovie()
	lo, hi := ptsOf(film, 4522), ptsOf(film, 4762)
	rng := rand.New(rand.NewPCG(3, 3))
	white := pan(720)
	for _, c := range []struct {
		name  string
		quiet bool // Too slow to hide a cut.
		f     func(n int) look
	}{
		{"pan 0.1 blocks a picture", true, func(n int) look { return texture(float64(n)*.1, 0) }},
		{"pan 0.25", true, func(n int) look { return texture(float64(n)*.25, 0) }},
		{"pan 0.5", true, func(n int) look { return texture(float64(n)*.5, 0) }},
		{"pan 1", false, func(n int) look { return texture(float64(n), 0) }},
		{"pan 2", false, func(n int) look { return texture(float64(n)*2, 0) }},
		{"diagonal pan 0.25", true, func(n int) look { return texture(float64(n)*.25, float64(n)*.25) }},
		{"diagonal pan 0.5", false, func(n int) look { return texture(float64(n)*.5, float64(n)*.5) }},
		{"vertical pan 0.8", false, func(n int) look { return texture(0, float64(n)*.8) }},
		{"slight shake", true, func(int) look { return texture(rng.Float64()*.6-.3, rng.Float64()*.6-.3) }},
		{"hard shake", false, func(int) look { return texture(rng.Float64()*2-1, rng.Float64()*2-1) }},
		{"white texture pan 1", true, func(n int) look { return white[n%720] }},
		{"object crossing", false, func(n int) look {
			v := texture(0, 0)
			for k := range v {
				if x := float64(k % 16); math.Abs(x-math.Mod(float64(n)*.9, 22)+3) < 3 && k/16 > 1 && k/16 < 7 {
					v[k] = 240
				}
			}
			return v
		}},
	} {
		s := blank(t, "a", film, int(m.length*film.Float()))
		s.play(0, len(s.Source.Frames), 1, func(n int) look {
			if x := ptsOf(film, n); x >= lo && x < hi {
				return c.f(n)
			}
			return m.at(ptsOf(film, n) + 1e-7)
		})
		sig := Detect(s, DefaultParams())
		in := []Span{{lo, hi}}
		busy := 100 * length(intersect(sig.Busy, in)) / (hi - lo)
		flicker := 100 * length(intersect(sig.Flicker, in)) / (hi - lo)
		t.Logf("%-26s busy %3.0f%%, flicker %3.0f%%", c.name, busy, flicker)
		// Where the window is half still and half moving the bar jumps, for a
		// few pictures.
		if c.quiet && busy > 2 {
			t.Errorf("%s: %.0f%% busy: %v", c.name, busy, sig.Busy)
		}
	}
}
