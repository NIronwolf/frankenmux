// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// gateSim drives the presentation gate (BudgetGate), the committed picture
// state, PairHealth and Repair together at 1 ms, with the repair sequence as the
// renderer runs it: a hold stops both players, the seek keeps them busy for
// seekLatency, and afterwards the players resume from the residual delay the seek
// left. The reference player is always on time; the follower player lags (or
// leads) by delay(t) until the first seek, then by afterSeek(s) with s the
// seconds since the seek finished. While displayStall(t) is true nothing is
// committed (the display is stalled) though the players keep going.
type gateSim struct {
	ref, fol       Source
	refFPS, folFPS float64
	end            float64
	delay          func(t float64) float64
	afterSeek      func(s float64) float64
	seekLatency    float64
	displayStall   func(t float64) bool
	holds, seeks   []float64
	front          [2]float64
	// withheld counts ticks on which the committed pair differs from the
	// candidate pair: the gate is keeping an older picture on screen.
	withheld int
}

func newGateSim(t *testing.T, refFPS, folFPS float64) *gateSim {
	t.Helper()
	return &gateSim{
		ref: Source{Frames: budgetGrid(t, refFPS, 0, int(60*refFPS))}, fol: Source{Frames: budgetGrid(t, folFPS, 0, int(60*folFPS))},
		refFPS: refFPS, folFPS: folFPS, end: 20, seekLatency: .03,
		delay:     func(float64) float64 { return 0 },
		afterSeek: func(float64) float64 { return 0 },
	}
}

func (s *gateSim) pic(fps, c float64) float64 { return math.Floor(math.Max(0, c)*fps+1e-9) / fps }

func (s *gateSim) run() *gateSim {
	var health PairHealth
	var repair Repair
	var cand [2]float64
	frozen, seeking, seeked, settled := false, false, false, false
	var seekDone float64
	s.front = [2]float64{0, 0}
	for step := 0; float64(step)/1000 < s.end; step++ {
		t := float64(step) / 1000
		if seeking && t >= seekDone {
			seeking, seeked, settled = false, true, true
		}
		if !frozen {
			d := s.delay(t)
			if seeked {
				d = s.afterSeek(t - seekDone)
			}
			cand = [2]float64{s.pic(s.refFPS, t), s.pic(s.folFPS, t-d)}
		}
		if !seeking && (s.displayStall == nil || !s.displayStall(t)) {
			matched, valid, keepRef, keepFollower := BudgetGate(s.ref, s.fol, cand, s.front)
			if matched || !valid {
				if !keepRef {
					s.front[0] = cand[0]
				}
				if !keepFollower {
					s.front[1] = cand[1]
				}
			}
		}
		if s.front != cand {
			s.withheld++
		}
		healthy, valid := health.Observe(t, s.ref, s.fol, cand, s.front)
		switch repair.UpdateMatch(t, healthy, valid, seeking, settled, false) {
		case RepairHold:
			s.holds = append(s.holds, t)
			frozen = true
		case RepairSeek:
			s.seeks = append(s.seeks, t)
			seeking, seekDone, seeked = true, t+s.seekLatency, false
		case RepairRelease:
			frozen, settled = false, false
			health.Reset()
		}
	}
	return s
}

// onFrom is a delay that starts at t0 and stays at d.
func onFrom(t0, d float64) func(float64) float64 {
	return func(t float64) float64 {
		if t >= t0 {
			return d
		}
		return 0
	}
}

// A follower the gate is withholding (60 ms is more than a picture, so its
// candidate is outside overlap and the committed picture stays stale) is repaired
// once, and once the seek's residual has decayed the gate commits again and the
// pair stays healthy: no hold, repair, hold loop.
func TestGateRepairRecoversWithoutALoop(t *testing.T) {
	residuals := map[string]func(float64) float64{
		"seek removes it":        func(float64) float64 { return 0 },
		"decays over 4 pictures": func(s float64) float64 { return math.Max(0, .06*(1-s/.16)) },
		"decays over 8 pictures": func(s float64) float64 { return math.Max(0, .06*(1-s/.32)) },
		"ahead, decays over 4":   nil, // filled below
		"halves every 40 ms":     func(s float64) float64 { return .06 * math.Pow(.5, s/.04) },
		"decays over 1/2 s":      func(s float64) float64 { return math.Max(0, .06*(1-s/.5)) },
	}
	for _, p := range healthPairs {
		for label, res := range residuals {
			sign := 1.
			if label == "ahead, decays over 4" {
				sign = -1
				res = func(s float64) float64 { return math.Max(0, .06*(1-s/.16)) }
			}
			s := newGateSim(t, p[0], p[1])
			s.end = 15
			s.delay = onFrom(2, sign*.06)
			s.afterSeek = func(x float64) float64 { return sign * res(x) }
			s.run()
			if s.withheld == 0 {
				t.Errorf("%s, %s: the gate never withheld the follower; the case does not test the withheld path", name(p), label)
			}
			if len(s.holds) != 1 {
				t.Errorf("%s, %s: %d repairs at %v, want one", name(p), label, len(s.holds), s.holds)
			}
			if m, v := BudgetMatches(s.ref, s.fol, s.pic(p[0], 14.99), s.front[1]); !m || !v {
				t.Errorf("%s, %s: committed follower %.3f is not inside the budget at the end", name(p), label, s.front[1])
			}
		}
	}
}

