// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

/*
#include "native.h"
*/
import "C"

import (
	"math"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The row of controls under the film, the buttons' faces, and the list of keys that have
// no button (transport.go has their parts that need no window).

// Sizes at 100% display scaling; the row's height is row_units in native.c.
const (
	rowWide  = 520 // A narrower film gets a smaller row.
	listWide = 385
)

// position is what the position bar shows. Render owner only.
type position struct {
	at, long float64
	aim      float64 // Where it was moved to, until the film is there; below 0 for none.
	asked    float64 // The place the drag asked for last; below 0 before it moved.
	held     bool
	drawn    string  // The time in the last frame,
	step     float64 // and how much of the film one pixel of the bar was.
	drawnAt  float64
}

// showPosition sets where the left film is. Pictures are drawn anyway, and the bar with
// them, so it asks for a frame only where the last one shows another place.
func showPosition(at, long float64) {
	p := &ov.pos
	if !p.held && barSeek.Load() == nil {
		p.aim = -1
	}
	p.at, p.long = at, long
	if p.aim < 0 && ov.bar.row && (math.Abs(at-p.drawnAt) >= p.step || clock(at, long) != p.drawn) {
		C.overlay_dirty()
	}
}

// letGo ends the hold on the position bar: the film goes to exactly where it is.
func (p *position) letGo() {
	if p.held {
		p.held = false
		if p.aim >= 0 {
			barSeek.Store(&barPlace{at: p.aim})
		}
	}
}

// pointerActive reports whether the row is wanted where it comes and goes: the mouse has moved a
// moment ago, or it is on a button. The panel beside the film has nothing to do with it.
func pointerActive() bool {
	if p, r := ov.at.Load(), ov.beside.Load(); p != nil && r != nil && r.has(p[0], p[1]) && !ov.pos.held {
		return false
	}
	if time.Since(time.Unix(0, ov.moved.Load())) < rowLinger || ov.held.Load() {
		return true
	}
	p := ov.at.Load()
	return p != nil && hit(&ov.groups, p[0], p[1])
}

// forceRedraw is for GUI tests.
func forceRedraw() { C.overlay_dirty() }

// fading moves the faces on towards what they should show.
func (o *overlay) fading() {
	now := time.Now()
	step := float32(now.Sub(o.fadeAt)) / float32(fadeTime)
	o.fadeAt = now
	if o.bar.help {
		o.fade = min(1, o.fade+step)
	} else {
		o.fade = max(0, o.fade-step)
	}
}

func (o *overlay) fadeDone() bool { return o.fade == 0 && !o.bar.help || o.fade == 1 && o.bar.help }

// space is the size of a button: the same whatever face it shows.
func (b barButton) space() imgui.Vec2 {
	pad, high := imgui.CurrentStyle().FramePadding(), imgui.FrameHeight()
	wide := max(b.faceWide(), imgui.CalcTextSize(b.shortcut).X)
	if b.room != "" {
		wide = max(wide, imgui.CalcTextSize(b.room).X)
	}
	return imgui.NewVec2(max(wide+2*pad.X, high*1.1), high)
}

func (b barButton) faceWide() float32 {
	wide := float32(0)
	if b.label != "" {
		wide = imgui.CalcTextSize(b.label).X
	}
	if b.glyph != noGlyph {
		if wide > 0 {
			wide += .3 * imgui.FontSize()
		}
		wide += b.glyph.wide() * imgui.FontSize()
	}
	return wide
}

// button draws b and passes on a click. wide is its width, 0 for as much as it needs.
func (o *overlay) button(b barButton, wide float32) {
	name := b.name
	if name == "" {
		name = b.shortcut
	}
	size := b.space()
	if wide > 0 {
		size.X = wide
	}
	color := textBright
	if b.off {
		color = imgui.NewVec4(.5, .5, .5, 1)
	}
	switch {
	case b.on && b.kept:
		pushButton(keptGreen, textBright)
	case b.on:
		pushButton(amber, textDark)
		color = textDark
	}
	again := b.key == keyQuieter || b.key == keyLouder // Those that repeat as keys.
	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, again)
	pressed := imgui.ButtonV("##"+name, size)
	imgui.PopItemFlag()
	if b.on {
		imgui.PopStyleColorV(3)
	}
	from, to := imgui.ItemRectMin(), imgui.ItemRectMax()
	o.take(from, to)
	placed(name, from, to)
	switch {
	case b.key == keyForward || isStepKey(b.key, false) || isStepKey(b.key, true):
		o.stepAt = append(o.stepAt, stepButton{barRect{float64(from.X), float64(from.Y), float64(to.X), float64(to.Y)}, b.key})
	case b.key == keyHelp:
		if imgui.IsItemActivated() {
			click(keyHelp)
		}
		if imgui.IsItemDeactivated() {
			click(keyHelpUp)
		}
	case pressed && b.key != 0 && (!again || imgui.IsItemActivated() || len(buttonKeys) == 0):
		event := b.key
		if o.shifted.Load() && event < keyAltDigit {
			event |= 0x10000
		}
		click(event)
	}
	if again && imgui.IsItemActive() {
		o.settle = max(o.settle, 2)
	}

	draw := imgui.WindowDrawList()
	fade := o.fade
	if b.shortcut == "" || b.shortcut == b.label {
		fade = 0
	}
	x, y := (from.X+to.X)/2, (from.Y+to.Y)/2
	if fade < 1 {
		c := color
		c.W *= 1 - fade
		col, left := imgui.ColorU32Vec4(c), x-b.faceWide()/2
		if b.glyph != noGlyph {
			half := b.glyph.wide() * imgui.FontSize() / 2
			b.glyph.draw(draw, left+half, y, imgui.FontSize(), col)
			left += 2*half + .3*imgui.FontSize()
		}
		if b.label != "" {
			draw.AddTextVec2(imgui.NewVec2(left, y-imgui.FontSize()/2), col, b.label)
		}
	}
	if fade > 0 {
		c := amber
		if b.on || b.off {
			c = color
		}
		c.W *= fade
		draw.AddTextVec2(imgui.NewVec2(x-imgui.CalcTextSize(b.shortcut).X/2, y-imgui.FontSize()/2), imgui.ColorU32Vec4(c), b.shortcut)
	}
}

