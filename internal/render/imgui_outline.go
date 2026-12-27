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
func (o *overlay) buildOutline(film place, k float32) {
	x, y, w, h := film.x, film.y, film.w, film.h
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
	snap := func(v float32) float32 { return float32(math.Round(float64(v))) }
	thick := max(2, snap(2*k))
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
		ring(thick, outlineDark)
		draw.PopClipRect()
		placed(fmt.Sprint("outline ", side), from, to)
	}
}

// buildAreas shows, for Info, what of the window is in no file, in gray, and the black bars that are inside of one,
// hatched. room is all that the picture could have.
func (o *overlay) buildAreas(film, room place, k float32) {
	goal := float32(0)
	if o.bar.info != ([2]releaseInfo{}) && o.bar.areas != ([2]area{}) {
		goal = 1
	}
	if o.areaLight != goal {
		o.areaLight = towards(o.areaLight, goal, min(time.Since(o.areaAt), 50*time.Millisecond), areaTime)
		o.settle = max(o.settle, 2)
	}
	o.areaAt = time.Now()
	if o.bar.areas != ([2]area{}) {
		o.areas, o.bars = o.bar.areas, o.bar.bars
	}
	if o.areaLight == 0 {
		return
	}
	draw := imgui.BackgroundDrawList()
	split := film.x + film.w*float32(C.split())
	if o.areas[1] == (area{}) { // One picture alone.
		split = room.x + room.w
	}
	gray, line := imgui.ColorU32Vec4(faint(filmAround, o.areaLight)), imgui.ColorU32Vec4(faint(hatchLine, o.areaLight))
	for side, a := range o.areas {
		if a == (area{}) {
			continue
		}
		x0, x1 := room.x, split
		if side == 1 {
			x0, x1 = split, room.x+room.w
		}
		draw.PushClipRectV(imgui.NewVec2(x0, room.y), imgui.NewVec2(x1, room.y+room.h), false)
		from := imgui.NewVec2(film.x+film.w*float32(a.x0), film.y+film.h*float32(a.y0))
		to := imgui.NewVec2(film.x+film.w*float32(a.x1), film.y+film.h*float32(a.y1))
		end := room.to()
		draw.AddRectFilled(room.from(), imgui.NewVec2(end.X, from.Y), gray)
		draw.AddRectFilled(imgui.NewVec2(room.x, to.Y), end, gray)
		draw.AddRectFilled(imgui.NewVec2(room.x, from.Y), imgui.NewVec2(from.X, to.Y), gray)
		draw.AddRectFilled(imgui.NewVec2(to.X, from.Y), imgui.NewVec2(end.X, to.Y), gray)
		b := o.bars[side]
		wide, high := to.X-from.X, to.Y-from.Y
		hatch := func(name string, x0, y0, x1, y1 float32) {
			if x1-x0 < 1 || y1-y0 < 1 {
				return
			}
			draw.PushClipRectV(imgui.NewVec2(x0, y0), imgui.NewVec2(x1, y1), true)
			for x := x0 - (y1 - y0); x < x1; x += 15 * k {
				draw.AddLineArgs(imgui.NewVec2(x, y1), imgui.NewVec2(x+y1-y0, y0), line, 1.1*k)
			}
			draw.PopClipRect()
			placed(fmt.Sprint(name, " ", side), imgui.NewVec2(x0, y0), imgui.NewVec2(x1, y1))
		}
		hatch("bar top", from.X, from.Y, to.X, from.Y+high*float32(b.top))
		hatch("bar bottom", from.X, to.Y-high*float32(b.bottom), to.X, to.Y)
		hatch("bar left", from.X, from.Y+high*float32(b.top), from.X+wide*float32(b.left), to.Y-high*float32(b.bottom))
		hatch("bar right", to.X-wide*float32(b.right), from.Y+high*float32(b.top), to.X, to.Y-high*float32(b.bottom))
		draw.PopClipRect()
	}
}
