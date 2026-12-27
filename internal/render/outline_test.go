// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"testing"
	"time"
)

func TestVideoArea(t *testing.T) {
	for s, want := range map[string]area{
		`{"w":1000,"h":500,"par":1,"aspect":2,"mt":50,"mb":50,"ml":0,"mr":0}`:   {0, .1, 1, .9},
		`{"w":1000,"h":500,"par":1,"aspect":2,"mt":0,"mb":0,"ml":250,"mr":250}`: {.25, 0, .75, 1},
		`{"w":1000,"h":500,"par":1,"aspect":2,"mt":0,"mb":0,"ml":0,"mr":0}`:     {0, 0, 1, 1},
		`{"w":0,"h":0,"par":0,"aspect":0,"mt":0,"mb":0,"ml":0,"mr":0}`:          {},
		"": {},
	} {
		if got, w := videoArea(s); got != want || (w == 1000) != (want != area{}) {
			t.Errorf("%s: %+v, %d wide, want %+v", s, got, w, want)
		}
	}
}

func TestOutlineStrength(t *testing.T) {
	for since, want := range map[time.Duration]float32{0: 1, time.Second: 1, 1250 * time.Millisecond: .5, outlineTime: 0, time.Hour: 0} {
		if got := outlineStrength(since); got != want {
			t.Errorf("after %v: %v, want %v", since, got, want)
		}
	}
}
