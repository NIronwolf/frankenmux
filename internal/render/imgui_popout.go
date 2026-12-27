// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

// The panel in a window of its own: a plain second GLFW window with its own GL context and its
// own ImGui context, which share nothing with the main window. ImGui's own way, more viewports,
// does not work on Wayland (docs/spikes/imgui.md).
//
// The startup thread makes and destroys the window and gets its events. The render owner draws in
// it, because ImGui has one current context for the whole program. It does so after the picture,
// and only when something in the panel has changed. Neither thread waits for the other: the
// window is destroyed once the render owner has let go of it.

/*
#include "imgui_popout.h"
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
void overlay_make_main_current(void);
void overlay_dirty(void);
void *main_window(void);
*/
import "C"

import (
	"fmt"
	"math"
	"os"
	"sync"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"
)

type popEvent struct {
	kind, a, b, mods C.int
	x, y             float32
}

// popSeen is what the panel shows besides its own state.
type popSeen struct {
	sign   buildSign
	dialog bool
	fade   float32
}

var pop struct {
	sync.Mutex // For these, which both threads use. It is never held while something waits.
	want       bool
	window     unsafe.Pointer // Changed by the startup thread only.
	closing    bool           // The render owner should let go of the window,
	released   bool           // and has.
	place      panelPlace
	state      C.popout_state
	changed    bool
	events     []popEvent

	// Render owner only.
	o      overlay // Its bar, panel and drawing state; the rest is the main window's.
	ctx    *imgui.Context
	seen   popSeen
	failed bool
	last   float64 // When it was drawn,
	cost   float64 // and how long that takes, on average.
	frames int
}

// popoutShow opens or closes the window, a moment later.
func popoutShow(on bool) {
	pop.Lock()
	defer pop.Unlock()
	pop.want = on
}

// popoutRemember sets the size and place for the next time that it opens, and popoutPlace adds
// those that it has, or had last, to p.
func popoutRemember(p panelPlace) {
	pop.Lock()
	defer pop.Unlock()
	pop.place = p
	panelTo(p.Side)
	lightNow.Store(int32(p.light()))
}

// panelMoved puts the panel at a side of the film, and rememberLight keeps lightNow, for the next time too.
func panelMoved(side string) {
	pop.Lock()
	defer pop.Unlock()
	pop.place.Side = side
	panelTo(side)
}

func rememberLight(percent int) {
	pop.Lock()
	defer pop.Unlock()
	pop.place.Light = &percent
}

func popoutPlace(p panelPlace) panelPlace {
	pop.Lock()
	defer pop.Unlock()
	out := p.Out
	p = pop.place
	p.Out = out
	return p
}

// popoutPump runs on the startup thread, before it dispatches events.
func popoutPump() {
	pop.Lock()
	window, released, want, place := pop.window, pop.released, pop.want, pop.place
	pop.closing = window != nil && !want || pop.closing
	pop.Unlock()
	switch {
	case released:
		popoutDestroy()
	case window == nil && want:
		place = place.fit(panelDisplays())
		window = C.popout_open(C.int(place.Width), C.int(place.Height), glfwBool(place.Placed), C.int(place.X), C.int(place.Y))
		pop.Lock()
		pop.window, pop.want = window, window != nil
		pop.Unlock()
		if window == nil {
			fmt.Fprintln(os.Stderr, "the panel gets no window of its own")
			click(keyPutPanel)
			return
		}
		frankenmuxPopoutChanged()
	case window != nil && C.popout_asked_to_close(window) != 0:
		click(keyPutPanel)
	}
}

// panelDisplays are the displays, the main one first. There are none on Wayland, where a program
// cannot choose a place. Startup thread only.
func panelDisplays() []workArea {
	var areas [32]workArea
	var raw [4 * len(areas)]C.int
	var scales [len(areas)]C.float
	n := int(C.popout_displays(&raw[0], &scales[0], C.int(len(areas))))
	for i := range n {
		areas[i] = workArea{int(raw[4*i]), int(raw[4*i+1]), int(raw[4*i+2]), int(raw[4*i+3]), float64(scales[i])}
	}
	return areas[:n]
}

func popoutDestroy() {
	pop.Lock()
	window := pop.window
	pop.window, pop.closing, pop.released, pop.events = nil, false, false, nil
	pop.Unlock()
	if window != nil {
		C.popout_destroy(window)
	}
}

// popoutClose is the end of the main window. The render owner has ended.
func popoutClose() {
	popoutDestroy()
	pop.Lock()
	defer pop.Unlock()
	pop.want, pop.place, pop.failed = false, panelPlace{}, false
	panelTo("")
}

