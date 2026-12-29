// SPDX-License-Identifier: GPL-3.0-or-later

package building

import (
	"testing"
	"time"
)

func TestPace(t *testing.T) {
	start := time.Unix(1000, 0)
	p := newPace(false)
	step := func(s State, part, at, done float64, left time.Duration) {
		t.Helper()
		d, l := p.step(s, part, start.Add(time.Duration(at*float64(time.Second))))
		if d < done-1e-9 || d > done+1e-9 || l != left {
			t.Errorf("%v, %.2f at %.0f s: %.4f, %v, want %.4f, %v", s, part, at, d, l, done, left)
		}
	}
	step(Building, 0, 0, 0, 0)
	step(Building, .2, 2, .1, 0) // Too early to tell.
	step(Building, .01, 9, .1, 0)
	step(Building, .25, 10, .125, 70*time.Second)
	step(Building, .3, 11, .15, 65*time.Second)
	step(Building, 1, 40, .5, 40*time.Second)
	step(Checking, 0, 40, .5, 40*time.Second) // By the speed of the step before.
	step(Checking, .5, 50, .75, 10*time.Second)
	step(Checking, 1, 60, 1, 5*time.Second)
	step(Placing, 0, 60, 1, 5*time.Second)

	p = newPace(true)
	step(Building, 0, 0, 0, 0)
	step(Building, .5, 100, 1./6, 9*time.Minute)
	step(Placing, .5, 101, 5./6, 55*time.Second)

	// It does not go back and forth.
	if got := plainTime(31, 30*time.Second); got != 30*time.Second {
		t.Error(got)
	}
	if got := plainTime(34, 30*time.Second); got != 35*time.Second {
		t.Error(got)
	}
	if got := plainTime(24, 30*time.Second); got != 25*time.Second {
		t.Error(got)
	}
}
