// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// Tests for scoped alignments (ADR 0004): Range edges, both causes of "no
// matching frame", the hold at the nearest Range endpoint, range-scoped
// validation, the residual envelope, and the Range gate in the budget, pair
// health and repair.

const scopeNTSC = 24000.0 / 1001

// uniform is an indexed source of n pictures at fps starting at origin.
func uniform(t *testing.T, fps, origin float64, n int) Source {
	t.Helper()
	tl := budgetGrid(t, fps, origin, n)
	return Source{Frames: tl, Start: origin, End: tl[len(tl)-1].End, FPS: fps}
}

// scopedPair is a same-cadence scoped alignment between two 200-picture sources:
// A pictures 40..120 map to B pictures 10..90 (B is trimmed by 30 pictures).
func scopedPair(t *testing.T) (FrameAlignment, [2]Source) {
	t.Helper()
	s := [2]Source{uniform(t, 24, 0, 200), uniform(t, 24, 0, 200)}
	a := FrameAlignment{FPS: 24, Anchors: [2]float64{40.0 / 24, 10.0 / 24}, Range: Range{40.0 / 24, 120.0 / 24}}
	return a, s
}

func TestRangeContainsIsClosedWithFrameStartTolerance(t *testing.T) {
	r := Range{10, 20}
	for p, want := range map[float64]bool{
		10: true, 20: true, 15: true,
		10 - .001: true, 20 + .001: true, // Within the 1.1 ms frame-start tolerance.
		10 - .0012: false, 20 + .0012: false, 9: false, 21: false,
		math.NaN(): false, math.Inf(1): false,
	} {
		if got := r.Contains(p); got != want {
			t.Errorf("Contains(%v) = %v", p, got)
		}
	}
	var whole Range
	if !whole.Whole() || !whole.Contains(-5) || !whole.Contains(1e9) {
		t.Fatal("the zero Range is the whole file")
	}
	if (Range{0, 1}).Whole() {
		t.Fatal("[0,1] is scoped")
	}
}