//export frankenmuxPopoutChanged
func frankenmuxPopoutChanged() {
	window := pop.window // Only this thread changes it.
	if window == nil {
		return // It is being made.
	}
	var s C.popout_state
	C.popout_read(window, &s) // Asks the X server, so without the lock: the render owner takes that all the time.
	pop.Lock()
	defer pop.Unlock()
	pop.state, pop.changed = s, true
	if s.plain == 0 || s.w == 0 || s.scale <= 0 {
		return
	}
	k := float64(s.fw) / float64(s.w) / float64(s.scale) // To 100% scaling, whatever the desktop counts in.
	pop.place.Width, pop.place.Height = int(math.Round(float64(s.w)*k)), int(math.Round(float64(s.h)*k))
	pop.place.Placed, pop.place.X, pop.place.Y = s.placed != 0, int(s.x), int(s.y)
}

//export frankenmuxPopoutEvent
func frankenmuxPopoutEvent(kind, a, b, mods C.int, x, y C.double) {
	pop.Lock()
	defer pop.Unlock()
	e := popEvent{kind, a, b, mods, float32(x), float32(y)}
	if n := len(pop.events); n > 0 && kind == C.pop_cursor && pop.events[n-1].kind == kind {
		pop.events[n-1] = e
	} else if n < inputCapacity { // More only while nothing is drawn.
		pop.events = append(pop.events, e)
	}
}

// popoutFrame draws the panel in its window if it has to. It runs on the render owner, each
// millisecond.
func popoutFrame() {
	now := float64(C.glfwGetTime())
	o := &pop.o
	if pop.ctx != nil {
		if seen := (popSeen{buildShown.list.sign, ov.dialogOpen(), ov.fade}); seen != pop.seen {
			pop.seen, o.fade, o.settle = seen, seen.fade, 4
		}
	}
	pop.Lock()
	window, s := pop.window, pop.state
	switch {
	case window == nil || pop.released:
		pop.Unlock()
		return
	case pop.closing:
		pop.Unlock()
		popoutRelease()
		return
	}
	if len(pop.events) > 0 || pop.changed {
		o.settle = max(o.settle, 4)
	}
	// While the film plays it gets most of the time, also on a slow GPU.
	if pop.failed || s.w == 0 || s.fw == 0 || s.fh == 0 || pop.ctx != nil && o.settle == 0 || now-pop.last < max(1./60, 3*pop.cost) {
		pop.Unlock()
		return
	}
	events := pop.events
	pop.events, pop.changed = nil, false
	pop.Unlock()

	if !ov.glReady && !ov.failed { // The main window's comes first: it stays the current one.
		ov.init()
	}
	first := pop.ctx == nil
	C.popout_begin(window, glfwBool(first))
	if ov.failed || first && !popoutInit() {
		pop.failed = true
		popoutBack()
		click(keyPutPanel)
		return
	}
	imgui.SetCurrentContext(pop.ctx)
	io := imgui.CurrentIO()
	unit := float32(s.fw) / float32(s.w)
	o.feed(io, events, unit)
	io.SetDeltaTime(overlayFrameDelta(now, pop.last))
	io.SetDisplaySize(imgui.NewVec2(float32(s.fw), float32(s.fh))) // In pixels, as the main window.
	io.SetMouseDragThreshold(6 * unit)
	pop.last = now
	gl3.NewFrame()
	imgui.NewFrame()
	o.placed, o.items, o.stepAt, o.hinted = nil, nil, nil, ""
	w, h, k := float32(s.fw), float32(s.fh), float32(s.scale)
	look.fonts, look.unit = o.fonts, unit
	if o.bar.browse || len(o.panel.rows) == 0 {
		o.buildAway(w, h, k)
	} else {
		all := place{0, 0, w, h}
		o.lights(barRect{}, all.units())
		if w > 2.1*h {
			o.buildPanel(all, true, 10, min(k, h/panelTopHigh))
		} else {
			o.buildPanel(all, false, 0, min(k, w/panelSideWide))
		}
	}
	if pop.seen.dialog { // As the main window is behind it.
		imgui.ForegroundDrawListViewportPtr().AddRectFilled(imgui.NewVec2(0, 0), io.DisplaySize(), imgui.ColorU32Vec4(veil))
	}
	imgui.Render()
	C.popout_clear(s.fw, s.fh, C.float(pageBack.X), C.float(pageBack.Y), C.float(pageBack.Z))
	gl3.RenderDrawData(imgui.CurrentDrawData())
	readFrame(popoutHook, int(s.fw), int(s.fh))
	C.popout_swap(window)
	o.settle = max(0, o.settle-1)
	popoutSays(o.hinted, o.pointer() != nil)
	popoutBack()
	pop.frames++
	pop.cost += (min(float64(C.glfwGetTime())-now, .05) - pop.cost) / 8 // One slow frame does not count for much.
}

// popoutSays gives the help line, in the main window, what is under the mouse in the panel's window.
func popoutSays(hint string, over bool) {
	if hint != ov.hintAway || over != ov.awayOver {
		ov.hintAway, ov.awayOver, ov.settle = hint, over, max(ov.settle, 4)
		C.overlay_dirty()
	}
}

