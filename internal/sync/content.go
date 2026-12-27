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
	Variable                bool // The scan found no constant rate, so FPS is only a label.
	Offset, Start, End, FPS float64
	follows                 float64 // The rate of the file it follows, if that is its own too. See Following.
}

// rateSlack is how far apart, in pictures, two files of one rate can seem at their
// end because each rate was measured. In each file the first and the last pictures
// can be half a millisecond off, and the rate search up to .002 of a picture: for
// both .054 of a picture at 25 a second. The length does not matter, as the last
// pictures are measured too.
const rateSlack = .06

// Following returns s for positions that are the starts of pictures of ref. Where the
// two are of one constant rate, to within rateSlack over the whole file, s is then
// looked up at the middle of ref's picture, as a whole-film alignment does it: a start
// that is rounded, or a measured rate, cannot tip that to the picture before. It can
// only where an offset is half a picture. Other files are looked up at the start.
func (s Source) Following(ref Source) Source {
	if !s.Variable && !ref.Variable && s.FPS > 0 && s.End > s.Start && math.Abs(s.FPS-ref.FPS)*(s.End-s.Start) <= rateSlack {
		s.follows = ref.FPS
	}
	return s
}

// Target returns a seekable frame start and whether content is covered. Missing
// coverage holds the closest boundary frame; unknown/NaN requests stay safe.
func (s Source) Target(content float64) (float64, bool) {
	p, rate := content-s.Offset, s.FPS
	if s.follows > 0 {
		// Counted at the rate it follows, so that two rates that are one do not drift.
		rate = s.follows
		p += .5 / rate
	}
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
	last := 0.
	if s.End > s.Start {
		last = math.Max(0, math.Ceil((s.End-s.Start)*s.FPS-1e-7)-1)
	}
	n := math.Floor((p-s.Start)*rate + 1e-7)
	return s.Start + math.Max(0, math.Min(last, n))/s.FPS, p >= s.Start && p < s.End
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
