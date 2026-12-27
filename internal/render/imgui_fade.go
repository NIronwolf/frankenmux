// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// lights moves on how bright the controls and the panel are (fade.go), each by its own mouse, and how
// much of the controls is there where they come and go over the film.
func (o *overlay) lights(controls, panel barRect) {
	now := time.Now()
	passed := min(now.Sub(o.lightAt), 100*time.Millisecond) // Nothing may have been drawn for a while.
	o.lightAt = now
	low := float32(1)
	if o.bar.playing && !o.bar.manual && !o.dialogOpen() {
		low = float32(lightNow.Load()) / 100
	}
	over := func(r barRect) bool {
		p := o.pointer()
		return p != nil && r.has(p[0], p[1])
	}
	goal := func(on bool) float32 {
		if on {
			return 1
		}
		return low
	}
	onPanel := over(panel) || o.drag != 0 || o.bar.help // Shortcuts are there to be read.
	goals := [4]float32{goal(over(controls) || o.pos.held), goal(onPanel), goal(onPanel || o.awayOver), 0}
	if o.bar.row {
		goals[3] = 1
	}
	for i, light := range []*float32{&o.barLight, &o.panelLight, &o.helpLight, &o.over} {
		all := dimTime
		if i == 3 {
			all = overTime
		}
		if *light != goals[i] {
			*light = towards(*light, goals[i], passed, all)
			o.settle = max(o.settle, 2)
		}
	}
}

// pointer is where the mouse is in this window; nil outside of it.
func (o *overlay) pointer() *[2]float64 { return o.at.Load() }

// dimmed darkens what was drawn in a part of the current window. It is a child window, as those are drawn
// after all else of the window.
func (o *overlay) dimmed(name string, p place, light float32) {
	if light >= 1 {
		return
	}
	imgui.SetCursorScreenPos(p.from())
	imgui.BeginChildStrV("dim "+name, imgui.NewVec2(p.w, p.h), 0, imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoBackground|imgui.WindowFlagsNoDecoration)
	imgui.WindowDrawList().AddRectFilled(p.from(), p.to(), imgui.ColorU32Vec4(faint(black, 1-light)))
	imgui.EndChild()
}
