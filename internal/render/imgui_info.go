// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
)

const (
	infoWide    = .4
	infoLetters = 65
)

// buildInfo shows what I asks for in the upper corners of the film, which is at x, y. It
// lies behind all windows of the layer and is none itself, so the mouse goes through it.
func (o *overlay) buildInfo(x, y, w, h, k float32) {
	if k <= 0 {
		k = 1
	}
	draw, font := imgui.BackgroundDrawList(), imgui.CurrentFont()
	film := imgui.NewVec4(x, y, x+w, y+h)
	for side, r := range o.bar.info {
		lines := r.lines()
		if len(lines) == 0 {
			continue
		}
		// Each side has at most 40% of the film's width, which holds about 65 letters. Long
		// names wrap; the text gets smaller where that is too high.
		letter := font.CalcTextSizeA(panelFont, math.MaxFloat32, 0, "n").X
		k := max(k, infoWide*w/(infoLetters*letter))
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
			if high <= h*.6 || k < .3 {
				break
			}
			k *= .9
		}
		from := imgui.NewVec2(x, y)
		if side == 1 {
			from.X = x + w - wide - 2*pad
		}
		to := imgui.NewVec2(from.X+wide+2*pad, y+high)
		back := panelBack
		back.W = .9
		draw.AddRectFilled(from, to, imgui.ColorU32Vec4(back))
		placed(fmt.Sprint("info ", side), from, to)
		top := y + pad
		for _, s := range lines {
			color := textDim
			switch s {
			case r.number:
				color = amber
			case r.title, r.file:
				color = textBright
			}
			draw.AddTextFontPtrV(font, panelFont*k, imgui.NewVec2(from.X+pad, top), imgui.ColorU32Vec4(color), s, inner, &film)
			top += measure(s, inner).Y + gap
		}
	}
}