func TestRangeValidation(t *testing.T) {
	for _, r := range []Range{{2, 1}, {math.NaN(), 1}, {0, math.Inf(1)}} {
		if err := (FrameAlignment{FPS: 24, Range: r}).Validate([2]Source{}); err == nil {
			t.Errorf("range %v accepted", r)
		}
	}
	if err := (FrameAlignment{Kind: Kind(9), FPS: 24}).Validate([2]Source{}); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

// Inside the Range the mapping is what it always was; the first and last matched
// pictures are both inside; one picture beyond either is "no matching frame".
func TestScopedTargetAndMatchesAtTheEdges(t *testing.T) {
	a, s := scopedPair(t)
	if err := a.Validate(s); err != nil {
		t.Fatal(err)
	}
	at := func(n int) float64 { return s[0].Frames[n].Start }
	for _, n := range []int{40, 41, 80, 119, 120} {
		got, valid := a.Target(s, at(n))
		want := s[1].Frames[n-30].Start
		if !valid || got != want {
			t.Fatalf("A %d: target %g valid %v, want %g valid", n, got, valid, want)
		}
		if m, v := a.Matches(s, at(n), want); !m || !v {
			t.Fatalf("A %d: its own picture is not a match (%v %v)", n, m, v)
		}
	}
	// A frame start a millisecond off its packet start is still the same picture.
	for _, jitter := range []float64{-.001, .001} {
		for _, n := range []int{40, 120} {
			if _, valid := a.Target(s, at(n)+jitter); !valid {
				t.Fatalf("A %d%+g ms is outside the range", n, jitter*1000)
			}
		}
	}
	for _, n := range []int{39, 38, 0, 121, 122, 199} {
		got, valid := a.Target(s, at(n))
		if valid {
			t.Fatalf("A %d is outside the range but valid", n)
		}
		// The hold is the mapped picture of the nearest endpoint: B 10 before the
		// Range, B 90 after it. Not B's file endpoint, not an extrapolation of n.
		want := s[1].Frames[10].Start
		if n > 120 {
			want = s[1].Frames[90].Start
		}
		if got != want {
			t.Fatalf("A %d: held %g, want %g", n, got, want)
		}
		// Even the picture that maps to A's position, which B has, is no match.
		mapped := s[1].Frames[max(0, min(199, n-30))].Start
		if m, v := a.Matches(s, at(n), mapped); m || v {
			t.Fatalf("A %d outside the range matched (%v %v)", n, m, v)
		}
		if !a.OutsideRange(s, at(n)) {
			t.Fatalf("A %d is outside but OutsideRange says no", n)
		}
	}
	// B has no picture for A's position here either: missing coverage, a different
	// cause with the same state, and it is not "outside the range".
	b := FrameAlignment{FPS: 24, Anchors: [2]float64{40.0 / 24, 10.0 / 24}, Range: Range{0, 199.0 / 24}}
	if _, valid := b.Target(s, at(5)); valid {
		t.Fatal("A 5 maps before B's first picture and must be missing coverage")
	}
	if b.OutsideRange(s, at(5)) {
		t.Fatal("missing coverage inside the range is not outside the range")
	}
}

func TestHoldMatchesOnlyOutsideTheRange(t *testing.T) {
	a, s := scopedPair(t)
	b := func(n int) float64 { return s[1].Frames[n].Start }
	if held, outside := a.HoldMatches(s, s[0].Frames[10].Start, b(10)); !held || !outside {
		t.Fatalf("before the range B's picture 10 is the hold: %v %v", held, outside)
	}
	if held, _ := a.HoldMatches(s, s[0].Frames[10].Start, b(11)); held {
		t.Fatal("the next picture is not the hold")
	}
	if held, outside := a.HoldMatches(s, s[0].Frames[150].Start, b(90)); !held || !outside {
		t.Fatalf("after the range B's picture 90 is the hold: %v %v", held, outside)
	}
	if held, outside := a.HoldMatches(s, s[0].Frames[80].Start, b(50)); held || outside {
		t.Fatalf("inside the range there is no hold: %v %v", held, outside)
	}
}

// Without a packet index the declared cadence drives the mapping, and the Range
// gate and the hold are the same.
func TestScopedWithoutPacketIndex(t *testing.T) {
	a, _ := scopedPair(t)
	s := [2]Source{{Start: 0, End: 200.0 / 24, FPS: 24}, {Start: 0, End: 200.0 / 24, FPS: 24}}
	if err := a.Validate(s); err != nil {
		t.Fatal(err)
	}
	got, valid := a.Target(s, 80.0/24)
	if !valid || math.Abs(got-50.0/24) > 1e-9 {
		t.Fatalf("inside: %g %v", got, valid)
	}
	got, valid = a.Target(s, 150.0/24)
	if valid || math.Abs(got-90.0/24) > 1e-9 {
		t.Fatalf("after: %g %v, want the hold at 90/24", got, valid)
	}
	got, valid = a.Target(s, 5.0/24)
	if valid || math.Abs(got-10.0/24) > 1e-9 {
		t.Fatalf("before: %g %v, want the hold at 10/24", got, valid)
	}
}

// A whole-file Range is the unscoped alignment: it never sees the second cause,
// and a Range that spans the file maps exactly as the unscoped alignment does.
func TestWholeFileRangeBehavesAsBefore(t *testing.T) {
	_, s := scopedPair(t)
	whole := FrameAlignment{FPS: 24, Anchors: [2]float64{40.0 / 24, 10.0 / 24}}
	spanning := whole
	spanning.Range = Range{0, 199.0 / 24}
	for n := range 200 {
		p := s[0].Frames[n].Start
		if whole.OutsideRange(s, p) {
			t.Fatalf("whole-file alignment is outside at %d", n)
		}
		g1, v1 := whole.Target(s, p)
		g2, v2 := spanning.Target(s, p)
		if g1 != g2 || v1 != v2 {
			t.Fatalf("A %d: whole-file %g %v, spanning range %g %v", n, g1, v1, g2, v2)
		}
		m1, _ := whole.Matches(s, p, g1)
		m2, _ := spanning.Matches(s, p, g2)
		if m1 != m2 || !m1 && v1 {
			t.Fatalf("A %d: matches differ %v %v", n, m1, m2)
		}
	}
}

// longPair is a same-cadence scoped alignment between two 600-picture sources: A
// pictures 300..420 map to B pictures 100..220, so B's projected Range plus and
// minus one second spans B pictures 76..244.
func longPair(t *testing.T) (FrameAlignment, [2]Source) {
	t.Helper()
	s := [2]Source{uniform(t, 24, 0, 600), uniform(t, 24, 0, 600)}
	a := FrameAlignment{FPS: 24, Anchors: [2]float64{300.0 / 24, 100.0 / 24}, Range: Range{300.0 / 24, 420.0 / 24}}
	return a, s
}

// drop removes picture n of a source, as a gap in its timestamps.
func drop(src Source, n int) Source {
	src.Frames = append(append(Timeline{}, src.Frames[:n]...), src.Frames[n+1:]...)
	return src
}

// B drops a picture well before the Range. The whole-grid check refuses the file;
// the scoped check, which looks only at the pictures the Range maps, accepts it,
// and the mapping counts pictures from the anchor, not from the start of the file.
func TestScopedAcceptsNonUniformGridOutsideTheRange(t *testing.T) {
	a, s := longPair(t)
	s[1] = drop(s[1], 3)
	if err := (FrameAlignment{FPS: 24, Anchors: [2]float64{a.Anchors[0], 100.0 / 24}}).Validate(s); err == nil {
		t.Fatal("the whole-grid check must refuse the dropped picture")
	}
	if err := a.Validate(s); err != nil {
		t.Fatalf("a scoped assertion may be accepted when the gap lies outside its range: %v", err)
	}
	// B's picture at 100/24 is now at index 99, and every later one is one slot
	// early. Counting from the file start would pick the wrong picture.
	got, valid := a.Target(s, s[0].Frames[350].Start)
	if !valid || math.Abs(got-150.0/24) > 1e-9 {
		t.Fatalf("A 350 maps to %g (valid %v), want the picture at 150/24, not an index-shifted one", got, valid)
	}
	if m, v := a.Matches(s, s[0].Frames[350].Start, 150.0/24); !m || !v {
		t.Fatalf("A 350 does not match its picture: %v %v", m, v)
	}
	if m, _ := a.Matches(s, s[0].Frames[350].Start, 151.0/24); m {
		t.Fatal("the next picture matched")
	}
}

// The same dropped picture inside the validated span, which is the Range on A and
// the projected Range plus and minus one second on B, is refused.
func TestScopedRefusesNonUniformGridInsideTheSpan(t *testing.T) {
	for _, c := range []struct {
		name   string
		side   int
		drop   int
		refuse bool
	}{
		{"A inside the range", 0, 350, true},
		{"A at the range's first picture", 0, 301, true},
		{"A just before the range", 0, 290, false},
		{"A long after the range", 0, 500, false},
		{"B inside the projected range", 1, 150, true},
		{"B inside the one-second margin before", 1, 80, true},
		{"B inside the one-second margin after", 1, 240, true},
		{"B beyond the margin before", 1, 70, false},
		{"B beyond the margin after", 1, 250, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, s := longPair(t)
			s[c.side] = drop(s[c.side], c.drop)
			if c.side == 1 && c.drop < 100 {
				a.Anchors[1] = s[1].Frames[99].Start // The anchor picture moved one slot.
			}
			err := a.Validate(s)
			switch {
			case c.refuse && err == nil:
				t.Fatal("non-uniform grid inside the validated span accepted")
			case !c.refuse && err != nil:
				t.Fatalf("non-uniform grid outside the validated span refused: %v", err)
			}
		})
	}
}

