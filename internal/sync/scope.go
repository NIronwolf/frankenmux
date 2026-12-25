// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
	"sort"
)

// Scoped alignments (ADR 0004, design note docs/design/auto-alignment.md section 9).
//
// An alignment carries a Kind and one Range of A time where its mapping is
// defined. Outside the Range there is no mapping, so no B picture can be named
// for A's position: that is the "no matching frame" state of ADR 0002 item 4,
// now with a second cause (missing alignment next to missing coverage). Target
// and Matches return valid = false for both. Every other consumer that decides
// coverage by itself (the budget, pair health, measurement, repair and the
// follower) must apply the same gate; BudgetMatchesIn, BudgetGateIn and
// PairHealth.ObserveIn are the sync-side ones, OutsideRange the shared test.

// Kind says how an alignment maps A's pictures to B's.
type Kind int

const (
	// OrdinalCadence is the cadence assertion: the compared span has the declared
	// constant cadence on both sides, and pictures correspond one for one from the
	// anchors. The zero value, so every alignment built before kinds existed is one.
	OrdinalCadence Kind = iota
	// TimestampOffset maps by presentation time: B's local time is A's plus the
	// offset the anchors imply (Anchors[1] - Anchors[0]), at any frame rates. It
	// is a mapping, not a cadence assertion, so a variable-rate timeline is fine.
	TimestampOffset
	// WholeFilm maps by a TimeMap: one speed, and an offset that can change along
	// the film. It is what the automatic sync produces.
	WholeFilm
)

func (k Kind) String() string {
	switch k {
	case OrdinalCadence:
		return "ordinal cadence"
	case TimestampOffset:
		return "timestamp offset"
	case WholeFilm:
		return "whole film"
	}
	return fmt.Sprintf("kind %d", int(k))
}

// Range is the closed interval [Range[0], Range[1]] of A frame starts where an
// alignment's mapping is defined. The first and last matched pictures are both
// inside; starts are compared with the 1.1 ms frame-start tolerance used
// everywhere else (muxRounding). The zero Range is the whole file: unscoped
// alignments (a manual anchor, the cadence assertion) never leave it. A scoped
// Range therefore cannot be exactly [0, 0].
type Range [2]float64

// Whole reports whether the Range is the zero value, that is the whole file.
func (r Range) Whole() bool { return r == Range{} }

// Contains reports whether the A frame start p is inside the Range. A whole-file
// Range contains everything.
func (r Range) Contains(p float64) bool {
	return r.Whole() || (Finite(p) && p >= r[0]-muxRounding && p <= r[1]+muxRounding)
}

func (r Range) validate() error {
	if r.Whole() {
		return nil
	}
	if !Finite(r[0]) || !Finite(r[1]) || r[1] < r[0] {
		return fmt.Errorf("invalid aligned range [%g, %g]", r[0], r[1])
	}
	return nil
}

// Scoped reports whether the alignment is limited to a Range.
func (a FrameAlignment) Scoped() bool { return !a.Range.Whole() }

// OutsideRange reports whether A's picture at reference lies outside the Range:
// the missing-alignment cause of "no matching frame". It is false for an
// unscoped alignment and for a position that is not a number (an unknown request
// is not an alignment result). reference is a picture start; it is snapped to
// the nearest packet start the way every observation is.
func (a FrameAlignment) OutsideRange(s [2]Source, reference float64) bool {
	if !a.Scoped() || !Finite(reference) {
		return false
	}
	return !a.Range.Contains(s[0].ObservedStart(reference))
}

// HoldMatches reports, for an A position outside the Range, whether shown (a B
// local PTS) is the picture B holds there: the mapped picture of the nearest
// Range endpoint (see Target). outside is false when the position is inside the
// Range, and then held is false as well: inside, Matches is the question.
func (a FrameAlignment) HoldMatches(s [2]Source, reference, shown float64) (held, outside bool) {
	if !a.OutsideRange(s, reference) {
		return false, false
	}
	target, _ := a.Target(s, reference)
	return a.samePicture(s[1], target, shown), true
}

// Mapped returns the sources as the playback budget reads them under this
// alignment with A at reference. A timestamp offset is carried by the anchors, so
// B's Offset is set to what the budget's reference-minus-follower shift needs; an
// ordinal cadence leaves the sources as they are.
func (a FrameAlignment) Mapped(s [2]Source, reference float64) [2]Source {
	if shift, ok := a.ShiftAt(reference); ok {
		s[1].Offset = s[0].Offset - shift
	}
	return s
}

// ByTime reports whether both files run at one clock under this alignment, so
// that pictures of different rates are paired by time and not one for one.
func (a FrameAlignment) ByTime() bool {
	return a.Kind == TimestampOffset || a.Kind == WholeFilm && a.Map.Scale == 1
}

// ShiftAt is B's local time minus A's with A at reference. ok is false when the
// alignment does not map by time.
func (a FrameAlignment) ShiftAt(reference float64) (shift float64, ok bool) {
	switch {
	case !a.ByTime():
		return 0, false
	case a.Kind == WholeFilm:
		_, shift = a.Map.Span(reference + 2*muxRounding)
		return shift, true
	}
	return a.Anchors[1] - a.Anchors[0], true
}

