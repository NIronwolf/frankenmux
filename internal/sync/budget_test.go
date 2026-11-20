// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// budgetGrid builds a constant-rate timeline of n pictures starting at origin.
func budgetGrid(t *testing.T, fps, origin float64, n int) Timeline {
	t.Helper()
	starts := make([]float64, n)
	for i := range starts {
		starts[i] = origin + float64(i)/fps
	}
	tl, err := New(starts, origin+float64(n)/fps)
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

func TestOverlapAndAdmissible(t *testing.T) {
	a := Frame{0, .040}
	for _, c := range []struct {
		name    string
		b       Frame
		overlap float64
		ok      bool
	}{
		{"same", Frame{0, .040}, .040, true},
		{"partial", Frame{.030, .070}, .010, true},
		{"sliver", Frame{.0399, .080}, .0001, true},
		{"touching", Frame{.040, .080}, 0, false},
		{"gap", Frame{.077, .117}, -.037, false},
		{"contains", Frame{-.1, .1}, .040, true},
	} {
		if got := Overlap(a, c.b); math.Abs(got-c.overlap) > 1e-12 {
			t.Errorf("%s: overlap %g, want %g", c.name, got, c.overlap)
		}
		if got := Admissible(a, c.b); got != c.ok {
			t.Errorf("%s: admissible %t, want %t", c.name, got, c.ok)
		}
		if Admissible(a, c.b) != Admissible(c.b, a) {
			t.Errorf("%s: not symmetric", c.name)
		}
	}
}

// The case from issue #17: between a reference change and the follower's
// matching change, the old follower picture is still a correct display.
func TestBudgetAdmitsBothFollowersAcrossAReferenceChange(t *testing.T) {
	ref := budgetGrid(t, 24, 0, 100)
	fol := budgetGrid(t, 25, 0, 100)
	// Reference picture 23 spans 0.95833..1.0; follower 23 (0.92..0.96) and
	// follower 24 (0.96..1.0) both overlap it, follower 22 and 25 do not.
	lo, hi, ok := fol.AdmissibleRange(ref[23])
	if !ok || lo != 23 || hi != 24 {
		t.Fatalf("range %d..%d ok=%t, want 23..24", lo, hi, ok)
	}
	// The strict rule picks the picture containing the reference start: 23.
	if n, _ := fol.At(ref[23].Start); n != 23 {
		t.Fatalf("strict pick %d", n)
	}
	var tally BudgetTally
	for shown, want := range map[int]int{22: 1, 23: 0, 24: 0, 25: 1} {
		off, ok := tally.Add(fol, ref[23], shown, -1)
		if !ok || off != want {
			t.Errorf("shown %d: off %d ok=%t, want %d", shown, off, ok, want)
		}
	}
	if tally.Samples != 4 || tally.Outside != 2 || tally.Exact != 1 || tally.MaxFramesOff != 1 {
		t.Errorf("tally %+v", tally)
	}
}

// Reference against follower grids: no reference picture
// spans more than three follower pictures (a longer picture can cover two
// slivers and one whole one), and the strict pick is always inside the range.
func TestBudgetRangeProperties(t *testing.T) {
	for _, r := range [][2]float64{{24, 25}, {25, 24}, {24000. / 1001, 25}, {24000. / 1001, 24}, {24, 24000. / 1001}} {
		ref := budgetGrid(t, r[0], 0, 480)
		fol := budgetGrid(t, r[1], 0, int(480*r[1]/r[0])+2)
		widest := 0
		for i, f := range ref {
			lo, hi, ok := fol.AdmissibleRange(f)
			if !ok {
				t.Fatalf("%v ref %d: no range", r, i)
			}
			widest = max(widest, hi-lo+1)
			strict, found := fol.At(f.Start)
			if !found || strict < lo || strict > hi {
				t.Fatalf("%v ref %d: strict pick %d outside %d..%d", r, i, strict, lo, hi)
			}
			for n := range fol {
				if (n >= lo && n <= hi) != Admissible(f, fol[n]) {
					t.Fatalf("%v ref %d: range %d..%d disagrees with Admissible at %d", r, i, lo, hi, n)
				}
			}
		}
		if widest > 3 {
			t.Errorf("%v: %d admissible followers for one reference picture", r, widest)
		}
	}
}

// The budget must not hide a whole-picture error between equal grids: only
// one follower overlaps each reference picture there.
func TestBudgetStaysExactForAlignedSameRate(t *testing.T) {
	ref := budgetGrid(t, 24, 0, 48)
	fol := budgetGrid(t, 24, 0, 48)
	for i := range ref {
		lo, hi, ok := fol.AdmissibleRange(ref[i])
		if !ok || lo != i || hi != i {
			t.Fatalf("ref %d: range %d..%d", i, lo, hi)
		}
		for _, d := range []int{-2, -1, 1, 2} {
			if j := i + d; j >= 0 && j < len(fol) {
				if off, _ := fol.FramesOff(ref[i], j); off != max(d, -d) {
					t.Errorf("ref %d shown %d: off %d", i, j, off)
				}
			}
		}
	}
}

func TestFramesOffMissingCoverage(t *testing.T) {
	fol := budgetGrid(t, 24, 0, 24) // covers 0..1 s
	if _, ok := fol.FramesOff(Frame{2, 2.04}, 23); ok {
		t.Fatal("reference past the follower's coverage has no admissible picture")
	}
	if _, ok := fol.FramesOff(Frame{-1, -.96}, 0); ok {
		t.Fatal("reference before the follower's coverage has no admissible picture")
	}
	// A reference straddling the follower's end still has one.
	if off, ok := fol.FramesOff(Frame{.99, 1.03}, 23); !ok || off != 0 {
		t.Fatalf("straddling end: off %d ok=%t", off, ok)
	}
	var tally BudgetTally
	if _, ok := tally.Add(fol, Frame{2, 2.04}, 23, -1); ok || tally.Samples != 0 {
		t.Fatal("uncovered sample must not be scored")
	}
	if _, ok := tally.Add(fol, Frame{0, .04}, 99, -1); ok {
		t.Fatal("out of range follower index must not be scored")
	}
}

func TestBudgetMarginalAndMinOverlap(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	var tally BudgetTally
	// Reference [0.0395, 0.0812): follower 0 overlaps by 0.5 ms (marginal),
	// follower 1 by 40 ms.
	ref := Frame{.0395, .0812}
	if off, ok := tally.Add(fol, ref, 0, -1); !ok || off != 0 {
		t.Fatal("follower 0 is inside the budget")
	}
	if tally.Marginal != 1 || math.Abs(tally.MinOverlap-.0005) > 1e-9 {
		t.Errorf("marginal %d min overlap %g", tally.Marginal, tally.MinOverlap)
	}
	if off, _ := tally.Add(fol, ref, 1, -1); off != 0 {
		t.Fatal("follower 1 is inside the budget")
	}
	if tally.Marginal != 1 || tally.Samples != 2 || tally.Exact != 1 {
		t.Errorf("tally %+v", tally)
	}
}

// Sliding grids at 23.976 and 24: the pair drifts 1 ms per 24 pictures, and
// every reference picture keeps an admissible follower in range.
func TestBudgetSlidingGrids(t *testing.T) {
	ref := budgetGrid(t, 24000./1001, 0, 1440)
	fol := budgetGrid(t, 24, 0, 1460)
	for i, f := range ref {
		lo, hi, ok := fol.AdmissibleRange(f)
		if !ok || hi-lo > 1 {
			t.Fatalf("ref %d: range %d..%d ok=%t", i, lo, hi, ok)
		}
	}
}

func TestPresentedInstantAndInstantError(t *testing.T) {
	ref := Frame{1, 1.0417}
	for _, c := range []struct{ elapsed, want float64 }{{-1, 1}, {0, 1}, {.02, 1.02}, {.0417, 1.0417}, {.5, 1.0417}} {
		got := PresentedInstant(ref, c.elapsed)
		if math.Abs(got-c.want) > 1e-6 || got >= ref.End {
			t.Errorf("elapsed %g: %g, want %g inside the picture", c.elapsed, got, c.want)
		}
	}
	f := Frame{1.04, 1.08}
	for _, c := range []struct{ at, want float64 }{{1.0, .04}, {1.04, 0}, {1.07, 0}, {1.08, 0}, {1.09, .01}} {
		if got := InstantError(c.at, f); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("at %g: %g, want %g", c.at, got, c.want)
		}
	}
}