// Drift between a file's own timestamps and the declared cadence, inside the
// span, is refused beyond a quarter picture; the origin is the first picture in the span.
func TestScopedOrdinalRefusesDriftInsideTheSpan(t *testing.T) {
	a, s := scopedPair(t)
	// B declared 24 fps but its pictures run 400 ppm slow: over the 5 s Range plus
	// 2 s that is 2.8 ms, under a quarter picture. 4000 ppm is 28 ms.
	for _, c := range []struct {
		ppm    float64
		refuse bool
	}{{400, false}, {4000, true}} {
		b := make(Timeline, 200)
		for n := range b {
			p := float64(n) / 24 * (1 + c.ppm*1e-6)
			b[n] = Frame{p, p + 1.0/24}
		}
		s[1].Frames = b
		s[1].FPS = 24
		a.Anchors[1] = b[10].Start
		err := a.Validate(s)
		if c.refuse && err == nil {
			t.Fatalf("%v ppm drift accepted", c.ppm)
		}
		if !c.refuse && err != nil {
			t.Fatalf("%v ppm drift refused: %v", c.ppm, err)
		}
	}
}

func TestScopedAnchorsMustLieInsideTheRange(t *testing.T) {
	a, s := scopedPair(t)
	a.Anchors[0] = 130.0 / 24 // A frame start, but after the Range.
	if err := a.Validate(s); err == nil {
		t.Fatal("anchor outside the range accepted")
	}
	a, s = scopedPair(t)
	a.Anchors[1] += .02 // Not a B frame start.
	if err := a.Validate(s); err == nil {
		t.Fatal("anchor off a frame start accepted")
	}
}

