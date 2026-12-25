// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// What each side showed, picture by picture, and what an alignment makes of it.
// Everything here goes through the alignment as internal/sync applies it, not
// through the fitted offset.

import (
	"fmt"
	"math"
	"sort"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

type pictureState uint8

const (
	seen     pictureState = 1 << iota // Measured.
	missed                            // Played and not measured.
	unjoined                          // Measured, but the change into it was not observed.
	strobing                          // Inside a flickering stretch.
	crowded                           // Change too high for a cut to be seen.
)

const scanned = seen | missed

func states(s Signature) []pictureState {
	out := make([]pictureState, len(s.Source.Frames))
	for n, f := range s.Source.Frames {
		mid := f.Start + (f.End-f.Start)/2
		for _, v := range []struct {
			spans []Span
			state pictureState
		}{{s.Measured, seen}, {s.Lost, missed}, {s.Seams, unjoined}, {s.Flicker, strobing}, {s.Busy, crowded}} {
			if spanAt(v.spans, mid, 0) >= 0 {
				out[n] |= v.state
			}
		}
	}
	return out
}

// evidence is what a suggestion keeps of the two sides so that it can be judged
// again under other anchors.
type evidence struct {
	sources           [2]timeline.Source
	sides             [2][]pictureState
	maxLost, maxFlick float64
}

// indices are the pictures of a matched pair.
func (e *evidence) indices(p Pair) (a, b int, ok bool) {
	a, okA := e.sources[0].Frames.At(e.sources[0].ObservedStart(p.A))
	b, okB := e.sources[1].Frames.At(e.sources[1].ObservedStart(p.B))
	return a, b, okA && okB
}

// pictureOffset is how many pictures A's index is ahead of B's at more than half
// of the matched pairs. Between files of one rate that is the mapping the pairs
// stand for; a time offset only approximates it where timestamps are rounded.
func (e *evidence) pictureOffset(pairs []Pair) (offset int, ok bool) {
	count := map[int]int{}
	for _, p := range pairs {
		if a, b, found := e.indices(p); found {
			count[a-b]++
			if 2*count[a-b] > len(pairs) {
				return a - b, true
			}
		}
	}
	return 0, false
}

// keeps reports whether the alignment shows, for every A picture of [t0, t1]
// that has one, the B picture offset pictures before it.
func (e *evidence) keeps(a timeline.FrameAlignment, offset int, t0, t1 float64) bool {
	frames := e.sources[0].Frames
	for n := sort.Search(len(frames), func(i int) bool { return frames[i].Start >= t0-frameSnap }); n < len(frames) && frames[n].Start <= t1+frameSnap; n++ {
		if want := n - offset; want >= 0 && want < len(e.sources[1].Frames) {
			if got, ok := e.shows(a, n); !ok || got != want {
				return false
			}
		}
	}
	return true
}

// shows is the B picture the alignment names for A picture n.
func (e *evidence) shows(a timeline.FrameAlignment, n int) (int, bool) {
	u, ok := a.Target(e.sources, e.sources[0].Frames[n].Start)
	if !ok {
		return 0, false
	}
	return e.sources[1].Frames.At(u)
}

// unclean is the lost and flickering share of the projected overlap of the Range
// [t0, t1], for whichever side is worse: lost pictures out of pictures, and
// flickering time out of time. Numerator and denominator cover the same pictures.
func (e *evidence) unclean(a timeline.FrameAlignment, t0, t1 float64) (lost, flicker float64) {
	var total, missing [2]int
	var time, strobe [2]float64
	count := func(side int, v pictureState, f timeline.Frame) {
		total[side]++
		time[side] += f.End - f.Start
		if v&missed != 0 {
			missing[side]++
		}
		if v&strobing != 0 {
			strobe[side] += f.End - f.Start
		}
	}
	first, last := -1, -1
	for n, f := range e.sources[0].Frames {
		if f.Start < t0-frameSnap || f.Start > t1+frameSnap {
			continue
		}
		j, ok := e.shows(a, n)
		if !ok {
			continue
		}
		if first < 0 {
			first = j
		}
		last = j
		if e.sides[0][n]&scanned != 0 && e.sides[1][j]&scanned != 0 {
			count(0, e.sides[0][n], f)
		}
	}
	for j := max(first, 0); j <= last; j++ {
		f := e.sources[1].Frames[j]
		t := a.Anchors[0] + (f.Start+(f.End-f.Start)/2-a.Anchors[1])/a.Speed()
		if n, ok := e.sources[0].Frames.At(t); ok && e.sides[1][j]&scanned != 0 && e.sides[0][n]&scanned != 0 {
			count(1, e.sides[1][j], f)
		}
	}
	for side := range total {
		if total[side] == 0 {
			return 1, 1
		}
		lost = math.Max(lost, float64(missing[side])/float64(total[side]))
		flicker = math.Max(flicker, strobe[side]/time[side])
	}
	return lost, flicker
}

// stable is internal/sync's envelope and the check of the pictures selected.
func (e *evidence) stable(a timeline.FrameAlignment, pairs [][2]float64, picture float64) error {
	if err := a.CheckMatches(pairs, picture); err != nil {
		return err
	}
	return e.selected(a, pairs, picture)
}

// selected judges the B picture playback would show at every matched event. The
// envelope bounds the calculated time, and the picture holding that time starts
// earlier, so it can be one more picture from the match than the time is.
//
// An ordinal cadence names pictures, so it must select the matched one. A
// timestamp offset must select one starting within one slower-grid picture of
// the match, give or take the rounding of a timestamp.
func (e *evidence) selected(a timeline.FrameAlignment, pairs [][2]float64, picture float64) error {
	for _, p := range pairs {
		n, okA := e.sources[0].Frames.At(e.sources[0].ObservedStart(p[0]))
		want, okB := e.sources[1].Frames.At(e.sources[1].ObservedStart(p[1]))
		if !okA || !okB {
			return fmt.Errorf("matched event at %.3f is not a picture of both files", p[0])
		}
		got, ok := e.shows(a, n)
		switch {
		case !ok:
			return fmt.Errorf("matched event at %.3f has no picture to show", p[0])
		case a.Kind == timeline.OrdinalCadence:
			if got != want {
				return fmt.Errorf("matched event at %.3f maps %d pictures from its match", p[0], got-want)
			}
		default:
			if off := e.sources[1].Frames[got].Start - p[1]; math.Abs(off) > picture+frameSnap {
				return fmt.Errorf("matched event at %.3f shows a picture %.0f ms from its match, over %.0f ms", p[0], off*1000, picture*1000)
			}
		}
	}
	return nil
}

// label is what the measurements alone hold against one A picture, or consistent.
func (e *evidence) label(n, j int, ok bool, previous int) Why {
	a := e.sides[0][n]
	if !ok || a&scanned == 0 || e.sides[1][j]&scanned == 0 {
		return Hole
	}
	// Every B picture passed since the previous A picture must have been seen
	// changing into the next.
	from := j
	if previous >= 0 && previous < j {
		from = previous + 1
	}
	all := a
	for k := from; k <= j; k++ {
		if e.sides[1][k]&scanned == 0 {
			return Hole
		}
		all |= e.sides[1][k]
	}
	switch {
	case all&missed != 0:
		return Lost
	case all&unjoined != 0:
		return Seam
	case all&strobing != 0:
		return Strobe
	case all&crowded != 0:
		return Busy
	}
	return consistent
}