// A follower that overlaps the reference by 1 ms is inside the overlap budget
// but late for nearly the whole reference picture once the instant is known.
func TestBudgetDatedSamplesCatchAStaleFollower(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	ref := Frame{.0390, .0807} // follower 0 ends at .040, follower 1 spans .040..080
	var early, late BudgetTally
	early.Add(fol, ref, 0, .0005) // 0.5 ms after the reference appeared
	late.Add(fol, ref, 0, .030)   // 30 ms after: the follower should have changed
	if early.Late != 0 || early.Outside != 0 {
		t.Errorf("early %+v", early)
	}
	if late.Outside != 0 || late.Late != 1 || math.Abs(late.MaxInstant-.029) > 1e-9 {
		t.Errorf("late %+v", late)
	}
	// The same instant with the right follower is on time.
	var ok BudgetTally
	ok.Add(fol, ref, 1, .030)
	if ok.Late != 0 || ok.Dated != 1 {
		t.Errorf("ok %+v", ok)
	}
	// Undated samples never count as late.
	var undated BudgetTally
	undated.Add(fol, ref, 0, -1)
	if undated.Dated != 0 || undated.Late != 0 {
		t.Errorf("undated %+v", undated)
	}
}

func budgetSources(t *testing.T, refFPS, folFPS float64) (Source, Source) {
	t.Helper()
	return Source{Frames: budgetGrid(t, refFPS, 0, 480)}, Source{Frames: budgetGrid(t, folFPS, 0, 500)}
}

