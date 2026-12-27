// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
)

// Heights of the keyboard over the picture, and from which width on the other keys are beside it.
const (
	keysHigh    = 260
	keysHighest = 356
	keysOneRow  = 1700
)

// keyboard draws the shortcuts in p: in the place of the panel, or over the picture.
func (o *overlay) keyboard(p place, panel, top bool, k float32) {
	k = setScale(k)
	imgui.PushStyleVarFloat(imgui.StyleVarAlpha, o.fade)
	defer imgui.PopStyleVar()
	ground := overFilm
	if panel {
		ground = pageBack
	}
	imgui.PushStyleColorVec4(imgui.ColWindowBg, ground)
	defer imgui.PopStyleColor()
	defer o.beginArea("keys", p)()
	placed("keys", p.from(), p.to())
	o.take(p.from(), p.to())
	if panel {
		defer func() { o.dimmed("keys", p, o.panelLight) }()
	}
	rows, others := boardKeys(o.bar, o.panel.alone)
	edge, above := float32(panelEdge*k), float32(10*k)
	if panel && !top {
		above = 2 * k
	}
	in := p.in(edge, above, edge, edge)
	beside := p.w >= keysOneRow*k
	board, gap := in, 5*k
	if beside {
		board.w = in.w * .664
	} else if over := float32((len(others) + 4) / 5); in.h > 250*k {
		board.h = in.h - over*29*k - 3*k
	}
	high := (board.h - 4*gap) / 5
	draw := imgui.WindowDrawList()
	for i, row := range rows {
		all := float32(0)
		for _, key := range row {
			all += float32(math.Abs(float64(key.wide)))
		}
		unit := (board.w - gap*float32(len(row)-1)) / all
		x := board.x
		for _, key := range row {
			at := place{x, board.y + float32(i)*(high+gap), float32(math.Abs(float64(key.wide))) * unit, high}
			x += at.w + gap
			if key.wide < 0 {
				o.keysTitle(draw, at, key.name)
				continue
			}
			key.draw(draw, at, true)
		}
	}
	if len(others) == 0 {
		return
	}
	if beside {
		rest := place{board.x + board.w + 16*k, in.y, in.w - board.w - 16*k, in.h}
		wide := (rest.w - 2*gap) / 3
		for i, key := range others {
			key.draw(draw, place{rest.x + float32(i%3)*(wide+gap), rest.y + float32(i/3)*(high+gap), wide, high}, true)
		}
		return
	}
	if board.h == in.h { // No room for them: the picture is too low.
		return
	}
	wide := (in.w - 4*gap) / 5
	for i, key := range others {
		key.draw(draw, place{in.x + float32(i%5)*(wide+gap), board.y + board.h + gap + float32(i/5)*29*k, wide, 24 * k}, false)
	}
}

func (o *overlay) keysTitle(draw *imgui.DrawList, p place, page string) {
	k := look.k
	wide := faceButton.wide(page)
	x := p.x + p.w - wide - 6*k
	faceButton.write(draw, x, p.y+p.h/2, textDim, page)
	const word = "Shortcuts"
	if x -= faceHeadingSmall.wide(word) + 9*k; x > p.x {
		faceHeadingSmall.write(draw, x, p.y+p.h/2, textBright, word)
	}
}

// draw draws a key. tall is that what it does is below its name.
func (b boardKey) draw(draw *imgui.DrawList, p place, tall bool) {
	k := look.k
	line, ink := keyLine, textBright
	if b.does == "" {
		line, ink = keyUnused, faint(textOff, .8)
	}
	box(draw, p.from(), p.to(), faint(black, 0), line, buttonRound)
	draw.PushClipRectV(p.from(), p.to(), true)
	defer draw.PopClipRect()
	x := p.x + 7*k
	if !tall {
		faceKeyName.write(draw, x, p.y+p.h/2, ink, b.name)
		x += faceKeyName.wide(b.name) + 8*k
		faceKey.write(draw, x, p.y+p.h/2, textBright, shorten(b.does, func(s string) bool { return faceKey.wide(s) <= p.x+p.w-4*k-x }))
		return
	}
	faceKeyName.write(draw, x, p.y+min(9.5*k, p.h/2), ink, b.name)
	if b.does == "" {
		return
	}
	// In one line, or broken between words where the longer of two is shortest.
	lines, widest := []string{b.does}, faceKey.wide(b.does)
	room := p.w - 15*k
	if widest > room {
		for i, r := range b.does {
			if r != ' ' {
				continue
			}
			if two := max(faceKey.wide(b.does[:i]), faceKey.wide(b.does[i+1:])); two < widest {
				lines, widest = []string{b.does[:i], b.does[i+1:]}, two
			}
		}
	}
	part := max(.75, min(1, room/widest))
	for i, s := range lines {
		faceKey.sized(draw, x, p.y+(21.5+float32(i)*11.5)*k, part, textBright, s)
	}
}
