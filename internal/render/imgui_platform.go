// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui

package render

/*
#include <stdbool.h>
#include <stdlib.h>
#include "imgui_platform.h"
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
void overlay_dirty(void);
void overlay_touch(void);
void film_move(double x, double y);
void film_button(int pressed);
*/
import "C"

import (
	"fmt"
	"math"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"
)

type viewportWindow struct {
	id       uintptr
	view     *imgui.Viewport // render owner only
	seen     *windowSnapshot // render owner only
	swapped  bool            // render owner only
	handle   unsafe.Pointer  // startup thread only
	applying bool            // startup thread only
	state    atomic.Pointer[windowSnapshot]
}

type windowSnapshot struct {
	handle         unsafe.Pointer
	geom           C.overlay_geometry
	moves, resizes uint64
}

type windowCommand struct {
	window                    *viewportWindow
	kind                      C.int
	x, y, width, height       C.int
	decorated, topmost, focus C.int
	value                     C.float
	title                     string
}

type overlayEvent struct {
	id               uintptr
	kind, a, b, mods C.int
	x, y             C.double
}

const inputCapacity = 512

var platform struct {
	// The mutex covers data transfer only. GLFW can call back synchronously
	// from window commands as well as from the Windows modal dispatch loop.
	sync.Mutex
	commands            []windowCommand
	events              [2][inputCapacity]overlayEvent
	eventBuffer         int
	eventCount, dropped int
	overflow            bool
	ready               atomic.Bool

	main                                *viewportWindow // lifetime is bracketed by render owner start/join
	shareAnchor                         unsafe.Pointer  // startup thread only
	supportsViewports                   bool
	pixels                              bool // ImGui works in pixels, not in units of the window. Render owner only.
	monitors                            []C.float
	startupWindows                      map[uintptr]*viewportWindow
	created, destroyed, failed          int
	renderWindows                       map[imgui.ID]*viewportWindow
	nextID                              uintptr
	lastFrame                           float64
	keyOwners                           map[imgui.Key]uintptr
	focused                             bool
	mouseWindow                         uintptr
	clipboard                           string  // As it was at the last Ctrl+V.
	clipboardText                       *C.char // The same, for ImGui; render owner only.
	secondarySwaps                      int
	secondarySwapTime, secondarySwapMax time.Duration
}

//export overlay_main_open
func overlay_main_open(handle unsafe.Pointer) {
	mode := overlayMode()
	if mode == "off" {
		return
	}
	platform.main = &viewportWindow{id: 1, handle: handle}
	platform.startupWindows = map[uintptr]*viewportWindow{1: platform.main}
	platform.supportsViewports = mode == "viewports" && C.overlay_viewports_supported() != 0
	if platform.supportsViewports {
		platform.monitors = make([]C.float, int(C.overlay_monitor_count())*10)
		for i := 0; i < len(platform.monitors)/10; i++ {
			C.overlay_monitor_bounds(C.int(i), &platform.monitors[i*10])
		}
	}
	if len(platform.monitors) != 0 {
		// window_open still owns the comparison context here. Create a shared
		// anchor before handing the comparison context to the render owner.
		platform.shareAnchor = C.overlay_create_window(0, handle, 0, 0, 1, 1, 0, 0, 0)
		platform.supportsViewports = platform.shareAnchor != nil
		if !platform.supportsViewports {
			fmt.Fprintln(os.Stderr, "imgui: share anchor creation failed")
		}
	}
	C.overlay_install_callbacks(handle, 1)
	platform.main.publish(false)
}

func (w *viewportWindow) publish(nativeChange bool) {
	var next windowSnapshot
	next.handle = w.handle
	C.overlay_geometry_read(w.handle, &next.geom)
	if prev := w.state.Load(); prev != nil {
		next.moves, next.resizes = prev.moves, prev.resizes
		if nativeChange && (next.geom.x != prev.geom.x || next.geom.y != prev.geom.y) {
			next.moves++
		}
		if nativeChange && (next.geom.width != prev.geom.width || next.geom.height != prev.geom.height) {
			next.resizes++
		}
		if next == *prev {
			return
		}
	}
	w.state.Store(&next)
	C.overlay_dirty()
}

