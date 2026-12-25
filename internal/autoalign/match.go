// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"math"
	"slices"
	"sort"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// The model for one piece is u = r*t + o: B's PTS u for A's PTS t (design note
// section 6). Only the nominal ratios are tried.

// point is an event as the matcher sees it.
type point struct {
	t       float64
	tol     float64 // Tolerance of this event, at least one picture.
	gradual bool
}

// points keeps the events that may be matched. Approximate ones never are, and
// neither is one without a usable time.
func points(events []Event, tau float64) []point {
	var out []point
	for _, e := range events {
		if !e.Approx && timeline.Finite(e.PTS) && timeline.Finite(e.Tolerance) {
			out = append(out, point{t: e.PTS, tol: math.Max(tau, e.Tolerance), gradual: e.Kind == Gradual})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].t < out[j].t })
	return out
}

type hypothesis struct{ r, o float64 }

func (h hypothesis) at(t float64) float64 { return h.r*t + h.o }

// equivalent reports whether two hypotheses predict the same B time, within tau,
// everywhere on [t0, t1]. The difference is linear, so the ends decide.
func equivalent(a, b hypothesis, t0, t1, tau float64) bool {
	return math.Abs(a.at(t0)-b.at(t0)) <= tau+1e-9 && math.Abs(a.at(t1)-b.at(t1)) <= tau+1e-9
}

// coverageTest reports whether A's time t and B's time u were both scanned on
// the other side, where h places them.
type coverageTest func(h hypothesis, t, u float64) bool

type match struct {
	i, j int // Indices into the A and B points.
	h    int // Index of the hypothesis.
}

// voter is the offset histogram of one ratio; its buffers are reused.
type voter struct {
	weight []float64
	hard   []int32
	capped bool // A search was wider than maxBins and was not made.
}

// vote returns up to peaks offset hypotheses of ratio r that at least minPairs
// hard pairs support, strongest first.
func (v *voter) vote(a, b []point, r, tau, gradualWeight float64, minPairs, peaks int) []hypothesis {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	slack := 0.0
	for _, p := range a {
		slack = math.Max(slack, p.tol)
	}
	for _, p := range b {
		slack = math.Max(slack, p.tol)
	}
	lo := b[0].t - r*a[len(a)-1].t - slack - tau
	hi := b[len(b)-1].t - r*a[0].t + slack + tau
	bins := (hi - lo) / tau
	if !(bins >= 0 && bins < maxBins) {
		v.capped = true
		return nil
	}
	n := int(bins) + 3
	if cap(v.weight) < n {
		v.weight, v.hard = make([]float64, n), make([]int32, n)
	}
	weight, hard := v.weight[:n], v.hard[:n]
	clear(weight)
	clear(hard)
	bin := func(o float64) int { return max(0, min(n-1, int((o-lo)/tau))) }
	for _, p := range a {
		for _, q := range b {
			if p.gradual != q.gradual {
				continue
			}
			o := q.t - r*p.t
			if !p.gradual {
				k := bin(o)
				weight[k]++
				hard[k]++
				continue
			}
			tol := math.Max(p.tol, q.tol)
			first, last := bin(o-tol), bin(o+tol)
			for k := first; k <= last; k++ {
				weight[k] += gradualWeight / float64(last-first+1)
			}
		}
	}
	type peak struct {
		k     int
		score float64
	}
	var found []peak
	for k := 1; k+1 < n; k++ {
		if int(hard[k-1]+hard[k]+hard[k+1]) >= minPairs {
			found = append(found, peak{k, weight[k-1] + weight[k] + weight[k+1]})
		}
	}
	// Strongest first; among equals the bin holding the most itself, so a peak is
	// centred on its pairs.
	sort.Slice(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		if x, y := weight[found[i].k], weight[found[j].k]; x != y {
			return x > y
		}
		return found[i].k < found[j].k
	})
	var kept []peak
	for _, p := range found {
		if len(kept) == peaks {
			break
		}
		if !slices.ContainsFunc(kept, func(q peak) bool { return abs(p.k-q.k) <= 2 }) {
			kept = append(kept, p)
		}
	}
	// Refine each offset to the median of the hard pairs in its three bins.
	offsets := make([][]float64, len(kept))
	owner := map[int][]int{}
	for i, p := range kept {
		for k := p.k - 1; k <= p.k+1; k++ {
			owner[k] = append(owner[k], i)
		}
	}
	for _, p := range a {
		if p.gradual {
			continue
		}
		for _, q := range b {
			if q.gradual {
				continue
			}
			o := q.t - r*p.t
			for _, i := range owner[bin(o)] {
				offsets[i] = append(offsets[i], o)
			}
		}
	}
	var out []hypothesis
	for i := range kept {
		if len(offsets[i]) == 0 {
			continue
		}
		h := hypothesis{r, median(offsets[i])}
		if !slices.ContainsFunc(out, func(q hypothesis) bool { return math.Abs(q.o-h.o) <= 2*tau }) {
			out = append(out, h)
		}
	}
	return out
}

func abs(v int) int { return max(v, -v) }

// median of a non-empty slice, which it sorts.
func median(v []float64) float64 {
	slices.Sort(v)
	return (v[(len(v)-1)/2] + v[len(v)/2]) / 2
}

