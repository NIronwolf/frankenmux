// SPDX-License-Identifier: GPL-3.0-or-later
package sync

// RepairAction describes a bounded clock-hold transaction. The renderer owns
// commands and reports restart plus presentation, rather than command acceptance.
type RepairAction int

const (
	RepairNone RepairAction = iota
	RepairHold
	RepairSeek
	RepairRelease
)

// Repair never integrates residual lag: seeking a stationary reference needs no
// latency prediction. Each attempt has a seek phase, deadline and cooldown.
// Two attempts with backoff exhaust an episode until stable matching rearms it, but
// while the pair is Hidden the attempts go on: giving up would leave the picture frozen.
type Repair struct {
	stage, attempts       int
	healthy               bool
	healthySince          float64
	since, deadline, next float64
	pending               bool
	Hidden                bool // The renderer holds the pair back because it does not match.
}

func (r *Repair) Update(now, reference, follower, interval float64, busy, settled, userControl bool) RepairAction {
	valid := Finite(reference) && Finite(follower) && Finite(interval) && interval > 0
	matched := reference >= follower-1e-7 && reference < follower+interval-1e-7
	return r.UpdateMatch(now, matched, valid, busy, settled, userControl)
}

const (
	repairHoldLimit = .5 // For both clocks to stop.
	repairSeekLimit = 3. // For both seeks to land: on a network file they often take over half a second.
	repairPause     = 2. // Between the attempts.
)

// Active reports whether a repair transaction is running (hold, seek or release
// pending). A caller that holds the follower for another reason must leave a
// running repair its own stages and limit.
func (r *Repair) Active() bool { return r.stage != 0 }

// UpdateMatch advances the repair. valid is false for every no-matching-frame
// position (ADR 0004): such a position never starts a repair, never starts or extends a pending mismatch, and
// consumes no attempt. A repair already running keeps its stages and its deadline.
func (r *Repair) UpdateMatch(now float64, matched, valid, busy, settled, userControl bool) RepairAction {
	if userControl {
		*r = Repair{Hidden: r.Hidden}
		return RepairNone // User controls own both clocks from this point.
	}
	if r.stage != 0 {
		if now >= r.deadline {
			r.stage, r.pending, r.next = 0, false, now+repairPause
			return RepairRelease
		}
		if r.stage == 1 && now-r.since >= .001 && !busy {
			r.stage, r.deadline = 2, now+repairSeekLimit
			return RepairSeek
		}
		if r.stage == 2 && settled && !busy {
			r.stage, r.pending, r.next = 0, false, now+repairPause
			return RepairRelease
		}
		return RepairNone
	}
	if valid && !busy && matched {
		if !r.healthy {
			r.healthy, r.healthySince = true, now
		}
		if now-r.healthySince >= .5 {
			r.attempts = 0
		}
	} else {
		r.healthy = false
	}
	if busy || !valid || matched {
		r.pending = false
		return RepairNone
	}
	if !r.pending {
		r.pending, r.since = true, now
	}
	if r.attempts >= 2 && !r.Hidden || now < r.next || now-r.since < .025 {
		return RepairNone
	}
	r.attempts++
	r.healthy = false
	r.stage, r.since, r.deadline = 1, now, now+repairHoldLimit
	return RepairHold
}
