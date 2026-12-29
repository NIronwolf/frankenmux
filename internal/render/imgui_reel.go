// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
)

// reelDrawing draws the film of the build page (reel.go). Render owner only.
type reelDrawing struct {
	pictures [reelShots]stillTexture

	key    reelKey // What the patterns are for.
	blocks map[int][][6]bool
	waves  map[int][][]float32
}

type reelKey struct {
	parts string
	turn  float32
}

// reelView is how the film is seen.
type reelView struct {
	done float64 // How much of the file is there,
	live float32 // and how far the film has turned from resting, 0, into being written, 1.
	hot  int     // The part that the mouse is on, or -1.
	time string  // Where in the film the last written picture is.
}

// draw draws it into p.
func (d *reelDrawing) draw(draw *imgui.DrawList, p place, parts []buildPart, pictures stills, v reelView) {
	s := p.w / filmWide
	high := p.h / s
	r := layReel(parts, high)
	d.patterns(r, parts)
	offset := r.offset(v.done, high)
	pen := filmPen{draw, p.x, p.y - offset*s, s, 1}
	from, to := p.from(), p.to()
	draw.PushClipRectV(from, to, true)
	defer draw.PopClipRect()
	draw.AddRectFilled(from, to, imgui.ColorU32Vec4(filmBack))
	first, last := int(math.Floor(float64(offset/r.frame))), int(math.Floor(float64((offset+high)/r.frame)))
	holes := max(filmHolesAtBest, int(math.Round(float64(r.frame)/filmHoleEvery)))
	frame := func(f int) filmPen { // Draws from the top of the frame f.
		at := pen
		at.y += float32(f) * r.frame * s
		return at
	}
	for f := first; f <= last; f++ {
		frame(f).holes(r.frame, holes)
	}
	gate := p.h * (1 - (1-reelGate)*v.live)
	edge := imgui.NewVec2(to.X, float32(math.Round(float64(from.Y+gate))))
	if v.live > 0 {
		draw.PushClipRectV(imgui.NewVec2(from.X, edge.Y), to, true)
		for i := range r.sounds {
			x := reelLeft + float32(i)*(r.soundWide+filmGap)
			pen.line(x, offset-4, r.soundWide, high+8, 1.5, filmBlank)
		}
		for f := first; f <= last; f++ {
			at := frame(f)
			at.line(r.pictureX, reelTop, r.pictureWide, r.pictureHigh, 1.5, filmBlank)
			for i := range r.subtitles {
				at.line(r.pictureX, r.bar(i), r.pictureWide, r.barHigh, 1.5, filmBlank)
			}
		}
		draw.PopClipRect()
	}
	draw.PushClipRectV(from, edge, true)
	d.written(pen, frame, r, parts, pictures, v, offset, high, first, last)
	draw.PopClipRect()
	if v.live > 0 {
		draw.AddRectFilled(imgui.NewVec2(from.X, edge.Y), imgui.NewVec2(to.X, edge.Y+max(1, float32(math.Round(float64(2*look.k))))), imgui.ColorU32Vec4(faint(white, v.live)))
		if v.time != "" {
			wide, tall := faceFigures.wide(v.time)+16*look.k, 27*look.k
			at := imgui.NewVec2(to.X-p.w*.16-wide, edge.Y-tall-6*look.k)
			box(draw, at, imgui.NewVec2(at.X+wide, at.Y+tall), faint(textDark, v.live), faint(black, 0), capRound)
			faceFigures.write(draw, at.X+8*look.k, at.Y+tall/2, faint(white, v.live), v.time)
		}
	}
}