// A seek that leaves the follower as it was (a stuck player) is bounded by the
// controller's two attempts per episode and its cooldown, not a loop.
func TestGateRepairWithFailedSeekIsBounded(t *testing.T) {
	for _, p := range healthPairs {
		for _, d := range []float64{.06, -.06, .03} {
			s := newGateSim(t, p[0], p[1])
			s.end = 30
			s.delay = onFrom(2, d)
			s.afterSeek = func(float64) float64 { return d }
			s.run()
			if len(s.holds) > 2 {
				t.Errorf("%s, delay %+.0f ms never fixed: %d repairs at %v, want at most 2", name(p), d*1000, len(s.holds), s.holds)
			}
		}
	}
}

// With no fault the gate commits the follower at its own instants and nothing is
// repaired, including while the display stalls (the players are fine).
func TestGateHealthyPlaybackAndDisplayStall(t *testing.T) {
	for _, p := range healthPairs {
		s := newGateSim(t, p[0], p[1])
		s.run()
		if len(s.holds) != 0 || s.withheld != 0 {
			t.Errorf("%s: healthy playback repaired at %v, withheld %d ticks", name(p), s.holds, s.withheld)
		}
		s = newGateSim(t, p[0], p[1])
		s.displayStall = func(t float64) bool { return t >= 3 && t < 5 }
		s.run()
		if len(s.holds) != 0 {
			t.Errorf("%s: a 2 s display stall with healthy players repaired at %v", name(p), s.holds)
		}
	}
}

// A stalled committed reference hides lag on the committed pair. Players that
// drift while the display is stalled are still caught, because the measurement
// falls back to the candidate pair; without that fallback they are not.
func TestGateDriftDuringDisplayStallIsRepaired(t *testing.T) {
	for _, p := range healthPairs {
		for _, d := range []float64{.03, -.03} {
			s := newGateSim(t, p[0], p[1])
			s.end = 8
			s.displayStall = func(t float64) bool { return t >= 2 && t < 7 }
			s.delay = onFrom(2.5, d)
			s.run()
			if len(s.holds) != 1 || s.holds[0] < 2.5 || s.holds[0] > 4 {
				t.Errorf("%s, %+.0f ms drift during a stall from 2 s: repairs at %v, want one within 1.5 s of 2.5 s", name(p), d*1000, s.holds)
			}
		}
	}
}

// The health sample says when the committed pair was stalled.
func TestPairHealthStallFallback(t *testing.T) {
	ref, fol := Source{Frames: budgetGrid(t, 24, 0, 480)}, Source{Frames: budgetGrid(t, 25, 0, 500)}
	var h PairHealth
	committed := [2]float64{ref.Frames[10].Start, fol.Frames[10].Start}
	// The committed reference changes once (so it is dated), then stays.
	h.Observe(0, ref, fol, [2]float64{ref.Frames[9].Start, fol.Frames[9].Start}, [2]float64{ref.Frames[9].Start, fol.Frames[9].Start})
	for step := 1; step < 400; step++ {
		now := float64(step) / 1000
		cand := [2]float64{ref.Frames[10+int(now*24)].Start, fol.Frames[10+int(now*25)].Start}
		h.Observe(now, ref, fol, cand, committed)
	}
	last := h.Last()
	if !last.Stalled || last.Held || !last.Dated {
		t.Errorf("sample %+v: want a stalled committed reference measured on the candidates", last)
	}
	// Candidates stalled too: nothing to measure.
	var both PairHealth
	for step := 0; step < 400; step++ {
		both.Observe(float64(step)/1000, ref, fol, committed, committed)
	}
	if last := both.Last(); last.Dated || last.Stalled {
		// Nothing ever changed, so nothing was ever dated.
		t.Errorf("sample %+v: nothing changed, nothing should be dated", last)
	}
	var moved PairHealth
	moved.Observe(0, ref, fol, [2]float64{ref.Frames[9].Start, fol.Frames[9].Start}, [2]float64{ref.Frames[9].Start, fol.Frames[9].Start})
	for step := 1; step < 400; step++ {
		moved.Observe(float64(step)/1000, ref, fol, committed, committed)
	}
	if last := moved.Last(); !last.Stalled || !last.Held {
		t.Errorf("sample %+v: both references held past their pictures, want Stalled and Held", last)
	}
}

// BudgetGate commits the follower alone, or the reference alone, when only that
// pair is inside the budget, and nothing when neither is.
func TestBudgetGateChoices(t *testing.T) {
	ref, fol := Source{Frames: budgetGrid(t, 24, 0, 480)}, Source{Frames: budgetGrid(t, 25, 0, 500)}
	// Reference picture 71 spans 2.958..3.0; follower 73 and 74 overlap it.
	r71, f73, f74, f76 := ref.Frames[71].Start, fol.Frames[73].Start, fol.Frames[74].Start, fol.Frames[76].Start
	r72 := ref.Frames[72].Start
	for _, c := range []struct {
		name                      string
		cand, front               [2]float64
		matched, keepRef, keepFol bool
	}{
		{"candidate inside", [2]float64{r71, f74}, [2]float64{r71, f73}, true, false, false},
		{"follower only moved", [2]float64{r71, f76}, [2]float64{r71, f73}, true, false, true},
		{"reference only moved", [2]float64{r72, f73}, [2]float64{r71, f74}, true, true, false},
		{"neither", [2]float64{r71, f76}, [2]float64{ref.Frames[80].Start, fol.Frames[90].Start}, false, false, false},
	} {
		matched, valid, keepRef, keepFol := BudgetGate(ref, fol, c.cand, c.front)
		// The "follower only moved" case: candidate follower 76 is outside, front
		// follower 73 is inside with the candidate reference.
		if !valid || matched != c.matched || keepRef != c.keepRef || keepFol != c.keepFol {
			t.Errorf("%s: matched %t keepRef %t keepFollower %t, want %t %t %t", c.name, matched, keepRef, keepFol, c.matched, c.keepRef, c.keepFol)
		}
	}
}
