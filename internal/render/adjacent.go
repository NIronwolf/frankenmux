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

// earlyAim is where an exact seek to the picture at target aims. mpv shows the first
// picture that starts no more than 5 ms before that place (video_output_image in its
// player/video.c), so a counted target misses a picture whose time runs further behind the
// count, and the next one is shown. A quarter of a picture earlier still leaves the picture
// before it out: that one starts a whole picture earlier, and a quarter and 5 ms are less
// than that up to 150 pictures a second (at 60 it is 9.2 ms of 16.7, at 24 it is 15.4 of
// 41.7). A quarter also still rounds to the same picture where mpv gives the place asked
// for as its position. Packet times need none of this.
func earlyAim(s timeline.Source, target float64) float64 {
	if len(s.Frames) > 0 || s.Variable || s.FPS <= 0 || !timeline.Finite(s.FPS) {
		return target
	}
	return math.Max(s.Start, target-.25/s.FPS)
}
