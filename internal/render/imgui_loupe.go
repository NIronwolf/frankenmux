// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

/*
#include "native.h"
#include "imgui_platform.h"
*/
import "C"

import (
	"fmt"
	"math"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
)

var loupe struct {
	open, shown atomic.Bool  // It is on; it is in the last frame.
	turned      atomic.Int64 // When its magnification was changed.

	wheel float64 // Window thread: part of a step.

	own   bool              // Render owner: the last one had the pixels of a smaller file.
	image *imgui.TextureRef // Render owner: its texture as ImGui has it,
	id    C.uint            // and the number of that.
}

const loupeValueTime = 1200 * time.Millisecond

// turnLoupe is the wheel over the film: closer, or with Ctrl a larger loupe. Window thread.
func turnLoupe(lines float64) {
	if !loupe.shown.Load() {
		loupe.wheel = 0
		return
	}
	loupe.wheel += lines
	steps := int(loupe.wheel)
	if steps == 0 {
		return
	}
	loupe.wheel -= float64(steps)
	size := C.ctrl_down() != 0
	now := loupeNow.Load().turned(steps, size)
	loupeNow.Store(&now)
	if !size {
		loupe.turned.Store(time.Now().UnixNano())
	}
}

// loupeMoved has it drawn again after any event of the mouse.
func loupeMoved() {
	if loupe.open.Load() {
		C.loupe_dirty()
	}
}

func (o *overlay) showLoupe(shown bool) {
	open := o.bar.loupe != [2]int{}
	loupe.open.Store(open)
	loupe.shown.Store(shown)
	C.loupe_state(glfwBool(open), glfwBool(shown))
}

func (o *overlay) hideLoupe() {
	o.low = false
	C.loupe_raw(0, 0, 0)
	o.showLoupe(false)
}

// buildLoupe draws the loupe, and the versions' numbers in the corners of the film. It lies over the film, the split and
// the outline, and behind all else of the layer; the mouse goes through it. low is how much of
// the lower edge is taken. unit is a unit of the layer in pixels.
func (o *overlay) buildLoupe(film filmPixels, low, unit, k float32) {
	if o.bar.loupe == ([2]int{}) || o.bar.browse || o.dialogOpen() {
		o.hideLoupe()
		return
	}
	if k <= 0 {
		k = 1
	}
	side := 1
	if C.shift_down() != 0 || o.bar.loupe[1] == 0 {
		side = 0
	}
	var canvas [2]C.int
	C.canvas_size(&canvas[0], &canvas[1])
	size := [2]int{int(canvas[0]), int(canvas[1])}
	var pixel [2]int
	mouse, shown := o.at.Load(), false
	if mouse != nil && !o.held.Load() && o.drag == 0 && !hit(&o.groups, mouse[0], mouse[1]) {
		pixel, shown = film.canvasPixel(mouse[0]*float64(unit), mouse[1]*float64(unit), size)
	}
	look := loupeNow.Load().fit()
	wide := 2 * int(math.Round(float64(min(float32(look.Size)*k*unit, float32(film.h)))/2))
	var from, to imgui.Vec2
	var at area
	if shown {
		x, y := int(mouse[0]*float64(unit))-wide/2, int(mouse[1]*float64(unit))-wide/2
		from = imgui.NewVec2(float32(x)/unit, float32(y)/unit)
		to = imgui.NewVec2(float32(x+wide)/unit, float32(y+wide)/unit)
		at = area{float64(from.X), float64(from.Y), float64(to.X), float64(to.Y)}
	}
	if o.bar.info == ([2]releaseInfo{}) { // That says it in the same corners.
		fx, fy := float32(film.x)/unit, float32(film.y)/unit
		fw, fh := float32(film.w)/unit, float32(film.h)/unit
		var corners [2][2]area
		for i, n := range o.bar.loupe {
			if n != 0 {
				corners[0][i] = ticketPlace(n, fx, fy, fw, fh, k, i == 1, false)
				corners[1][i] = ticketPlace(n, fx, fy, fw, fh-low, k, i == 1, true)
			}
		}
		o.low = ticketsLow(o.low, at, corners[0], corners[1], float64(k))
		for i, n := range o.bar.loupe {
			if n != 0 {
				drawTicket(fmt.Sprint("ticket ", i), n, corners[map[bool]int{true: 1}[o.low]][i], k)
			}
		}
	}
	o.showLoupe(shown)
	if !shown {
		C.loupe_raw(0, 0, 0)
		return
	}

	var raw [2]int
	file := o.bar.loupeFiles[side]
	if look.Raw && file.area != (area{}) {
		raw = rawSize(size, file.size)
	}
	// Not in playback, and not until it is there. Then the loupe has the pixels of the canvas.
	loupe.own = C.loupe_raw(C.int(side), C.int(raw[0]), C.int(raw[1])) != 0
	var x, y, ownX, ownY [4]C.int
	for i, s := range []*[4]C.int{&x, &y} {
		a, b, c, d := loupeSpan(pixel[i], size[i], look.Times, wide)
		*s = [4]C.int{C.int(a), C.int(b), C.int(c), C.int(d)}
	}
	var acrossOwn, downOwn *C.int
	if loupe.own {
		for i, s := range []*[4]C.int{&ownX, &ownY} {
			a, b, c, d := file.span(i, pixel[i], size, raw, look.Times, wide)
			*s = [4]C.int{C.int(a), C.int(b), C.int(c), C.int(d)}
		}
		acrossOwn, downOwn = &ownX[0], &ownY[0]
	}
	if id := C.loupe_fill(C.int(side), C.int(wide), &x[0], &y[0], acrossOwn, downOwn); loupe.image == nil || id != loupe.id {
		loupe.image, loupe.id = imgui.NewTextureRefTextureID(imgui.TextureID(id)), id
	}
	draw, round := imgui.BackgroundDrawList(), 20*k
	// The texture has the size it is drawn in, so nothing is smoothed.
	draw.AddImageRoundedV(*loupe.image, from, to, imgui.NewVec2(0, 0), imgui.NewVec2(1, 1), 0xffffffff, round, 0)
	line := max(1/unit, k)
	ring := func(out float32, color imgui.Vec4) {
		draw.AddRectV(imgui.NewVec2(from.X-out, from.Y-out), imgui.NewVec2(to.X+out, to.Y+out), imgui.ColorU32Vec4(color), round+out, line, 0)
	}
	ring(line, imgui.NewVec4(0, 0, 0, .8))
	ring(0, textDim)
	placed(fmt.Sprint("loupe ", side), from, to)
	n := o.bar.loupe[side]
	drawTicket("loupe ticket", n, ticketPlace(n, from.X, from.Y, to.X-from.X, to.Y-from.Y, k, side == 1, true), k)
	if left := loupeValueTime - time.Since(time.Unix(0, loupe.turned.Load())); left > 0 {
		value := fmt.Sprintf("%dx", look.Times)
		word := imgui.CurrentFont().CalcTextSizeA(barFont*k, math.MaxFloat32, 0, value)
		px, py := (from.X+to.X-word.X)/2, from.Y+14*k
		draw.AddRectFilledV(imgui.NewVec2(px-8*k, py-4*k), imgui.NewVec2(px+word.X+8*k, py+word.Y+4*k), imgui.ColorU32Vec4(panelBack), 4*k, 0)
		draw.AddTextFontPtr(imgui.CurrentFont(), barFont*k, imgui.NewVec2(px, py), imgui.ColorU32Vec4(textBright), value)
		placed("loupe value", from, to)
		o.settle = max(o.settle, 2) // It is taken away in the end.
	}
}