// Through is a WholeFilm alignment moved as a whole so that it maps A's picture at
// pair[0] to B's at pair[1].
func (a FrameAlignment) Through(s [2]Source, pair [2]float64) FrameAlignment {
	if same, ok := a.Matches(s, pair[0], pair[1]); same && ok {
		return a
	}
	at := pair[0] + s[0].pictureLength(pair[0])/2
	_, shift := a.Map.Span(at)
	m := a.Map.Shifted(pair[1] + s[1].pictureLength(pair[1])/2 - (a.Map.Scale*at + shift))
	a.Map = &m
	return a
}

// RangeAt is the stretch of A around reference that has one mapping: the Range,
// or one segment of a TimeMap without the material only A has.
func (a FrameAlignment) RangeAt(reference float64) Range {
	if a.Kind == WholeFilm {
		r, _ := a.Map.Span(reference + 2*muxRounding)
		r[1] -= 2 * muxRounding // A picture starting at the end is past it.
		return r
	}
	return a.Range
}

// timestampSource is B as a Source whose Target takes the content time that
// corresponds to A's picture at reference under the anchors' offset.
func (a FrameAlignment) timestampSource(s [2]Source, reference float64) (Source, float64) {
	return s[1], reference + a.Anchors[1] - a.Anchors[0] + s[1].Offset
}

// pictureIndex is the index in src.Frames of the picture starting at p (within
// the 1.1 ms frame-start tolerance), or the nearest picture when none does.
func (a FrameAlignment) pictureIndex(src Source, p float64) int {
	n, _ := src.Frames.At(src.ObservedStart(p))
	return n
}

// samePicture reports whether shown is the same B picture as target. A scoped
// alignment on an indexed source compares packet indices, never the time
// ordinals of an unscoped grid, which a file only known to be uniform near the
// Range does not have.
func (a FrameAlignment) samePicture(b Source, target, shown float64) bool {
	if !Finite(shown) {
		return false
	}
	switch {
	case (a.Scoped() || a.Kind != OrdinalCadence) && len(b.Frames) > 0:
		t, tok := b.Frames.At(b.ObservedStart(target))
		n, ok := b.Frames.At(b.ObservedStart(shown))
		return tok && ok && t == n
	case a.Kind == TimestampOffset:
		return math.Abs(target-b.ObservedStart(shown)) < 1e-7
	case a.Kind == WholeFilm:
		return math.Abs(target-b.ObservedStart(shown)) < b.pictureLength(target)/2
	}
	return a.ordinal(b, target, 1) == a.ordinal(b, shown, 1)
}

// span is the stretch of local time on one side over which a scoped ordinal
// alignment's grid is validated: A's Range itself, and on B the Range projected
// through the mapping, plus and minus one second.
func (a FrameAlignment) span(side int) (lo, hi float64) {
	if side == 0 {
		return a.Range[0] - muxRounding, a.Range[1] + muxRounding
	}
	project := func(t float64) float64 { return a.Anchors[1] + (t-a.Anchors[0])*a.Speed() }
	return project(a.Range[0]) - 1, project(a.Range[1]) + 1
}

// validateScoped checks one indexed source of a scoped ordinal alignment, over
// the pictures whose starts lie inside the validated span (span) and nowhere
// else, so a non-uniform stretch outside the Range does not refuse an alignment
// that never maps it. Inside the span the grid must hold as in the unscoped
// check (a quarter picture, Tolerance), with the ordinal origin at the first
// picture in the span; the anchor must be a picture start inside it.
func (a FrameAlignment) validateScoped(side int, src Source) error {
	fps := a.LocalFPS(side)
	for n, f := range src.Frames {
		if !Finite(f.Start) || !Finite(f.End) {
			return fmt.Errorf("source %d has invalid frame interval at %d", side, n)
		}
	}
	lo, hi := a.span(side)
	first := sort.Search(len(src.Frames), func(i int) bool { return src.Frames[i].Start >= lo })
	if first >= len(src.Frames) || src.Frames[first].Start > hi {
		return fmt.Errorf("source %d has no picture inside the aligned range", side)
	}
	origin := src.Frames[first].Start
	for n := first; n < len(src.Frames) && src.Frames[n].Start <= hi; n++ {
		if k := float64(n - first); math.Abs(src.Frames[n].Start-origin-k/fps) > Tolerance(fps) {
			return fmt.Errorf("source %d has nonuniform cadence inside the aligned range at frame %d: start %.6f, expected %.6f at declared %.6f fps (grid error over %.1f ms, a quarter picture)", side, n, src.Frames[n].Start, origin+k/fps, fps, Tolerance(fps)*1000)
		}
	}
	anchor := a.Anchors[side]
	n, ok := src.Frames.At(src.ObservedStart(anchor))
	if !ok || math.Abs(src.Frames[n].Start-anchor) > muxRounding || anchor < lo || anchor > hi {
		return fmt.Errorf("source %d anchor is not a covered frame start inside the aligned range", side)
	}
	return nil
}

