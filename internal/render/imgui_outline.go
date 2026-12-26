// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

/*
#include "native.h"
*/
import "C"

import (
	"fmt"
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// outlineColors are those of the left and right file. White is the line at the split.
var outlineColors = [2]imgui.Vec4{imgui.NewVec4(.2, .85, 1, 1), imgui.NewVec4(1, .45, .8, 1)}

// outlined is how much of the outline shows now, 0 to 1.
func (o *overlay) outlined() float32 {
	switch {
	case o.bar.areas == [2]area{}:
		return 0
	case o.bar.info != [2]releaseInfo{}:
		return 1
	case o.bar.playing:
		return 0
	}
	return outlineStrength(time.Since(o.pausedAt))
}

// buildOutline draws it over the film, which is at x, y. Each side of the split has that
// of its own file. It lies behind all else of the layer, and the mouse goes through it.
func (o *overlay) buildOutline(x, y, w, h, k float32) {
	strong := o.outlined()
	if strong == 0 {
		return
	}
	if o.bar.info == ([2]releaseInfo{}) {
		o.settle = max(o.settle, 2) // It fades, and is taken away in the end.
	}
	if k <= 0 {
		k = 1
	}
	unit := imgui.CurrentIO().DisplayFramebufferScale().X
	snap := func(v float32) float32 { return float32(math.Round(float64(v*unit))) / unit }
	thick := max(2/unit, snap(2*k))
	draw := imgui.BackgroundDrawList()
	split := x + w*float32(C.split())
	if o.bar.areas[1] == (area{}) { // One picture alone.
		split = x + w
	}
	for side, a := range o.bar.areas {
		if a == (area{}) {
			continue
		}
		clip := [2]imgui.Vec4{imgui.NewVec4(x, y, split, y+h), imgui.NewVec4(split, y, x+w, y+h)}[side]
		if clip.X >= clip.Z {
			continue
		}
		from := imgui.NewVec2(snap(x+w*float32(a.x0)), snap(y+h*float32(a.y0)))
		to := imgui.NewVec2(snap(x+w*float32(a.x1)), snap(y+h*float32(a.y1)))
		draw.PushClipRectV(imgui.NewVec2(clip.X, clip.Y), imgui.NewVec2(clip.Z, clip.W), false)
		// All of it is inside the picture, so that it shows at the window's edge too. The
		// dark line has it read on a bright picture.
		ring := func(in float32, color imgui.Vec4) {
			color.W *= strong
			col, x0, y0, x1, y1 := imgui.ColorU32Vec4(color), from.X+in, from.Y+in, to.X-in, to.Y-in
			draw.AddRectFilled(imgui.NewVec2(x0, y0), imgui.NewVec2(x1, y0+thick), col)
			draw.AddRectFilled(imgui.NewVec2(x0, y1-thick), imgui.NewVec2(x1, y1), col)
			draw.AddRectFilled(imgui.NewVec2(x0, y0+thick), imgui.NewVec2(x0+thick, y1-thick), col)
			draw.AddRectFilled(imgui.NewVec2(x1-thick, y0+thick), imgui.NewVec2(x1, y1-thick), col)
		}
		ring(0, outlineColors[side])
		ring(thick, imgui.NewVec4(0, 0, 0, .8))
		draw.PopClipRect()
		placed(fmt.Sprint("outline ", side), from, to)
	}
}
