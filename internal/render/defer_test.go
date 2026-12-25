// SPDX-License-Identifier: GPL-3.0-or-later
package render

import "testing"

func TestDeferPaced(t *testing.T) {
	for _, c := range []struct {
		name                                            string
		playing, controlling, paused, aligning, holding bool
		want                                            bool
	}{
		{name: "steady playback", playing: true, want: true},
		{name: "follower held while the reference plays", want: false},
		{name: "pair paused", paused: true, want: false},
		{name: "control during playback", playing: true, controlling: true, want: false},
		{name: "paused pair, core not yet stopped", playing: true, paused: true, want: false},
		{name: "forward hold, played side", playing: true, paused: true, aligning: true, holding: true, want: true},
		{name: "forward hold, other side", paused: true, aligning: true, holding: true, want: false},
		{name: "control during a forward hold", playing: true, controlling: true, paused: true, aligning: true, holding: true, want: false},
	} {
		if got := deferPaced(c.playing, c.controlling, c.paused, c.aligning, c.holding); got != c.want {
			t.Errorf("%s: %t, want %t", c.name, got, c.want)
		}
	}
}