//export frankenmuxOverlayGeometry
func frankenmuxOverlayGeometry(id C.uintptr_t) {
	if w := platform.startupWindows[uintptr(id)]; w != nil {
		w.publish(!w.applying)
	}
}

//export overlay_main_pump
func overlay_main_pump() {
	popoutPump()
	if !platform.ready.Load() {
		return
	}
	platform.Lock()
	commands := platform.commands
	platform.commands = nil
	platform.Unlock()
	for _, command := range commands {
		command.run()
	}
}

func (c windowCommand) run() {
	w := c.window
	switch c.kind {
	case C.ov_create:
		w.handle = C.overlay_create_window(C.uintptr_t(w.id), platform.shareAnchor,
			c.x, c.y, c.width, c.height, c.decorated, c.topmost, c.focus)
		if w.handle == nil {
			platform.failed++
			w.state.Store(&windowSnapshot{geom: C.overlay_geometry{closed: 1}})
			return
		}
		platform.created++
		platform.startupWindows[w.id] = w
		w.publish(false)
	case C.ov_destroy:
		destroyWindow(w)
	default:
		if w.handle == nil {
			return
		}
		var title *C.char
		if c.kind == C.ov_title || c.kind == C.ov_clipboard {
			title = C.CString(c.title)
		}
		x := C.double(c.x)
		if c.kind == C.ov_alpha {
			x = C.double(c.value)
		}
		w.applying = true
		C.overlay_window_command(w.handle, c.kind, x, C.double(c.y), title)
		w.applying = false
		C.free(unsafe.Pointer(title))
		w.publish(false)
	}
}

func destroyWindow(w *viewportWindow) {
	if w.handle != nil {
		delete(platform.startupWindows, w.id)
		C.overlay_destroy_window(w.handle)
		w.handle = nil
		platform.destroyed++
	}
}

//export overlay_main_close
func overlay_main_close() {
	popoutClose()
	if platform.main == nil {
		return
	}
	for id, w := range platform.startupWindows {
		if id != 1 {
			destroyWindow(w)
		}
	}
	if platform.shareAnchor != nil {
		C.overlay_destroy_window(platform.shareAnchor)
		platform.shareAnchor = nil
	}
	ov.closed()
	platform.commands = nil
	platform.eventCount, platform.dropped, platform.overflow = 0, 0, false
	platform.created, platform.destroyed, platform.failed = 0, 0, 0
	platform.main, platform.startupWindows, platform.monitors = nil, nil, nil
}

func postWindowCommand(command windowCommand) {
	platform.Lock()
	defer platform.Unlock()
	for i := len(platform.commands) - 1; i >= 0; i-- {
		old := platform.commands[i]
		if old.window != command.window {
			continue
		}
		if old.kind == C.ov_create && command.kind == C.ov_destroy {
			// Creation has not been taken by the startup thread yet.
			platform.commands = slices.Delete(platform.commands, i, i+1)
			return
		}
		if old.kind != C.ov_create && command.kind == C.ov_destroy {
			platform.commands = slices.Delete(platform.commands, i, i+1)
		} else if old.kind == command.kind {
			if command.kind == C.ov_focus_window {
				// Keep the latest focus request after other queued focus requests.
				platform.commands = slices.Delete(platform.commands, i, i+1)
				break
			}
			platform.commands[i] = command
			return
		}
	}
	platform.commands = append(platform.commands, command)
}