func TestScopedRangeBeyondTheFileIsRefused(t *testing.T) {
	a, s := scopedPair(t)
	a.Range = Range{300.0 / 24, 400.0 / 24}
	if err := a.Validate(s); err == nil {
		t.Fatal("range with no pictures accepted")
	}
}

// A timestamp offset maps by presentation time plus the anchors' offset, at any
// frame rates, with no cadence assertion.
func TestTimestampOffsetKind(t *testing.T) {
	a := uniform(t, scopeNTSC, 0, 600)
	b := uniform(t, 25, 1, 600) // B starts at 1 s local time, 25 fps.
	s := [2]Source{a, b}
	al := FrameAlignment{Kind: TimestampOffset, Anchors: [2]float64{a.Frames[48].Start, 1 + 2}, Range: Range{a.Frames[48].Start, a.Frames[240].Start}}
	// Anchors: A's picture 48 (2.002 s) pairs with B's picture at 3 s, a +0.998 s offset.
	if err := al.Validate(s); err != nil {
		t.Fatal(err)
	}
	if al.Speed() != 1 {
		t.Fatal("a timestamp offset runs both clocks at one")
	}
	shift := 3 - a.Frames[48].Start
	for _, n := range []int{48, 100, 240} {
		p := a.Frames[n].Start
		got, valid := al.Target(s, p)
		want, _ := b.Target(p + shift)
		if !valid || got != want {
			t.Fatalf("A %d: %g %v, want %g", n, got, valid, want)
		}
		if m, v := al.Matches(s, p, want); !m || !v {
			t.Fatalf("A %d: own picture not a match", n)
		}
	}
	for _, n := range []int{47, 0, 241, 599} {
		p := a.Frames[n].Start
		held, valid := al.Target(s, p)
		wantEnd := a.Frames[48].Start
		if n > 240 {
			wantEnd = a.Frames[240].Start
		}
		want, _ := b.Target(wantEnd + shift)
		if valid || held != want {
			t.Fatalf("A %d: held %g valid %v, want hold %g invalid", n, held, valid, want)
		}
		if m, v := al.Matches(s, p, want); m || v {
			t.Fatalf("A %d outside the range matched", n)
		}
	}
	// Mapped carries the shift for the content-time budget.
	m := al.Mapped(s, 0)
	if got := m[0].Offset - m[1].Offset; math.Abs(got-shift) > 1e-12 {
		t.Fatalf("mapped shift %g, want %g", got, shift)
	}
	if o := (FrameAlignment{Kind: OrdinalCadence, FPS: 24}).Mapped(s, 0); o[0].Offset != 0 || o[1].Offset != 0 {
		t.Fatal("an ordinal alignment leaves the sources alone")
	}
}

// A timestamp offset has no grid-uniformity check, so a variable-rate timeline is
// fine; its anchors must be picture starts and its Range inside each file's
// packet-index coverage.
func TestTimestampOffsetValidation(t *testing.T) {
	a := uniform(t, 24, 0, 240)
	vfr := make(Timeline, 0, 240)
	for n := range 240 {
		p := float64(n) / 24
		if n > 100 {
			p += .013 * float64(n%5) // Irregular, far beyond any cadence tolerance.
		}
		vfr = append(vfr, Frame{p, p + 1.0/24})
	}
	for n := range vfr[:239] {
		vfr[n].End = vfr[n+1].Start
	}
	b := Source{Frames: vfr, Start: 0, End: vfr[239].End, FPS: 24}
	s := [2]Source{a, b}
	al := FrameAlignment{Kind: TimestampOffset, Anchors: [2]float64{a.Frames[10].Start, vfr[10].Start}, Range: Range{a.Frames[10].Start, a.Frames[200].Start}}
	if err := al.Validate(s); err != nil {
		t.Fatalf("variable-rate timeline refused by a timestamp offset: %v", err)
	}
	bad := al
	bad.Anchors[1] += .02
	if err := bad.Validate(s); err == nil {
		t.Fatal("anchor off a picture start accepted")
	}
	bad = al
	bad.Range = Range{a.Frames[10].Start, 50}
	if err := bad.Validate(s); err == nil {
		t.Fatal("range beyond A's coverage accepted")
	}
	bad = al
	bad.Anchors = [2]float64{a.Frames[10].Start, vfr[10].Start}
	bad.Range = Range{a.Frames[10].Start, a.Frames[235].Start}
	bad.Anchors[1] = vfr[10].Start
	shifted := s
	shifted[1].Frames = vfr[:100]
	shifted[1].End = vfr[99].End
	if err := bad.Validate(shifted); err == nil {
		t.Fatal("range projected beyond B's coverage accepted")
	}
	bad = al
	bad.FPS = 24
	if err := bad.Validate(s); err == nil {
		t.Fatal("a timestamp offset with a cadence accepted")
	}
}

