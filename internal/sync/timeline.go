// SPDX-License-Identifier: GPL-3.0-or-later

// Package sync maps review time to decoded presentation-order frame intervals.
package sync

import (
	"fmt"
	"math"
	"sort"
)

type Frame struct{ Start, End float64 }
type Timeline []Frame

func New(starts []float64, end float64) (Timeline, error) {
	t := make(Timeline, len(starts))
	for i, p := range starts {
		next := end
		if i+1 < len(starts) {
			next = starts[i+1]
		}
		if math.IsNaN(p) || math.IsInf(p, 0) || math.IsNaN(next) || math.IsInf(next, 0) || next <= p {
			return nil, fmt.Errorf("invalid presentation interval %d", i)
		}
		t[i] = Frame{p, next}
	}
	if len(t) == 0 {
		return nil, fmt.Errorf("empty timeline")
	}
	return t, nil
}

// At uses half-open intervals; outside coverage is explicitly missing.
func (t Timeline) At(p float64) (int, bool) {
	i := sort.Search(len(t), func(i int) bool { return t[i].Start > p+1e-7 }) - 1
	return i, i >= 0 && p < t[i].End
}
func Gap(a, b Frame) float64 { return math.Max(0, math.Max(a.Start, b.Start)-math.Min(a.End, b.End)) }
