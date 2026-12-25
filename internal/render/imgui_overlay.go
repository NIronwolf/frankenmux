// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

// The buttons in the window, drawn with Dear ImGui in the player's own GL context just
// before the swap (ADR 0002, item 7). So far they are those of manual sync mode.
//
// The player must not notice the layer. ImGui gets no keys at all, and of the mouse
// only what happens on a button group: everything else is the player's, as without it.
// With nothing to show no ImGui code runs, and a shown button is only drawn again when
// the picture is, or when the pointer is on it.

/*
#cgo CFLAGS: -DFRANKENMUX_IMGUI
#include "native.h"
#include "imgui_platform.h"
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
*/
import "C"

import (
	"fmt"
	"math"
	"os"
	"slices"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"
)

const barBuilt = true

// Sizes at 100% display scaling.
const (
	barFont      = 18
	barSidesWide = 520  // The two pairs of step buttons next to each other.
	barRowWide   = 1200 // Those and the middle group.
	barRates     = 340  // Added to both by the rate buttons in the same row.
	barLine      = 44   // The height of one more row of buttons.
)

// barRect is a button group's place in window coordinates.
type barRect struct{ x0, y0, x1, y1 float64 }

func (r barRect) has(x, y float64) bool { return x >= r.x0 && x < r.x1 && y >= r.y0 && y < r.y1 }

type overlay struct {
	// Render owner only.
	bar     barState
	glReady bool
	failed  bool
	hidden  bool // The last frame had nothing to show.
	settle  int  // Frames still to draw, for layout and hover to come to rest.
	placed  []barRect

	groups  atomic.Pointer[[]barRect] // Where the groups are; nil when nothing is shown.
	input   atomic.Bool               // Events came in since the last frame.
	shifted atomic.Bool               // Shift was down at the last press.

	// Startup thread only.
	x, y            float64
	inside, pressed bool
}

var ov overlay

func overlayMode() string { return "" }

func (o *overlay) closed() { ov = overlay{} }

// showBar sets what the next frame shows. It runs on the render owner.
func showBar(b barState) {
	if b == ov.bar {
		return
	}
	ov.bar, ov.settle = b, 4
	C.overlay_dirty()
}

// overlayWants decides on the startup thread whether an event is ImGui's. A press on a
// group belongs to it until the release, so the split does not follow that drag; a drag
// of the split goes on across a group.
func overlayWants(e overlayEvent) bool {
	o := &ov
	want := false
	switch e.kind {
	case C.ov_cursor:
		o.x, o.y = float64(e.x), float64(e.y)
		was := o.inside
		o.inside = o.hit(o.x, o.y)
		want = o.inside || was || o.pressed
	case C.ov_leave:
		want = o.inside
		o.inside = false
	case C.ov_button:
		switch {
		case e.a != C.GLFW_MOUSE_BUTTON_LEFT:
		case e.b == C.GLFW_PRESS:
			want = o.hit(o.x, o.y)
			if want {
				o.shifted.Store(e.mods&C.GLFW_MOD_SHIFT != 0)
				o.pressed = true
				C.overlay_grab(1)
			}
		default:
			want = o.pressed
			o.pressed = false
			C.overlay_grab(0)
		}
	}
	if want {
		o.input.Store(true)
	}
	return want
}

func (o *overlay) hit(x, y float64) bool {
	groups := o.groups.Load()
	return groups != nil && slices.ContainsFunc(*groups, func(r barRect) bool { return r.has(x, y) })
}

func (o *overlay) init() {
	imgui.CreateContext()
	io := imgui.CurrentIO()
	io.SetConfigFlags(imgui.ConfigFlagsNoKeyboard)
	io.SetIniFilename("")
	io.Fonts().AddFontDefaultVector()
	if !gl3.InitV("#version 330") {
		fmt.Fprintln(os.Stderr, "buttons unavailable: ImGui's OpenGL part did not start; the keys still work")
		imgui.DestroyContext()
		o.failed = true
		return
	}
	imgui.StyleColorsDark()
	imgui.CurrentStyle().SetFontSizeBase(barFont)
	startOverlayPlatform(false)
	o.glReady = true
}

// frankenmuxOverlayFrame draws the layer. The window is w x h framebuffer pixels, with
// the picture's upper left corner at px, py.
//
//export frankenmuxOverlayFrame
func frankenmuxOverlayFrame(w, h, px, py, pw, ph C.int) {
	o := &ov
	if o.failed || !o.bar.manual && !o.bar.offer {
		o.groups.Store(nil)
		o.hidden = true
		C.overlay_want(0)
		return
	}
	if !o.glReady {
		if o.init(); o.failed {
			return
		}
	}
	io := imgui.CurrentIO()
	if o.input.Swap(false) {
		o.settle = 4
	}
	if o.hidden { // The pointer has moved unseen since.
		o.hidden = false
		io.AddMousePosEvent(-math.MaxFloat32, -math.MaxFloat32)
	}
	scale := overlayPlatformFrame(io, int(w), int(h), false)
	gl3.NewFrame()
	imgui.NewFrame()
	// Window units are pixels on Windows and X11, and scaled already on Wayland.
	unit := io.DisplayFramebufferScale().X
	o.build(float32(px)/unit, float32(py)/unit, float32(pw)/unit, float32(ph)/unit, io.DisplaySize(), scale/unit)
	imgui.Render()
	gl3.RenderDrawData(imgui.CurrentDrawData())
	o.settle = max(0, o.settle-1)
	C.overlay_want(C.int(min(1, o.settle)))
}

