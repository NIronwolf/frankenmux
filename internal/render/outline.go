// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"encoding/json"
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

// videoArea reads where mpv has put the video in its canvas, from its osd-dimensions.
func videoArea(s string) area {
	var d struct{ W, H, ML, MR, MT, MB float64 }
	if json.Unmarshal([]byte(s), &d) != nil || d.W <= 0 || d.H <= 0 {
		return area{}
	}
	a := area{d.ML / d.W, d.MT / d.H, 1 - d.MR/d.W, 1 - d.MB/d.H}
	if a.x0 >= a.x1 || a.y0 >= a.y1 {
		return area{}
	}
	return a
}

// outlineStrength is how much of the outline shows so long after a pause, 0 to 1.
func outlineStrength(since time.Duration) float32 {
	return float32(max(0, min(1, float64(outlineTime-since)/float64(outlineFade))))
}