//export frankenmuxOverlayPlatform
func frankenmuxOverlayPlatform(ptr unsafe.Pointer, request C.int, x, y *C.float, title *C.char) C.bool {
	v := imgui.NewViewportFromC(ptr)
	w := platform.renderWindows[v.ID()]
	if request == C.ov_create {
		platform.nextID++
		w = &viewportWindow{id: platform.nextID, view: v}
		platform.renderWindows[v.ID()] = w
		v.SetPlatformHandle(w.id)
		pos, size, flags := v.Pos(), v.Size(), v.Flags()
		postWindowCommand(windowCommand{
			window: w, kind: request, x: C.int(pos.X), y: C.int(pos.Y),
			width: max(1, C.int(size.X)), height: max(1, C.int(size.Y)),
			decorated: glfwBool(flags&imgui.ViewportFlagsNoDecoration == 0),
			topmost:   glfwBool(flags&imgui.ViewportFlagsTopMost != 0),
			focus:     glfwBool(flags&imgui.ViewportFlagsNoFocusOnAppearing == 0),
		})
		return false
	}
	if w == nil {
		return false
	}
	if request == C.ov_destroy {
		if w.id != 1 {
			releaseOverlayKeys(imgui.CurrentIO(), w.id)
			postWindowCommand(windowCommand{window: w, kind: request})
		}
		delete(platform.renderWindows, v.ID())
		v.SetPlatformHandle(0)
		return false
	}

	// Getters use a single snapshot for the frame. A pending or failed window
	// has no native geometry yet, so use ImGui's desired geometry.
	switch request {
	case C.ov_scale, C.ov_get_pos, C.ov_get_size:
		setViewportVector(v, w.seen, request, x, y)
	case C.ov_focused:
		return C.bool(w.seen != nil && w.seen.geom.focused != 0)
	case C.ov_minimized:
		return C.bool(w.seen != nil && w.seen.geom.minimized != 0)
	case C.ov_dpi:
		*x = 1
		if w.seen != nil && w.seen.geom.scale > 0 {
			*x = w.seen.geom.scale
		}
	default:
		command := windowCommand{window: w, kind: request}
		if x != nil {
			command.x, command.value = C.int(*x), *x
		}
		if y != nil {
			command.y = C.int(*y)
		}
		if title != nil {
			command.title = C.GoString(title)
		}
		postWindowCommand(command)
	}
	return false
}

func setViewportVector(v *imgui.Viewport, snapshot *windowSnapshot, request C.int, x, y *C.float) {
	switch request {
	case C.ov_get_pos:
		pos := v.Pos()
		*x, *y = C.float(pos.X), C.float(pos.Y)
		if snapshot != nil && snapshot.handle != nil {
			*x, *y = C.float(snapshot.geom.x), C.float(snapshot.geom.y)
		}
	case C.ov_get_size:
		size := v.Size()
		*x, *y = C.float(size.X), C.float(size.Y)
		if snapshot != nil && snapshot.handle != nil {
			*x, *y = C.float(snapshot.geom.width), C.float(snapshot.geom.height)
		}
	case C.ov_scale:
		*x, *y = 1, 1
		if snapshot != nil && snapshot.geom.width > 0 && snapshot.geom.height > 0 {
			*x = C.float(snapshot.geom.fb_width) / C.float(snapshot.geom.width)
			*y = C.float(snapshot.geom.fb_height) / C.float(snapshot.geom.height)
		}
	}
}

func glfwBool(value bool) C.int {
	if value {
		return 1
	}
	return 0
}

//export frankenmuxOverlayEvent
func frankenmuxOverlayEvent(id C.uintptr_t, kind, a, b, mods C.int, x, y C.double) {
	if kind == C.ov_cursor {
		if w := platform.startupWindows[uintptr(id)]; w != nil {
			if snapshot := w.state.Load(); snapshot != nil {
				a, b = snapshot.geom.x, snapshot.geom.y
			}
		}
	}
	event := overlayEvent{uintptr(id), kind, a, b, mods, x, y}
	want := platform.ready.Load() && overlayWants(event)
	if id == 1 { // The film takes what is not on the layer.
		switch {
		case kind == C.ov_cursor:
			C.film_move(x, y)
		case kind == C.ov_button && a == C.GLFW_MOUSE_BUTTON_LEFT:
			C.film_button(glfwBool(b == C.GLFW_PRESS))
		}
	}
	if !want {
		return
	}
	platform.Lock()
	events := &platform.events[platform.eventBuffer]
	count := platform.eventCount
	if count > 0 && events[count-1].id == event.id && events[count-1].kind == kind {
		switch kind {
		case C.ov_scroll:
			event.x += events[count-1].x
			event.y += events[count-1].y
			fallthrough
		case C.ov_cursor:
			events[count-1] = event
			platform.Unlock()
			C.overlay_touch()
			return
		}
	}
	if count == len(events) {
		// A dropped release could leave input stuck. Discard the stale batch
		// and reset ImGui input on the next drain.
		platform.dropped += count
		platform.overflow = true
		count = 0
	}
	events[count] = event
	platform.eventCount = count + 1
	platform.Unlock()
	C.overlay_touch()
}

