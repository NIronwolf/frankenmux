// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

/*
#include "native.h"
*/
import "C"

import (
	"cmp"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The row of controls under the film, the buttons' faces, and the list of keys that have
// no button (transport.go has their parts that need no window).

const listWide = 400 // At 100%.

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

// face is the font of a button: smaller where all of them are lower.
func (b barButton) face() role {
	switch {
	case imgui.FrameHeight() < 28*look.k:
		return faceButtonSmall
	case b.main:
		return faceMain
	}
	return faceButton
}

// space is the size of a button: the same whatever face it shows.
func (b barButton) space() imgui.Vec2 {
	pad, high := imgui.CurrentStyle().FramePadding(), imgui.FrameHeight()
	wide, key := max(b.faceWide(b.label), b.faceWide(b.room)), max(capWide(b.shortcut), capWide(b.keyRoom))
	if b.cap && key > 0 {
		wide += buttonGap*look.k + key
	} else {
		wide = max(wide, key)
	}
	return imgui.NewVec2(float32(math.Ceil(float64(max(wide+2*pad.X, high)))), high)
}

// faceWide is the width of the sign and the word.
func (b barButton) faceWide(word string) float32 {
	wide := float32(0)
	if word != "" {
		wide = b.face().wide(word)
	}
	if b.glyph != noGlyph {
		if wide > 0 {
			wide += buttonGap * look.k
		}
		wide += b.glyph.wide() * iconSize * look.k
	}
	return wide
}

// colors are the ground, the line and the words of a button.
func (b barButton) colors(hovered bool) (ground, line, ink imgui.Vec4) {
	none := faint(black, 0)
	switch {
	case b.off || b.dead:
		ground, line, ink = none, offLine, textOff
	case b.main:
		ground, line, ink = mainFill, none, textDark
	case b.bad:
		ground, line, ink = markedFill, none, white
	case b.on && b.kept:
		ground, line, ink = pickedFill, none, white
	case b.on:
		ground, line, ink = stateFill, none, white
	default:
		ground, line, ink = none, buttonLine, textBright
		if hovered {
			ground = faint(white, .08)
		}
	}
	if hovered && !b.dead {
		line = white
		if b.main {
			ground = white
		}
	}
	return
}

// button draws b, passes on a click and returns it. wide is its width, 0 for as much as it needs.
func (o *overlay) button(b barButton, wide float32) (pressed bool) {
	name := b.name
	if name == "" {
		name = b.shortcut
	}
	size := b.space()
	if wide > 0 {
		size.X = wide
	}
	// ImGui has the behavior; all that is seen is drawn here.
	for _, c := range []imgui.Col{imgui.ColButton, imgui.ColButtonHovered, imgui.ColButtonActive, imgui.ColBorder, imgui.ColNavCursor} {
		imgui.PushStyleColorVec4(c, faint(black, 0))
	}
	again := b.key == keyQuieter || b.key == keyLouder // Those that repeat as keys.
	imgui.PushItemFlag(imgui.ItemFlagsButtonRepeat, again)
	imgui.BeginDisabledV(b.dead)
	pressed = imgui.ButtonV("##"+name, size)
	imgui.EndDisabled()
	imgui.PopItemFlag()
	imgui.PopStyleColorV(5)
	from, to := imgui.ItemRectMin(), imgui.ItemRectMax()
	o.take(from, to)
	placed(name, from, to)
	switch {
	case b.dead:
	case b.key == keyForward || isStepKey(b.key, false) || isStepKey(b.key, true):
		o.stepAt = append(o.stepAt, stepButton{pixelRect(from.X, from.Y, to.X, to.Y), b.key})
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
	b.draw(from, to, o.fade, imgui.IsItemHovered(), imgui.IsItemFocused() && imgui.CurrentIO().NavVisible())
	return pressed
}

// draw draws the button. fade is how much of its key it shows instead of its face; one with a cap
// has the key on it anyway.
func (b barButton) draw(from, to imgui.Vec2, fade float32, hovered, focused bool) {
	draw, k := imgui.WindowDrawList(), look.k
	ground, line, ink := b.colors(hovered)
	if b.off || b.dead {
		dashedBox(draw, from, to, line)
	} else {
		box(draw, from, to, ground, line, buttonRound)
	}
	if focused {
		in := 1.5 * k
		draw.AddRectV(imgui.NewVec2(from.X+in, from.Y+in), imgui.NewVec2(to.X-in, to.Y-in), imgui.ColorU32Vec4(white), buttonRound*k, 2*k, 0)
	}
	if b.tall {
		wide := b.face().wide(b.label)
		b.face().write(draw, (from.X+to.X-wide)/2, from.Y+16*k, ink, b.label)
		bigKey(draw, (from.X+to.X)/2, from.Y+41*k, ink, b.shortcut)
		return
	}
	if b.shortcut == "" || b.cap || b.shortcut == b.label {
		fade = 0
	}
	x, y := (from.X+to.X)/2, (from.Y+to.Y)/2
	if fade < 1 {
		ink := faint(ink, 1-fade)
		wide := b.faceWide(b.label)
		if b.cap && b.shortcut != "" {
			wide += buttonGap*k + capWide(b.shortcut)
		}
		left := float32(math.Round(float64(x - wide/2)))
		if b.spread {
			left = from.X + 9*k
		}
		if b.glyph != noGlyph {
			half := b.glyph.wide() * iconSize * k / 2
			b.glyph.draw(draw, left+half, y, iconSize*k, imgui.ColorU32Vec4(ink))
			left += 2*half + buttonGap*k
		}
		if b.label != "" {
			b.face().write(draw, left, y, ink, b.label)
			left += b.face().wide(b.label) + buttonGap*k
		}
		if b.cap && b.shortcut != "" {
			if b.spread {
				left = to.X - 7*k - capWide(b.shortcut)
			}
			keyCap(draw, left, y, ink, b.shortcut)
		}
	}
	if fade > 0 {
		keyCap(draw, x-capWide(b.shortcut)/2, y, faint(ink, fade), b.shortcut)
	}
}

// dashedBox is the line around a button that is off.
func dashedBox(draw *imgui.DrawList, from, to imgui.Vec2, color imgui.Vec4) {
	col, thick, dash := imgui.ColorU32Vec4(color), hairline(), 4*look.k
	round := buttonRound * look.k
	in := thick / 2
	// The corners are whole, and the dashes are spread evenly between them.
	for i, c := range []imgui.Vec2{{X: from.X + round, Y: from.Y + round}, {X: to.X - round, Y: from.Y + round}, {X: to.X - round, Y: to.Y - round}, {X: from.X + round, Y: to.Y - round}} {
		draw.PathArcToFast(c, round-in, int32(6+3*i), int32(9+3*i))
		draw.PathStrokeV(col, thick, 0)
	}
	spread := func(long float32, line func(a, b float32)) {
		n := float32(math.Floor(float64(long / (2 * dash))))
		step := long / max(1, n)
		for i := float32(0); i < n; i++ {
			line(i*step+step/4, i*step+step*3/4)
		}
	}
	spread(to.X-from.X-2*round, func(a, b float32) {
		for _, y := range []float32{from.Y, to.Y - thick} {
			draw.AddRectFilled(imgui.NewVec2(from.X+round+a, y), imgui.NewVec2(from.X+round+b, y+thick), col)
		}
	})
	spread(to.Y-from.Y-2*round, func(a, b float32) {
		for _, x := range []float32{from.X, to.X - thick} {
			draw.AddRectFilled(imgui.NewVec2(x, from.Y+round+a), imgui.NewVec2(x+thick, from.Y+round+b), col)
		}
	})
}

// wide is the width of a sign by its size.
func (g glyph) wide() float32 {
	switch g {
	case glyphSound, glyphMuted, glyphSwap, glyphKeys:
		return 1.1
	case glyphOut:
		return 1
	}
	return .9
}

// draw draws a sign of size s around x, y. Straight edges lie on whole pixels.
func (g glyph) draw(d *imgui.DrawList, x, y, s float32, col uint32) {
	snap := func(v float32) float32 { return float32(math.Round(float64(v))) }
	x, y = snap(x), snap(y)
	// The places below are in tenths of the size from the middle.
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*s/10, y+py*s/10) }
	box := func(x0, y0, x1, y1 float32) {
		a, b := at(x0, y0), at(x1, y1)
		d.AddRectFilled(imgui.NewVec2(snap(a.X), snap(a.Y)), imgui.NewVec2(snap(b.X), snap(b.Y)), col)
	}
	thick := max(1, s*.1)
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
	case glyphList:
		for _, v := range []float32{-3.4, 0, 3.4} {
			line(-4.4, v, 4.4, v)
		}
	case glyphPicture, glyphSubtitles:
		line(-4.6, -3.8, 4.6, -3.8, 4.6, 3.8, -4.6, 3.8, -4.6, -4.2)
		if g == glyphPicture {
			line(-4.6, -1.4, 4.6, -1.4)
			line(-4.6, 1.4, 4.6, 1.4)
			break
		}
		line(-2.8, 1.8, -.4, 1.8)
		line(.6, 1.8, 2.8, 1.8)
		line(-2.8, -.4, .4, -.4)
	case glyphHand:
		line(0, -4.2, 0, 4.2)
		line(-5, -4.2, -5, 4.2)
		line(5, -4.2, 5, 4.2)
		d.AddTriangleFilled(at(-3.6, -1.8), at(-1.2, 0), at(-3.6, 1.8), col)
		d.AddTriangleFilled(at(3.6, -1.8), at(1.2, 0), at(3.6, 1.8), col)
	case glyphInfo:
		d.AddCircleV(at(0, 0), 4.6*s/10, col, 0, thick)
		box(-.6, -.8, .6, 2.6)
		box(-.6, -2.7, .6, -1.6)
	case glyphKeys:
		line(-5.4, -3.6, 5.4, -3.6, 5.4, 3.6, -5.4, 3.6, -5.4, -4)
		for _, h := range []float32{-3.4, -1.2, 1, 3.2} {
			box(h-.5, -2, h+.5, -1)
			box(h-.5, -.1, h+.5, .9)
		}
		box(-2.4, 1.7, 2.4, 2.5)
	case glyphBelow, glyphAbove, glyphLeft, glyphRight:
		line(-4.6, -3.8, 4.6, -3.8, 4.6, 3.8, -4.6, 3.8, -4.6, -4.2)
		switch g {
		case glyphBelow:
			box(-4.6, .6, 4.6, 3.8)
		case glyphAbove:
			box(-4.6, -3.8, 4.6, -.6)
		case glyphLeft:
			box(-4.6, -3.8, -.4, 3.8)
		default:
			box(.4, -3.8, 4.6, 3.8)
		}
	case glyphOut:
		line(1, -1, 1, 4, -5, 4, -5, -1.4, -5, -1, 1, -1)
		box(-1.4, -4.6, 5, .4)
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

// buildControls is the ruler, the buttons and the help line, in their place under the film.
func (o *overlay) buildControls(p place, k float32) {
	k = setScale(k)
	defer o.beginArea("controls", p)()
	placed("controls", p.from(), p.to())
	ruler := place{p.x, p.y, p.w, C.ruler_units * k}
	row := place{p.x, ruler.y + ruler.h, p.w, C.buttons_units * k}
	help := place{p.x, row.y + row.h, p.w, p.y + p.h - row.y - row.h}
	draw := imgui.WindowDrawList()
	draw.AddRectFilled(ruler.from(), ruler.to(), imgui.ColorU32Vec4(rulerBack))
	o.ruler(ruler)
	o.buttonRow(row)
	o.helpLine(help)
	o.dimmed("row", place{p.x, p.y, p.w, ruler.h + row.h}, o.barLight)
	o.dimmed("help", help, max(o.barLight, o.helpLight))
}

// rulerSteps are the distances that the times on the ruler can have, and the lines between two.
var rulerSteps = []struct{ seconds, lines int }{
	{1, 5}, {5, 5}, {10, 10}, {30, 6}, {60, 6}, {300, 5}, {600, 10}, {1800, 6}, {3600, 12}, {36000, 10},
}

// ruler is the length of the left film with its times, and where it is. A press on it jumps there.
func (o *overlay) ruler(r place) {
	p, k := &o.pos, look.k
	long := p.long
	x0, x1 := r.x+26*k, r.x+r.w-26*k
	if !(long > 0) || math.IsInf(long, 0) || x1 <= x0 {
		p.letGo()
		return // Not known yet.
	}
	imgui.SetCursorScreenPos(r.from())
	imgui.InvisibleButton("position", imgui.NewVec2(r.w, r.h))
	o.take(r.from(), r.to())
	placed("position", imgui.NewVec2(x0, r.y), imgui.NewVec2(x1, r.y+r.h))
	p.step = long / float64(x1-x0)
	active := imgui.IsItemActive()
	if active && !p.held {
		p.held, p.asked = true, -1
	}
	pointed := -1.
	if imgui.IsMousePosValid() { // Not when the pointer has left the window: the last place holds then.
		pointed = long * float64(max(0, min(1, (imgui.MousePos().X-x0)/(x1-x0))))
	}
	if p.held { // The last move can come with the release.
		if pointed >= 0 {
			p.aim = pointed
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
	if pointed >= 0 {
		o.hint("Goes to " + clock(pointed, long) + ".")
	}

	draw := imgui.WindowDrawList()
	snap := func(v float32) float32 { return float32(math.Round(float64(v))) }
	head := x0 + (x1-x0)*float32(min(1, at/long))
	draw.AddRectFilled(r.from(), imgui.NewVec2(head, r.y+r.h), imgui.ColorU32Vec4(rulerDone))
	step := rulerSteps[len(rulerSteps)-1]
	for _, s := range rulerSteps {
		if float64(s.seconds)/p.step >= float64(72*k) {
			step = s
			break
		}
	}
	line := hairline()
	for i := 0; ; i++ {
		t := float64(i) * float64(step.seconds) / float64(step.lines)
		if t > long {
			break
		}
		x, high := snap(x0+float32(t/p.step)), float32(5)
		switch {
		case i%step.lines == 0:
			high = 11
			word := clock(t+.001, long)
			if long >= 3600 && step.seconds >= 60 {
				word = word[:len(word)-3] // Only the hours and minutes.
			}
			faceFigures.write(draw, x-faceFigures.wide(word)/2, r.y+31*k, textGroup, word)
		case step.lines%2 == 0 && i%step.lines == step.lines/2:
			high = 8
		}
		draw.AddRectFilled(imgui.NewVec2(x, r.y+23*k-high*k), imgui.NewVec2(x+line, r.y+23*k), imgui.ColorU32Vec4(rulerLine))
	}
	wide := 8 * k
	if p.held || imgui.IsItemHovered() {
		wide = 9.5 * k
	}
	draw.AddRectFilled(imgui.NewVec2(snap(head-k), r.y), imgui.NewVec2(snap(head+k), r.y+r.h), imgui.ColorU32Vec4(white))
	draw.AddTriangleFilled(imgui.NewVec2(head-wide, r.y+k), imgui.NewVec2(head+wide, r.y+k), imgui.NewVec2(head, r.y+wide*1.4), imgui.ColorU32Vec4(white))
}

// picturesText is the pictures after the last full second, at that many per second.
func picturesText(at, fps float64) string {
	if !(fps > 0) || !(at >= 0) {
		return ""
	}
	return fmt.Sprintf(":%02d", int((at-math.Floor(at))*fps+.01))
}

// fit is how much is on the buttons of the row: the words go first, and then the keys. It goes by the width alone,
// so that no state changes it.
type fit int

const (
	fitWords fit = iota
	fitKeys
	fitSigns
)

func (f fit) button(b barButton) barButton {
	b.cap = f != fitSigns
	if f != fitWords && b.short {
		b.label, b.room = "", ""
	}
	return b
}

// slotButtons are those in the changing part of the row, for a page of the panel.
func (o *overlay) slotButtons(page int) (out []barButton, help []string) {
	b := o.bar
	add := func(b barButton, s string) { out, help = append(out, b), append(help, s) }
	if page == panelPicture {
		hand := barButton{label: "Sync by hand", glyph: glyphHand, short: true, shortcut: "Y", key: keyManualSync, on: b.manual, dead: o.panel.alone}
		add(hand, "Steps the two pictures separately until they match, and locks them there. Shift: finds the sync by itself again.")
		add(barButton{label: "Swap sides", glyph: glyphSwap, short: true, shortcut: "X", key: keySwapSides, dead: o.panel.alone || b.manual}, "The left version goes to the right, and the right one to the left.")
		return
	}
	at, nudge := -1, 0
	commentary := false
	for i, t := range o.panel.tracks {
		if t.now {
			at, nudge, commentary = i, t.ms, t.commentary
		}
	}
	none := at < 0
	step := func(plain, fine int) int {
		switch {
		case o.alted.Load():
			return fine
		case o.shifted.Load():
			return plain | 0x10000
		}
		return plain
	}
	what := "track"
	if page == panelSubtitles {
		what = "subtitles"
		add(barButton{label: "Subtitles off", shortcut: "O", key: keyNoSubtitles, name: "Off", on: o.panel.noSubtitles}, "Shows the picture without subtitles.")
	}
	add(barButton{label: "Flip", shortcut: "T", key: keyFlip}, "Goes back and forth between the last two.")
	add(barButton{label: "Earlier", shortcut: "F", key: step(keyEarlier, keyEarlierFine), dead: none}, "Moves the "+what+" 10 ms earlier. Shift: 100 ms. Alt: 1 ms.")
	value := fmt.Sprintf("%+d ms", nudge)
	if nudge == 0 {
		value = "0 ms"
	}
	add(barButton{label: value, room: "-1000 ms", key: keyUndo, name: "Reset", dead: nudge == 0}, "Moved by so much. A click, or Backspace, takes that back.")
	add(barButton{label: "Later", shortcut: "H", key: step(keyLater, keyLaterFine), dead: none}, "Moves the "+what+" 10 ms later. Shift: 100 ms. Alt: 1 ms.")
	if page == panelSound {
		word := "Mark commentary"
		if commentary {
			word = "No commentary"
		}
		add(barButton{label: word, room: "Mark commentary", key: keyCommentaryTrack + max(0, at), name: "Commentary", on: commentary, dead: none}, "Says that this track is a commentary, or that it is none. A commentary is never the default.")
	}
	return
}

// syncWord is how the two pictures are kept together.
func (b barState) syncWord() (word string, sign glyph, help string) {
	switch {
	case b.manual:
		return "By hand", glyphOpen, "You step the two pictures yourself. Enter locks them, Escape goes back."
	case b.locked:
		return "In sync", glyphLocked, "The two versions show the same moment, in the whole film."
	}
	return "Not locked", glyphOpen, "The two versions are not matched by their pictures. Sync by hand does it, or Shift+Y."
}

// buttonRow is the row of buttons, with the changing part at a place of its own.
func (o *overlay) buttonRow(p place) {
	k, b := look.k, o.bar
	defer buttonsHigh(buttonHigh, 10)()
	gap, edge := 6*k, 14*k
	play, playWord, sound, soundWord := glyphPlay, "Play", glyphSound, "off"
	if b.playing {
		play, playWord = glyphPause, "Pause"
	}
	if b.muted {
		sound, soundWord = glyphMuted, "on"
	}
	type item struct {
		barButton
		help string
	}
	left := []item{
		{barButton{glyph: glyphStepBack, shortcut: ",", key: keyStepBack, off: b.manual}, "One picture back. Held down it goes on."},
		{barButton{label: playWord, glyph: play, short: true, shortcut: "Space", key: 32, room: "Pause", off: b.manual}, "Plays the film or stops it."},
		{barButton{glyph: glyphStep, shortcut: ".", key: keyForward, off: b.manual}, "One picture on. Held down it plays."},
	}
	titles := item{barButton{label: "Titles", glyph: glyphList, short: true, shortcut: "B", key: keyBack, off: b.manual}, "Back to the list of titles. Everything that you chose stays."}
	if !b.titles {
		titles.key, titles.dead, titles.help = 0, true, "There is no list of titles: the files were opened by themselves."
	}
	volume := []item{
		{barButton{glyph: sound, shortcut: "M", key: keyMute, on: false}, fmt.Sprintf("Turns the sound %s. It is at %d %%.", soundWord, o.panel.volume)},
		{barButton{label: "-", name: "-", key: keyQuieter}, fmt.Sprintf("Quieter. The sound is at %d %%.", o.panel.volume)},
		{barButton{label: "+", name: "=", key: keyLouder}, fmt.Sprintf("Louder. The sound is at %d %%.", o.panel.volume)},
	}
	full := item{barButton{label: "Full screen", glyph: glyphFull, short: true, shortcut: "F11", key: keyFullscreen}, "Only the picture, on the whole screen."}
	if b.full {
		full.glyph, full.help = glyphWindow, "Back to the window."
	}
	right := []item{
		{barButton{label: "Info", glyph: glyphInfo, short: true, shortcut: "I", key: keyInfo, on: b.info != [2]releaseInfo{}}, "What is known about the files that are shown, over the picture. Black areas inside a file are hatched then."},
		{barButton{label: "Shortcuts", glyph: glyphKeys, short: true, shortcut: "?", key: keyHelp, on: b.help}, "What each key does. Hold the key to look at them for a moment."},
		full,
	}

	long := max(o.pos.long, 0)
	whole := clock(long, long)
	timeWide := faceTime.wide(whole) + faceFigures.wide(":00") + 14*k + faceFigures.wide("/ "+whole)
	word, sign, syncHelp := b.syncWord()
	status := 24*k + max(faceButton.wide("In sync"), faceButton.wide("Not locked")) + gap
	measure := func(f fit, list []item) (wide float32) {
		for _, i := range list {
			wide += f.button(i.barButton).space().X + gap
		}
		return wide
	}
	// The part that changes has room for the widest of its three contents.
	slot := func(f fit) (wide float32) {
		for page := range panelPages {
			buttons, _ := o.slotButtons(page)
			all := float32(0)
			for _, b := range buttons {
				all += f.button(b).space().X + gap
			}
			if page == panelPicture {
				all += status
			}
			wide = max(wide, all)
		}
		return wide
	}
	f := fitWords
	for ; f < fitSigns; f++ {
		if measure(f, append(append(append([]item{titles}, left...), volume...), right...))+timeWide+slot(f)+4*16*k+2*edge <= p.w {
			break
		}
	}
	// The narrowest windows get smaller buttons.
	if need := measure(f, append(append(append([]item{titles}, left...), volume...), right...)) + timeWide + slot(f) + 4*8*k + 2*edge; need > p.w && need > 0 {
		k = setScale(k * max(.3, p.w/need))
		gap, edge = 6*k, 14*k
		defer buttonsHigh(buttonHigh, 10)()
		timeWide = faceTime.wide(whole) + faceFigures.wide(":00") + 14*k + faceFigures.wide("/ "+whole)
		status = 24*k + max(faceButton.wide("In sync"), faceButton.wide("Not locked")) + gap
	}
	draw := imgui.WindowDrawList()
	top := p.y + (p.h-buttonHigh*k)/2 + 2*look.k
	middle := top + buttonHigh*k/2
	x := p.x + edge
	show := func(i item) {
		b := f.button(i.barButton)
		o.put(b, x, top, 0, i.help)
		x += b.space().X + gap
	}
	rule := func(x float32) {
		draw.AddRectFilled(imgui.NewVec2(x, middle-10*k), imgui.NewVec2(x+hairline(), middle+10*k), imgui.ColorU32Vec4(cardLine))
	}
	show(titles)
	rule(x + 3*k)
	x += 12 * k
	for _, i := range left {
		show(i)
	}
	x += 6 * k
	from := x
	now := o.pos.drawn
	x = from + faceTime.wide(whole) - faceTime.wide(now)
	faceTime.write(draw, x, middle, textBright, now)
	x = from + faceTime.wide(whole)
	faceFigures.write(draw, x, middle+3*k, textDim, picturesText(o.pos.drawnAt, b.fps))
	x += faceFigures.wide(":00") + 14*k
	if long > 0 {
		faceFigures.write(draw, x, middle+3*k, textDim, "/ "+whole)
	}
	placed("time", imgui.NewVec2(from, top), imgui.NewVec2(from+timeWide, top+buttonHigh*k))
	x = from + timeWide + 14*k
	for _, i := range volume {
		show(i)
	}

	x = p.x + p.w - edge + gap - measure(f, right)
	end := x - 12*k
	for _, i := range right {
		show(i)
	}
	rule(end + 3*k)
	buttons, help := o.slotButtons(o.page())
	x = end - 6*k + gap
	for _, b := range buttons {
		x -= f.button(b).space().X + gap
	}
	if o.page() == panelPicture {
		at := x - status
		sign.draw(draw, at+9*k, middle, iconSize*k, imgui.ColorU32Vec4(textBright))
		faceButton.write(draw, at+22*k, middle, textBright, word)
		placed("sync", imgui.NewVec2(at, top), imgui.NewVec2(x-gap, top+buttonHigh*k))
		if imgui.IsMouseHoveringRect(imgui.NewVec2(at, top), imgui.NewVec2(x-gap, top+buttonHigh*k)) {
			o.hinted = syncHelp
		}
	}
	for i, b := range buttons {
		show(item{b, help[i]})
	}
	setScale(o.k)
}

// helpLine says what the thing under the mouse does, what was just done, or what is going on. What
// was just done stays until the mouse is on something else.
func (o *overlay) helpLine(p place) {
	k, edge := look.k, float32(16*look.k)
	wide := p.w - 2*edge
	if o.place == 0 && !o.bar.full && pop.ctx == nil {
		func() { // The way back to the panel.
			defer buttonsHigh(24, 8)()
			b := barButton{label: "Show panel", shortcut: "C", key: keyPanel, cap: true}
			size := b.space().X
			o.put(b, p.x+p.w-14*k-size, p.y+2*k, 0, "Brings the panel back.")
			wide -= size
		}()
	}
	hint := cmp.Or(o.hinted, o.hintAway)
	said := o.said()
	if said != o.saidLast {
		o.saidLast, o.saidOver = said, hint
	}
	s, color := said, textBright
	if said == "" || hint != "" && hint != o.saidOver {
		s, color = hint, textHelp
	}
	if hint == "" { // The next thing that is pointed at counts, also the same one.
		o.saidOver = ""
	}
	if s == "" {
		s, color = cmp.Or(o.bar.moving, o.panel.heard, "Point at anything to read what it does."), textHelp
	}
	fits := func(s string) bool { return faceHelp.wide(s) <= wide }
	o.saidFits = said == "" || fits(said)
	faceHelp.write(imgui.WindowDrawList(), p.x+edge, p.y+13*k, color, shorten(s, fits))
	placed("help", p.from(), p.to())
	if helpHook != nil {
		helpHook(s)
	}
}

// helpHook receives what the help line says. Internal GUI regression seam; nil in the executable.
var helpHook func(string)

// said is what was just done, or went wrong.
func (o *overlay) said() string { return cmp.Or(o.bar.message, o.bar.picture) }

// buildList names the keys that have no button, at the left edge of the film, which is
// at x, y. The mouse goes through it.
func (o *overlay) buildList(x, y, w, h, k float32, panel bool) {
	keys := keysWithoutButton(o.bar, panel)
	if k <= 0 {
		k = 1
	}
	const line, pad = 23, 12
	k = setScale(min(k, w*.96/listWide, h*.96/float32(len(keys)*line+2*pad)))
	imgui.PushStyleVarFloat(imgui.StyleVarAlpha, o.fade)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(2)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, overFilm)
	defer imgui.PopStyleColor()
	high := float32(len(keys)*line+2*pad) * k
	at := imgui.NewVec2(x, y+(h-high)/2)
	imgui.SetNextWindowPosV(at, imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(listWide*k, high), imgui.CondAlways)
	imgui.BeginV("keys", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	placed("keys", at, imgui.NewVec2(at.X+listWide*k, at.Y+high))
	for i, key := range keys {
		top := at.Y + (pad+float32(i*line))*k
		draw, left, ink := imgui.WindowDrawList(), at.X+pad*k, faint(textBright, o.fade)
		for _, one := range strings.Split(key.keys, " / ") {
			keyCap(draw, left, top+line*k/2, ink, one)
			left += capWide(one) + 4*k
		}
		faceText.write(draw, at.X+148*k, top+line*k/2, ink, key.edge)
	}
}
