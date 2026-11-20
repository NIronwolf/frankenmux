// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
	"testing"
)

// sim steps a reference at refFPS and a follower at folFPS through the real
// PairHealth and Repair controllers. The reference shows the picture containing
// the clock; the follower shows the picture containing the clock minus
// delay(t): positive is a follower running late, negative one running ahead.
// Observation times advance by cadence with a deterministic jitter and start at
// phase, as a polling loop's would. A repair seek does not have to remove the
// offset at once: afterSeek(s) gives the delay s seconds after the seek.
type sim struct {
	ref, fol         Source
	refFPS, folFPS   float64
	end              float64
	cadence, phase   float64
	jitter           float64 // Fraction of the cadence each step may vary by.
	refObsDelay      float64 // The reference picture is seen this late.
	delay            func(t float64) float64
	afterSeek        func(s float64) float64 // Nil: the seek removes the delay.
	overlapOnly      bool                    // Feed the controller the overlap rule alone.
	holds, seeks     []float64
	maxLag, finalLag float64
}

func newSim(t *testing.T, refFPS, folFPS float64) *sim {
	t.Helper()
	return &sim{
		ref: Source{Frames: budgetGrid(t, refFPS, 0, int(60*refFPS))}, fol: Source{Frames: budgetGrid(t, folFPS, 0, int(60*folFPS))},
		refFPS: refFPS, folFPS: folFPS, end: 20, cadence: .001,
		delay: func(float64) float64 { return 0 },
	}
}

func (s *sim) pic(fps, c float64) float64 { return math.Floor(math.Max(0, c)*fps+1e-9) / fps }

// run executes the simulation and returns it for inspection.
func (s *sim) run() *sim {
	var health PairHealth
	var repair Repair
	var seeked bool
	var seekAt float64
	rng := uint32(12345)
	next := func() float64 { rng = rng*1664525 + 1013904223; return float64(rng>>8)/float64(1<<24) - .5 }
	settled := false
	for t := s.phase; t < s.end; t += s.cadence * (1 + s.jitter*next()) {
		d := s.delay(t)
		if seeked {
			d = 0
			if s.afterSeek != nil {
				d = s.afterSeek(t - seekAt)
			}
		}
		refPTS := s.pic(s.refFPS, t-s.refObsDelay)
		shown := s.pic(s.folFPS, t-d)
		pair := [2]float64{refPTS, shown}
		var matched, valid bool
		if s.overlapOnly {
			matched, valid = BudgetMatches(s.ref, s.fol, refPTS, shown)
		} else {
			// The gate commits the candidate whenever it is inside the budget, so
			// committed and candidate coincide in this schedule.
			matched, valid = health.Observe(t, s.ref, s.fol, pair, pair)
			s.finalLag = health.Lag()
			s.maxLag = math.Max(s.maxLag, s.finalLag)
		}
		switch repair.UpdateMatch(t, matched, valid, false, settled, false) {
		case RepairHold:
			s.holds = append(s.holds, t)
		case RepairSeek:
			seeked, seekAt, settled = true, t, true
			s.seeks = append(s.seeks, t)
		case RepairRelease:
			settled = false
			health.Reset()
		}
	}
	return s
}

var healthPairs = [][2]float64{{24, 25}, {25, 24}, {24000. / 1001, 25}, {25, 24000. / 1001}, {24000. / 1001, 24}, {24, 24000. / 1001}}

func name(p [2]float64) string { return fmt.Sprintf("%.3f/%.3f fps", p[0], p[1]) }

// Ordinary grid transitions, with the follower anywhere from on time to 2 ms
// late or 2 ms ahead, never trigger a repair.
func TestPairHealthOrdinaryTransitionsNeverRepair(t *testing.T) {
	for _, p := range healthPairs {
		for _, late := range []float64{-.002, -.001, 0, .001, .002} {
			s := newSim(t, p[0], p[1])
			s.end = 30
			s.delay = func(float64) float64 { return late }
			if s.run(); len(s.holds) != 0 {
				t.Errorf("%s, follower %+.0f ms: repairs at %v", name(p), late*1000, s.holds)
			}
		}
	}
}