func TestMixedRates(t *testing.T) {
	for _, c := range []struct {
		a, b float64
		want bool
	}{{24, 25, true}, {24000. / 1001, 24, true}, {24, 24, false}, {24, 24 * (1 + 1e-6), false}, {0, 25, false}, {25, 0, false}} {
		if got := MixedRates(c.a, c.b); got != c.want {
			t.Errorf("%g %g: %t, want %t", c.a, c.b, got, c.want)
		}
	}
}

func TestBudgetMatches(t *testing.T) {
	ref, fol := budgetSources(t, 24, 25)
	// Reference picture 71 spans 2.958..3.0; follower 73 (2.92..2.96) and 74
	// (2.96..3.0) overlap it, 72 and 75 do not.
	r := ref.Frames[71].Start
	for n, want := range map[int]bool{72: false, 73: true, 74: true, 75: false} {
		got, valid := BudgetMatches(ref, fol, r, fol.Frames[n].Start)
		if !valid || got != want {
			t.Errorf("follower %d: matched %t valid %t, want %t", n, got, valid, want)
		}
	}
	// The strict rule accepts only 73; the follower running 2 ms ahead (74)
	// is what made the old gate wait and repair.
	if m, _ := fol.Matches(r, fol.Frames[74].Start); m {
		t.Error("strict rule unexpectedly admits follower 74")
	}
	// Every pair the strict rule accepts is inside the budget.
	for i := range ref.Frames[:470] {
		p := ref.Frames[i].Start
		for j := range fol.Frames {
			if m, v := fol.Matches(p, fol.Frames[j].Start); m && v {
				if got, _ := BudgetMatches(ref, fol, p, fol.Frames[j].Start); !got {
					t.Fatalf("ref %d follower %d: strict matches, budget refuses", i, j)
				}
			}
		}
	}
}

