// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"math"
	"slices"
	"sort"
)

// Span is a half-open stretch [Start, End) of one side's local PTS, in seconds.
type Span struct{ Start, End float64 }

// sliver is the length below which a span is float rounding, not a stretch.
const sliver = 1e-6

// normalize sorts spans and merges the ones that touch.
func normalize(s []Span) []Span {
	s = slices.Clone(s)
	sort.Slice(s, func(i, j int) bool { return s[i].Start < s[j].Start })
	var out []Span
	for _, v := range s {
		if v.End-v.Start <= sliver {
			continue
		}
		if n := len(out); n > 0 && v.Start <= out[n-1].End+sliver {
			out[n-1].End = math.Max(out[n-1].End, v.End)
			continue
		}
		out = append(out, v)
	}
	return out
}

// intersect of two normalized span lists.
func intersect(a, b []Span) []Span {
	var out []Span
	for i, j := 0, 0; i < len(a) && j < len(b); {
		lo, hi := math.Max(a[i].Start, b[j].Start), math.Min(a[i].End, b[j].End)
		if hi-lo > sliver {
			out = append(out, Span{lo, hi})
		}
		if a[i].End < b[j].End {
			i++
		} else {
			j++
		}
	}
	return out
}

// subtract returns the parts of normalized a that no span of normalized b covers.
func subtract(a, b []Span) []Span {
	var out []Span
	j := 0
	for _, v := range a {
		at := v.Start
		for j < len(b) && b[j].End <= at {
			j++
		}
		for k := j; k < len(b) && b[k].Start < v.End; k++ {
			if b[k].Start-at > sliver {
				out = append(out, Span{at, b[k].Start})
			}
			at = math.Max(at, b[k].End)
		}
		if v.End-at > sliver {
			out = append(out, Span{at, v.End})
		}
	}
	return out
}

func clip(s []Span, lo, hi float64) []Span {
	if hi <= lo {
		return nil
	}
	return intersect(s, []Span{{lo, hi}})
}

func length(s []Span) float64 {
	total := 0.0
	for _, v := range s {
		total += v.End - v.Start
	}
	return total
}

// spanAt returns the index of the span of normalized s holding t within slack,
// or -1.
func spanAt(s []Span, t, slack float64) int {
	i := sort.Search(len(s), func(i int) bool { return s[i].End+slack > t })
	if i < len(s) && t >= s[i].Start-slack {
		return i
	}
	return -1
}

// mapSpans carries B spans into A time under u = r*t + o.
func mapSpans(s []Span, r, o float64) []Span {
	out := make([]Span, len(s))
	for i, v := range s {
		out[i] = Span{(v.Start - o) / r, (v.End - o) / r}
	}
	return out
}
