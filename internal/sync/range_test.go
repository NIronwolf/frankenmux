// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// Tests for Range, and for its gate in the budget, pair health and repair.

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
		t.Fatal("[0,1] is not the whole file")
	}
}

func TestUnknownKindIsRefused(t *testing.T) {
	if err := (FrameAlignment{Kind: Kind(9), FPS: 24}).Validate([2]Source{}); err == nil {
		t.Fatal("unknown kind accepted")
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
		t.Fatalf("the plain budget sees a match at %g: %v %v", outside, m, v)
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
	// The same input over the whole file is a valid pair the gate reasons about.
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

// A position without a matching frame is valid = false, so it never starts a repair, never
// starts or extends a pending mismatch, and consumes no attempt; a repair already
// running keeps its stages and deadline.
func TestRepairIgnoresNoMatch(t *testing.T) {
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
		now += 3.1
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