// chain is the value of an order-preserving chain ending at one pair.
type chain struct {
	score    float64
	switches int
	residual float64 // Sum of absolute residuals.
	start    float64 // A time of the first pair.
	last     int     // Index of the last pair, -1 for no chain.
}

var noChain = chain{last: -1}

// better orders chains: weight, then fewer switches, then smaller residuals,
// then the earlier start.
func better(a, b chain) bool {
	switch {
	case a.last < 0 || b.last < 0:
		return b.last < 0 && a.last >= 0
	case math.Abs(a.score-b.score) > 1e-9:
		return a.score > b.score
	case a.switches != b.switches:
		return a.switches < b.switches
	case math.Abs(a.residual-b.residual) > 1e-9:
		return a.residual < b.residual
	case a.start != b.start:
		return a.start < b.start
	}
	return a.last < b.last
}

// prefix is a Fenwick tree of the best chain over B ranks 1..n.
type prefix []chain

func newPrefix(n int) prefix {
	t := make(prefix, n+1)
	for i := range t {
		t[i] = noChain
	}
	return t
}

func (t prefix) add(rank int, c chain) {
	for ; rank < len(t); rank += rank & -rank {
		if better(c, t[rank]) {
			t[rank] = c
		}
	}
}

// below returns the best chain over ranks 1..rank-1.
func (t prefix) below(rank int) chain {
	best := noChain
	for rank--; rank > 0; rank -= rank & -rank {
		if better(t[rank], best) {
			best = t[rank]
		}
	}
	return best
}

// assign is the order-preserving assignment over the hypotheses: the chain of
// eligible pairs, strictly increasing in both A and B time, that maximizes total
// weight minus penalty per change of hypothesis. It has no distance limit; the
// splitting rule decides where a piece ends. A pair is only eligible where each
// time projects into what was scanned on the other side.
func assign(a, b []point, hyps []hypothesis, penalty, gradualWeight float64, eligible coverageTest) ([]match, float64) {
	type pair struct {
		match
		t, u, weight, residual float64
		rank, prev             int
	}
	var pairs []pair
	widest := 0.0
	for _, q := range b {
		widest = math.Max(widest, q.tol)
	}
	for h, hyp := range hyps {
		for i, p := range a {
			predicted := hyp.at(p.t)
			reach := math.Max(p.tol, widest)
			j := sort.Search(len(b), func(j int) bool { return b[j].t >= predicted-reach-1e-9 })
			for ; j < len(b) && b[j].t <= predicted+reach+1e-9; j++ {
				q := b[j]
				residual := math.Abs(q.t - predicted)
				if p.gradual != q.gradual || residual > math.Max(p.tol, q.tol)+1e-9 || !eligible(hyp, p.t, q.t) {
					continue
				}
				w := 1.0
				if p.gradual {
					w = gradualWeight
				}
				pairs = append(pairs, pair{match: match{i, j, h}, t: p.t, u: q.t, weight: w, residual: residual})
			}
		}
	}
	if len(pairs) == 0 {
		return nil, 0
	}
	sort.Slice(pairs, func(i, j int) bool {
		x, y := pairs[i], pairs[j]
		if x.t != y.t {
			return x.t < y.t
		}
		if x.u != y.u {
			return x.u < y.u
		}
		return x.h < y.h
	})
	us := make([]float64, len(pairs))
	for i, p := range pairs {
		us[i] = p.u
	}
	slices.Sort(us)
	us = slices.Compact(us)
	own := make([]prefix, len(hyps))
	for h := range own {
		own[h] = newPrefix(len(us))
	}
	all := newPrefix(len(us))
	best := noChain
	var ends []chain
	for first := 0; first < len(pairs); {
		// Pairs at one A time cannot follow each other: evaluate, then insert.
		last := first
		for last+1 < len(pairs) && pairs[last+1].t == pairs[first].t {
			last++
		}
		ends = ends[:0]
		for n := first; n <= last; n++ {
			p := &pairs[n]
			p.rank = sort.SearchFloat64s(us, p.u) + 1
			value := chain{score: p.weight, residual: p.residual, start: p.t, last: n}
			p.prev = -1
			extend := func(from chain, cost float64, switched int) {
				if from.last < 0 {
					return
				}
				next := chain{from.score + p.weight - cost, from.switches + switched, from.residual + p.residual, from.start, n}
				if better(next, value) {
					value, p.prev = next, from.last
				}
			}
			extend(own[p.h].below(p.rank), 0, 0)
			if len(hyps) > 1 {
				// If the best of all is the same hypothesis, the line above dominates it.
				from := all.below(p.rank)
				extend(from, penalty, 1)
			}
			ends = append(ends, value)
		}
		for k, value := range ends {
			p := pairs[first+k]
			own[p.h].add(p.rank, value)
			all.add(p.rank, value)
			if better(value, best) {
				best = value
			}
		}
		first = last + 1
	}
	var out []match
	for n := best.last; n >= 0; n = pairs[n].prev {
		out = append(out, pairs[n].match)
	}
	slices.Reverse(out)
	return out, best.score
}

// weigh is a single hypothesis's score: the weight of its best assignment.
func weigh(a, b []point, h hypothesis, gradualWeight float64, eligible coverageTest) float64 {
	_, score := assign(a, b, []hypothesis{h}, 0, gradualWeight, eligible)
	return score
}
