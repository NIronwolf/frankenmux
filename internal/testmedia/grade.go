// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"fmt"
	"math"
)

// Grade is a different look for the same content (fixture F1 of the
// auto-alignment design note). It is applied to every picture before the frame
// code band is drawn, so identities stay decodable. The zero value is no grade.
type Grade struct {
	// Gamma is the exponent applied to normalized luma (out = in^Gamma), so 0.8
	// lifts the midtones. Zero means 1.
	Gamma float64
	// Contrast scales luma around mid grey. Zero means 1.
	Contrast float64
	// Brightness is added to luma, in 8-bit display code values.
	Brightness float64
	// FullRange encodes full-range pictures, tagged as such, instead of limited
	// range. The displayed levels stay the same.
	FullRange bool
	// Letterbox adds black bars of this fraction of the height at top and
	// bottom, shrinking the picture between them.
	Letterbox float64
	// Crop removes this fraction of the width and height from each side and
	// scales the rest back to size.
	Crop float64
}

// Grades are the named single-change grades the alignment tests use.
func Grades() map[string]Grade {
	return map[string]Grade{
		"gamma08":    {Gamma: 0.8},
		"contrast85": {Contrast: 0.85},
		"brightness": {Brightness: 12},
		"fullrange":  {FullRange: true},
		"letterbox":  {Letterbox: 0.12},
		"crop":       {Crop: 0.1},
	}
}

// filter returns the grade as filter chain links, each followed by a comma.
func (g Grade) filter(w, h int) string {
	var f string
	if g.Gamma != 0 || g.Contrast != 0 || g.Brightness != 0 {
		gamma, contrast := g.Gamma, g.Contrast
		if gamma == 0 {
			gamma = 1
		}
		if contrast == 0 {
			contrast = 1
		}
		f += fmt.Sprintf("lutyuv=y='clip(16+219*(0.5+(pow(clip((val-16)/219,0,1),%g)-0.5)*%g)+%g,16,235)',",
			gamma, contrast, g.Brightness*219/255)
	}
	even := func(v float64) int { return 2 * int(math.Round(v/2)) }
	if g.Crop > 0 {
		f += fmt.Sprintf("crop=%d:%d,scale=%d:%d,", w-2*even(g.Crop*float64(w)), h-2*even(g.Crop*float64(h)), w, h)
	}
	if g.Letterbox > 0 {
		bar := even(g.Letterbox * float64(h))
		f += fmt.Sprintf("scale=%d:%d,pad=%d:%d:0:%d:black,", w, h-2*bar, w, h, bar)
	}
	if g.FullRange {
		f += "scale=in_range=tv:out_range=pc,format=yuv420p,setparams=range=pc,"
	}
	return f
}
