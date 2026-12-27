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
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
)

// stillTexture has a still as the graphics card needs it. Each window needs one of its own, and only
// the render owner may use it, with that window's context current.
type stillTexture struct {
	of  *still
	id  C.uint
	ref *imgui.TextureRef
}

func (t *stillTexture) show(s *still) *imgui.TextureRef {
	if t.of != s {
		id := C.still_texture(t.id, C.int(s.wide), C.int(s.high), (*C.uchar)(unsafe.Pointer(&s.rgba[0])))
		if t.ref == nil || id != t.id {
			t.id, t.ref = id, imgui.NewTextureRefTextureID(imgui.TextureID(id))
		}
		t.of = s
	}
	return t.ref
}

// draw draws the frame wide pixels wide, with its upper left corner at x, y. texture is that of the
// window for this frame.
func (f filmFrame) draw(draw *imgui.DrawList, x, y, wide float32, texture *stillTexture) {
	s := wide / filmWide
	high := f.high()
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*s, y+py*s) }
	fill := func(x, y, wide, high float32, c imgui.Vec4, round float32) {
		draw.AddRectFilledV(at(x, y), at(x+wide, y+high), imgui.ColorU32Vec4(c), round*s, 0)
	}
	line := func(x, y, wide, high, strong float32, c imgui.Vec4) { // The line is inside.
		in := strong / 2
		draw.AddRectV(at(x+in, y+in), at(x+wide-in, y+high-in), imgui.ColorU32Vec4(c), 0, max(1, strong*s), 0)
	}
	write := func(face int, em, cx, cy, room float32, c imgui.Vec4, word string) {
		unit, middle := float32(parkEm), float32(parkMiddle)
		if face == fontRouted {
			unit, middle = routedEm, routedMiddle
		}
		font, size := look.fonts[face], em*unit*s
		has := font.CalcTextSizeA(size, math.MaxFloat32, 0, word).X
		if has > room*s {
			size, has = size*room*s/has, room*s
		}
		draw.AddTextFontPtr(font, size, imgui.NewVec2(x+cx*s-has/2, y+cy*s-size*middle), imgui.ColorU32Vec4(c), word)
	}
	number := func(cx, cy, wide, high, em float32, n int) {
		fill(cx-wide/2, cy-high/2, wide, high, textDark, 4*em/28)
		write(fontRouted, em, cx, cy, wide-4, white, fmt.Sprint(n))
	}
	more := func(p filmPart) {
		line(p.x, p.y, p.wide, p.high, 2, filmEmpty)
		write(fontPark650, 25, p.x+p.wide/2, p.y+p.high/2, p.wide-4, white, fmt.Sprint("+", p.more))
	}
	color := func(n int) imgui.Vec4 { return ticketColors[(max(1, n)-1)%6][0] }

	fill(0, 0, filmWide, high, filmBack, 0)
	holes := max(filmHolesAtBest, int(math.Round(float64(high)/filmHoleEvery)))
	for i := range holes {
		cy := (float32(i) + .5) * high / float32(holes)
		for _, cx := range []float32{filmHoleLeft, filmHoleRight} {
			fill(cx-filmHoleWide/2, cy-filmHoleHigh/2, filmHoleWide, filmHoleHigh, filmHole, 6.5)
		}
	}

	sounds, subtitles := f.parts()
	if len(sounds) == 0 {
		line(filmSoundX, filmTop, 60, high-2*filmTop, 2, filmEmpty)
	}
	for i, p := range sounds {
		if p.more > 0 {
			more(p)
			continue
		}
		c, seed := color(p.track.number), uint64(77+i*13+p.track.number)
		fill(p.x, p.y, p.wide, p.high, faint(c, .3), 0)
		if p.track.channels > 2 {
			const pitch, tall = 5.925, 5.2
			cell := (p.wide - 6) / 6
			for row, has := range filmBlocks(seed, int((p.high-tall)/pitch)+1) {
				for k, is := range has {
					if is {
						fill(p.x+3+float32(k)*cell, p.y+float32(row)*pitch, cell-.6, tall, c, 0)
					}
				}
			}
		} else {
			channels := max(1, p.track.channels)
			room, step := (p.wide-6)/float32(channels), float32(2.5)
			for k := range channels {
				cx := p.x + 3 + room*(float32(k)+.5)
				wave := filmWave(seed, k, int(p.high/step)+1)
				for j := range wave[1:] {
					y0, a, b := p.y+float32(j)*step, wave[j]*room*.46, wave[j+1]*room*.46
					draw.AddQuadFilled(at(cx-a, y0), at(cx+a, y0), at(cx+b, y0+step), at(cx-b, y0+step), imgui.ColorU32Vec4(c))
				}
			}
		}
		cx, cy := p.x+p.wide/2, p.y+p.high/2
		label := float32(72)
		if p.track.code == "" {
			label = 40
		}
		fill(cx-18, cy-label/2, 36, label, textDark, 4)
		if p.track.code == "" {
			write(fontRouted, 33, cx, cy, 32, white, fmt.Sprint(p.track.number))
			continue
		}
		write(fontRouted, 33, cx, cy-17, 32, white, fmt.Sprint(p.track.number))
		write(fontPark650, 25, cx, cy+17, 34, white, p.track.code)
	}

	if f.picture == 0 {
		line(filmPictureX, filmTop, filmPictureWide, filmPictureHigh, 2, filmEmpty)
	} else {
		if f.still != nil {
			draw.AddImageV(*texture.show(f.still), at(filmPictureX, filmTop), at(filmPictureX+filmPictureWide, filmTop+filmPictureHigh),
				imgui.NewVec2(0, 0), imgui.NewVec2(1, 1), imgui.ColorU32Vec4(white))
		}
		line(filmPictureX, filmTop, filmPictureWide, filmPictureHigh, 4, color(f.picture))
		number(filmPictureX+38, filmTop+40, 57, 61, 53, f.picture)
	}

	if len(subtitles) == 0 {
		line(filmPictureX, filmTop+filmPictureHigh+filmGap, filmPictureWide, filmCell, 2, filmEmpty)
	}
	for _, p := range subtitles {
		if p.more > 0 {
			more(p)
			continue
		}
		cy := p.y + p.high/2
		fill(p.x, p.y, p.wide, p.high, color(p.track.number), 0)
		number(p.x+17, cy, 28, p.high-6, 27, p.track.number)
		write(fontPark650, 25, p.x+31+(p.wide-31)/2, cy, p.wide-35, textDark, p.track.code)
	}
}