// Mirrored schedules: a follower that runs ahead, and one that advances to the
// later overlapping picture near the end of each reference picture (the last
// fifth of it, up to 8 ms early), is healthy and must not repair. Neither may a
// follower early by less than the repair bound for a whole run.
func TestPairHealthAheadScheduleDoesNotRepair(t *testing.T) {
	for _, p := range healthPairs {
		for _, lead := range []float64{.001, .002, .005, .008} {
			s := newSim(t, p[0], p[1])
			s.end = 30
			s.delay = func(tt float64) float64 {
				if u := tt*p[0] - math.Floor(tt*p[0]); u > .8 {
					return -lead
				}
				return 0
			}
			if s.run(); len(s.holds) != 0 {
				t.Errorf("%s, follower advances %.0f ms early near the reference's end: repairs at %v (max smoothed %.2f ms)", name(p), lead*1000, s.holds, s.maxLag*1000)
			}
			s = newSim(t, p[0], p[1])
			s.end = 30
			s.delay = func(float64) float64 { return -lead }
			if s.run(); len(s.holds) != 0 {
				t.Errorf("%s, follower %.0f ms ahead throughout: repairs at %v (max smoothed %.2f ms)", name(p), lead*1000, s.holds, s.maxLag*1000)
			}
		}
	}
}

// Observation cadence and phase do not matter: from half a millisecond to 5 ms
// between observations, at several phases and with jittered timing, ordinary
// transitions never repair, and a persistent 30 ms delay (late or ahead) is
// repaired exactly once within a second.
func TestPairHealthCadenceAndPhase(t *testing.T) {
	for _, p := range healthPairs {
		for _, cadence := range []float64{.0005, .001, .002, .005} {
			for _, phase := range []float64{0, .37, .8} {
				for _, jitter := range []float64{0, .6} {
					for _, ref := range []float64{0, .005} { // Reference seen late by 0 or 5 ms.
						s := newSim(t, p[0], p[1])
						s.cadence, s.phase, s.jitter, s.refObsDelay, s.end = cadence, phase*cadence, jitter, ref, 20
						if s.run(); len(s.holds) != 0 {
							t.Errorf("%s cadence %.1f ms phase %.2f jitter %.1f ref seen %.0f ms late: ordinary playback repaired at %v", name(p), cadence*1000, phase, jitter, ref*1000, s.holds)
						}
					}
					for _, d := range []float64{.03, -.03} {
						s := newSim(t, p[0], p[1])
						s.cadence, s.phase, s.jitter, s.end = cadence, phase*cadence, jitter, 12
						s.delay = func(tt float64) float64 {
							if tt >= 2 {
								return d
							}
							return 0
						}
						if s.run(); len(s.holds) != 1 || s.holds[0] > 3 {
							t.Errorf("%s cadence %.1f ms phase %.2f jitter %.1f delay %+.0f ms: repairs at %v, want one within a second", name(p), cadence*1000, phase, jitter, d*1000, s.holds)
						}
					}
				}
			}
		}
	}
}

// A follower that stays late is repaired within a second, once, and the pair
// stays healthy afterwards. The same 20 ms delay is invisible to the overlap
// rule alone, which is the defect of the first gate.
func TestPairHealthPersistentDelayIsRepaired(t *testing.T) {
	for _, p := range healthPairs {
		period := 1 / p[1]
		for _, d := range []float64{.02, .03, -.02, -.03} {
			if math.Abs(d) >= period {
				continue
			}
			s := newSim(t, p[0], p[1])
			s.end = 12
			s.delay = func(tt float64) float64 {
				if tt >= 2 {
					return d
				}
				return 0
			}
			s.run()
			if len(s.holds) != 1 {
				t.Errorf("%s, %+.0f ms delay: %d repairs at %v, want one", name(p), d*1000, len(s.holds), s.holds)
				continue
			}
			if s.holds[0] < 2 || s.holds[0] > 3 {
				t.Errorf("%s, %+.0f ms delay: repaired at %.3f, want within 1 s of 2", name(p), d*1000, s.holds[0])
			}
		}
	}
	s := newSim(t, 24, 25)
	s.end = 12
	s.delay = func(tt float64) float64 {
		if tt >= 2 {
			return .02
		}
		return 0
	}
	s.overlapOnly = true
	if s.run(); len(s.holds) != 0 {
		t.Errorf("overlap-only controller repaired at %v; the case no longer shows the defect", s.holds)
	}
}