// validateTimestamp is Validate for a timestamp offset: finite anchors that are
// picture starts, and a Range inside each file's packet-index coverage (the
// coverage of the timeline, not of any measurement: holes inside it are allowed).
// There is deliberately no grid-uniformity check, so a variable-rate timeline is
// fine. Drift against matched events is judged by CheckMatches.
func (a FrameAlignment) validateTimestamp(s [2]Source) error {
	if a.FPS != 0 || a.Cadences != [2]float64{} {
		return fmt.Errorf("a timestamp offset carries no cadence")
	}
	shift := a.Anchors[1] - a.Anchors[0]
	for i, src := range s {
		if !Finite(a.Anchors[i]) {
			return fmt.Errorf("invalid alignment anchor")
		}
		if len(src.Frames) == 0 {
			continue
		}
		n, ok := src.Frames.At(src.ObservedStart(a.Anchors[i]))
		if !ok || math.Abs(src.Frames[n].Start-a.Anchors[i]) > muxRounding {
			return fmt.Errorf("source %d anchor is not a covered frame start", i)
		}
		if !a.Scoped() {
			continue
		}
		lo, hi := a.Range[0], a.Range[1]
		if i == 1 {
			lo, hi = lo+shift, hi+shift
		}
		last := src.Frames[len(src.Frames)-1]
		if lo < src.Frames[0].Start-muxRounding || hi >= last.End {
			return fmt.Errorf("aligned range [%.3f, %.3f] is outside source %d coverage [%.3f, %.3f)", lo, hi, i, src.Frames[0].Start, last.End)
		}
	}
	return nil
}

// excursionRun is the number of consecutive matched pairs whose median residual
// is compared with the median of all (design note 6.5, the local-excursion test).
const excursionRun = 5

// CheckMatches is the residual envelope of a scoped alignment (design note 6.5),
// judged against the mapping the alignment would actually apply. pairs are the
// matched events as (A local time, B local time). picture is one picture of the
// slower of the two grids, in seconds (the design's tau).
//
//   - Every matched residual u - pred(t) is within one picture for a timestamp
//     offset, within half a picture for an ordinal cadence, which refuses drift.
//   - There is no local excursion: for every run of five consecutive matched
//     pairs (in A time) the median residual of the run is within half a picture
//     of the median of all. A broad excursion, a nonlinear drift or a wrong ratio
//     that individual residuals do not show is refused. With fewer than five
//     pairs there is no run to test.
//   - The Range does not reach beyond the first and last matched events: there
//     is no extrapolation.
//
// A slope estimated from the pairs never rescues a pair that breaks the envelope.
func (a FrameAlignment) CheckMatches(pairs [][2]float64, picture float64) error {
	if len(pairs) == 0 {
		return fmt.Errorf("no matched events")
	}
	if !Finite(picture) || picture <= 0 {
		return fmt.Errorf("invalid picture length %g", picture)
	}
	tolerance := picture
	if a.Kind == OrdinalCadence {
		tolerance = picture / 2
	}
	slope := a.Speed()
	if !Finite(slope) || slope <= 0 {
		return fmt.Errorf("invalid mapping slope %g", slope)
	}
	for _, p := range pairs {
		if !Finite(p[0]) || !Finite(p[1]) {
			return fmt.Errorf("invalid matched event")
		}
	}
	ordered := append([][2]float64(nil), pairs...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i][0] < ordered[j][0] })
	residual := make([]float64, len(ordered))
	for i, p := range ordered {
		residual[i] = p[1] - (a.Anchors[1] + slope*(p[0]-a.Anchors[0]))
		if math.Abs(residual[i]) > tolerance+1e-9 {
			return fmt.Errorf("matched event at %.3f is %.1f ms from the mapping, over %.1f ms (%s)", p[0], residual[i]*1000, tolerance*1000, a.Kind)
		}
	}
	all := median(residual)
	for i := 0; i+excursionRun <= len(residual); i++ {
		if d := median(residual[i : i+excursionRun]); math.Abs(d-all) > picture/2+1e-9 {
			return fmt.Errorf("matched events at %.3f to %.3f sit %.1f ms from the overall residual, over %.1f ms (local excursion)", ordered[i][0], ordered[i+excursionRun-1][0], (d-all)*1000, picture/2*1000)
		}
	}
	first, last := ordered[0][0], ordered[len(ordered)-1][0]
	if a.Scoped() && (a.Range[0] < first-muxRounding || a.Range[1] > last+muxRounding) {
		return fmt.Errorf("aligned range [%.3f, %.3f] reaches past the matched events [%.3f, %.3f]", a.Range[0], a.Range[1], first, last)
	}
	return nil
}

// median of a non-empty slice; it does not modify it.
func median(v []float64) float64 {
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if n := len(s); n%2 == 1 {
		return s[n/2]
	} else {
		return (s[n/2-1] + s[n/2]) / 2
	}
}