func TestBudgetMatchesOffsetsMissingCoverageAndFallback(t *testing.T) {
	ref, fol := budgetSources(t, 24, 25)
	// A content offset on the reference of exactly 1 s: reference picture 24
	// (1.0..1.0417 local) sits at content 2.0, follower picture 50 starts there.
	ref.Offset = 1
	if m, v := BudgetMatches(ref, fol, ref.Frames[24].Start, fol.Frames[50].Start); !m || !v {
		t.Errorf("offset: matched %t valid %t", m, v)
	}
	if m, _ := BudgetMatches(ref, fol, ref.Frames[24].Start, fol.Frames[40].Start); m {
		t.Error("offset: a follower picture a second away must not match")
	}
	// Past the follower's coverage: no matching frame, not a mismatch.
	ref.Offset = 100
	if _, v := BudgetMatches(ref, fol, ref.Frames[0].Start, fol.Frames[0].Start); v {
		t.Error("uncovered reference must be invalid")
	}
	// Without packet intervals on either side the strict rule decides.
	bare := Source{FPS: 25, Start: 0, End: 20}
	got, valid := BudgetMatches(Source{FPS: 24, Start: 0, End: 20}, bare, 2.958, 2.92)
	want, wantValid := bare.Matches(2.958, 2.92)
	if got != want || valid != wantValid {
		t.Errorf("fallback: %t %t, want %t %t", got, valid, want, wantValid)
	}
	if got, valid := BudgetMatches(ref, fol, math.NaN(), 0); got || valid {
		t.Error("NaN must be unmatched and invalid")
	}
}

func TestBudgetViolationsAndPercentile(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	ref := Frame{.039, .0807} // follower 0 ends at .040, follower 1 spans .040..080
	var tally BudgetTally
	// 1000 dated samples: 985 on time, 15 late (1.5%) -> five over the 1% budget.
	for i := 0; i < 985; i++ {
		tally.Add(fol, ref, 1, .005) // presented instant .044, inside follower 1
	}
	for i := 0; i < 15; i++ {
		tally.Add(fol, ref, 0, .030) // presented instant .069, follower 0 ended at .040
	}
	if tally.Dated != 1000 || tally.Late != 15 || tally.Outside != 0 {
		t.Fatalf("tally %+v", tally)
	}
	if got := tally.ExcessLate(); got != 5 {
		t.Errorf("excess late %d, want 5", got)
	}
	if got := tally.Violations(); got != 5 {
		t.Errorf("violations %d, want 5", got)
	}
	if p := tally.Percentile(.5); p != 0 {
		t.Errorf("median %g, want 0", p)
	}
	if p := tally.Percentile(1); math.Abs(p-.029) > 1e-9 {
		t.Errorf("max %g, want .029", p)
	}
	// An outside sample is a violation whatever the late count.
	var hard BudgetTally
	hard.Add(fol, ref, 5, -1)
	if hard.Violations() != 1 || hard.ExcessLate() != 0 {
		t.Errorf("hard %+v", hard)
	}
	var none BudgetTally
	if none.Percentile(.99) != 0 || none.Violations() != 0 {
		t.Error("empty tally")
	}
}

// A reference held past its own picture (a stall or the end-of-file hold)
// freezes the pair; it is counted as held, never late.
func TestBudgetHeldReferenceIsNotLate(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	ref := Frame{.039, .0807}
	var tally BudgetTally
	tally.Add(fol, ref, 0, .5) // overlaps by 1 ms, shown 500 ms after it appeared
	if tally.Held != 1 || tally.Dated != 0 || tally.Late != 0 || tally.Outside != 0 || tally.Violations() != 0 {
		t.Errorf("held %+v", tally)
	}
	// A hold still has to satisfy the overlap rule.
	tally.Add(fol, ref, 5, .5)
	if tally.Held != 2 || tally.Outside != 1 || tally.Violations() != 1 {
		t.Errorf("held and outside %+v", tally)
	}
	// Just inside the picture's length is dated.
	var edge BudgetTally
	edge.Add(fol, ref, 0, ref.End-ref.Start-1e-6)
	if edge.Held != 0 || edge.Dated != 1 || edge.Late != 1 {
		t.Errorf("edge %+v", edge)
	}
}

