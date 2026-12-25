// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"math"
	"slices"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Blocks is the number of block means in one measurement: a 16x9 grid.
const Blocks = 16 * 9

// frameSnap is internal/sync's frame-start tolerance (millisecond mux rounding).
const frameSnap = .0011

// Sample is the brightness measurement of one picture that was actually shown.
type Sample struct {
	// PTS is the picture's local presentation time, as resolved from the
	// playback cursor over the packet index.
	PTS float64
	// Gen is the render generation at draw time. Pictures are only differenced
	// when one generation measured both, so a change across a seek, window change
	// or restart is never read as an edge. Every seek needs a new generation:
	// pictures missing inside one generation are counted as lost.
	Gen uint64
	// Luma is the block means, row by row, in 8-bit display codes (see Luma).
	Luma [Blocks]float32
}

// Luma is the measured brightness of one display code triple.
func Luma(r, g, b uint8) float32 {
	return float32(0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b))
}

// Side is everything known about one file. Samples may arrive in any order,
// cover any disjoint parts of the file and repeat pictures. Whatever is not
// covered by a sample is unmeasured: it is never treated as matching anything or
// as having no events.
type Side struct {
	// ID identifies the file (ADR 0003 identity); it only seeds the null test.
	ID string
	// Source is the packet-index timeline. Its Frames are required: they are the
	// only way to know which samples are successive pictures.
	Source timeline.Source
	// Rate is the exact picture rate.
	Rate    media.Rational
	Samples []Sample
	// Lost holds the PTS of pictures that played and could not be measured
	// (readback ring full, handoff overflow, generation discard).
	Lost []float64
	// Unresolved counts measurements that could not be attributed to a PTS.
	Unresolved int
	// HDR marks samples measured after tone mapping, where flashes may clip.
	// It changes nothing here and is carried to the result so it can be shown.
	HDR bool
}

// picture is one measured packet-index picture.
type picture struct {
	sample int // Sample shown as this picture's level (latest generation).
	// prev and cur are the samples of one generation that measured the previous
	// picture and this one; linked is false when no generation measured both.
	prev, cur int
	linked    bool
}

// coverage is a Side resolved onto its packet index.
type coverage struct {
	frames     timeline.Timeline
	samples    []Sample
	pictures   map[int]*picture
	lost       []bool // Played but not measured, by frame index.
	order      []int  // Measured frame indices, ascending.
	unresolved int
	conflicts  int // Pictures whose measurements in one generation disagree.
}

func (s Side) resolve(pts float64) (int, bool) {
	if !timeline.Finite(pts) {
		return 0, false
	}
	n, ok := s.Source.Frames.At(s.Source.ObservedStart(pts))
	if !ok || math.Abs(s.Source.Frames[n].Start-pts) > frameSnap {
		return 0, false
	}
	return n, true
}

func finiteLuma(v *[Blocks]float32) bool {
	for _, x := range v {
		if f := float64(x); math.IsNaN(f) || math.IsInf(f, 0) {
			return false
		}
	}
	return true
}

func buildCoverage(s Side) coverage {
	c := coverage{frames: s.Source.Frames, samples: s.Samples, pictures: map[int]*picture{}, lost: make([]bool, len(s.Source.Frames)), unresolved: s.Unresolved}
	generations := map[uint64]map[int]int{}
	// One generation measuring one picture twice with different results leaves no
	// way to tell which is right, and delivery order must not decide: the picture
	// counts as lost everywhere.
	conflicting := map[int]bool{}
	for i, v := range s.Samples {
		n, ok := s.resolve(v.PTS)
		if !ok || !finiteLuma(&v.Luma) {
			c.unresolved++
			continue
		}
		g := generations[v.Gen]
		if g == nil {
			g = map[int]int{}
			generations[v.Gen] = g
		}
		if j, seen := g[n]; seen && s.Samples[j].Luma != v.Luma {
			conflicting[n] = true
		}
		g[n] = i // A repeated picture's measurements are identical here.
	}
	var implied []int
	for n := range conflicting {
		for _, g := range generations {
			delete(g, n)
		}
		implied = append(implied, n)
	}
	c.conflicts = len(conflicting)
	ids := make([]uint64, 0, len(generations))
	for id := range generations {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		g := generations[id]
		indices := make([]int, 0, len(g))
		for n := range g {
			indices = append(indices, n)
		}
		slices.Sort(indices)
		for k, n := range indices {
			p := c.pictures[n]
			if p == nil {
				p = &picture{}
				c.pictures[n] = p
			}
			p.sample = g[n]
			if prev, ok := g[n-1]; ok {
				p.prev, p.cur, p.linked = prev, g[n], true
			}
			if k > 0 {
				for m := indices[k-1] + 1; m < n; m++ {
					implied = append(implied, m)
				}
			}
		}
	}
	for n := range c.pictures {
		c.order = append(c.order, n)
	}
	slices.Sort(c.order)
	for _, pts := range s.Lost {
		if n, ok := s.resolve(pts); ok {
			implied = append(implied, n)
		} else {
			c.unresolved++
		}
	}
	for _, n := range implied {
		if c.pictures[n] == nil {
			c.lost[n] = true
		}
	}
	return c
}

// spans turns the frame indices for which keep is true into PTS spans.
func (c coverage) spans(keep func(int) bool) []Span {
	var out []Span
	for n := 0; n < len(c.frames); n++ {
		if !keep(n) {
			continue
		}
		first := n
		for n+1 < len(c.frames) && keep(n+1) {
			n++
		}
		out = append(out, Span{c.frames[first].Start, c.frames[n].End})
	}
	return out
}

func (c coverage) measured(n int) bool { return c.pictures[n] != nil }

// runs returns the maximal [first, last] frame stretches in which every
// picture-to-picture change is known.
func (c coverage) runs() [][2]int {
	var out [][2]int
	for _, n := range c.order {
		if len(out) > 0 && out[len(out)-1][1] == n-1 && c.pictures[n].linked {
			out[len(out)-1][1] = n
			continue
		}
		out = append(out, [2]int{n, n})
	}
	return out
}

// seam reports a measured picture whose previous picture was measured too, but
// by no generation that also measured this one: the change into it is unknown.
func (c coverage) seam(n int) bool {
	p := c.pictures[n]
	return p != nil && !p.linked && c.pictures[n-1] != nil
}
