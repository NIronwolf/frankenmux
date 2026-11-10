// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
	"testing"
)

func TestAdjacentDisplayedPicture(t *testing.T) {
	indexed := timeline.Source{Frames: timeline.Timeline{{Start: 0, End: .041}, {Start: .041, End: .105}, {Start: .105, End: .147}}, Offset: 9}
	for _, tc := range []struct {
		name  string
		src   timeline.Source
		shown float64
		back  bool
		want  float64
		ok    bool
	}{
		{"quantized last seek", timeline.Source{FPS: 24000.0 / 1001, End: 30.03}, 719 * 1001.0 / 24000, true, 718 * 1001.0 / 24000, true},
		{"VFR previous", indexed, .105, true, .041, true},
		{"VFR next", indexed, .041, false, .105, true},
		{"indexed end", indexed, .105, false, .105, true},
		{"indexed start", indexed, 0, true, 0, true},
		{"quantized observation", indexed, .1053, true, .041, true},
		{"outside index", indexed, .2, true, 0, false},
		{"invalid observation", indexed, math.NaN(), true, 0, false},
		{"unknown cadence", timeline.Source{}, 0, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := adjacentPicture(tc.src, tc.shown, tc.back)
			if ok != tc.ok || ok && math.Abs(got-tc.want) > 1e-7 {
				t.Fatalf("got %g/%t want %g/%t", got, ok, tc.want, tc.ok)
			}
		})
	}
}