func TestBudgetLateShareNeedsEnoughSamples(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	ref := Frame{.039, .0807}
	// 999 of 999 late: the share is not enforced below the minimum, but the run
	// must not read as a pass.
	var short BudgetTally
	for i := 0; i < MinDatedForLate-1; i++ {
		short.Add(fol, ref, 0, .030)
	}
	if short.Late != MinDatedForLate-1 || short.ExcessLate() != 0 || short.Violations() != 0 {
		t.Errorf("short %+v", short)
	}
	if got := short.Verdict(); got != VerdictInsufficient {
		t.Errorf("999 of 999 late: verdict %q, want %q", got, VerdictInsufficient)
	}
	// At the minimum the share is judged.
	short.Add(fol, ref, 0, .030)
	if short.ExcessLate() == 0 || short.Verdict() != VerdictFail {
		t.Errorf("at the minimum: excess %d verdict %q", short.ExcessLate(), short.Verdict())
	}
	// All on time at the minimum is a pass; below it, insufficient evidence.
	var good, few BudgetTally
	for i := 0; i < MinDatedForLate; i++ {
		good.Add(fol, ref, 1, .005)
		if i < 400 {
			few.Add(fol, ref, 1, .005)
		}
	}
	if good.Verdict() != VerdictPass || few.Verdict() != VerdictInsufficient {
		t.Errorf("verdicts %q %q", good.Verdict(), few.Verdict())
	}
	// An outside sample fails at any count.
	var hard BudgetTally
	hard.Add(fol, ref, 5, .005)
	if hard.Verdict() != VerdictFail {
		t.Errorf("outside verdict %q", hard.Verdict())
	}
}

// A held reference is excluded from the instant test: its timing is
// undetermined, which is neither a pass nor a late sample. A follower that keeps
// changing under a held reference is counted, since an end-of-file hold does
// not show that and a stall may.
func TestBudgetHeldReferenceWithMovingFollower(t *testing.T) {
	fol := budgetGrid(t, 25, 0, 50)
	ref := Frame{.039, .0807} // follower 0 (..0.040) and 1 (0.040..) both overlap it
	var tally BudgetTally
	tally.Add(fol, ref, 0, .5) // held, follower 0
	tally.Add(fol, ref, 0, .6) // held, follower unchanged
	if tally.Held != 2 || tally.HeldMoved != 0 {
		t.Fatalf("stationary hold %+v", tally)
	}
	tally.Add(fol, ref, 1, .7) // held, follower moved on
	tally.Add(fol, ref, 0, .8) // and back
	if tally.Held != 4 || tally.HeldMoved != 2 {
		t.Errorf("moving follower: held %d moved %d, want 4 and 2", tally.Held, tally.HeldMoved)
	}
	if tally.Dated != 0 || tally.Late != 0 || tally.Violations() != 0 {
		t.Errorf("held samples must not be dated or late: %+v", tally)
	}
	if tally.Verdict() != VerdictInsufficient {
		t.Errorf("a run of held samples proves nothing: verdict %q", tally.Verdict())
	}
	// A new reference picture starts a new comparison.
	tally.Add(fol, Frame{.0807, .1224}, 2, .5)
	tally.Add(fol, Frame{.0807, .1224}, 2, .6)
	if tally.HeldMoved != 2 {
		t.Errorf("moved %d after a new picture, want 2", tally.HeldMoved)
	}
}
