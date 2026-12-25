// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
)

// Kind says how an alignment maps A's pictures to B's.
type Kind int

const (
	// OrdinalCadence is the cadence assertion: the compared span has the declared
	// constant cadence on both sides, and pictures correspond one for one from the
	// anchors. The zero value, so every alignment built before kinds existed is one.
	OrdinalCadence Kind = iota
	// WholeFilm maps by a TimeMap: one speed, and an offset that can change along
	// the film. It is what the automatic sync produces.
	WholeFilm
)

func (k Kind) String() string {
	switch k {
	case OrdinalCadence:
		return "ordinal cadence"
	case WholeFilm:
		return "whole film"
	}
	return fmt.Sprintf("kind %d", int(k))
}

// Range is a closed interval [Range[0], Range[1]] of A frame starts that has one
// mapping: a segment of a TimeMap. Starts are compared with the 1.1 ms frame-start
// tolerance used everywhere else (muxRounding). The zero Range is the whole file.
type Range [2]float64

// Whole reports whether the Range is the zero value, that is the whole file.
func (r Range) Whole() bool { return r == Range{} }

// Contains reports whether the A frame start p is inside the Range. A whole-file
// Range contains everything.
func (r Range) Contains(p float64) bool {
	return r.Whole() || (Finite(p) && p >= r[0]-muxRounding && p <= r[1]+muxRounding)
}

// Mapped returns the sources as the playback budget reads them under this
// alignment with A at reference. The shift is in the alignment's TimeMap, so B's
// Offset is set to what the budget's reference-minus-follower shift needs; an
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
	return a.Kind == WholeFilm && a.Map.Scale == 1
}

// ShiftAt is B's local time minus A's with A at reference. ok is false when the
// alignment does not map by time.
func (a FrameAlignment) ShiftAt(reference float64) (shift float64, ok bool) {
	if !a.ByTime() {
		return 0, false
	}
	_, shift = a.Map.Span(reference + 2*muxRounding)
	return shift, true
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

// RangeAt is the stretch of A around reference that has one mapping: one
// segment of a TimeMap without the material only A has, or the whole file.
func (a FrameAlignment) RangeAt(reference float64) Range {
	if a.Kind == WholeFilm {
		r, _ := a.Map.Span(reference + 2*muxRounding)
		r[1] -= 2 * muxRounding // A picture starting at the end is past it.
		return r
	}
	return Range{}
}

// samePicture reports whether shown is the same B picture as target. A whole-film
// alignment asserts no cadence, so it compares packet indices or times and never
// ordinals of a grid.
func (a FrameAlignment) samePicture(b Source, target, shown float64) bool {
	if !Finite(shown) {
		return false
	}
	switch {
	case a.Kind == WholeFilm && len(b.Frames) > 0:
		t, tok := b.Frames.At(b.ObservedStart(target))
		n, ok := b.Frames.At(b.ObservedStart(shown))
		return tok && ok && t == n
	case a.Kind == WholeFilm:
		return math.Abs(target-b.ObservedStart(shown)) < b.pictureLength(target)/2
	}
	return a.ordinal(b, target, 1) == a.ordinal(b, shown, 1)
}
