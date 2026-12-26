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
	for side, r := range o.bar.info {
		o.corner(fmt.Sprint("info ", side), r.lines(), x, y, w, h, .6*h, k, side == 1, false, func(s string) imgui.Vec4 {
			switch s {
			case r.number:
				return amber
			case r.title, r.file:
				return textBright
			}
			return textDim
		})
		if r.place != "" {
			o.corner(fmt.Sprint("place ", side), strings.Split(r.place, "\n"), x, y, w, h-low, .25*h, k, side == 1, true, func(string) imgui.Vec4 { return textBright })
		}
	}
}

// corner writes lines into a corner of the film, at most most high.
func (o *overlay) corner(name string, lines []string, x, y, w, h, most, k float32, right, below bool, color func(string) imgui.Vec4) {
	if len(lines) == 0 {
		return
	}
	if k <= 0 {
		k = 1
	}
	draw, font := imgui.BackgroundDrawList(), imgui.CurrentFont()
	film := imgui.NewVec4(x, y, x+w, y+h)
	// Each side has at most 40% of the film's width, which holds about 65 letters. Long
	// names wrap; the text gets smaller where that is too high.
	letter := font.CalcTextSizeA(panelFont, math.MaxFloat32, 0, "n").X
	k = max(k, infoWide*w/(infoLetters*letter))
	measure := func(s string, wrap float32) imgui.Vec2 {
		return font.CalcTextSizeA(panelFont*k, math.MaxFloat32, wrap, s)
	}
	var wide, high, pad, gap, inner float32
	for {
		pad, gap = 8*k, 3*k
		inner = infoWide*w - 2*pad
		wide, high = 0, 2*pad-gap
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
	back := panelBack
	back.W = .9
	draw.AddRectFilled(from, to, imgui.ColorU32Vec4(back))
	placed(name, from, to)
	top := from.Y + pad
	for _, s := range lines {
		draw.AddTextFontPtrV(font, panelFont*k, imgui.NewVec2(from.X+pad, top), imgui.ColorU32Vec4(color(s)), s, inner, &film)
		top += measure(s, inner).Y + gap
	}
}