// The residual envelope (design 6.5): matched residuals against the mapping the
// alignment applies, no extrapolation past the matched events, and a slope never
// rescues an event outside the envelope.
func TestCheckMatchesEnvelope(t *testing.T) {
	const picture = 1.0 / 24
	mk := func(kind Kind, rng Range) FrameAlignment {
		a := FrameAlignment{Kind: kind, Anchors: [2]float64{10, 20}, Range: rng}
		if kind == OrdinalCadence {
			a.FPS = 24
		}
		return a
	}
	pairs := func(residuals ...float64) [][2]float64 {
		var out [][2]float64
		for i, r := range residuals {
			t := 10 + float64(i)*5
			out = append(out, [2]float64{t, 20 + float64(i)*5 + r})
		}
		return out
	}
	for _, c := range []struct {
		name  string
		kind  Kind
		res   []float64
		want  bool // accepted
		scope Range
	}{
		{"timestamp, exact", TimestampOffset, []float64{0, 0, 0}, true, Range{10, 20}},
		{"timestamp, just under one picture of drift", TimestampOffset, []float64{0, picture * .99, picture * .5}, true, Range{10, 20}},
		{"timestamp, over one picture", TimestampOffset, []float64{0, picture * 1.01, 0}, false, Range{10, 20}},
		{"timestamp, drift away on the early side", TimestampOffset, []float64{-picture * 1.2, 0, 0}, false, Range{10, 20}},
		{"ordinal, just under half a picture", OrdinalCadence, []float64{0, picture * .49, 0}, true, Range{10, 20}},
		{"ordinal, over half a picture", OrdinalCadence, []float64{0, picture * .51, 0}, false, Range{10, 20}},
		{"whole-file range needs no hull", TimestampOffset, []float64{0, 0, 0}, true, Range{}},
		{"range stays inside the matched hull", TimestampOffset, []float64{0, 0, 0}, true, Range{12, 18}},
		{"range extrapolates after the last event", TimestampOffset, []float64{0, 0, 0}, false, Range{10, 25}},
		{"range extrapolates before the first event", TimestampOffset, []float64{0, 0, 0}, false, Range{8, 20}},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := mk(c.kind, c.scope).CheckMatches(pairs(c.res...), picture)
			if c.want && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !c.want && err == nil {
				t.Fatal("accepted")
			}
		})
	}
	a := mk(TimestampOffset, Range{10, 20})
	if err := a.CheckMatches(nil, picture); err == nil {
		t.Fatal("no events accepted")
	}
	if err := a.CheckMatches([][2]float64{{10, math.NaN()}}, picture); err == nil {
		t.Fatal("non-finite event accepted")
	}
	// A retimed ordinal mapping follows the slope fpsA/fpsB, not one.
	retimed := FrameAlignment{Cadences: [2]float64{scopeNTSC, 25}, Anchors: [2]float64{10, 20}}
	slope := scopeNTSC / 25
	if err := retimed.CheckMatches([][2]float64{{10, 20}, {20, 20 + 10*slope}, {30, 20 + 20*slope}}, 1.0/scopeNTSC); err != nil {
		t.Fatalf("retimed mapping refused: %v", err)
	}
}

