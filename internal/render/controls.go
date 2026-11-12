// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"sort"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func jumpTarget(digit int, duration float64) (float64, bool) {
	if digit == 0 {
		return 0, true
	}
	if digit < 1 || digit > 9 || duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, false
	}
	return duration * (float64(digit) / 10), true
}

// Chapter landings are frame-quantized, so a picture just before a chapter's
// nominal start still counts as that chapter. Going back more than the threshold
// into a chapter returns to its start first, as mpv does.
const (
	chapterLandingTolerance = .25
	chapterBackThreshold    = 5.0
)

// chapterTarget returns the reference-local start of the next or previous
// chapter from pos. Before the first chapter, previous goes home.
func chapterTarget(starts []float64, pos float64, next bool) (float64, bool) {
	if !timeline.Finite(pos) {
		return 0, false
	}
	var s []float64
	for _, v := range starts {
		if timeline.Finite(v) {
			s = append(s, v)
		}
	}
	if len(s) == 0 {
		return 0, false
	}
	sort.Float64s(s)
	if next {
		for _, v := range s {
			if v > pos+chapterLandingTolerance {
				return v, true
			}
		}
		return 0, false
	}
	current := -1
	for i, v := range s {
		if v <= pos+chapterLandingTolerance {
			current = i
		}
	}
	switch {
	case current < 0:
		return 0, true
	case pos-s[current] > chapterBackThreshold:
		return s[current], true
	case current > 0:
		return s[current-1], true
	default:
		return 0, true
	}
}

// repairTargets starts from a paused observation, not an arbitrary seek request.
// Normalize it once before constructing either target: a millisecond-rounded
// observation can be just before its nominal CFR boundary. Strict containment
// of that raw value would move only the reference back by one picture.
func repairTargets(s [2]timeline.Source, alignment *timeline.FrameAlignment, observed float64) [2]float64 {
	reference := s[0].ObservedStart(observed)
	follower, _ := s[1].Target(reference + s[0].Offset)
	if alignment != nil {
		follower, _ = alignment.Target(s, reference)
	}
	return [2]float64{reference, follower}
}

// burstLength limits a forward-step burst to the pictures after index (0-based)
// in a timeline of frames pictures.
func burstLength(want, frames, index int) int {
	return max(0, min(want, frames-1-index))
}

// stepLanding is the encoded ID a single step by delta reaches from id, held
// at the first and last of frames pictures starting at origin.
func stepLanding(id, delta, origin, frames int) int {
	return max(origin, min(origin+frames-1, id+delta))
}

// GLFW key codes stay in the low word; Shift is captured in the queue at press
// time. In particular GLFW_KEY_COMMA is 44, never raw ASCII '<' (60).
func decodeInput(event int) (key, side int) {
	key = event & 0xffff
	if event&0x10000 != 0 {
		side = 1
	}
	return
}
