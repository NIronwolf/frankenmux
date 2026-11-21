// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Consumer-side pieces of scoped alignments (ADR 0004). The mapping and its Range
// live in internal/sync; these are the small decisions the render loop makes
// from them, kept pure so they can be tested without a window.

// measureCounts is what one measurement phase counted, for tests of the counters.
type measureCounts struct {
	Samples, Invalid, Mismatch, NoMatch, Budget int
}

// outsideCounters says which counters one measured sample feeds when its
// reference picture is outside the alignment's Range. The sample is a "no matching
// frame" sample and nothing else (one counter, never the budget); a reference that
// did not land where the control asked is still the control failure it always was,
// reported on its own as an identity mismatch and not counted as no-match.
func outsideCounters(controlFailed bool) (mismatch, noMatch int) {
	if controlFailed {
		return 1, 0
	}
	return 0, 1
}

// noMatchStatus is the status-strip text for a position with no matching frame.
// Missing coverage keeps the existing words; a position outside a scoped
// alignment's Range adds its reason (ADR 0004 point 4). Strip glyphs only.
func noMatchStatus(outsideRange bool) string {
	if outsideRange {
		return " NO MATCH OUTSIDE ALIGNED RANGE"
	}
	return " NO MATCH"
}

// noMatchTitle is the window-title form: the existing text, plus the reason when
// the position is outside the Range.
func noMatchTitle(outsideRange bool) string {
	if outsideRange {
		return " | B: no matching frame (outside aligned range)"
	}
	return " | B: no matching frame"
}

// rangeText is a Range for the readout and the console, in the strip's glyph set.
func rangeText(r timeline.Range) string {
	if r.Whole() {
		return "WHOLE FILE"
	}
	return fmt.Sprintf("%.3f-%.3f", r[0], r[1])
}

// holdReseekGap is the least time, in seconds, between two re-targetings of a
// held follower whose picture is not the one held for A's side of the Range, so a
// seek that lands somewhere else cannot be reissued on every service tick.
const holdReseekGap = 0.25

// reentryLimit is how long a re-entry may wait, in seconds, before it acts on a
// seek that has not finished. See followerReentry.
const reentryLimit = 1.0

type reentryAction int

const (
	reentryNone    reentryAction = iota
	reentrySeek                  // Send B to the mapped picture; it stays paused. Also the one reissue of a stalled seek.
	reentryRelease               // B landed and A is still inside: let B play.
	reentryRehold                // B landed but A is outside (or uncovered) again: send B back to the hold.
	reentryStalled               // The seek is still outstanding after the reissue: keep holding, say so once.
)

// reentryInput is what the re-entry decision reads each service tick.
type reentryInput struct {
	valid  bool // A is inside the Range and B has a picture for it.
	repair bool // A repair transaction is running.
	busy   bool // B has a command or a seek outstanding: the landing is unconfirmed.
	frame  bool // The command and seek are done, but no new-picture notification has come yet.
}

// followerReentry is the release of a held follower (one parked on a hold: A was
// outside the Range, or B had no coverage). It is the single owner of that
// pause/seek/release transaction:
//
//   - A re-entry queues an asynchronous seek while A plays on. B stays paused until
//     the seek has landed, and A is judged again at that moment: inside, B is
//     released; outside again, B is sent back to the held picture.
//   - "Landed" means no command or seek of B is outstanding. A seek to the picture B
//     already shows produces no new-picture notification, so once the command and
//     seek are done a missing notification is waited for reentryLimit and then
//     accepted (the harmless case). An outstanding command or seek is never accepted
//     as landed, however long it takes: after reentryLimit the seek is reissued
//     once, and after another reentryLimit B keeps its hold and the stall is
//     reported once (reentryStalled). B is never unpaused on an unconfirmed landing.
//   - While a repair transaction is running it owns both clocks: the re-entry waits
//     (its timer restarts) and neither starts nor finishes. The repair's release
//     keeps the hold (keepHoldAtRepairRelease).
//
// The zero value is idle.
type followerReentry struct {
	active, retried, warned bool
	since                   float64
}

func (r *followerReentry) reset() { *r = followerReentry{} }

// step decides what to do for a held follower at time now (seconds).
func (r *followerReentry) step(now float64, in reentryInput) reentryAction {
	if !r.active {
		if !in.valid || in.repair {
			return reentryNone
		}
		*r = followerReentry{active: true, since: now}
		return reentrySeek
	}
	if in.repair {
		r.since = now // The repair's seek supersedes ours; give the re-entry a fresh limit after it.
		return reentryNone
	}
	waited := now - r.since
	if in.busy {
		switch {
		case waited < reentryLimit:
		case !r.retried:
			r.retried, r.since = true, now
			return reentrySeek
		case !r.warned:
			r.warned = true
			return reentryStalled
		}
		return reentryNone
	}
	if in.frame && waited < reentryLimit {
		return reentryNone
	}
	r.reset()
	if in.valid {
		return reentryRelease
	}
	return reentryRehold
}

// keepHoldAtRepairRelease says whether a repair's release must leave the follower
// paused. It must whenever B is held for any reason: it is parked on a hold, a
// re-entry is in flight (its landing is not confirmed), or the pair has no mapping
// now (A outside the Range, or B has no picture). Only a free follower is released
// with the reference.
func keepHoldAtRepairRelease(held, reentryActive, valid bool) bool {
	return held || reentryActive || !valid
}