// The Range gate in the budget layer: an outside reference picture is valid =
// false whatever the follower shows, so it is in neither the numerator nor the
// denominator of any budget, and the whole-file Range changes nothing.
func TestBudgetRangeGate(t *testing.T) {
	ref := Source{Frames: budgetGrid(t, 24, 0, 480)}
	fol := Source{Frames: budgetGrid(t, 25, 0, 500)}
	r := Range{5, 15}
	inside, outside := ref.Frames[24*10].Start, ref.Frames[24*2].Start
	shownInside := fol.Frames[25*10].Start
	if m, v := BudgetMatchesIn(r, ref, fol, inside, shownInside); !m || !v {
		t.Fatalf("inside the range: %v %v", m, v)
	}
	// The follower has a picture that overlaps the outside position, and shows it.
	shownOutside := fol.Frames[25*2].Start
	if m, v := BudgetMatches(ref, fol, outside, shownOutside); !m || !v {
		t.Fatalf("the unscoped budget sees a match at %g: %v %v", outside, m, v)
	}
	if m, v := BudgetMatchesIn(r, ref, fol, outside, shownOutside); m || v {
		t.Fatalf("outside the range: matched %v valid %v", m, v)
	}
	if m, v := BudgetMatchesIn(Range{}, ref, fol, outside, shownOutside); !m || !v {
		t.Fatal("a whole-file range must behave as BudgetMatches")
	}
	// Edges: the first and last pictures of the range are inside.
	for _, p := range []float64{ref.Frames[24*5].Start, ref.Frames[24*15].Start} {
		if _, v := BudgetMatchesIn(r, ref, fol, p, fol.Frames[int(p*25)].Start); !v {
			t.Fatalf("range edge %g is outside", p)
		}
	}
	if _, v := BudgetMatchesIn(r, ref, fol, ref.Frames[24*15+1].Start, fol.Frames[25*15].Start); v {
		t.Fatal("the picture after the range's last is inside")
	}
}

func TestBudgetGateRangeGate(t *testing.T) {
	ref := Source{Frames: budgetGrid(t, 24, 0, 480)}
	fol := Source{Frames: budgetGrid(t, 25, 0, 500)}
	r := Range{5, 15}
	inFront := [2]float64{ref.Frames[24*10].Start, fol.Frames[25*10].Start}
	// Candidate reference outside the range, with a front pair that would
	// otherwise allow the reference alone to advance (keepFollower).
	candidate := [2]float64{ref.Frames[24*19].Start, fol.Frames[25*10].Start}
	if m, v, kr, kf := BudgetGateIn(r, ref, fol, candidate, inFront); m || v || kr || kf {
		t.Fatalf("outside candidate committed: %v %v %v %v", m, v, kr, kf)
	}
	// The same input, unscoped, is a valid pair the gate reasons about.
	if _, v, _, _ := BudgetGateIn(Range{}, ref, fol, candidate, inFront); !v {
		t.Fatal("whole-file range changed validity")
	}
	// Inside, the gate is the ordinary one.
	ok := [2]float64{ref.Frames[24*10+1].Start, fol.Frames[25*10].Start}
	if m, v, _, _ := BudgetGateIn(r, ref, fol, ok, inFront); !m || !v {
		t.Fatalf("inside candidate refused: %v %v", m, v)
	}
	// Entering: the candidate is inside, the front pair's reference is still
	// outside. Only the candidate's own pair may be judged.
	entering := [2]float64{ref.Frames[24*5].Start, fol.Frames[25*5].Start}
	outFront := [2]float64{ref.Frames[24*5-1].Start, fol.Frames[25*5-1].Start}
	if m, v, _, _ := BudgetGateIn(r, ref, fol, entering, outFront); !m || !v {
		t.Fatalf("first picture of the range refused: %v %v", m, v)
	}
}