// The number of a version in a corner of its picture or of the loupe. These two are its
// whole look: ticketPlace is where it goes in the corner of an area, and drawTicket draws it there.
func ticketPlace(n int, x, y, w, h, k float32, right, below bool) area {
	word := imgui.CurrentFont().CalcTextSizeA(1.3*barFont*k, math.MaxFloat32, 0, fmt.Sprint(n))
	wide, high, edge := max(word.X+16*k, word.Y+6*k), word.Y+6*k, 12*k
	left, top := x+edge, y+edge
	if right {
		left = x + w - edge - wide
	}
	if below {
		top = y + h - edge - high
	}
	return area{float64(left), float64(top), float64(left + wide), float64(top + high)}
}

func drawTicket(name string, n int, at area, k float32) {
	draw, font, s := imgui.BackgroundDrawList(), imgui.CurrentFont(), fmt.Sprint(n)
	from, to := imgui.NewVec2(float32(at.x0), float32(at.y0)), imgui.NewVec2(float32(at.x1), float32(at.y1))
	word := font.CalcTextSizeA(1.3*barFont*k, math.MaxFloat32, 0, s)
	draw.AddRectFilledV(from, to, imgui.ColorU32Vec4(panelBack), 4*k, 0)
	draw.AddTextFontPtr(font, 1.3*barFont*k, imgui.NewVec2((from.X+to.X-word.X)/2, (from.Y+to.Y-word.Y)/2), imgui.ColorU32Vec4(amber), s)
	placed(name, from, to)
}

// frameHook receives each frame of the window: its size and pixels, the lowest line first.
// Internal GUI regression seam; nil in the executable.
var frameHook func(w, h int, rgba []byte)

func readFrame(w, h int) {
	if frameHook != nil {
		rgba := make([]byte, w*h*4)
		C.frame_read((*C.uchar)(unsafe.Pointer(&rgba[0])), C.int(w), C.int(h))
		frameHook(w, h, rgba)
	}
}