// A seek does not necessarily remove the offset at once: the follower can still
// be late by a decaying residual for a few pictures. That must not cause a second
// repair. A seek that removes none of it is bounded by the controller's two
// attempts per episode, not a loop.
func TestPairHealthResidualAfterSeekDoesNotChurn(t *testing.T) {
	residuals := map[string]func(s float64) float64{
		"linear 4 pictures":        func(s float64) float64 { return math.Max(0, .03*(1-s/.16)) },
		"halving each 40 ms":       func(s float64) float64 { return .03 * math.Pow(.5, s/.04) },
		"linear 8 pictures, 15":    func(s float64) float64 { return math.Max(0, .015*(1-s/.32)) },
		"ahead, linear 4 pictures": func(s float64) float64 { return -math.Max(0, .03*(1-s/.16)) },
	}
	for _, p := range healthPairs {
		for label, res := range residuals {
			s := newSim(t, p[0], p[1])
			s.end = 14
			s.delay = func(tt float64) float64 {
				if tt >= 2 {
					return .03
				}
				return 0
			}
			s.afterSeek = res
			if label[:5] == "ahead" {
				s.delay = func(tt float64) float64 {
					if tt >= 2 {
						return -.03
					}
					return 0
				}
			}
			if s.run(); len(s.holds) != 1 {
				t.Errorf("%s, residual %s: %d repairs at %v, want one", name(p), label, len(s.holds), s.holds)
			}
		}
		// The seek removes nothing: the controller stops after its two attempts.
		s := newSim(t, p[0], p[1])
		s.end = 20
		s.delay = func(tt float64) float64 {
			if tt >= 2 {
				return .03
			}
			return 0
		}
		s.afterSeek = func(float64) float64 { return .03 }
		if s.run(); len(s.holds) > 2 {
			t.Errorf("%s, seek that fixes nothing: %d repairs at %v, want at most 2", name(p), len(s.holds), s.holds)
		}
	}
}

// A delay below the limit is tolerated, and a pair with no coverage is invalid.
func TestPairHealthTolerance(t *testing.T) {
	s := newSim(t, 24, 25)
	s.end = 20
	s.delay = func(tt float64) float64 {
		if tt >= 2 {
			return .008
		}
		return 0
	}
	if s.run(); len(s.holds) != 0 {
		t.Errorf("8 ms delay repaired at %v", s.holds)
	}
	var h PairHealth
	if healthy, valid := h.Observe(0, s.ref, s.fol, [2]float64{100, 0}, [2]float64{100, 0}); healthy || valid {
		t.Error("reference past the follower's coverage must be invalid")
	}
}

// The lag is judged on the committed pair, the one on screen, not on a
// candidate the gate has not shown. A candidate that is ahead while the
// committed follower stays on time does not accumulate lag; a committed follower
// held back while the candidate keeps moving does.
func TestPairHealthJudgesTheCommittedPair(t *testing.T) {
	s := newSim(t, 24, 25)
	var onTime, held PairHealth
	for step := 0; step < 3000; step++ {
		tt := float64(step) / 1000
		ref := s.pic(24, tt)
		right := s.pic(25, tt)
		early := s.pic(25, tt+.03)
		onTime.Observe(tt, s.ref, s.fol, [2]float64{ref, early}, [2]float64{ref, right})
		// Committed follower stuck on the picture it showed at 1 s while the
		// candidate follows the clock.
		stuck := s.pic(25, 1)
		held.Observe(tt, s.ref, s.fol, [2]float64{ref, right}, [2]float64{ref, math.Min(right, stuck)})
	}
	if onTime.Lag() > LagLimit {
		t.Errorf("an early candidate with an on-time committed picture accumulated %.2f ms", onTime.Lag()*1000)
	}
	if held.Lag() <= LagLimit {
		t.Errorf("a stuck committed picture accumulated only %.2f ms", held.Lag()*1000)
	}
	if last := held.Last(); !last.Dated || last.Smoothed != held.Lag() || last.Distance <= 0 {
		t.Errorf("last sample %+v", last)
	}
}

