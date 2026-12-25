// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"fmt"
	"math"
	"sort"
)

// Segment says that from A time From on, B's time is Scale*A + Shift.
type Segment struct {
	From  float64 `json:"from"`
	Shift float64 `json:"shift"`
}

// TimeMap says which moment of B belongs to each moment of A, over the whole
// film. Times are seconds on each file's own clock, starting at zero. It is not
// tied to pictures, so audio, commentary and subtitles can be placed with it too.
//
// Segments are in A time; the first also covers everything before its From. Where
// a segment ends, two things can happen: B skips ahead (B has material A lacks),
// or the next segment starts earlier in B than this one got to (A has material B
// lacks). In the second case the end of the segment has no counterpart in B.
type TimeMap struct {
	Scale    float64   `json:"scale"` // Seconds of B per second of A.
	Segments []Segment `json:"segments"`
}

// Index is the segment in force at A time a.
func (m TimeMap) Index(a float64) int {
	return max(0, sort.Search(len(m.Segments), func(i int) bool { return m.Segments[i].From > a })-1)
}

// At is B's time for A time a. ok is false inside material only A has; then the
// time is the last moment before it.
func (m TimeMap) At(a float64) (b float64, ok bool) {
	i := m.Index(a)
	if end := m.covered(i); a >= end {
		return math.Nextafter(m.Scale*end+m.Segments[i].Shift, 0), false
	}
	return m.Scale*a + m.Segments[i].Shift, true
}

// covered is the A time at which segment i runs out of B material (or ends).
func (m TimeMap) covered(i int) float64 {
	if i+1 >= len(m.Segments) {
		return math.Inf(1)
	}
	n := m.Segments[i+1]
	return math.Min(n.From, n.From+(n.Shift-m.Segments[i].Shift)/m.Scale)
}

// Span is the stretch of A time around a that one segment maps to B, for code
// that needs a single offset and its limits.
func (m TimeMap) Span(a float64) (Range, float64) {
	i := m.Index(a)
	r := Range{math.Inf(-1), m.covered(i)}
	if i > 0 {
		r[0] = m.Segments[i].From
	}
	return r, m.Segments[i].Shift
}

// Brief reports whether a is inside material only A has that is too short (under
// half a second) to stop B for.
func (m TimeMap) Brief(a float64) bool {
	i := m.Index(a)
	end := m.covered(i)
	return a >= end-2*muxRounding && i+1 < len(m.Segments) && m.Segments[i+1].From-end < .5
}

// Shifted is the map with every B time moved by d seconds.
func (m TimeMap) Shifted(d float64) TimeMap {
	out := TimeMap{Scale: m.Scale, Segments: make([]Segment, len(m.Segments))}
	for i, s := range m.Segments {
		out.Segments[i] = Segment{s.From, s.Shift + d}
	}
	return out
}

// Inverse is the same correspondence with the two files changed over: A's time for
// each moment of B.
func (m TimeMap) Inverse() TimeMap {
	out := TimeMap{Scale: 1 / m.Scale, Segments: make([]Segment, len(m.Segments))}
	for i, s := range m.Segments {
		out.Segments[i] = Segment{m.Scale*s.From + s.Shift, -s.Shift / m.Scale}
	}
	return out
}

// Validate rejects a map that cannot be used, such as a damaged stored one.
func (m TimeMap) Validate() error {
	if !Finite(m.Scale) || m.Scale < .01 || m.Scale > 100 || len(m.Segments) == 0 {
		return fmt.Errorf("invalid time map")
	}
	for i, s := range m.Segments {
		if !Finite(s.From) || !Finite(s.Shift) || i > 0 && s.From <= m.Segments[i-1].From {
			return fmt.Errorf("invalid time map segment %d", i)
		}
	}
	return nil
}
