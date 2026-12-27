// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
)

const (
	infoWide    = .4
	infoLetters = 65
)

// buildInfo shows what I asks for in the corners of the film, which is at x, y: above which
// files these are, below where they are. low is how much of the lower edge is taken. It lies
// behind all windows of the layer and is none itself, so the mouse goes through it.
func (o *overlay) buildInfo(x, y, w, h, low, k float32) {
	k = setScale(k)
	for side, r := range o.bar.info {
		lines := r.lines()
		if len(lines) > 0 && lines[0] == r.number { // Its ticket says it.
			lines = lines[1:]
		}
		o.corner(fmt.Sprint("info ", side), r.ticket, lines, x, y, w, h, .6*h, k, side == 1, false, func(s string) (role, imgui.Vec4) {
			switch s {
			case r.title, r.file:
				return faceStrong, textBright
			}
			return faceText, textDim
		})
		if r.place != "" {
			o.corner(fmt.Sprint("place ", side), 0, strings.Split(r.place, "\n"), x, y, w, h-low, .25*h, k, side == 1, true, func(string) (role, imgui.Vec4) { return faceText, textBright })
		}
	}
	setScale(k)
}

// corner writes lines into a corner of the film, at most most high. n is the version whose ticket
// is above them, 0 for none.
func (o *overlay) corner(name string, n int, lines []string, x, y, w, h, most, k float32, right, below bool, as func(string) (role, imgui.Vec4)) {
	if len(lines) == 0 {
		return
	}
	draw := imgui.BackgroundDrawList()
	film := imgui.NewVec4(x, y, x+w, y+h)
	// Each side has at most 40% of the film's width, which holds about 65 letters. Long
	// names wrap; the text gets smaller where that is too high.
	look.k = k
	letter := faceText.wide("nnnnnnnnnn") / 10
	k = max(k, k*infoWide*w/(infoLetters*letter))
	measure := func(s string, wrap float32) imgui.Vec2 {
		r, _ := as(s)
		font, size := r.font()
		return font.CalcTextSizeA(size, math.MaxFloat32, wrap, s)
	}
	var wide, high, pad, gap, inner, head float32
	for {
		look.k = k
		pad, gap = 10*k, 1*k
		inner = infoWide*w - 2*pad
		wide, high, head = 0, 2*pad-gap, 0
		if n > 0 {
			wide, head = ticketNormal*k, ticketHigh(ticketNormal)+6*k
			high += head
		}
		for _, s := range lines {
			size := measure(s, inner)
			wide, high = max(wide, size.X), high+size.Y+gap
		}
		if high <= most || k < .3 {
			break
		}
		k *= .9
	}
	from := imgui.NewVec2(x, y)
	if right {
		from.X = x + w - wide - 2*pad
	}
	if below {
		from.Y = y + h - high
	}
	to := imgui.NewVec2(from.X+wide+2*pad, from.Y+high)
	box(draw, from, to, infoBack, infoLine, 0)
	placed(name, from, to)
	top := from.Y + pad
	if n > 0 {
		ticket(draw, n, from.X+pad, top, ticketNormal*k)
		top += head
	}
	for _, s := range lines {
		r, color := as(s)
		font, size := r.font()
		draw.AddTextFontPtrV(font, size, imgui.NewVec2(from.X+pad, top), imgui.ColorU32Vec4(color), s, inner, &film)
		top += measure(s, inner).Y + gap
	}
}
