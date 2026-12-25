// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

// The G4 study behind docs/auto-alignment-tuning.md. It changes the limit only
// in these calls; DefaultParams is untouched. It takes minutes, so it only runs
// on request:
//
//	FRANKENMUX_TUNING=1 go test -run TestTuningG4 -v ./internal/autoalign

import (
	"context"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// timedCase is a related pair at wall time whose cut times are rounded to
// pictures. With twice, each side reports the first picture at or after a cut,
// as the detector does, so both carry a rounding error. Otherwise B is A's
// already rounded times moved by whole B pictures: B's rounding alone.
func timedCase(t testing.TB, rateA, rateB media.Rational, twice bool, seed int) searchCase {
	rng := rand.New(rand.NewPCG(uint64(seed+1800), 33))
	c := searchCase{ratio: 1, rateB: rateB.Float()}
	c.offset = float64(12+rng.IntN(83)) / c.rateB
	cuts := randomTimes(uint64(seed+177), 2, 415, 2+float64(seed%5))
	first := func(r media.Rational, v []float64) []float64 {
		out := make([]float64, len(v))
		for i, x := range v {
			out[i] = math.Ceil(x*r.Float()-1e-9) / r.Float()
		}
		return out
	}
	if twice {
		c.offset += rng.Float64() / c.rateB
		c.a = signature(t, "a", rateA, 420, first(rateA, cuts))
		c.b = signature(t, "b", rateB, 435, first(rateB, shift(cuts, 1, c.offset)))
		return c
	}
	c.a = signature(t, "a", rateA, 420, cuts)
	var at []float64
	for _, e := range c.a.Events {
		at = append(at, e.PTS+c.offset)
	}
	c.b = signature(t, "b", rateB, 435, at)
	return c
}

func TestTuningG4(t *testing.T) {
	if os.Getenv("FRANKENMUX_TUNING") == "" {
		t.Skip("set FRANKENMUX_TUNING=1 to run")
	}
	limits := []float64{0.40, 0.42, 0.45, 0.50, 0.60}
	const related, unrelated = 160, 2000
	for _, limit := range limits {
		p := DefaultParams()
		p.Gates.MaxRMS = limit
		for _, rates := range []struct {
			name string
			a, b media.Rational
		}{{"23.976/24", ntsc, film}, {"23.976/25", ntsc, pal}, {"24/25", film, pal}} {
			for _, twice := range []bool{true, false} {
				proposed, wrong := 0, 0
				refused := map[string]int{}
				for seed := range related {
					c := timedCase(t, rates.a, rates.b, twice, seed)
					res, err := Match(context.Background(), c.a, c.b, p)
					if err != nil {
						t.Fatal(err)
					}
					if len(res.Pieces) == 0 {
						best := -1
						for i, r := range res.Rejected {
							if best < 0 || len(r.Pairs) > len(res.Rejected[best].Pairs) {
								best = i
							}
						}
						var failed []string
						if best >= 0 {
							for _, g := range res.Rejected[best].Gates {
								if !g.Passed && !g.Skipped {
									failed = append(failed, g.ID.String())
								}
							}
						}
						refused[strings.Join(failed, "+")]++
						continue
					}
					proposed++
					v := c.mappings(t, rates.name, seed, res.Pieces)
					wrong += boolInt(v.wrongConsistent > 0 || v.landmark > 0)
				}
				t.Logf("G4 %.2f related %s both-rounded=%v: proposed %d of %d, wrong %d, refused by %v", limit, rates.name, twice, proposed, related, wrong, refused)
				if wrong > 0 {
					t.Errorf("G4 %.2f: %d wrong proposals", limit, wrong)
				}
			}
		}
		proposed := 0
		rate := []media.Rational{film, pal, ntsc}
		for i := range unrelated {
			seed := uint64(7000 + 2*i)
			mean := 2 + float64(i%5)
			a := signature(t, "a", rate[i%3], 620, randomTimes(seed, 2, 600, mean))
			b := signature(t, "b", rate[i/3%3], 620, randomTimes(seed+1, 2, 600, mean))
			res, err := Match(context.Background(), a, b, p)
			if err != nil {
				t.Fatal(err)
			}
			proposed += boolInt(len(res.Pieces) > 0)
		}
		t.Logf("G4 %.2f unrelated: proposed %d of %d", limit, proposed, unrelated)
	}
}
