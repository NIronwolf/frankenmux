// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
)

// adjacentPicture selects by presentation order, never by mpv's seek-request
// time-pos. Packet intervals handle VFR; the pre-index fallback is CFR only.
func adjacentPicture(s timeline.Source, shown float64, back bool) (float64, bool) {
	delta := 1
	if back {
		delta = -1
	}
	if !timeline.Finite(shown) {
		return 0, false
	}
	if len(s.Frames) > 0 {
		n, ok := s.Frames.At(s.ObservedStart(shown))
		if !ok {
			return 0, false
		}
		return s.Frames[min(len(s.Frames)-1, max(0, n+delta))].Start, true
	}
	if s.FPS <= 0 || !timeline.Finite(s.FPS) {
		return 0, false
	}
	n := math.Round((shown - s.Start) * s.FPS)
	target := s.Start + math.Max(0, n+float64(delta))/s.FPS
	target, _ = s.Target(target + s.Offset)
	return target, true
}
