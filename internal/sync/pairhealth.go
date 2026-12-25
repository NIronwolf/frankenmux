// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
)

// Repair health for a mixed-rate pair.
//
// The playback gate admits any pair inside the overlap budget, so a follower
// can be shown while it is nearly a whole picture stale (reference
// [0.958333, 1.000) with follower [0.920, 0.960) overlap, yet 28 ms after the
// reference appeared the follower should have changed). If repair judged
// health by overlap too, stale episodes that each last less than the
// controller's continuous mismatch window would never add up and a follower
// that is persistently late would never be repaired.
//
// PairHealth therefore measures the follower's lag against the reference's
// presented content time (the same quantity as the budget's late test) and
// smooths it. A transition between two grids shows up as a few milliseconds of
// lag once per picture and averages out; a follower that is persistently late
// by d seconds adds roughly d*d/(2*period) of mean lag and does not.

// LagLimit is the smoothed presented-time lag above which a pair is unhealthy.
// With a follower picture period p, a persistent delay d (d < p) averages
// d*d/(2p) of lag, so 2 ms corresponds to a delay near 13 ms at 25 fps: a
// follower later than that is repaired, a smaller delay is tolerated. It is a
// proposed bound, chosen well above the lag ordinary transitions and loop
// jitter produce (a fraction of a millisecond averaged).
const LagLimit = .002

// LagWindow is the time constant of the lag smoothing, in seconds. It sets how
// long a persistent delay must last before it is repaired (a delay of 30 ms
// crosses LagLimit in well under a second) and how little a single stall of a
// picture or two moves the average.
const LagWindow = .5

// healthGap is the longest silence between observations that keeps the state;
// a longer one (paused, controlled, repairing) starts afresh, so lag from before
// is not charged to the pair after a seek.
const healthGap = .25

// HealthSample is what the last Observe measured, for tracing a repair. Times
// are seconds. Elapsed is how long the reference picture had been on screen
// (the committed one, or the candidate while the display is stalled); Distance
// is the follower picture's content-time distance from the reference's presented
// instant (the unsigned InstantError, early or late); Smoothed is the averaged
// distance the controller judges. Dated is false until the first reference change
// after a reset. Stalled marks a committed reference held past its own picture,
// so the distance was taken on the candidate pair instead; Held marks that
// nothing could be measured (both held), and Distance is zero for it and for an
// undated sample.
type HealthSample struct {
	Elapsed, Distance, Smoothed float64
	Dated, Stalled, Held        bool
}

// refClock dates a reference picture from the first observation of it.
type refClock struct {
	ref, seen    float64
	known, dated bool
}

// observe returns how long ref has been seen, and whether that is known: the
// picture showing at the first observation after a reset is undated.
func (c *refClock) observe(now, ref float64) (elapsed float64, dated bool) {
	if !c.known || ref != c.ref {
		c.ref, c.seen, c.dated, c.known = ref, now, c.known, true
	}
	return now - c.seen, c.dated
}

// PairHealth is the pure repair-health decision for a mixed-rate pair. The
// caller supplies the clock; the zero value is ready. Reset it when a repair
// finishes.
type PairHealth struct {
	lag, last            float64
	started              bool
	committed, candidate refClock
	sample               HealthSample
}

// Reset forgets the lag and when the reference pictures appeared.
func (h *PairHealth) Reset() { *h = PairHealth{} }

// Lag is the smoothed presented-time lag in seconds.
func (h *PairHealth) Lag() float64 { return h.lag }

// Last is the measurement of the most recent Observe.
func (h *PairHealth) Last() HealthSample { return h.sample }

