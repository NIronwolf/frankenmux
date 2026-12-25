// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// The cross-family review's seeded search over related, edited, sparse and
// unrelated event lists (PR 92). It takes minutes, so it only runs on request:
//
//	FRANKENMUX_SEARCH=1 go test -run TestSeededSearch -v ./internal/autoalign

import (
	"context"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// searchCase is one seeded pair. B shows A's time t at truth(t).
type searchCase struct {
	a, b           Signature
	edited         bool
	ratio, offset  float64
	from, to, jump float64 // The edit: B is jump seconds further on in [from, to).
	rateB          float64
}

func (c searchCase) truth(t float64) float64 {
	if c.edited && t >= c.from && t < c.to {
		return c.ratio*t + c.offset + c.jump
	}
	return c.ratio*t + c.offset
}

var searchFamilies = []string{"same/full", "same/edited+sparse", "wall/full", "wall/edited+sparse", "ordinal/full", "ordinal/edited+sparse", "unrelated", "wall/first picture"}

func newSearchCase(t testing.TB, family, seed int) searchCase {
	rng := rand.New(rand.NewPCG(uint64(seed+1800), 33))
	rateA, rateB := film, film
	if family >= 2 {
		rateA, rateB = ntsc, []media.Rational{film, pal}[seed%2]
	}
	if family == 6 {
		rateB = []media.Rational{film, pal, ntsc}[seed%3]
	}
	c := searchCase{ratio: 1, rateB: rateB.Float(), edited: family < 6 && family%2 == 1}
	if family == 4 || family == 5 {
		c.ratio = rateA.Float() / rateB.Float()
	}
	c.offset = float64(12+rng.IntN(83)) / c.rateB
	c.from, c.to = 105+rng.Float64()*70, 255+rng.Float64()*55
	if seed%3 == 0 { // Excursions short enough to hold few landmarks.
		c.to = c.from + 2 + rng.Float64()*18
	}
	c.jump = float64(3+rng.IntN(70)) / c.rateB
	if seed%3 == 0 {
		c.jump = float64(2+rng.IntN(8)) / c.rateB
	}
	cuts := randomTimes(uint64(seed+177), 2, 415, 2+float64(seed%5))
	c.a = signature(t, "a", rateA, 420, cuts)
	// A detector reports the first picture at or after a change, where the other
	// families take the nearest. Offsets here fall anywhere between pictures.
	first := func(r media.Rational, v []float64) []float64 {
		out := make([]float64, len(v))
		for i, x := range v {
			out[i] = math.Ceil(x*r.Float()-1e-9) / r.Float()
		}
		return out
	}
	if family == 7 {
		c.offset += rng.Float64() / c.rateB
		c.a = signature(t, "a", rateA, 420, first(rateA, cuts))
		var shown []float64
		for _, x := range cuts {
			shown = append(shown, c.truth(x))
		}
		c.b = signature(t, "b", rateB, 435, first(rateB, shown))
		return c
	}
	var times []float64
	if family == 6 {
		times = randomTimes(uint64(seed+98213), 2, 425, 2+float64(seed%5))
	} else {
		for _, e := range c.a.Events {
			times = append(times, c.truth(e.PTS))
		}
		slices.Sort(times)
	}
	c.b = signature(t, "b", rateB, 435, times)
	if c.edited { // Three separate visits on each side, with differing edges.
		c.a = windows(c.a, Span{0, 125 + rng.Float64()*85}, Span{215 + rng.Float64()*55, 320 + rng.Float64()*25}, Span{370, 420})
		c.b = windows(c.b, Span{0, 120 + rng.Float64()*85}, Span{200 + rng.Float64()*50, 325 + rng.Float64()*25}, Span{365, 435})
	}
	return c
}

// eventInEdit reports whether either side has a detected event inside the edit.
// Without one, nothing measured distinguishes the edit from its surroundings,
// which the design accepts (6.5).
func (c searchCase) eventInEdit() bool {
	lo, hi := c.ratio*c.from+c.offset+c.jump, c.ratio*c.to+c.offset+c.jump
	return slices.ContainsFunc(c.a.Events, func(e Event) bool { return e.PTS >= c.from && e.PTS < c.to }) ||
		slices.ContainsFunc(c.b.Events, func(e Event) bool { return e.PTS >= lo && e.PTS < hi })
}

// tally is what one family's mappings did wrong, counted in input pairs.
type tally struct{ wrongRange, wrongConsistent, unexplained, landmark int }

// mappings judges every frame of every given mapping of one pair against truth.
func (c searchCase) mappings(t *testing.T, name string, seed int, pieces []Piece) tally {
	var badRange, badConsistent, bad, badLandmark bool
	sources := [2]timeline.Source{c.a.Source, c.b.Source}
	for _, p := range pieces {
		for _, v := range p.Pairs {
			n, _ := c.a.Source.Frames.At(c.a.Source.ObservedStart(v.A))
			u, ok := p.Alignment.Target(sources, c.a.Source.Frames[n].Start)
			if got, at := c.b.Source.Frames.At(u); !ok || !at || math.Abs(c.b.Source.Frames[got].Start-v.B) > p.Picture+frameSnap {
				badLandmark = true
			}
		}
		for _, f := range c.a.Source.Frames {
			if !p.Alignment.Range.Contains(f.Start) {
				continue
			}
			want, ok := c.b.Source.Frames.At(c.truth(f.Start))
			if !ok {
				continue
			}
			u, ok := p.Alignment.Target(sources, f.Start)
			got, _ := c.b.Source.Frames.At(u)
			// More than one picture of the slower grid from the truth.
			if ok && math.Abs(float64(got-want))/c.rateB <= p.Picture+1e-8 {
				continue
			}
			badRange = true
			if inside(p.Consistent, f.Start) {
				badConsistent = true
				if !(c.edited && f.Start >= c.from && f.Start < c.to && !c.eventInEdit()) && !bad {
					bad = true
					t.Logf("%s %d, anchors %v: A=%.6f shows B=%.6f, truth %.6f; edit [%.3f, %.3f) jump %.3f, event inside %v", name, seed, p.Alignment.Anchors, f.Start, u, c.truth(f.Start), c.from, c.to, c.jump, c.eventInEdit())
				}
			}
		}
	}
	return tally{boolInt(badRange), boolInt(badConsistent), boolInt(bad), boolInt(badLandmark)}
}

func (a *tally) add(b tally) {
	a.wrongRange += b.wrongRange
	a.wrongConsistent += b.wrongConsistent
	a.unexplained += b.unexplained
	a.landmark += b.landmark
}

func TestSeededSearch(t *testing.T) {
	if os.Getenv("FRANKENMUX_SEARCH") == "" {
		t.Skip("set FRANKENMUX_SEARCH=1 to run")
	}
	const pairs, playheads = 160, 8
	for family, name := range searchFamilies {
		var proposed, accepted, refused int
		var provisional, landed tally
		for seed := range pairs {
			c := newSearchCase(t, family, seed)
			res, err := Match(context.Background(), c.a, c.b, DefaultParams())
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Pieces) == 0 {
				continue
			}
			proposed++
			if family == 6 {
				t.Errorf("%s %d: unrelated lists proposed", name, seed)
				continue
			}
			provisional.add(c.mappings(t, name, seed, res.Pieces))
			// Random landings: the chosen anchor at a random playhead, and a
			// random landmark landed outright.
			rng := rand.New(rand.NewPCG(uint64(seed), uint64(family)+41))
			var mappings []Piece
			seen := map[[2]float64]bool{}
			for _, p := range res.Pieces {
				for range playheads {
					at := p.Span[0] + rng.Float64()*(p.Span[1]-p.Span[0])
					chosen, _ := p.LandingAnchor(at)
					q := []Piece{chosen}
					v := p.Pairs[rng.IntN(len(p.Pairs))]
					if direct, err := p.Land([2]float64{v.A, v.B}); err == nil {
						q = append(q, direct)
						accepted++
					} else {
						refused++
					}
					for _, m := range q {
						if !seen[m.Alignment.Anchors] {
							seen[m.Alignment.Anchors] = true
							mappings = append(mappings, m)
						}
					}
				}
			}
			landed.add(c.mappings(t, name, seed, mappings))
		}
		t.Logf("%-22s pairs %d, proposed %d; mapped >1 picture off / of those Consistent / not an eventless edit / landmark shown >1 picture off: provisional %d/%d/%d/%d, landed %d/%d/%d/%d; direct landings %d accepted, %d refused",
			name, pairs, proposed, provisional.wrongRange, provisional.wrongConsistent, provisional.unexplained, provisional.landmark,
			landed.wrongRange, landed.wrongConsistent, landed.unexplained, landed.landmark, accepted, refused)
		for what, v := range map[string]tally{"provisional": provisional, "landed": landed} {
			if v.unexplained > 0 || v.landmark > 0 {
				t.Errorf("%s %s: %d pairs with an unexplained wrong picture, %d with a landmark shown wrong", name, what, v.unexplained, v.landmark)
			}
		}
	}
}