// written draws the parts themselves.
func (d *reelDrawing) written(pen filmPen, frame func(int) filmPen, r filmReel, parts []buildPart, pictures stills, v reelView, offset, high float32, first, last int) {
	strength := func(i int) float32 {
		if v.hot >= 0 && v.hot != i {
			return .28
		}
		return 1
	}
	// At rest the frame in the middle is the one to look at. While it is written all are the same, and
	// every second one has the numbers.
	middle := int(math.Floor(float64((offset + high/2) / r.frame)))
	bright := func(f int) float32 {
		if f == middle {
			return 1
		}
		return .5 + .5*v.live
	}
	numbered := func(f int) float32 {
		switch rest, even := f == middle, shotOf(f)%2 == 0; {
		case rest && even:
			return 1
		case rest:
			return 1 - v.live
		case even:
			return v.live
		}
		return 0
	}
	turn := reelShots * r.frame
	for i, n := range r.sounds {
		p, x := parts[n], reelLeft+float32(i)*(r.soundWide+filmGap)
		at := pen
		at.strong = strength(n)
		if p.out {
			at.line(x, offset-4, r.soundWide, high+8, 2, filmEmpty)
			continue
		}
		c := versionColor(p.number)
		at.fill(x, offset, r.soundWide, high, faint(c, .3), 0)
		// The pattern goes on without a joint: it comes again after a turn.
		around := func(count int, draw func(y, step float32, from, to int)) {
			step := turn / float32(count)
			for a, end := int(math.Floor(float64(offset/step))), int(math.Ceil(float64((offset+high)/step))); a < end; {
				in := ((a % count) + count) % count
				n := min(count-in, end-a)
				draw(float32(a)*step, step, in, in+n)
				a += n
			}
		}
		if rows := d.blocks[n]; len(rows) > 0 {
			around(len(rows), func(y, step float32, from, to int) { at.blocks(x, y, r.soundWide, step, rows[from:to], c) })
		}
		for k, points := range d.waves[n] {
			around(len(points)-1, func(y, step float32, from, to int) {
				at.wave(x, y, r.soundWide, step, k, len(d.waves[n]), points[from:to+1], c)
			})
		}
		for f := first; f <= last; f++ {
			if on := numbered(f); on > 0 {
				at := frame(f)
				at.strong = strength(n) * on
				size := max(.4, min(1, r.soundWide/36))
				at.number(x+r.soundWide/2, r.frame/2, 30*size, 32*size, 28*size, p.number)
			}
		}
	}
	for f := first; f <= last; f++ {
		at, x, wide := frame(f), r.pictureX, r.pictureWide
		if r.picture >= 0 {
			p := parts[r.picture]
			at.strong = strength(r.picture) * bright(f)
			if s := pictures[shotOf(f)]; s != nil {
				at.draw.AddImageV(*d.pictures[shotOf(f)].show(s), at.at(x, reelTop), at.at(x+wide, reelTop+r.pictureHigh), imgui.NewVec2(0, 0), imgui.NewVec2(1, 1), at.ink(white))
			}
			at.line(x, reelTop, wide, r.pictureHigh, 4, versionColor(p.number))
			if at.strong *= numbered(f); at.strong > 0 {
				at.number(x+30, reelTop+32, 37.5, 40, 35, p.number)
			}
		}
		for i, n := range r.subtitles {
			p, y, high := parts[n], r.bar(i), r.barHigh
			at.strong = strength(n)
			if p.out {
				at.line(x, y, wide, high, 2, filmEmpty)
				continue
			}
			at.strong *= bright(f)
			at.fill(x, y, wide, high, versionColor(p.number), 0)
			size := high / 36
			at.number(x+20, y+high/2, 30*size, 32*size, 28*size, p.number)
			at.write(fontPark650, high*.6, x+52, y+high/2, 40, textDark, p.code)
			at.write(fontPark600, high*.6, x+wide/2+20, y+high/2, wide-150, textDark, p.name)
		}
	}
}

// patterns makes what the sound looks like, once for the same parts.
func (d *reelDrawing) patterns(r filmReel, parts []buildPart) {
	key := reelKey{turn: reelShots * r.frame}
	for _, n := range r.sounds {
		key.parts += string(rune(parts[n].number)) + string(rune('0'+parts[n].channels))
	}
	if key == d.key && d.blocks != nil {
		return
	}
	d.key, d.blocks, d.waves = key, map[int][][6]bool{}, map[int][][]float32{}
	for i, n := range r.sounds {
		p := parts[n]
		seed := uint64(77 + i*13 + p.number)
		if p.channels > 2 {
			d.blocks[n] = filmBlocks(seed, int(math.Round(float64(key.turn)/filmBlockPitch)))
			continue
		}
		for k := range max(1, p.channels) {
			d.waves[n] = append(d.waves[n], filmWaves(seed, k, int(key.turn/filmWaveStep)+1, reelShots))
		}
	}
}
