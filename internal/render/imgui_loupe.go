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
// the lower edge is taken.
func (o *overlay) buildLoupe(film filmPixels, low, k float32) {
	if o.bar.loupe == ([2]int{}) || o.bar.browse || o.dialogOpen() {
		o.hideLoupe()
		return
	}
	k = setScale(k)
	side, unit := 1, float64(look.unit)
	if C.shift_down() != 0 || o.bar.loupe[1] == 0 {
		side = 0
	}
	var canvas [2]C.int
	C.canvas_size(&canvas[0], &canvas[1])
	size := [2]int{int(canvas[0]), int(canvas[1])}
	var pixel [2]int
	mouse, shown := o.at.Load(), false
	if mouse != nil && !o.held.Load() && o.drag == 0 && !hit(&o.groups, mouse[0], mouse[1]) {
		pixel, shown = film.canvasPixel(mouse[0]*unit, mouse[1]*unit, size)
	}
	now := loupeNow.Load().fit()
	wide := 2 * int(math.Round(float64(min(float32(now.Size)*k, float32(film.h)))/2))
	var from, to imgui.Vec2
	var at area
	if shown {
		x, y := int(mouse[0]*unit)-wide/2, int(mouse[1]*unit)-wide/2
		from = imgui.NewVec2(float32(x), float32(y))
		to = imgui.NewVec2(float32(x+wide), float32(y+wide))
		at = area{float64(from.X), float64(from.Y), float64(to.X), float64(to.Y)}
	}
	if o.bar.info == ([2]releaseInfo{}) { // That says it in the same corners.
		fx, fy, fw, fh := float32(film.x), float32(film.y), float32(film.w), float32(film.h)
		var corners [2][2]area
		for i, n := range o.bar.loupe {
			if n != 0 {
				corners[0][i] = ticketPlace(fx, fy, fw, fh, k, i == 1, false)
				corners[1][i] = ticketPlace(fx, fy, fw, fh-low, k, i == 1, true)
			}
		}
		o.low = ticketsLow(o.low, at, corners[0], corners[1], float64(k))
		for i, n := range o.bar.loupe {
			if n != 0 {
				drawTicket(fmt.Sprint("ticket ", i), n, corners[map[bool]int{true: 1}[o.low]][i])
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
	if now.Raw && file.area != (area{}) {
		raw = rawSize(size, file.size)
	}
	// Not in playback, and not until it is there. Then the loupe has the pixels of the canvas.
	loupe.own = C.loupe_raw(C.int(side), C.int(raw[0]), C.int(raw[1])) != 0
	var x, y, ownX, ownY [4]C.int
	for i, s := range []*[4]C.int{&x, &y} {
		a, b, c, d := loupeSpan(pixel[i], size[i], now.Times, wide)
		*s = [4]C.int{C.int(a), C.int(b), C.int(c), C.int(d)}
	}
	var acrossOwn, downOwn *C.int
	if loupe.own {
		for i, s := range []*[4]C.int{&ownX, &ownY} {
			a, b, c, d := file.span(i, pixel[i], size, raw, now.Times, wide)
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
	line := max(1, k)
	ring := func(out float32, color imgui.Vec4) {
		draw.AddRectV(imgui.NewVec2(from.X-out, from.Y-out), imgui.NewVec2(to.X+out, to.Y+out), imgui.ColorU32Vec4(color), round+out, line, 0)
	}
	ring(line, outlineDark)
	ring(0, textDim)
	placed(fmt.Sprint("loupe ", side), from, to)
	n := o.bar.loupe[side]
	drawTicket("loupe ticket", n, ticketPlace(from.X, from.Y, to.X-from.X, to.Y-from.Y, k, side == 1, true))
	if left := loupeValueTime - time.Since(time.Unix(0, loupe.turned.Load())); left > 0 {
		value := fmt.Sprintf("%dx", now.Times)
		px, py, half := (from.X+to.X-faceTitle.wide(value))/2, from.Y+25*k, faceTitle.wide(value)/2+9*k
		middle := (from.X + to.X) / 2
		upper, lower := imgui.NewVec2(middle-half, py-13*k), imgui.NewVec2(middle+half, py+13*k)
		box(draw, upper, lower, infoBack, infoLine, buttonRound)
		faceTitle.write(draw, px, py, textBright, value)
		placed("loupe value", upper, lower)
		o.settle = max(o.settle, 2) // It is taken away in the end.
	}
}

// ticketPlace is where the ticket of a version goes in a corner of its picture or of the loupe.
func ticketPlace(x, y, w, h, k float32, right, below bool) area {
	wide, high, edge := float32(ticketNormal*k), ticketHigh(ticketNormal), 12*k
	left, top := x+edge, y+edge
	if right {
		left = x + w - edge - wide
	}
	if below {
		top = y + h - edge - high
	}
	return area{float64(left), float64(top), float64(left + wide), float64(top + high)}
}

func drawTicket(name string, n int, at area) {
	to := ticket(imgui.BackgroundDrawList(), n, float32(at.x0), float32(at.y0), float32(at.x1-at.x0))
	placed(name, imgui.NewVec2(float32(at.x0), float32(at.y0)), to)
}

// frameHook receives each frame of the window: its size and pixels, the lowest line first.
// Internal GUI regression seam; nil in the executable.
var frameHook func(w, h int, rgba []byte)

// popoutHook does so for the panel's own window.
var popoutHook func(w, h int, rgba []byte)

func readFrame(hook func(w, h int, rgba []byte), w, h int) {
	if hook != nil {
		rgba := make([]byte, w*h*4)
		C.frame_read((*C.uchar)(unsafe.Pointer(&rgba[0])), C.int(w), C.int(h))
		hook(w, h, rgba)
	}
}
