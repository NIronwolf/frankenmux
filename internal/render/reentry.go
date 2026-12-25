// SPDX-License-Identifier: GPL-3.0-or-later
package render

// Release of a follower that was held because it has no picture for A's position:
// before its start, after its end, or inside material only A has (ADR 0004). Kept
// pure so it can be tested without a window.

// reentryLimit is how long a re-entry may wait, in seconds, before it acts on a
// seek that has not finished. See followerReentry.
const reentryLimit = 1.0

type reentryAction int

const (
	reentryNone    reentryAction = iota
	reentrySeek                  // Send B to the mapped picture; it stays paused. Also the one reissue of a stalled seek.
	reentryRelease               // B landed and B still has a picture for A: let B play.
	reentryRehold                // B landed but B has no picture for A again: send B back to the hold.
	reentryStalled               // The seek is still outstanding after the reissue: keep holding, say so once.
)

// reentryInput is what the re-entry decision reads each service tick.
type reentryInput struct {
	valid  bool // B has a picture for A's position.
	repair bool // A repair transaction is running.
	busy   bool // B has a command or a seek outstanding: the landing is unconfirmed.
	frame  bool // The command and seek are done, but no new-picture notification has come yet.
}

// followerReentry is the release of a held follower (one parked on a hold: B
// had no picture for A). It is the single owner of that
// pause/seek/release transaction:
//
//   - A re-entry queues an asynchronous seek while A plays on. B stays paused until
//     the seek has landed, and A is judged again at that moment: if B has a
//     picture for it, B is released; if not, B is sent back to the held picture.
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
// now (B has no picture). Only a free follower is released
// with the reference.
func keepHoldAtRepairRelease(held, reentryActive, valid bool) bool {
	return held || reentryActive || !valid
}