// The clipboard belongs to the window thread and ImGui to the render owner, which must not
// wait for it. So the window thread reads it at the key that pastes, and writes it later.

//export frankenmuxClipboard
func frankenmuxClipboard(text *C.char) {
	platform.Lock()
	defer platform.Unlock()
	platform.clipboard = C.GoString(text)
}

//export frankenmuxClipboardText
func frankenmuxClipboardText() *C.char {
	platform.Lock()
	defer platform.Unlock()
	C.free(unsafe.Pointer(platform.clipboardText))
	platform.clipboardText = C.CString(platform.clipboard)
	return platform.clipboardText
}

//export frankenmuxCopy
func frankenmuxCopy(text *C.char) {
	postWindowCommand(windowCommand{window: platform.main, kind: C.ov_clipboard, title: C.GoString(text)})
}

func startOverlayPlatform(viewports bool) {
	C.overlay_clipboard_install()
	main := platform.main
	main.view = imgui.MainViewport()
	main.view.SetPlatformHandle(1)
	platform.renderWindows = map[imgui.ID]*viewportWindow{main.view.ID(): main}
	platform.nextID = 1
	platform.lastFrame = float64(C.glfwGetTime())
	platform.keyOwners = make(map[imgui.Key]uintptr)
	if viewports {
		C.overlay_platform_install()
		C.overlay_platform_monitors(&platform.monitors[0], C.int(len(platform.monitors)/10))
		imgui.CurrentIO().SetBackendFlags(imgui.CurrentIO().BackendFlags() | imgui.BackendFlagsPlatformHasViewports)
	}
	platform.ready.Store(true)
}

func overlayPlatformFrame(io *imgui.IO, width, height int, viewports bool) float32 {
	focused := false
	for _, w := range platform.renderWindows {
		prev := w.seen
		w.seen = w.state.Load()
		if w.seen == nil {
			continue
		}
		focused = focused || w.seen.geom.focused != 0
		if prev != nil && w.id != 1 {
			if w.seen.moves != prev.moves {
				w.view.SetPlatformRequestMove(true)
			}
			if w.seen.resizes != prev.resizes {
				w.view.SetPlatformRequestResize(true)
			}
		}
		if w.id != 1 && w.seen.geom.closed != 0 && (prev == nil || prev.geom.closed == 0) {
			w.view.SetPlatformRequestClose(true)
		}
	}
	platform.Lock()
	events := platform.events[platform.eventBuffer][:platform.eventCount]
	platform.eventBuffer ^= 1
	overflow := platform.overflow
	platform.eventCount, platform.overflow = 0, false
	platform.Unlock()
	if overflow {
		io.ClearEventsQueue()
		io.ClearInputKeys()
		io.ClearInputMouse()
		clear(platform.keyOwners)
		platform.mouseWindow = 0
	}
	if focused != platform.focused {
		io.AddFocusEvent(focused)
		if !focused {
			clear(platform.keyOwners)
		}
		platform.focused = focused
	}
	g := platform.main.seen.geom
	width, height = max(1, width), max(1, height)
	w, h := max(1, g.width), max(1, g.height)
	unit := float32(1)
	if platform.pixels {
		unit = float32(width) / float32(w)
	}
	for _, event := range events {
		if event.id != 1 && !overlayWindowAlive(event.id) {
			continue
		}
		event.x, event.y = event.pixels(unit)
		event.apply(io, viewports)
	}
	now := float64(C.glfwGetTime())
	io.SetDeltaTime(overlayFrameDelta(now, platform.lastFrame))
	platform.lastFrame = now
	if platform.pixels {
		w, h = C.int(width), C.int(height)
	}
	io.SetDisplaySize(imgui.NewVec2(float32(w), float32(h)))
	io.SetDisplayFramebufferScale(imgui.NewVec2(float32(width)/float32(w), float32(height)/float32(h)))
	return float32(g.scale)
}

// ImGui requires a positive delta even when two frames sample the same clock tick.
func overlayFrameDelta(now, previous float64) float32 {
	return float32(max(now-previous, 1e-6))
}

