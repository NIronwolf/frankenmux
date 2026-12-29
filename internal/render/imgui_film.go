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

// filmPen draws in the units of a film: 700 across. x and y are where those begin, s is a unit in
// pixels, and strong how much all of it stands out.
type filmPen struct {
	draw    *imgui.DrawList
	x, y, s float32
	strong  float32
}

func (p filmPen) at(px, py float32) imgui.Vec2 { return imgui.NewVec2(p.x+px*p.s, p.y+py*p.s) }

func (p filmPen) ink(c imgui.Vec4) uint32 { return imgui.ColorU32Vec4(faint(c, p.strong)) }

func (p filmPen) fill(x, y, wide, high float32, c imgui.Vec4, round float32) {
	p.draw.AddRectFilledV(p.at(x, y), p.at(x+wide, y+high), p.ink(c), round*p.s, 0)
}

// line is around that, strong units strong and inside.
func (p filmPen) line(x, y, wide, high, strong float32, c imgui.Vec4) {
	in := strong / 2
	p.draw.AddRectV(p.at(x+in, y+in), p.at(x+wide-in, y+high-in), p.ink(c), 0, max(1, strong*p.s), 0)
}

// write puts a word around cx, cy. It gets smaller if it has less room than it needs.
func (p filmPen) write(face int, em, cx, cy, room float32, c imgui.Vec4, word string) {
	unit, middle := float32(parkEm), float32(parkMiddle)
	if face == fontRouted {
		unit, middle = routedEm, routedMiddle
	}
	font, size := look.fonts[face], em*unit*p.s
	has := font.CalcTextSizeA(size, math.MaxFloat32, 0, word).X
	if has > room*p.s {
		size, has = size*room*p.s/has, room*p.s
	}
	p.draw.AddTextFontPtr(font, size, imgui.NewVec2(p.x+cx*p.s-has/2, p.y+cy*p.s-size*middle), p.ink(c), word)
}

// number is that of a version on a dark ground.
func (p filmPen) number(cx, cy, wide, high, em float32, n int) {
	p.fill(cx-wide/2, cy-high/2, wide, high, textDark, 4*em/28)
	p.write(fontRouted, em, cx, cy, wide-4, white, fmt.Sprint(n))
}

// holes are count perforations on each side within the height high. A hole is round, cut flat above and below.
func (p filmPen) holes(high float32, count int) {
	const radius = filmHoleWide / 2.
	turn := float32(math.Asin(filmHoleHigh / 2 / radius))
	for i := range count {
		cy := (float32(i) + .5) * high / float32(count)
		for _, cx := range []float32{filmHoleLeft, filmHoleRight} {
			p.draw.PathArcTo(p.at(cx, cy), radius*p.s, -turn, turn)
			p.draw.PathArcTo(p.at(cx, cy), radius*p.s, math.Pi-turn, math.Pi+turn)
			p.draw.PathFillConvex(p.ink(filmHole))
		}
	}
}

const filmBlockPitch, filmWaveStep = 5.925, 2.5

// blocks are rows of data from the height y on, a pitch from each other, in a track that is wide.
func (p filmPen) blocks(x, y, wide, pitch float32, rows [][6]bool, c imgui.Vec4) {
	cell := (wide - 6) / 6
	for row, has := range rows {
		for k, is := range has {
			if is {
				p.fill(x+3+float32(k)*cell, y+float32(row)*pitch, cell-.6, pitch-.725, c, 0)
			}
		}
	}
}

// wave is the sound of the channel k of so many, with its points a step from each other.
func (p filmPen) wave(x, y, wide, step float32, k, channels int, points []float32, c imgui.Vec4) {
	room := (wide - 6) / float32(channels)
	cx := x + 3 + room*(float32(k)+.5)
	// The pieces are filled without smoothing, as that would leave lines between them. Their edge gets it.
	flags, ink := p.draw.Flags(), p.ink(c)
	p.draw.SetFlags(flags &^ imgui.DrawListFlagsAntiAliasedFill)
	for j := range max(1, len(points)) - 1 {
		y0, a, b := y+float32(j)*step, points[j]*room*.46, points[j+1]*room*.46
		p.draw.AddQuadFilled(p.at(cx-a, y0), p.at(cx+a, y0), p.at(cx+b, y0+step), p.at(cx-b, y0+step), ink)
	}
	p.draw.SetFlags(flags)
	for _, side := range []float32{-1, 1} {
		for j, at := range points {
			p.draw.PathLineTo(p.at(cx+side*at*room*.46, y+float32(j)*step))
		}
		p.draw.PathStrokeV(ink, 1, 0)
	}
}

func versionColor(n int) imgui.Vec4 { return ticketColors[(max(1, n)-1)%6][0] }

// draw draws the frame wide pixels wide, with its upper left corner at x, y. texture is that of the
// window for this frame.
func (f filmFrame) draw(draw *imgui.DrawList, x, y, wide float32, texture *stillTexture) {
	s := wide / filmWide
	high := f.high()
	pen := filmPen{draw, x, y, s, 1}
	at, fill, line, write, number := pen.at, pen.fill, pen.line, pen.write, pen.number
	more := func(p filmPart) {
		line(p.x, p.y, p.wide, p.high, 2, filmEmpty)
		write(fontPark650, 25, p.x+p.wide/2, p.y+p.high/2, p.wide-4, white, fmt.Sprint("+", p.more))
	}
	color := versionColor

	fill(0, 0, filmWide, high, filmBack, 0)
	pen.holes(high, max(filmHolesAtBest, int(math.Round(float64(high)/filmHoleEvery))))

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
			pen.blocks(p.x, p.y, p.wide, filmBlockPitch, filmBlocks(seed, int((p.high-5.2)/filmBlockPitch)+1), c)
		} else {
			channels := max(1, p.track.channels)
			for k := range channels {
				pen.wave(p.x, p.y, p.wide, filmWaveStep, k, channels, filmWave(seed, k, int(p.high/filmWaveStep)+1), c)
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
