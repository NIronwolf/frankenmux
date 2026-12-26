// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func TestPlaceText(t *testing.T) {
	at := &timeline.FrameAlignment{Anchors: [2]float64{12.5, 13}}
	for _, c := range [][2]string{
		{placeText(timeline.Source{FPS: 24}, 62.5, 100), "1:02.500, about picture 1500"},
		{placeText(timeline.Source{}, 1.9996, 4000), "0:00:02.000"},
		{speedText(25, false, 1, true), ""},
		{speedText(25, false, 24/25., true), "Played at 0.960x: 25.000 fps become 24.000"},
		{speedText(0, false, 1.5, true), "Played at 1.500x"},
		{syncText(syncTimestamp, nil, 0, [2]float64{}), "Not synced: the same time on both sides"},
		{syncText(syncTimestamp, nil, -.2, [2]float64{}), "Synced: 0.200 s earlier than the left one"},
		{syncText(syncAnchoredSame, at, 0, [2]float64{}), "Synced: 13.000 s here is 12.500 s on the left"},
	} {
		if c[0] != c[1] {
			t.Errorf("%q, want %q", c[0], c[1])
		}
	}
}