func TestPairHealthRangeGate(t *testing.T) {
	ref := Source{Frames: budgetGrid(t, 24, 0, 480)}
	fol := Source{Frames: budgetGrid(t, 25, 0, 500)}
	r := Range{5, 15}
	var h PairHealth
	pair := func(a, b int) [2]float64 { return [2]float64{ref.Frames[a].Start, fol.Frames[b].Start} }
	// Settle some lag state inside the range first.
	if _, v := h.ObserveIn(r, 1, ref, fol, pair(24*10, 25*10), pair(24*10, 25*10)); !v {
		t.Fatal("inside observation invalid")
	}
	healthy, valid := h.ObserveIn(r, 1.01, ref, fol, pair(24*19, 25*19), pair(24*10, 25*10))
	if healthy || valid {
		t.Fatalf("outside observation: healthy %v valid %v", healthy, valid)
	}
	if h.Lag() != 0 {
		t.Fatal("an outside observation must start afresh, as missing coverage does")
	}
	// Whole-file and Observe agree.
	var whole, plain PairHealth
	h1, v1 := whole.ObserveIn(Range{}, 1, ref, fol, pair(24*19, 25*19), pair(24*19, 25*19))
	h2, v2 := plain.Observe(1, ref, fol, pair(24*19, 25*19), pair(24*19, 25*19))
	if h1 != h2 || v1 != v2 {
		t.Fatal("whole-file ObserveIn differs from Observe")
	}
}

// An outside-Range position is valid = false, so it never starts a repair, never
// starts or extends a pending mismatch, and consumes no attempt; a repair already
// running keeps its stages and deadline.
func TestRepairIgnoresOutsideRange(t *testing.T) {
	var r Repair
	for i := range 400 {
		if got := r.UpdateMatch(float64(i)/100, false, false, false, false, false); got != RepairNone {
			t.Fatalf("outside position at %d acted: %v", i, got)
		}
	}
	if r.Active() {
		t.Fatal("repair active without a mismatch")
	}
	// A real mismatch right afterwards still gets both attempts: none was consumed.
	holds := 0
	now := 4.0
	for range 2 {
		r.UpdateMatch(now, false, true, false, false, false)
		if r.UpdateMatch(now+.03, false, true, false, false, false) != RepairHold {
			t.Fatal("no hold for a real mismatch after outside time")
		}
		holds++
		now += .031
		r.UpdateMatch(now, false, true, false, false, false)
		now += .002
		r.UpdateMatch(now+.001, false, true, false, false, false) // Seek stage.
		now += .6
		r.UpdateMatch(now, false, true, false, false, false) // Deadline releases it.
		now += 2.1
	}
	if holds != 2 {
		t.Fatalf("attempts consumed by outside time: %d holds", holds)
	}
	// A mismatch that is pending when A leaves the range is dropped, not carried.
	var p Repair
	p.UpdateMatch(0, false, true, false, false, false)
	p.UpdateMatch(.02, false, false, false, false, false) // Left the range.
	if p.UpdateMatch(.04, false, true, false, false, false) != RepairNone {
		t.Fatal("a pending mismatch survived the outside stretch")
	}
	// A running repair keeps its stages while A is outside.
	var run Repair
	run.UpdateMatch(0, false, true, false, false, false)
	if run.UpdateMatch(.03, false, true, false, false, false) != RepairHold || !run.Active() {
		t.Fatal("setup: no hold")
	}
	if got := run.UpdateMatch(.04, false, false, false, false, false); got != RepairSeek {
		t.Fatalf("running repair lost its stage outside the range: %v", got)
	}
	if got := run.UpdateMatch(.05, false, false, false, true, false); got != RepairRelease {
		t.Fatalf("running repair did not release: %v", got)
	}
	if run.Active() {
		t.Fatal("repair still active after release")
	}
}

// Playback crossing both edges, at the presentation gate: whatever the follower's
// decoder offers (it free-runs past both ends of the range, the worst case), B
// shows the held picture outside the range, the first mapped picture when A
// enters, the mapping inside, and the mapped last picture when A leaves.
func TestScopedPlaybackCrossesBothEdges(t *testing.T) {
	for name, kind := range map[string]Kind{"ordinal cadence": OrdinalCadence, "timestamp offset": TimestampOffset} {
		t.Run(name, func(t *testing.T) {
			s := [2]Source{uniform(t, 24, 0, 300), uniform(t, 24, 0, 300)}
			a := FrameAlignment{Kind: kind, Anchors: [2]float64{100.0 / 24, 40.0 / 24}, Range: Range{100.0 / 24, 200.0 / 24}}
			if kind == OrdinalCadence {
				a.FPS = 24
			}
			if err := a.Validate(s); err != nil {
				t.Fatal(err)
			}
			frontB := s[1].Frames[40].Start // On screen when playback starts.
			var shown []int
			for n := 60; n < 300; n++ { // A plays from outside before to outside after.
				aPTS := s[0].Frames[n].Start
				// The follower's decoder runs on at the mapping, unclamped.
				candidate := s[1].Frames[max(0, min(299, n-60))].Start
				if a.OutsideRange(s, aPTS) {
					if held, _ := a.HoldMatches(s, aPTS, candidate); held {
						frontB = candidate
					}
				} else if m, v := a.Matches(s, aPTS, candidate); m && v {
					frontB = candidate
				}
				id, _ := s[1].Frames.At(frontB)
				shown = append(shown, id)
			}
			for i, id := range shown {
				n := 60 + i
				want := max(40, min(140, n-60))
				if n < 100 {
					want = 40 // Before the range: the mapped first picture, from the start.
				}
				if id != want {
					t.Fatalf("A %d: B shows %d, want %d", n, id, want)
				}
			}
			// The moment of entry and of exit.
			if got, want := shown[100-60], 40; got != want {
				t.Fatalf("A enters the range: B %d, want its first mapped picture %d", got, want)
			}
			if got, want := shown[201-60], 140; got != want {
				t.Fatalf("A leaves the range: B %d, want its mapped last picture %d", got, want)
			}
		})
	}
}