func overlayWindowAlive(id uintptr) bool {
	for _, w := range platform.renderWindows {
		if w.id == id {
			return true
		}
	}
	return false
}

// pixels is where the mouse is in pixels, of which a unit of the window has so many.
func (e overlayEvent) pixels(unit float32) (x, y C.double) {
	if e.kind != C.ov_cursor {
		return e.x, e.y
	}
	return e.x * C.double(unit), e.y * C.double(unit)
}

func (e overlayEvent) apply(io *imgui.IO, viewports bool) {
	if e.kind == C.ov_key || e.kind == C.ov_button {
		io.AddKeyEvent(imgui.ModCtrl, e.mods&C.GLFW_MOD_CONTROL != 0)
		io.AddKeyEvent(imgui.ModShift, e.mods&C.GLFW_MOD_SHIFT != 0)
		io.AddKeyEvent(imgui.ModAlt, e.mods&C.GLFW_MOD_ALT != 0)
		io.AddKeyEvent(imgui.ModSuper, e.mods&C.GLFW_MOD_SUPER != 0)
	}
	switch e.kind {
	case C.ov_key:
		if key := imguiKey(e.a); key != imgui.KeyNone {
			down := e.b == C.GLFW_PRESS
			if down {
				platform.keyOwners[key] = e.id
			} else if owner := platform.keyOwners[key]; owner != 0 && owner != e.id {
				return
			} else {
				delete(platform.keyOwners, key)
			}
			io.AddKeyEvent(key, down)
		}
	case C.ov_button:
		if e.a < 5 {
			io.AddMouseButtonEvent(int32(e.a), e.b == C.GLFW_PRESS)
		}
	case C.ov_char:
		io.AddInputCharacter(uint32(e.a))
	case C.ov_cursor:
		x, y := float32(e.x), float32(e.y)
		if viewports {
			x, y = x+float32(e.a), y+float32(e.b)
		}
		io.AddMousePosEvent(x, y)
		platform.mouseWindow = e.id
	case C.ov_leave:
		if platform.mouseWindow == e.id {
			io.AddMousePosEvent(-math.MaxFloat32, -math.MaxFloat32)
			platform.mouseWindow = 0
		}
	case C.ov_scroll:
		io.AddMouseWheelEvent(float32(e.x), float32(e.y))
	}
}

func releaseOverlayKeys(io *imgui.IO, id uintptr) {
	for key, owner := range platform.keyOwners {
		if owner == id {
			io.AddKeyEvent(key, false)
			delete(platform.keyOwners, key)
		}
	}
	// Synthesize the modifier state too, preserving keys held in other windows.
	io.AddKeyEvent(imgui.ModCtrl, platform.keyOwners[imgui.KeyLeftCtrl] != 0 || platform.keyOwners[imgui.KeyRightCtrl] != 0)
	io.AddKeyEvent(imgui.ModShift, platform.keyOwners[imgui.KeyLeftShift] != 0 || platform.keyOwners[imgui.KeyRightShift] != 0)
	io.AddKeyEvent(imgui.ModAlt, platform.keyOwners[imgui.KeyLeftAlt] != 0 || platform.keyOwners[imgui.KeyRightAlt] != 0)
	io.AddKeyEvent(imgui.ModSuper, platform.keyOwners[imgui.KeyLeftSuper] != 0 || platform.keyOwners[imgui.KeyRightSuper] != 0)
}

func imguiKey(key C.int) imgui.Key {
	switch {
	case key >= C.GLFW_KEY_A && key <= C.GLFW_KEY_Z:
		return imgui.KeyA + imgui.Key(key-C.GLFW_KEY_A)
	case key >= C.GLFW_KEY_0 && key <= C.GLFW_KEY_9:
		return imgui.Key0 + imgui.Key(key-C.GLFW_KEY_0)
	case key >= C.GLFW_KEY_F1 && key <= C.GLFW_KEY_F24:
		return imgui.KeyF1 + imgui.Key(key-C.GLFW_KEY_F1)
	case key >= C.GLFW_KEY_KP_0 && key <= C.GLFW_KEY_KP_EQUAL:
		return imgui.KeyKeypad0 + imgui.Key(key-C.GLFW_KEY_KP_0)
	}
	return glfwKeys[key]
}

