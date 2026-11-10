// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
)

// displayStatus describes the committed textures, not the decoders currently
// pumping. Even packet-backed ordinals depend on a landing/serial estimate;
// they are not decoded content IDs. Negative/unknown coverage stays explicit.
func displayStatus(side string, s timeline.Source, pts float64, speed float64, speedKnown bool) string {
	index, kind := "?", "CFR EST"
	if len(s.Frames) > 0 {
		kind = "PACKET SERIAL EST"
		if n, ok := s.Frames.At(s.ObservedStart(pts)); ok {
			index = fmt.Sprint(n)
		}
	} else if timeline.Finite(pts) && s.FPS > 0 && timeline.Finite(s.FPS) {
		index = fmt.Sprintf("%.0f", math.Round((pts-s.Start)*s.FPS))
	}
	return fmt.Sprintf("%s PTS %.3f%s INDEX %s %s", side, pts, displayRate(speed, speedKnown), index, kind)
}

// displayRate is observed configuration, independent of paused state.
func displayRate(speed float64, known bool) string {
	if !known || !timeline.Finite(speed) || speed <= 0 {
		return " RATE ?"
	}
	return fmt.Sprintf(" RATE %.5fx", speed)
}