// Observe scores the pair at time now in seconds. candidate holds the newest
// decoded pair (reference and follower local PTS, not yet shown); committed holds
// the pair on screen, which the gate may keep older than the candidate.
//
// Two things are judged. The candidate pair must overlap in content time (the
// players have not drifted a whole picture apart): valid is false when no follower
// picture overlaps the candidate reference picture (missing coverage), and an
// outside pair is unhealthy at once. The committed pair is what a viewer sees, so
// the lag is measured on it: the distance, early or late, between the committed
// follower picture and the reference's presented instant. That includes a
// follower the gate is withholding while the players drift, as well as one it is
// showing. healthy is false while the candidate is outside overlap or the
// smoothed distance exceeds LagLimit.
//
// The reference's time on screen is dated from the first observation of each
// committed picture, so the picture showing at the first observation is undated
// and contributes no distance until the reference changes.
//
// Presentation stall. A committed reference held past its own picture has no
// presented instant, so the committed pair says nothing about the players while
// the display is stalled. Observe then falls back to the candidate pair, dated
// from the candidate reference's own changes: players that drift while the
// display stalls are still caught, and the display stall itself, which a seek
// of the players cannot repair, is not charged to the follower. Known limit: if
// the candidate reference is held past its picture too (decoding stalled as
// well), nothing is measured (Held) and only the overlap check applies.
func (h *PairHealth) Observe(now float64, ref, follower Source, candidate, committed [2]float64) (healthy, valid bool) {
	return h.ObserveIn(Range{}, now, ref, follower, candidate, committed)
}

// ObserveIn is Observe for a mapping that holds only inside r (one segment). A candidate
// reference picture outside r has no mapping: valid is false and the state is
// reset, exactly as for missing coverage, so it is never unhealthy and never
// starts or extends a repair. The zero Range is the whole file.
func (h *PairHealth) ObserveIn(r Range, now float64, ref, follower Source, candidate, committed [2]float64) (healthy, valid bool) {
	matched, valid := BudgetMatchesIn(r, ref, follower, candidate[0], candidate[1])
	if !valid {
		h.Reset()
		return false, false
	}
	if h.started && now-h.last > healthGap {
		h.Reset()
	}
	distance := func(pair [2]float64, elapsed float64) (d float64, held, ok bool) {
		r, f, ok := pairFrames(ref, follower, pair[0], pair[1])
		if !ok {
			return 0, false, false
		}
		if elapsed > r.End-r.Start {
			return 0, true, true
		}
		return InstantError(PresentedInstant(r, elapsed), f), false, true
	}
	elapsed, dated := h.committed.observe(now, committed[0])
	kElapsed, kDated := h.candidate.observe(now, candidate[0])
	s := HealthSample{Elapsed: elapsed, Dated: dated}
	if dated {
		d, held, ok := distance(committed, elapsed)
		s.Distance = d
		if ok && held {
			s.Stalled = true
			s.Elapsed = kElapsed
			s.Distance = 0
			if kDated {
				d, kHeld, ok := distance(candidate, kElapsed)
				if ok && !kHeld {
					s.Distance = d
				} else if ok {
					s.Held = true
				}
			}
		}
	}
	dt := 0.
	if h.started {
		dt = now - h.last
	}
	h.lag += (s.Distance - h.lag) * (1 - math.Exp(-dt/LagWindow))
	h.last, h.started = now, true
	s.Smoothed = h.lag
	h.sample = s
	return matched && h.lag <= LagLimit, true
}

// pairFrames returns the reference picture (in the follower's local time) and
// the shown follower picture, both from packet intervals; ok is false without
// them.
func pairFrames(ref, follower Source, refPTS, shownPTS float64) (r, f Frame, ok bool) {
	if len(ref.Frames) == 0 || len(follower.Frames) == 0 || !Finite(refPTS) || !Finite(shownPTS) {
		return Frame{}, Frame{}, false
	}
	ri, found := ref.Frames.At(ref.ObservedStart(refPTS))
	if !found {
		return Frame{}, Frame{}, false
	}
	fi, found := follower.Frames.At(follower.ObservedStart(shownPTS))
	if !found {
		return Frame{}, Frame{}, false
	}
	shift := ref.Offset - follower.Offset
	return Frame{Start: ref.Frames[ri].Start + shift, End: ref.Frames[ri].End + shift}, follower.Frames[fi], true
}