// build places the button groups. k is the size of things against 100%.
func (o *overlay) build(x, y, w, h float32, window imgui.Vec2, k float32) {
	if k <= 0 {
		k = 1
	}
	if o.bar.manual {
		k = min(k, w/barSidesWide) // A small window gets small buttons.
	}
	imgui.CurrentStyle().SetFontScaleDpi(k)
	pad := imgui.NewVec2(10*k, 6*k)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, pad)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, pad)
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, pad)
	defer imgui.PopStyleVarV(3)
	o.placed = nil
	defer func() { placed := o.placed; o.groups.Store(&placed) }()
	if !o.bar.manual {
		// In the strip, out of the picture's way, on its last lines, which are short.
		o.group("offer", window.X, window.Y, 1, 1, barOffer)
		return
	}
	bottom := y + h - 16*k
	row, rates, below := float32(barRowWide), o.bar.rates[0] > 0, false
	if rates {
		if below = w < (barSidesWide+barRates)*k; !below {
			row += barRates * 2 // The middle must clear both.
		}
	}
	for i, steps := range barSides {
		buttons := steps[:]
		if rates {
			b := rateButton(i, o.bar.rates)
			b.below, b.on = below, o.bar.pace == paceLeft+pace(i)
			buttons = append(slices.Clone(buttons), b)
		}
		o.group([]string{"left", "right"}[i], x+w*(.25+.5*float32(i)), bottom, .5, 1, buttons...)
	}
	if w < row*k {
		bottom -= 64 * k
		if below {
			bottom -= barLine * k
		}
	}
	o.group("middle", x+w/2, bottom, .5, 1, barMiddle[:]...)
}

// group is a row of buttons at x, y, which is the point ax, ay of it (0 to 1 each way).
func (o *overlay) group(name string, x, y, ax, ay float32, buttons ...barButton) {
	imgui.SetNextWindowPosV(imgui.NewVec2(x, y), imgui.CondAlways, imgui.NewVec2(ax, ay))
	imgui.SetNextWindowBgAlpha(1)
	imgui.BeginV(name, nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoMove|
		imgui.WindowFlagsNoSavedSettings|imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	if name == "middle" {
		lines := []string{o.bar.moved}
		if o.bar.rates[0] > 0 {
			lines = append(lines, paceText(o.bar.pace, o.bar.rates))
		}
		for _, line := range lines {
			free := imgui.ContentRegionAvail().X - imgui.CalcTextSize(line).X
			imgui.SetCursorPosX(imgui.CursorPosX() + max(0, free/2))
			imgui.TextUnformatted(line)
		}
	}
	for i, b := range buttons {
		if i > 0 && !b.below {
			imgui.SameLine()
		}
		if b.on { // Dark on amber, against white on blue.
			amber := imgui.NewVec4(1, .75, .2, 1)
			imgui.PushStyleColorVec4(imgui.ColButton, amber)
			imgui.PushStyleColorVec4(imgui.ColButtonHovered, amber)
			imgui.PushStyleColorVec4(imgui.ColText, imgui.NewVec4(0, 0, 0, 1))
		}
		pressed := imgui.Button(b.label)
		if b.on {
			imgui.PopStyleColorV(3)
		}
		if pressed {
			event := b.key
			if _, _, step := manualStep(b.key); step && o.shifted.Load() {
				event |= 0x10000
			}
			select {
			case buttonKeys <- event:
			default:
			}
		}
	}
	p, s := imgui.WindowPos(), imgui.WindowSize()
	o.placed = append(o.placed, barRect{float64(p.X), float64(p.Y), float64(p.X + s.X), float64(p.Y + s.Y)})
	imgui.End()
}

// injectMouse puts the pointer at x, y and presses or releases the left button there,
// through the entry of real events. For GUI tests, like injectKey.
func injectMouse(x, y float64, press bool, mods int) {
	onMain(func() {
		frankenmuxOverlayEvent(1, C.ov_cursor, 0, 0, 0, C.double(x), C.double(y))
		frankenmuxOverlayEvent(1, C.ov_button, C.GLFW_MOUSE_BUTTON_LEFT, glfwBool(press), C.int(mods), 0, 0)
	})
}

//export frankenmuxOverlayShutdown
func frankenmuxOverlayShutdown() {
	platform.ready.Store(false)
	if !ov.glReady {
		return
	}
	gl3.Shutdown()
	imgui.DestroyContext()
	platform.renderWindows, platform.keyOwners = nil, nil
	platform.focused, platform.mouseWindow = false, 0
	ov.glReady = false
}