// wide is the width of a sign in font heights.
func (g glyph) wide() float32 {
	switch g {
	case glyphSound, glyphMuted, glyphSwap:
		return 1.1
	}
	return .9
}

// draw draws a sign of size s around x, y. Straight edges lie on whole pixels.
func (g glyph) draw(d *imgui.DrawList, x, y, s float32, col uint32) {
	unit := imgui.CurrentIO().DisplayFramebufferScale().X
	snap := func(v float32) float32 { return float32(math.Round(float64(v*unit))) / unit }
	x, y = snap(x), snap(y)
	// The places below are in tenths of the font height from the middle.
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*s/10, y+py*s/10) }
	box := func(x0, y0, x1, y1 float32) {
		a, b := at(x0, y0), at(x1, y1)
		d.AddRectFilled(imgui.NewVec2(snap(a.X), snap(a.Y)), imgui.NewVec2(snap(b.X), snap(b.Y)), col)
	}
	thick := max(1/unit, snap(s*.12))
	line := func(points ...float32) {
		for i := 0; i < len(points); i += 2 {
			d.PathLineTo(at(points[i], points[i+1]))
		}
		d.PathStrokeV(col, thick, 0)
	}
	switch g {
	case glyphPlay:
		d.AddTriangleFilled(at(-3.2, -4.2), at(4, 0), at(-3.2, 4.2), col)
	case glyphPause:
		box(-3.4, -4, -1, 4)
		box(1, -4, 3.4, 4)
	case glyphStep:
		box(-4, -4, -2.4, 4)
		d.AddTriangleFilled(at(-1.2, -4.2), at(4.4, 0), at(-1.2, 4.2), col)
	case glyphStepBack:
		box(2.4, -4, 4, 4)
		d.AddTriangleFilled(at(1.2, 4.2), at(-4.4, 0), at(1.2, -4.2), col)
	case glyphSound, glyphMuted:
		box(-5, -1.7, -3, 1.7)
		d.AddQuadFilled(at(-3.4, -1.7), at(-.4, -4.4), at(-.4, 4.4), at(-3.4, 1.7), col)
		if g == glyphMuted {
			line(1.4, -2, 5.2, 2)
			line(1.4, 2, 5.2, -2)
			break
		}
		for _, r := range []float32{2.6, 5} {
			d.PathArcTo(at(0, 0), r*s/10, -.8, .8)
			d.PathStrokeV(col, thick, 0)
		}
	case glyphFull, glyphWindow:
		// Four corners: at the edges, or turned inwards.
		corner, arm := float32(4), float32(-2.4)
		if g == glyphWindow {
			corner, arm = 1.4, 2.6
		}
		for _, h := range []float32{-1, 1} {
			for _, v := range []float32{-1, 1} {
				line(h*(corner+arm), v*corner, h*corner, v*corner, h*corner, v*(corner+arm))
			}
		}
	case glyphSwap:
		line(-4.6, -2.2, 3, -2.2)
		d.AddTriangleFilled(at(2, -4.4), at(5.4, -2.2), at(2, 0), col)
		line(4.6, 2.2, -3, 2.2)
		d.AddTriangleFilled(at(-2, 4.4), at(-5.4, 2.2), at(-2, 0), col)
	case glyphOpen, glyphLocked:
		padlock(d, at, s/10, thick, g == glyphLocked, col)
	}
}

