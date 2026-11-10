// SPDX-License-Identifier: GPL-3.0-or-later

package sync

import "testing"

func TestPlaybackHealth(t *testing.T) {
	for _, tc := range []struct {
		name    string
		a, b, d int
	}{
		{"slow reference", 25, 48, 0}, {"slow follower", 48, 25, 0}, {"drops", 48, 48, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h PlaybackHealth
			if h.Observe(tc.a, tc.b, 48, tc.d) {
				t.Fatal("transient warned")
			}
			if !h.Observe(tc.a, tc.b, 48, tc.d) {
				t.Fatal("sustained failure hidden")
			}
			if !h.Observe(48, 48, 48, 0) {
				t.Fatal("warning must remain until reset")
			}
		})
	}
	var h PlaybackHealth
	h.Observe(1, 1, 48, 0)
	h.Observe(48, 48, 48, 0)
	if h.Observe(1, 1, 48, 0) {
		t.Fatal("nonconsecutive failures warned")
	}
	if h.Observe(0, 0, 0, 0) {
		t.Fatal("unknown rate warned")
	}
}