// TraceLine formats one health observation for the repair trace: the label
// (before or during the hold), the clock, what Observe measured, and the candidate
// (newest decoded) and committed (on screen) picture timestamps of both sources,
// reference first. Times are printed in milliseconds except the picture
// timestamps, which are seconds.
func TraceLine(label string, now float64, s HealthSample, candidate, committed [2]float64) string {
	return fmt.Sprintf("repair_trace %s t_ms=%.1f elapsed_ms=%.2f dated=%t stalled=%t held=%t distance_ms=%.2f smoothed_ms=%.3f ref_committed=%.6f ref_candidate=%.6f fol_committed=%.6f fol_candidate=%.6f",
		label, now*1000, s.Elapsed*1000, s.Dated, s.Stalled, s.Held, s.Distance*1000, s.Smoothed*1000, committed[0], candidate[0], committed[1], candidate[1])
}

// HealthTrace keeps the most recent health observations, bounded, for the
// repair trace. The zero value is ready.
type HealthTrace struct {
	rows  [48]TraceRow
	total int
}

// TraceRow is one observation: the clock, what Observe measured, and the
// candidate and committed picture timestamps (reference first).
type TraceRow struct {
	Now                  float64
	Sample               HealthSample
	Candidate, Committed [2]float64
}

// Add records an observation, overwriting the oldest once 48 are held.
func (t *HealthTrace) Add(r TraceRow) {
	t.rows[t.total%len(t.rows)] = r
	t.total++
}

// Len is how many observations have been added in all; it marks a position for
// Since.
func (t *HealthTrace) Len() int { return t.total }

// Last returns up to n of the most recent observations, oldest first: fewer when
// fewer have been added or n exceeds what is retained.
func (t *HealthTrace) Last(n int) []TraceRow { return t.Since(t.total - max(n, 0)) }

// Since returns the observations added at or after mark (a value of Len), oldest
// first, limited to those still retained; a mark in the future or before the
// start is clamped.
func (t *HealthTrace) Since(mark int) []TraceRow {
	from := max(mark, 0, t.total-len(t.rows))
	if from >= t.total {
		return nil
	}
	rows := make([]TraceRow, 0, t.total-from)
	for n := from; n < t.total; n++ {
		rows = append(rows, t.rows[n%len(t.rows)])
	}
	return rows
}

// BudgetGate is the presentation gate for a mixed-rate pair in steady playback.
// candidate is the newest decoded pair, front the pair on screen (reference
// first). matched is true when the pair that would be on screen after this
// present is inside the overlap budget; valid is false when the follower has no
// picture overlapping the reference picture (missing coverage). The candidate
// pair is shown whole when it is inside the budget. Otherwise the follower
// alone may move on to its candidate with the reference picture already on
// screen (keepRef), or the reference alone to its candidate with the follower
// picture already on screen (keepFollower), when that pair is inside the budget;
// with neither, nothing is committed and matched is false.
func BudgetGate(ref, follower Source, candidate, front [2]float64) (matched, valid, keepRef, keepFollower bool) {
	return BudgetGateIn(Range{}, ref, follower, candidate, front)
}

// BudgetGateIn is BudgetGate for a mapping that holds only inside r (one segment): a candidate
// reference picture outside r is valid = false and commits nothing through this
// gate, whatever the front pair is; the caller holds the follower instead. The
// zero Range is the whole file.
func BudgetGateIn(r Range, ref, follower Source, candidate, front [2]float64) (matched, valid, keepRef, keepFollower bool) {
	matched, valid = BudgetMatchesIn(r, ref, follower, candidate[0], candidate[1])
	if matched {
		return matched, valid, false, false
	}
	if !valid && Finite(candidate[0]) && !r.Contains(ref.ObservedStart(candidate[0])) {
		return false, false, false, false
	}
	if m, _ := BudgetMatchesIn(r, ref, follower, candidate[0], front[1]); m {
		return true, valid, false, true
	}
	if m, _ := BudgetMatchesIn(r, ref, follower, front[0], candidate[1]); m {
		return true, valid, true, false
	}
	return false, valid, false, false
}
