// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"encoding/json"
	"math"
	"time"
)

// The outline of what each file's own picture covers (issue 153). Black inside of it is in
// the file; black outside is only there because the two files, or the window, have
// different shapes. It is there for a moment after a pause, and for as long as I shows
// which files these are. imgui_outline.go has the drawing.

const (
	outlineTime = 1500 * time.Millisecond
	outlineFade = 500 * time.Millisecond // The last part of it.
)

// area is a part of the canvas, each way from 0 to 1. It is empty if it is not known.
type area struct{ x0, y0, x1, y1 float64 }

// videoArea reads where mpv has put the video in its canvas, from its osd-dimensions, and how
// wide that is.
func videoArea(s string) (area, int) {
	var d struct{ W, H, ML, MR, MT, MB float64 }
	if json.Unmarshal([]byte(s), &d) != nil || d.W <= 0 || d.H <= 0 {
		return area{}, 0
	}
	a := area{d.ML / d.W, d.MT / d.H, 1 - d.MR/d.W, 1 - d.MB/d.H}
	if a.x0 >= a.x1 || a.y0 >= a.y1 {
		return area{}, 0
	}
	return a, int(d.W)
}

// near is whether two areas are the same but for the rounding in a smaller canvas.
func (a area) near(b area) bool {
	const most = .01
	return math.Abs(a.x0-b.x0) < most && math.Abs(a.y0-b.y0) < most && math.Abs(a.x1-b.x1) < most && math.Abs(a.y1-b.y1) < most
}

// videoSize is the size of a file's video with square pixels, before the rotation, and that in degrees.
type videoSize [3]int

func (s videoSize) upright() [2]int {
	if s[2]%180 == 90 {
		return [2]int{s[1], s[0]}
	}
	return [2]int{s[0], s[1]}
}

// outlineStrength is how much of the outline shows so long after a pause, 0 to 1.
func outlineStrength(since time.Duration) float32 {
	return float32(max(0, min(1, float64(outlineTime-since)/float64(outlineFade))))
}