// padlock has its shackle in the body, or lifted out of it on one side.
func padlock(d *imgui.DrawList, at func(x, y float32) imgui.Vec2, tenth, thick float32, closed bool, col uint32) {
	d.AddRectFilledV(at(-3.8, -.4), at(3.8, 4.8), col, tenth, 0)
	lift := float32(0)
	if !closed {
		lift = -1.6
	}
	d.PathLineTo(at(-2.4, 0))
	d.PathArcTo(at(0, -2.4+lift), 2.4*tenth, math.Pi, 2*math.Pi)
	if closed {
		d.PathLineTo(at(2.4, 0))
	} else {
		d.PathLineTo(at(2.4, -2.2))
	}
	d.PathStrokeV(col, thick, 0)
}

// buildRow is the row of controls, w x h with its upper left corner at x, y.
func (o *overlay) buildRow(x, y, w, h, k float32) {
	if k <= 0 {
		k = 1
	}
	least := float32(rowWide)
	if o.bar.titles {
		least += 60
	}
	k = min(k, w/least)
	imgui.CurrentStyle().SetFontScaleDpi(k * panelFont / barFont)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(7*k, 4*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(4*k, 0))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowMinSize, imgui.NewVec2(1, 1))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(4)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, panelBack)
	defer imgui.PopStyleColor()
	imgui.SetNextWindowPosV(imgui.NewVec2(x, y), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV("row", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	o.placed = append(o.placed, barRect{float64(x), float64(y), float64(x + w), float64(y + h)})

	left, right := rowButtons(o.bar)
	gap, top := 4*k, y+(h-imgui.FrameHeight())/2
	at := x + gap
	for _, b := range left {
		imgui.SetCursorScreenPos(imgui.NewVec2(at, top))
		o.button(b, 0)
		at += b.space().X + gap
	}
	end := x + w
	for i := len(right) - 1; i >= 0; i-- {
		end -= right[i].space().X + gap
		imgui.SetCursorScreenPos(imgui.NewVec2(end, top))
		o.button(right[i], 0)
	}
	o.positionBar(at+6*k, y, end-6*k, h, k)
}

// positionBar is the place in the left film, from x0 to x1, with the time at its right.
func (o *overlay) positionBar(x0, y, x1, h, k float32) {
	p := &o.pos
	long := p.long
	if !(long > 0) || math.IsInf(long, 0) {
		p.letGo()
		return // Not known yet.
	}
	full := clock(long, long)
	time := imgui.CalcTextSize(full + " / " + full).X
	x1 -= time + 10*k
	if x1 <= x0 {
		p.letGo()
		return
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(x0, y))
	imgui.InvisibleButton("position", imgui.NewVec2(x1-x0, h))
	o.take(imgui.NewVec2(x0, y), imgui.NewVec2(x1, y+h))
	placed("position", imgui.NewVec2(x0, y), imgui.NewVec2(x1, y+h))
	unit := imgui.CurrentIO().DisplayFramebufferScale().X
	p.step = long / float64((x1-x0)*unit)
	active := imgui.IsItemActive()
	if active && !p.held {
		p.held, p.asked = true, -1
	}
	if p.held { // The last move can come with the release.
		if imgui.IsMousePosValid() { // Not when the pointer has left the window: the last place holds then.
			p.aim = long * float64(max(0, min(1, (imgui.MousePos().X-x0)/(x1-x0))))
		}
		switch {
		case !active:
			p.letGo()
		case imgui.IsMouseDragging(imgui.MouseButtonLeft) && (p.asked < 0 || math.Abs(p.aim-p.asked) >= p.step/2):
			p.asked = p.aim
			barSeek.Store(&barPlace{at: p.aim, rough: true})
		}
	}
	at := p.at
	if p.aim >= 0 {
		at = p.aim
	}
	if !(at > 0) {
		at = 0
	}
	p.drawnAt, p.drawn = at, clock(at, long)

	draw := imgui.WindowDrawList()
	snap := func(v float32) float32 { return float32(math.Round(float64(v*unit))) / unit }
	middle, half := snap(y+h/2), max(1/unit, snap(2*k))
	knob := x0 + (x1-x0)*float32(min(1, at/long))
	draw.AddRectFilledV(imgui.NewVec2(x0, middle-half), imgui.NewVec2(x1, middle+half), imgui.ColorU32Vec4(imgui.NewVec4(.36, .36, .36, 1)), half, 0)
	draw.AddRectFilledV(imgui.NewVec2(x0, middle-half), imgui.NewVec2(knob, middle+half), imgui.ColorU32Vec4(textDim), half, 0)
	radius := 5 * k
	if p.held || imgui.IsItemHovered() {
		radius = 6.5 * k
	}
	draw.AddCircleFilled(imgui.NewVec2(knob, middle), radius, imgui.ColorU32Vec4(textBright))
	draw.AddTextVec2(imgui.NewVec2(x1+10*k, middle-imgui.FontSize()/2), imgui.ColorU32Vec4(textBright), p.drawn+" / "+full)
}

// buildList names the keys that have no button, at the left edge of the film, which is
// at x, y. The mouse goes through it.
func (o *overlay) buildList(x, y, w, h, k float32, panel bool) {
	keys := keysWithoutButton(o.bar, panel)
	if k <= 0 {
		k = 1
	}
	const line, pad = 19, 10
	k = min(k, w*.96/listWide, h*.96/float32(len(keys)*line+2*pad))
	imgui.CurrentStyle().SetFontScaleDpi(k * panelFont / barFont)
	imgui.PushStyleVarFloat(imgui.StyleVarAlpha, o.fade)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(2)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, panelBack)
	defer imgui.PopStyleColor()
	high := float32(len(keys)*line+2*pad) * k
	at := imgui.NewVec2(x, y+(h-high)/2)
	imgui.SetNextWindowPosV(at, imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(listWide*k, high), imgui.CondAlways)
	imgui.SetNextWindowBgAlpha(.9)
	imgui.BeginV("keys", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	placed("keys", at, imgui.NewVec2(at.X+listWide*k, at.Y+high))
	for i, key := range keys {
		top := at.Y + (pad+float32(i*line))*k
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+pad*k, top))
		text(amber, key.keys)
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+118*k, top))
		text(textBright, key.edge)
	}
}
