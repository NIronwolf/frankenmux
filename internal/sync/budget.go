// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"sort"
)

// Playback sync budget for mixed frame-rate pairs
//
// Two grids with different rates change picture at different instants. A
// display that follows content time exactly shows, at content time c, the
// reference picture whose interval contains c and the follower picture whose
// interval contains c. Between a reference change and the matching follower
// change both pairs (old follower, new follower) are correct displays, because
// both follower pictures contain some c inside the reference picture's
// interval. A sample taken there is not an error.
//
// The budget is therefore pairwise, in content time: a displayed pair
// (reference picture R, follower picture F) is inside the budget when their
// presentation intervals overlap, that is when some content instant exists at
// which a correct display shows exactly this pair. A pair whose intervals only
// touch or are apart is outside the budget: no instant of content time shows
// it, and the follower is FramesOff pictures from the nearest picture that
// would. Intervals are half-open, as in Timeline.At.
//
// The overlap rule alone is too loose to catch a follower that is a whole
// picture behind for most of a reference picture (a follower whose interval
// ends 1 ms into the reference picture overlaps it, yet is stale for the other
// 40 ms). When the instant of the sample inside the reference picture is
// known, the budget tightens to what a correct display shows at that instant:
// the follower picture must contain the reference's presented content time,
// to within InstantSlack. The presented time is the reference picture's start
// plus how long it has been on screen. A reference held past the end of its
// own interval (a stall, or the intentional hold at end of file) has no
// presented instant to test against: such samples are counted as Held, judged
// by the overlap rule only, and reported as excluded from the instant test. A
// held sample is not evidence that the pair froze correctly: HeldMoved counts
// those where the follower picture still changed, which an end-of-file hold
// does not show and a stall may.
//
// Same-rate pairs with aligned grids keep their exact check: there only one
// follower picture overlaps each reference picture, so the budget and the
// identity check agree, and callers should keep scoring those by identity.

// overlapEpsilon is the numeric noise allowed on interval arithmetic, the
// same 0.1 µs as Timeline.At. It is not a time tolerance: packet times are
// the truth, so quantization in the container is already in the intervals.
const overlapEpsilon = 1e-7

// InstantSlack is how far a follower picture may lie from the reference's
// presented content time before a sample counts as late. It is a proposed
// sampling tolerance, not a demonstrated bound: it allows for the error in
// dating the instant a picture appeared, which a loop polling at about 1 ms
// resolves to a few milliseconds. It has not been shown to hold on other
// machines or on Windows, and display latency, which both pictures share, is
// not part of it.
const InstantSlack = .003

// LateBudget is the share of dated samples that may be late. A follower swap
// is made by a polling loop, so a stall of that loop (a collection, a busy
// compositor) delays it past InstantSlack now and then; the budget tolerates
// that rarity and nothing else. Samples outside the overlap rule, which no
// instant of content time explains, are never tolerated.
const LateBudget = .01

// MinDatedForLate is the fewest dated samples for which the late share is
// judged. Below it the share is not enforced, because one stalled loop pass in
// a short run (a few hundred samples) would otherwise decide the result, but
// the run is not a pass either: Verdict reports insufficient evidence, however
// many samples were late, and callers that need evidence must treat that as a
// failure. Late samples are still counted and reported. Outside samples are
// judged at any count.
const MinDatedForLate = 1000

// MarginalOverlap is the overlap below which an in-budget pair is reported as
// marginal: a correct display shows it for less than the container's
// millisecond quantization (muxRounding), so it is in the budget only on
// paper. It never changes pass or fail.
const MarginalOverlap = muxRounding

// Overlap is the length of content time during which both intervals contain
// the instant. It is zero for touching intervals and negative for a gap.
func Overlap(a, b Frame) float64 {
	return math.Min(a.End, b.End) - math.Max(a.Start, b.Start)
}

// Admissible reports whether a correct display could show the reference
// picture and the follower picture together at some content instant.
func Admissible(ref, follower Frame) bool {
	return Overlap(ref, follower) > overlapEpsilon
}

// PresentedInstant is the content time a correct display shows when the
// reference picture has been on screen for elapsed seconds, kept inside the
// picture: a reference held past its end (a late successor) is still showing
// content from its own interval.
func PresentedInstant(ref Frame, elapsed float64) float64 {
	return math.Min(math.Max(ref.Start+elapsed, ref.Start), math.Nextafter(ref.End, ref.Start))
}