// feed gives ImGui what the mouse did. While a dialog is open in the main window that comes first.
func (o *overlay) feed(io *imgui.IO, events []popEvent, unit float32) {
	away := func() {
		io.AddMousePosEvent(-math.MaxFloat32, -math.MaxFloat32)
		o.at.Store(nil)
	}
	if pop.seen.dialog {
		away()
	}
	for _, e := range events {
		if pop.seen.dialog && (e.kind != C.pop_button || e.b != 0) {
			continue
		}
		switch e.kind {
		case C.pop_cursor:
			io.AddMousePosEvent(e.x*unit, e.y*unit)
			o.at.Store(&[2]float64{float64(e.x), float64(e.y)})
		case C.pop_leave:
			away()
		case C.pop_scroll:
			io.AddMouseWheelEvent(e.x, e.y)
		case C.pop_button:
			if e.a != C.GLFW_MOUSE_BUTTON_LEFT {
				continue
			}
			if e.b != 0 {
				o.shifted.Store(e.mods&C.GLFW_MOD_SHIFT != 0)
				o.alted.Store(e.mods&C.GLFW_MOD_ALT != 0)
			}
			io.AddMouseButtonEvent(0, e.b != 0)
		}
	}
}

// popoutInit makes the window's ImGui context. The window's GL context is current.
func popoutInit() bool {
	ctx := imgui.CreateContext()
	imgui.SetCurrentContext(ctx)
	io := imgui.CurrentIO()
	io.SetConfigFlags(imgui.ConfigFlagsNoKeyboard)
	io.SetIniFilename("")
	if !gl3.InitV("#version 330") {
		fmt.Fprintln(os.Stderr, "the panel gets no window of its own: ImGui's OpenGL part did not start there")
		imgui.DestroyContextV(ctx)
		return false
	}
	pop.o.fonts = startLook()
	pop.ctx = ctx
	pop.seen = popSeen{buildShown.list.sign, ov.dialogOpen(), ov.fade}
	pop.o.window, pop.o.fade = true, ov.fade
	pop.o.bar = ov.bar
	pop.o.setPanel(ov.panel)
	return true
}

// popoutBack makes the main window's contexts the current ones again.
func popoutBack() {
	if ov.glReady {
		imgui.SetCurrentContext(ov.ctx)
	}
	C.overlay_make_main_current()
}

// popoutRelease has the render owner let go of the window.
func popoutRelease() {
	pop.Lock()
	window, released := pop.window, pop.released
	pop.Unlock()
	if window == nil || released {
		return
	}
	if pop.ctx != nil {
		C.popout_begin(window, 0)
		imgui.SetCurrentContext(pop.ctx)
		gl3.Shutdown()
		imgui.DestroyContextV(pop.ctx)
		pop.ctx = nil
		popoutBack()
	}
	pop.o, pop.failed, pop.cost = newOverlay(), false, 0
	pop.last = 0 // GLFW's clock starts again with the next main window.
	popoutSays("", false)
	pop.Lock()
	pop.released = true
	pop.Unlock()
}

// injectPanelMouse is injectMouse for the panel's window.
func injectPanelMouse(x, y float64, press bool, mods int) {
	onMain(func() {
		frankenmuxPopoutEvent(C.pop_cursor, 0, 0, 0, C.double(x), C.double(y))
		frankenmuxPopoutEvent(C.pop_button, C.GLFW_MOUSE_BUTTON_LEFT, glfwBool(press), C.int(mods), 0, 0)
	})
}

// buildAway is the panel's window, w x h, while no title is open.
func (o *overlay) buildAway(w, h, k float32) {
	k = setScale(k)
	defer o.beginArea("panel", place{0, 0, w, h})()
	draw := imgui.WindowDrawList()
	centered(draw, w/2, h/2-40*k, w-28*k, "No title is open", "Choose one in the main window.")
	wide := min(180*k, w-28*k)
	defer buttonsHigh(buttonHigh, 10)()
	o.put(barPutBack, (w-wide)/2, h/2+30*k, wide, "")
}

var barPutBack = barButton{label: "Put panel back", key: keyPutPanel, name: "Put panel back"}

// popoutStaysInFront, popoutFocused, mainMinimizes and popoutPointer are for GUI tests, on the startup thread.
func popoutStaysInFront() bool { return C.popout_stays_in_front() != 0 }

func popoutFocused() bool {
	return pop.window != nil && C.popout_attribute(pop.window, C.GLFW_FOCUSED) != 0
}

func mainMinimizes() (auto, gone bool) {
	w := unsafe.Pointer(C.main_window())
	return C.popout_attribute(w, C.GLFW_AUTO_ICONIFY) != 0, C.popout_attribute(w, C.GLFW_ICONIFIED) != 0
}

// maximizeMain is for GUI tests too.
func maximizeMain() { C.glfwMaximizeWindow((*C.GLFWwindow)(C.main_window())) }

func popoutPointer() (x, y float64, inside bool) {
	if pop.window == nil {
		return
	}
	var cx, cy C.double
	C.popout_pointer(pop.window, &cx, &cy)
	return float64(cx), float64(cy), C.popout_attribute(pop.window, C.GLFW_HOVERED) != 0
}
