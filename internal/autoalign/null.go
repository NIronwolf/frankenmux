// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
)

// The null test of gate G7: the same search on the same inputs with B's gaps
// shuffled inside each scanned interval. A real alignment has to beat what
// chance can do with events of the same density and spacing.

// nullBatch trials run together. The batch is fixed, not sized by the machine,
// so that stopping early cannot make the result depend on scheduling.
const nullBatch = 32

// shuffle rebuilds the points of each stretch with their gaps in a new order.
// The first point of a stretch stays, so evenly spaced events shuffle to
// themselves. Event classes keep their order.
func shuffle(out, b []point, stretches []Span, rng *rand.Rand) []point {
	out = append(out[:0], b...)
	var g []float64
	for _, stretch := range stretches {
		first, last := 0, 0
		for first < len(b) && b[first].t < stretch.Start {
			first++
		}
		for last = first; last < len(b) && b[last].t < stretch.End; last++ {
		}
		if last-first < 3 {
			continue
		}
		g = g[:0]
		for i := first + 1; i < last; i++ {
			g = append(g, b[i].t-b[i-1].t)
		}
		rng.Shuffle(len(g), func(i, j int) { g[i], g[j] = g[j], g[i] })
		for i := first + 1; i < last; i++ {
			out[i].t = out[i-1].t + g[i-first-1]
		}
	}
	return out
}

// eligiblePoints are what the null test runs on, and so what the real score it
// is compared with runs on: the piece's A events that h places in B's scanned
// time, and the B events of its projected interval that lie in A's.
func (m *matcher) eligiblePoints(piece []point, h hypothesis, t0, t1 float64) (a, b []point) {
	for _, v := range piece {
		if spanAt(m.scannedB, h.at(v.t), m.tau) >= 0 {
			a = append(a, v)
		}
	}
	for _, v := range within(m.pb, h.at(t0)-m.tau, h.at(t1)+m.tau) {
		if spanAt(m.scannedA, (v.t-h.o)/h.r, m.tau) >= 0 {
			b = append(b, v)
		}
	}
	return a, b
}

// null returns the best score chance reaches over the piece's A events and the
// B events of its projected interval (eligiblePoints). Shuffling stays within
// the time scanned on both sides. It stops early once the piece has failed.
func (m *matcher) null(ctx context.Context, piece, b []point, h hypothesis, t0, t1, score float64) (float64, error) {
	lo, hi := h.at(t0)-m.tau, h.at(t1)+m.tau
	aInB := make([]Span, len(m.scannedA))
	for i, v := range m.scannedA {
		aInB[i] = Span{h.at(v.Start), h.at(v.End)}
	}
	stretches := intersect(clip(m.scannedB, lo, hi+m.tau), aInB)
	sum := sha256.Sum256([]byte(m.a.ID + "\x00" + m.b.ID + "\x00" + DetectorVersion))
	seed1, seed2 := binary.LittleEndian.Uint64(sum[:8]), binary.LittleEndian.Uint64(sum[8:16])
	// Half the processors: a search runs while the pair plays.
	workers := min(max(1, runtime.GOMAXPROCS(0)/2), nullBatch)
	if len(b) > 0 && len(piece) > 0 && (b[len(b)-1].t-b[0].t+piece[len(piece)-1].t-piece[0].t)/m.tau > manyBins {
		workers = min(workers, 4) // Each worker holds its own histogram.
	}
	type scratch struct {
		voter voter
		b     []point
		best  float64
	}
	state := make([]scratch, workers)
	best := 0.0
	trials := m.p.Match.NullTrials
	for done := 0; done < trials; done += nullBatch {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		end := min(done+nullBatch, trials)
		var wg sync.WaitGroup
		for w := range state {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s := &state[w]
				for trial := done + w; trial < end; trial += workers {
					s.b = shuffle(s.b, b, stretches, rand.New(rand.NewPCG(seed1, seed2+uint64(trial))))
					// Shuffled gaps keep the order within a stretch; sort anyway so
					// the search's precondition does not depend on it.
					slices.SortStableFunc(s.b, func(x, y point) int {
						if x.t < y.t {
							return -1
						}
						if x.t > y.t {
							return 1
						}
						return 0
					})
					for _, r := range m.ratios {
						// No minimum support: chance's best counts, however small.
						for _, other := range s.voter.vote(piece, s.b, r, m.tau, m.p.Match.GradualWeight, 1, m.p.Match.Peaks) {
							s.best = math.Max(s.best, weigh(piece, s.b, other, m.p.Match.GradualWeight, m.covered))
						}
					}
				}
			}()
		}
		wg.Wait()
		for _, s := range state {
			best = math.Max(best, s.best)
		}
		if best*m.p.Gates.MinOverNull > score+1e-9 {
			break
		}
	}
	return best, nil
}