// InstantError is the content-time distance from instant c to a follower
// picture's half-open interval: zero when the picture contains c.
func InstantError(c float64, follower Frame) float64 {
	switch {
	case c < follower.Start:
		return follower.Start - c
	case c >= follower.End:
		return c - follower.End
	}
	return 0
}

// Admissible follower pictures for a reference interval are contiguous in a
// presentation-ordered timeline. AdmissibleRange returns them as the inclusive
// index range lo..hi; ok is false when no follower picture overlaps ref (the
// reference lies in a coverage gap or outside the follower).
func (t Timeline) AdmissibleRange(ref Frame) (lo, hi int, ok bool) {
	lo = sort.Search(len(t), func(i int) bool { return t[i].End > ref.Start+overlapEpsilon })
	hi = sort.Search(len(t), func(i int) bool { return t[i].Start >= ref.End-overlapEpsilon }) - 1
	// A frame in the range might still miss an overlap of more than the
	// epsilon at an edge; trim until the ends overlap or the range empties.
	for lo <= hi && !Admissible(ref, t[lo]) {
		lo++
	}
	for lo <= hi && !Admissible(ref, t[hi]) {
		hi--
	}
	return lo, hi, lo <= hi && lo < len(t) && hi >= 0
}

// FramesOff is how many follower pictures the shown picture is from the
// nearest picture that is inside the budget for ref: 0 when it is inside, and
// ok false when no follower picture overlaps ref at all (missing coverage,
// which is counted separately and not scored). shown is an index into t.
func (t Timeline) FramesOff(ref Frame, shown int) (off int, ok bool) {
	lo, hi, ok := t.AdmissibleRange(ref)
	if !ok {
		return 0, false
	}
	switch {
	case shown < lo:
		return lo - shown, true
	case shown > hi:
		return shown - hi, true
	}
	return 0, true
}

// BudgetTally accumulates a run of displayed-pair samples against the budget.
// Samples without follower coverage are not added; count them separately.
type BudgetTally struct {
	Samples, Outside int
	// Marginal counts in-budget samples whose overlap was under MarginalOverlap.
	Marginal int
	// Exact counts samples where the follower picture was the one the strict
	// timestamp rule picks (the picture containing the reference start); it is
	// reported next to the budget to show how much the strict rule overcounted.
	Exact int
	// MaxFramesOff is the worst distance of an outside sample, in pictures.
	MaxFramesOff int
	// Dated counts samples whose time on screen was known; Late counts those
	// where the follower lay more than InstantSlack from the presented instant
	// (a stricter test than Outside, never fewer), MaxInstant is the worst such
	// distance in seconds.
	Dated, Late int
	// Held counts samples with the reference on screen longer than its own
	// picture; they are not dated, so their timing is undetermined: neither
	// late nor on time. HeldMoved counts held samples where the follower
	// picture differed from the previous held sample of the same reference
	// picture (a follower still moving under a held reference).
	Held, HeldMoved int
	heldRef         float64
	heldShown       int
	heldKnown       bool
	MaxInstant      float64
	// instant holds every dated sample's distance, for Percentile.
	instant []float64
	// MinOverlap is the smallest overlap of any in-budget sample, in seconds;
	// zero until one is added.
	MinOverlap float64
}

// Add scores one displayed pair. ref is the reference picture's interval in
// the follower's local time (content time shifted by the two offsets); shown
// is the follower picture's index in t. elapsed is how long the reference
// picture had been on screen at the sample, or negative when that is unknown;
// beyond the picture's own length the reference is held and the sample is not
// dated.
// It returns the pictures the follower is off the overlap budget; a dated
// sample is also tested at the presented instant, see Late.
func (b *BudgetTally) Add(t Timeline, ref Frame, shown int, elapsed float64) (off int, ok bool) {
	if shown < 0 || shown >= len(t) {
		return 0, false
	}
	off, ok = t.FramesOff(ref, shown)
	if !ok {
		return 0, false
	}
	b.Samples++
	if elapsed > ref.End-ref.Start {
		b.Held++
		if b.heldKnown && b.heldRef == ref.Start && b.heldShown != shown {
			b.HeldMoved++
		}
		b.heldRef, b.heldShown, b.heldKnown = ref.Start, shown, true
	} else if elapsed >= 0 {
		b.heldKnown = false
		b.Dated++
		e := InstantError(PresentedInstant(ref, elapsed), t[shown])
		b.MaxInstant = math.Max(b.MaxInstant, e)
		b.instant = append(b.instant, e)
		if e > InstantSlack {
			b.Late++
		}
	}
	if n, found := t.At(ref.Start); found && n == shown {
		b.Exact++
	}
	if off > 0 {
		b.Outside++
		b.MaxFramesOff = max(b.MaxFramesOff, off)
		return off, true
	}
	ov := Overlap(ref, t[shown])
	if ov < MarginalOverlap {
		b.Marginal++
	}
	if b.MinOverlap == 0 || ov < b.MinOverlap {
		b.MinOverlap = ov
	}
	return 0, true
}