var glfwKeys = map[C.int]imgui.Key{
	C.GLFW_KEY_TAB: imgui.KeyTab, C.GLFW_KEY_LEFT: imgui.KeyLeftArrow,
	C.GLFW_KEY_RIGHT: imgui.KeyRightArrow, C.GLFW_KEY_UP: imgui.KeyUpArrow,
	C.GLFW_KEY_DOWN: imgui.KeyDownArrow, C.GLFW_KEY_PAGE_UP: imgui.KeyPageUp,
	C.GLFW_KEY_PAGE_DOWN: imgui.KeyPageDown, C.GLFW_KEY_HOME: imgui.KeyHome,
	C.GLFW_KEY_END: imgui.KeyEnd, C.GLFW_KEY_INSERT: imgui.KeyInsert,
	C.GLFW_KEY_DELETE: imgui.KeyDelete, C.GLFW_KEY_BACKSPACE: imgui.KeyBackspace,
	C.GLFW_KEY_SPACE: imgui.KeySpace, C.GLFW_KEY_ENTER: imgui.KeyEnter,
	C.GLFW_KEY_ESCAPE: imgui.KeyEscape, C.GLFW_KEY_APOSTROPHE: imgui.KeyApostrophe,
	C.GLFW_KEY_COMMA: imgui.KeyComma, C.GLFW_KEY_MINUS: imgui.KeyMinus,
	C.GLFW_KEY_PERIOD: imgui.KeyPeriod, C.GLFW_KEY_SLASH: imgui.KeySlash,
	C.GLFW_KEY_SEMICOLON: imgui.KeySemicolon, C.GLFW_KEY_EQUAL: imgui.KeyEqual,
	C.GLFW_KEY_LEFT_BRACKET: imgui.KeyLeftBracket, C.GLFW_KEY_BACKSLASH: imgui.KeyBackslash,
	C.GLFW_KEY_RIGHT_BRACKET: imgui.KeyRightBracket, C.GLFW_KEY_GRAVE_ACCENT: imgui.KeyGraveAccent,
	C.GLFW_KEY_CAPS_LOCK: imgui.KeyCapsLock, C.GLFW_KEY_SCROLL_LOCK: imgui.KeyScrollLock,
	C.GLFW_KEY_NUM_LOCK: imgui.KeyNumLock, C.GLFW_KEY_PRINT_SCREEN: imgui.KeyPrintScreen,
	C.GLFW_KEY_PAUSE: imgui.KeyPause, C.GLFW_KEY_LEFT_SHIFT: imgui.KeyLeftShift,
	C.GLFW_KEY_LEFT_CONTROL: imgui.KeyLeftCtrl, C.GLFW_KEY_LEFT_ALT: imgui.KeyLeftAlt,
	C.GLFW_KEY_LEFT_SUPER: imgui.KeyLeftSuper, C.GLFW_KEY_RIGHT_SHIFT: imgui.KeyRightShift,
	C.GLFW_KEY_RIGHT_CONTROL: imgui.KeyRightCtrl, C.GLFW_KEY_RIGHT_ALT: imgui.KeyRightAlt,
	C.GLFW_KEY_RIGHT_SUPER: imgui.KeyRightSuper, C.GLFW_KEY_MENU: imgui.KeyMenu,
}

func drawSecondaryWindows() {
	for _, w := range platform.renderWindows {
		s := w.seen
		if w.id == 1 || s == nil || s.handle == nil || s.geom.minimized != 0 || s.geom.closed != 0 {
			continue
		}
		data := w.view.DrawData()
		if data == nil || data.CData == nil || !data.Valid() {
			continue
		}
		if C.overlay_begin_secondary(s.handle, glfwBool(!w.swapped)) == 0 {
			continue
		}
		gl3.RenderDrawData(data)
		start := time.Now()
		C.overlay_swap_secondary(s.handle)
		elapsed := time.Since(start)
		platform.secondarySwaps++
		platform.secondarySwapTime += elapsed
		platform.secondarySwapMax = max(platform.secondarySwapMax, elapsed)
		w.swapped = true
	}
	C.overlay_make_main_current()
}