// Observations separated by a pause start afresh: lag from before a seek is not
// charged to the pair after it.
func TestPairHealthResetsAcrossGaps(t *testing.T) {
	s := newSim(t, 24, 25)
	var h PairHealth
	// 2 s of a follower stuck 30 ms late.
	for step := 0; step < 2000; step++ {
		tt := float64(step) / 1000
		pair := [2]float64{s.pic(24, tt), s.pic(25, tt-.03)}
		h.Observe(tt, s.ref, s.fol, pair, pair)
	}
	if h.Lag() <= LagLimit {
		t.Fatalf("lag %g not above the limit", h.Lag())
	}
	h.Observe(5, s.ref, s.fol, [2]float64{5, 5}, [2]float64{5, 5}) // after a 3 s silence
	if h.Lag() != 0 {
		t.Errorf("lag %g after a gap, want 0", h.Lag())
	}
}

// The repair trace line carries every field the owner needs to judge a repair,
// in a fixed order that can be grepped.
func TestTraceLine(t *testing.T) {
	got := TraceLine("before", 1.1469, HealthSample{Elapsed: .0123, Distance: .0071, Smoothed: .00234, Dated: true}, [2]float64{3.045, 3.08}, [2]float64{3.003, 3.04})
	want := "repair_trace before t_ms=1146.9 elapsed_ms=12.30 dated=true stalled=false held=false distance_ms=7.10 smoothed_ms=2.340 ref_committed=3.003000 ref_candidate=3.045000 fol_committed=3.040000 fol_candidate=3.080000"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// The trace keeps at most 48 observations and never indexes outside them: a
// repair with fewer than 40 observations returns what exists, and a ring that
// has wrapped returns the most recent in order.
func TestHealthTraceBounds(t *testing.T) {
	row := func(n int) TraceRow { return TraceRow{Now: float64(n)} }
	nows := func(rows []TraceRow) []int {
		out := make([]int, len(rows))
		for i, r := range rows {
			out[i] = int(r.Now)
		}
		return out
	}
	seq := func(from, to int) []int {
		var out []int
		for n := from; n < to; n++ {
			out = append(out, n)
		}
		return out
	}
	same := func(a, b []int) bool {
		if len(a) != len(b) {
			return false
		}
		for i := range a {
			if a[i] != b[i] {
				return false
			}
		}
		return true
	}
	var tr HealthTrace
	if got := tr.Last(40); len(got) != 0 {
		t.Errorf("empty trace returned %d rows", len(got))
	}
	// Fewer than 40 observations (the reported panic: 30 rows, Last(40)).
	for n := 0; n < 30; n++ {
		tr.Add(row(n))
	}
	if got := nows(tr.Last(40)); !same(got, seq(0, 30)) {
		t.Errorf("30 observations, Last(40): %v", got)
	}
	if got := nows(tr.Since(0)); !same(got, seq(0, 30)) {
		t.Errorf("Since(0): %v", got)
	}
	// Exactly full, then wrapped.
	for n := 30; n < 48; n++ {
		tr.Add(row(n))
	}
	if got := nows(tr.Last(48)); !same(got, seq(0, 48)) {
		t.Errorf("full ring, Last(48): %v", got)
	}
	for n := 48; n < 130; n++ {
		tr.Add(row(n))
	}
	if got := nows(tr.Last(40)); !same(got, seq(90, 130)) {
		t.Errorf("wrapped, Last(40): %v", got)
	}
	if got := nows(tr.Last(1000)); !same(got, seq(82, 130)) {
		t.Errorf("wrapped, Last(1000) must be the 48 retained: %v", got)
	}
	if got := tr.Last(0); len(got) != 0 {
		t.Errorf("Last(0): %d rows", len(got))
	}
	if got := tr.Last(-5); len(got) != 0 {
		t.Errorf("Last(-5): %d rows", len(got))
	}
	// A mark taken before a wrap keeps only what is retained; marks outside the
	// range clamp.
	if got := nows(tr.Since(100)); !same(got, seq(100, 130)) {
		t.Errorf("Since(100): %v", got)
	}
	if got := nows(tr.Since(10)); !same(got, seq(82, 130)) {
		t.Errorf("Since(10) after a wrap: %v", got)
	}
	if got := tr.Since(130); len(got) != 0 {
		t.Errorf("Since(Len): %d rows", len(got))
	}
	if got := tr.Since(500); len(got) != 0 {
		t.Errorf("Since(future): %d rows", len(got))
	}
	if got := nows(tr.Since(-3)); !same(got, seq(82, 130)) {
		t.Errorf("Since(-3): %v", got)
	}
	if tr.Len() != 130 {
		t.Errorf("Len %d", tr.Len())
	}
}