// The local-excursion test (design 6.5): five consecutive matched pairs whose
// median residual sits more than half a picture from the overall median are
// refused, even when every single residual is inside the envelope.
func TestCheckMatchesLocalExcursion(t *testing.T) {
	const picture = 1.0 / 24
	a := FrameAlignment{Kind: TimestampOffset, Anchors: [2]float64{10, 20}}
	build := func(residuals []float64) [][2]float64 {
		var out [][2]float64
		for i, r := range residuals {
			out = append(out, [2]float64{10 + float64(i)*5, 20 + float64(i)*5 + r*picture})
		}
		return out
	}
	rep := func(v float64, n int) []float64 {
		out := make([]float64, n)
		for i := range out {
			out[i] = v
		}
		return out
	}
	cat := func(parts ...[]float64) []float64 {
		var out []float64
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	for _, c := range []struct {
		name string
		res  []float64
		want bool
	}{
		// Each residual is under one picture; the middle five sit .75 picture from
		// the overall median of zero.
		{"broad excursion of .75 picture", cat(rep(0, 5), rep(.75, 5), rep(0, 5)), false},
		{"excursion of .4 picture is tolerated", cat(rep(0, 5), rep(.4, 5), rep(0, 5)), true},
		{"excursion just over half a picture", cat(rep(0, 5), rep(.51, 5), rep(0, 5)), false},
		{"a single outlier does not move a run's median", cat(rep(0, 7), []float64{.9}, rep(0, 7)), true},
		{"two outliers in one run do not either", cat(rep(0, 7), []float64{.9, .9}, rep(0, 6)), true},
		{"three outliers in a run do", cat(rep(0, 7), []float64{.9, .9, .9}, rep(0, 5)), false},
		{"steady drift to .9 picture stays inside both bounds", []float64{0, .1, .2, .3, .4, .5, .6, .7, .8, .9}, true},
		{"slow drift", []float64{0, .05, .1, .15, .2, .25, .3, .35, .4, .45}, true},
		{"fewer than five pairs have no run to test", []float64{0, .9, .9, 0}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := a.CheckMatches(build(c.res), picture)
			if c.want && err != nil {
				t.Fatalf("refused: %v", err)
			}
			if !c.want && err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// The order of the pairs does not matter: runs are consecutive in A time.
	pairs := build(cat(rep(0, 5), rep(.75, 5), rep(0, 5)))
	for i, j := 0, len(pairs)-1; i < j; i, j = i+1, j-1 {
		pairs[i], pairs[j] = pairs[j], pairs[i]
	}
	if err := a.CheckMatches(pairs, picture); err == nil {
		t.Fatal("reversed pairs escaped the excursion test")
	}
	// An ordinal cadence also applies the half-picture excursion bound.
	o := FrameAlignment{FPS: 24, Anchors: [2]float64{10, 20}}
	if err := o.CheckMatches(build(cat(rep(0, 5), rep(.4, 5), rep(0, 5))), picture); err != nil {
		t.Fatalf("ordinal: .4 picture is within half a picture: %v", err)
	}
	if err := o.CheckMatches(build(cat(rep(0, 5), rep(.55, 5), rep(0, 5))), picture); err == nil {
		t.Fatal("ordinal: .55 picture residuals accepted")
	}
}