// MixedRates reports whether two picture rates differ by more than the 0.01%
// that separates 24 from 23.976 (0.1%) from measurement noise. Unknown rates
// (zero) are not mixed: without both rates the strict rule stays in force.
func MixedRates(a, b float64) bool {
	return a > 0 && b > 0 && math.Abs(a-b)/math.Max(a, b) > 1e-4
}

// BudgetMatches is the playback gate for a mixed-rate pair, the budget form of
// Source.Matches: shown (a follower local PTS) matches when its picture is one
// a correct display could show with the reference picture at refPTS (a
// reference local PTS), that is when the two intervals overlap in content
// time. valid is false when no follower picture overlaps the reference
// picture at all (missing coverage). Both sources need packet intervals; with
// either missing it falls back to the strict rule, which never admits a
// picture the budget would refuse.
func BudgetMatches(ref, follower Source, refPTS, shownPTS float64) (matched, valid bool) {
	return BudgetMatchesIn(Range{}, ref, follower, refPTS, shownPTS)
}

// BudgetMatchesIn is BudgetMatches for a mapping that holds only inside r (one segment): a
// reference picture outside r has no mapping, so it is valid = false like missing
// coverage, never a match, and out of the budget on both sides. The zero Range
// is the whole file. The follower's Offset must already carry the alignment's
// shift (FrameAlignment.Mapped).
func BudgetMatchesIn(r Range, ref, follower Source, refPTS, shownPTS float64) (matched, valid bool) {
	if Finite(refPTS) && !r.Contains(ref.ObservedStart(refPTS)) {
		return false, false
	}
	strict := func() (bool, bool) { return follower.Matches(refPTS+ref.Offset, shownPTS) }
	if len(ref.Frames) == 0 || len(follower.Frames) == 0 || !Finite(refPTS) || !Finite(shownPTS) {
		return strict()
	}
	rf, found := ref.Frames.At(ref.ObservedStart(refPTS))
	if !found {
		return strict()
	}
	shift := ref.Offset - follower.Offset // Reference interval in the follower's local time.
	lo, hi, covered := follower.Frames.AdmissibleRange(Frame{Start: ref.Frames[rf].Start + shift, End: ref.Frames[rf].End + shift})
	if !covered {
		return false, false
	}
	s, found := follower.Frames.At(follower.ObservedStart(shownPTS))
	return found && s >= lo && s <= hi, true
}

// ExcessLate is how many late samples exceed LateBudget of the dated ones, or
// zero while there are fewer than MinDatedForLate dated samples.
func (b *BudgetTally) ExcessLate() int {
	if b.Dated < MinDatedForLate {
		return 0
	}
	return max(0, b.Late-int(LateBudget*float64(b.Dated)))
}

// Violations is the number of samples that break the budget: every sample
// outside the overlap rule, plus the late samples beyond LateBudget.
func (b *BudgetTally) Violations() int { return b.Outside + b.ExcessLate() }

// Percentile is the p-th percentile (0..1, nearest rank) of the dated
// samples' distance from the presented instant, in seconds; zero when none.
func (b *BudgetTally) Percentile(p float64) float64 {
	if len(b.instant) == 0 {
		return 0
	}
	sorted := append([]float64(nil), b.instant...)
	sort.Float64s(sorted)
	return sorted[max(0, min(len(sorted)-1, int(math.Ceil(p*float64(len(sorted))))-1))]
}

// Verdicts of BudgetTally.Verdict.
const (
	VerdictPass         = "pass"
	VerdictFail         = "fail"
	VerdictInsufficient = "insufficient evidence"
)

// Verdict is fail when any sample broke the budget, insufficient evidence when
// nothing did but fewer than MinDatedForLate samples were dated (the late share
// cannot be called a pass, whatever it was), and pass otherwise.
func (b *BudgetTally) Verdict() string {
	switch {
	case b.Violations() > 0:
		return VerdictFail
	case b.Dated < MinDatedForLate:
		return VerdictInsufficient
	}
	return VerdictPass
}
