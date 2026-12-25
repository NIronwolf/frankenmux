// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"sort"
)

func Finite(p float64) bool { return !math.IsNaN(p) && !math.IsInf(p, 0) }

// Source maps local PTS to shared content time by adding Offset. End is the
// exclusive local coverage end. Packet intervals supersede the CFR fallback.
type Source struct {
	Frames                  Timeline
	IncompleteTiming        bool // Packet index discarded missing or duplicate timestamps.
	Offset, Start, End, FPS float64
}

// Target returns a seekable frame start and whether content is covered. Missing
// coverage holds the closest boundary frame; unknown/NaN requests stay safe.
func (s Source) Target(content float64) (float64, bool) {
	p := content - s.Offset
	if !Finite(p) {
		if len(s.Frames) > 0 {
			return s.Frames[0].Start, false
		}
		return s.Start, false
	}
	if len(s.Frames) > 0 {
		if n, ok := s.Frames.At(p); ok {
			return s.Frames[n].Start, true
		}
		if p < s.Frames[0].Start {
			return s.Frames[0].Start, false
		}
		return s.Frames[len(s.Frames)-1].Start, false
	}
	if s.FPS <= 0 || !Finite(s.FPS) {
		return s.Start, false
	}
	last := s.Start
	if s.End > s.Start {
		last += math.Max(0, math.Ceil((s.End-s.Start)*s.FPS-1e-7)-1) / s.FPS
	}
	covered := p >= s.Start && p < s.End
	p = math.Max(s.Start, math.Min(last, p))
	return s.Start + math.Floor((p-s.Start)*s.FPS+1e-7)/s.FPS, covered
}

// Matches compares frame identity in the follower's grid, never the distance
// between starts in two different grids. valid=false means no matching frame.
func (s Source) Matches(content, shown float64) (matched, valid bool) {
	if !Finite(content) || !Finite(shown) {
		return false, false
	}
	target, covered := s.Target(content)
	if !covered {
		return false, false
	}
	if len(s.Frames) > 0 {
		a, _ := s.Frames.At(target)
		b, ok := s.Frames.At(s.ObservedStart(shown))
		return ok && a == b, true
	}
	return math.Abs(target-s.ObservedStart(shown)) < 1e-7, true
}

// ObservedStart identifies a paused/rendered frame observation on the CFR grid.
// Indexed observations within 1.1 ms of a packet start use that start; this
// accommodates millisecond mux/rebase rounding without accepting an adjacent
// frame. Container timestamps may be quantized (e.g. Matroska milliseconds). This is
// deliberately not used for arbitrary content requests, which stay half-open.
func (s Source) ObservedStart(p float64) float64 {
	if len(s.Frames) > 0 && Finite(p) {
		n := sort.Search(len(s.Frames), func(i int) bool { return s.Frames[i].Start >= p })
		best := -1
		for _, i := range []int{n - 1, n} {
			if i >= 0 && i < len(s.Frames) && math.Abs(s.Frames[i].Start-p) <= .0011 && (best < 0 || math.Abs(s.Frames[i].Start-p) < math.Abs(s.Frames[best].Start-p)) {
				best = i
			}
		}
		if best >= 0 {
			return s.Frames[best].Start
		}
		return p
	}
	if !Finite(p) || s.FPS <= 0 || !Finite(s.FPS) {
		return p
	}
	return s.Start + math.Round((p-s.Start)*s.FPS)/s.FPS
}

// pictureLength is how long the picture at p is meant to be shown: the file's
// regular picture length where that is known, so that a gap in the file or a long
// first picture does not count as one long picture.
func (s Source) pictureLength(p float64) float64 {
	if s.FPS > 0 && Finite(s.FPS) {
		return 1 / s.FPS
	}
	if n, ok := s.Frames.At(p); ok {
		return s.Frames[n].End - s.Frames[n].Start
	}
	return 0
}
