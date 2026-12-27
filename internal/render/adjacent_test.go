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

// Where an exact seek lands, by mpv's rule: the first picture that starts no more than 5 ms before the aim.
func TestEarlyAim(t *testing.T) {
	for _, fps := range []float64{24000. / 1001, 24, 25, 50, 60000. / 1001, 60} {
		s := timeline.Source{FPS: fps, End: 100}
		for _, behind := range []float64{-.004, 0, .004, .007, .008} { // Of the count, in seconds. At 60 a second 9.2 ms is the most, less the rounding to milliseconds.
			for want := 1; want < 200; want++ { // Picture 0 is the start itself.
				aim := earlyAim(s, float64(want)/fps)
				got := 0
				for math.Round((float64(got)/fps-behind)*1000)/1000 < aim-.005 {
					got++
				}
				if got != want {
					t.Fatalf("%.3f pictures a second, %.0f ms behind the count: a seek to picture %d shows %d", fps, behind*1000, want, got)
				}
			}
		}
	}
	for name, s := range map[string]timeline.Source{"packet times": {FPS: 24, Frames: timeline.Timeline{{Start: 0, End: 2}}}, "no constant rate": {FPS: 24, Variable: true}, "no rate": {}} {
		if got := earlyAim(s, 1); got != 1 {
			t.Errorf("%s: the aim went from 1 to %v", name, got)
		}
	}
}
