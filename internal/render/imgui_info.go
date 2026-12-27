// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"fmt"
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
)

const (
	infoWide   = 320 // At 100%.
	infoEdge   = 14  // From the edges of the room for the picture.
	infoPad    = 16
	infoLabels = 83
)

// buildInfo shows what I asks for: a card for each file, in the upper corners of p. The cards lie over
// the picture, which stays as it is, and the mouse goes through them.
func (o *overlay) buildInfo(p place, k float32) {
	k = min(k, p.w/(2*infoWide+3*infoEdge))
	for side, r := range o.bar.info {
		if r == (releaseInfo{}) {
			continue
		}
		at := k
		for range 12 { // A low window gets smaller cards.
			if o.infoCard(side, r, p, infoEdge*k, at, false) <= p.h-2*infoEdge*k {
				break
			}
			at *= .92
		}
		o.infoCard(side, r, p, infoEdge*k, at, true)
	}
	setScale(k)
}

// infoCard draws one of them, edge from the edges of p, or only says how high it is.
func (o *overlay) infoCard(side int, r releaseInfo, p place, edge, k float32, draws bool) (high float32) {
	setScale(k)
	draw := imgui.BackgroundDrawList()
	from := imgui.NewVec2(p.x+edge, p.y+edge)
	if side == 1 {
		from.X = p.x + p.w - edge - infoWide*k
	}
	if draws {
		to := imgui.NewVec2(from.X+infoWide*k, from.Y+o.infoCard(side, r, p, edge, k, false))
		box(draw, from, to, infoBack, infoLine, cardRound)
		placed(fmt.Sprint("info ", side), from, to)
	}
	x, y, inner := from.X+infoPad*k, from.Y+13*k, float32((infoWide-2*infoPad)*k)
	write := func(face role, x, wide float32, color imgui.Vec4, s string) {
		font, size := face.font()
		if draws {
			clip := imgui.NewVec4(p.x, p.y, p.x+p.w, p.y+p.h)
			draw.AddTextFontPtrV(font, size, imgui.NewVec2(x, y), imgui.ColorU32Vec4(color), s, wide, &clip)
		}
		y += font.CalcTextSizeA(size, math.MaxFloat32, wide, s).Y
	}
	if draws {
		next := ticket(draw, r.ticket, x, y, ticketNormal*k).X + 9*k
		name := cmp.Or(r.row.said.Group, r.title)
		face := faceGroupCard
		name = shorten(name, func(s string) bool { return face.groupWide(s) <= x+inner-next })
		if name != "..." {
			face.writeGroup(draw, next, y+ticketHigh(ticketNormal)/2, textGroup, name)
		}
	}
	y += ticketHigh(ticketNormal) + 7*k
	write(faceStrong, x, inner, textBright, r.file)
	y += 2 * k
	write(faceText, x, inner, textDim, r.folder)
	y += 9 * k
	if draws {
		draw.AddRectFilled(imgui.NewVec2(x, y), imgui.NewVec2(x+inner, y+hairline()), imgui.ColorU32Vec4(cardLine))
	}
	y += 8 * k
	for _, l := range r.table() {
		if l.value == "" {
			continue
		}
		at := y
		write(faceText, x, inner, textDim, l.name)
		y = at
		face := faceText
		if l.best {
			face = faceStrong
		}
		write(face, x+infoLabels*k, inner-infoLabels*k, textBright, l.value)
		if draws && l.best {
			underline(draw, x+infoLabels*k, y-2*k, faceStrong.wide(l.value), textBright)
		}
		y += 2 * k
	}
	return y + 11*k - from.Y
}
