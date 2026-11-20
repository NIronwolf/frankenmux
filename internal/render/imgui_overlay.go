// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui

package render

// Dear ImGui widget-layer spike (#51, docs/spikes/imgui.md). Findings, not product
// code: it exists only under -tags imgui and nothing here ships. It drives
// imgui_impl_glfw and imgui_impl_opengl3 (from cimgui-go) against the C-side GLFW
// window and context in native.c; the frame is built on the render owner, right
// before the swap.

/*
#cgo CFLAGS: -DFRANKENMUX_IMGUI
#include <stdlib.h>
#include "native.h"
int overlay_screenshot(const char *path, int w, int h);
void overlay_make_main_current(void);
void *overlay_context_save(void);
void overlay_context_restore(void *);
*/
import "C"

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
	glfwimpl "github.com/AllenDang/cimgui-go/impl/glfw"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"
)

// Spike configuration, from the environment so a run needs no new flags:
//
//	FRANKENMUX_IMGUI_MODE      off | panel | dock | viewports   (default panel)
//	FRANKENMUX_IMGUI_PLATFORM  x11 | wayland                    (read in native.c)
//	FRANKENMUX_IMGUI_ANIMATE   1 = request a UI frame every ~16 ms (worst case)
//	FRANKENMUX_IMGUI_FONT      TTF path, for non-Latin text
//	FRANKENMUX_IMGUI_SHOT      directory; writes shot-<frame>.ppm at the frames in _SHOT_AT
//	FRANKENMUX_IMGUI_SHOT_AT   comma list of overlay frame numbers
//	FRANKENMUX_IMGUI_DETACH    1 = open the Queue panel outside the main window at frame 30
type overlay struct {
	inited     bool
	mode       string
	frame      int
	idle       int
	animate    bool
	shotDir    string
	shotAt     map[int]bool
	detach     bool
	text       string
	checked    bool
	slider     float32
	combo      int32
	scheme     atomic.Int32 // 0 no preference, 1 dark, 2 light (freedesktop color-scheme)
	appliedFor int32
	lastLog    time.Time
	logNow     bool
	lastText   string
	lastSig    string
	fontLoaded string
	glfwScale  float32
}

var ov overlay

// cimgui-go v1.6.1 dereferences a nil *WindowClass in DockSpaceOverViewportV
// (typedefs.go Handle), so pass a real, zeroed one instead of nil.
var dockClass *imgui.WindowClass

func overlayWindow() *glfwimpl.GLFWwindow {
	return glfwimpl.NewGLFWwindowFromC(unsafe.Pointer(C.native_window()))
}

// init runs once per process. There is no shutdown: reopening a comparison in the same
// process would keep backend pointers to the destroyed GLFW window and leave the theme
// goroutine running. The spike supports one comparison per process.
func (o *overlay) init() {
	o.inited = true
	o.mode = os.Getenv("FRANKENMUX_IMGUI_MODE")
	if o.mode == "" {
		o.mode = "panel"
	}
	o.animate = os.Getenv("FRANKENMUX_IMGUI_ANIMATE") == "1"
	o.detach = os.Getenv("FRANKENMUX_IMGUI_DETACH") == "1"
	o.shotDir = os.Getenv("FRANKENMUX_IMGUI_SHOT")
	o.shotAt = map[int]bool{}
	for _, f := range strings.Split(os.Getenv("FRANKENMUX_IMGUI_SHOT_AT"), ",") {
		var n int
		if _, err := fmt.Sscanf(f, "%d", &n); err == nil {
			o.shotAt[n] = true
		}
	}
	o.text = "/media/música/日本語/ünï.mkv"
	if o.mode == "off" {
		return
	}
	imgui.CreateContext()
	dockClass = imgui.NewWindowClass()
	io := imgui.CurrentIO()
	flags := imgui.ConfigFlagsNavEnableKeyboard
	if o.mode == "dock" || o.mode == "viewports" {
		flags |= imgui.ConfigFlagsDockingEnable
	}
	if o.mode == "viewports" {
		flags |= imgui.ConfigFlagsViewportsEnable
	}
	io.SetConfigFlags(flags)
	io.SetIniFilename("") // no imgui.ini in the working directory during the spike
	if f := os.Getenv("FRANKENMUX_IMGUI_FONT"); f != "" {
		io.Fonts().AddFontFromFileTTF(f)
		o.fontLoaded = f
	}
	win := overlayWindow()
	if !glfwimpl.InitForOpenGL(win, true) {
		fmt.Fprintln(os.Stderr, "imgui: imgui_impl_glfw init failed")
		o.mode = "off"
		return
	}
	if !gl3.InitV("#version 330") {
		fmt.Fprintln(os.Stderr, "imgui: imgui_impl_opengl3 init failed")
		o.mode = "off"
		return
	}
	o.glfwScale = glfwimpl.ContentScaleForWindow(win)
	fmt.Fprintf(os.Stderr, "imgui: version=%s mode=%s platform=%q backend_flags=%d config_flags=%d content_scale=%.2f fb_scale=%v\n",
		imgui.Version(), o.mode, io.BackendPlatformName(), io.BackendFlags(), io.ConfigFlags(), o.glfwScale, io.DisplayFramebufferScale())
	if io.BackendFlags()&imgui.BackendFlagsPlatformHasViewports == 0 && o.mode == "viewports" {
		fmt.Fprintln(os.Stderr, "imgui: backend did not advertise PlatformHasViewports; detached panels are unavailable on this platform")
	}
	go o.watchScheme()
}

// watchScheme polls the freedesktop appearance setting. GLFW and ImGui report no
// system theme, so the application has to ask the portal (Linux); Windows reads
// AppsUseLightTheme from the registry. A product build would use a D-Bus library and
// the SettingChanged signal instead of polling an external tool.
func (o *overlay) watchScheme() {
	if runtime.GOOS != "linux" {
		// No Windows adapter exists in this prototype (AppsUseLightTheme is never
		// read), so follow-system behavior cannot be exercised there.
		fmt.Fprintln(os.Stderr, "imgui: no system theme adapter for "+runtime.GOOS)
		return
	}
	for {
		out, err := exec.Command("busctl", "--user", "call", "org.freedesktop.portal.Desktop",
			"/org/freedesktop/portal/desktop", "org.freedesktop.portal.Settings", "ReadOne", "ss",
			"org.freedesktop.appearance", "color-scheme").Output()
		if err == nil {
			f := strings.Fields(string(out))
			if len(f) >= 3 {
				switch f[len(f)-1] {
				case "1":
					o.scheme.Store(1)
				case "2":
					o.scheme.Store(2)
				default:
					o.scheme.Store(0)
				}
			}
		}
		time.Sleep(time.Second)
	}
}

func (o *overlay) applyTheme() {
	s := o.scheme.Load()
	if s == o.appliedFor && o.frame > 1 {
		return
	}
	o.appliedFor = s
	if s == 2 {
		imgui.StyleColorsLight()
	} else {
		imgui.StyleColorsDark()
	}
	st := imgui.CurrentStyle()
	if o.mode == "viewports" {
		st.SetWindowRounding(0)
		c := st.Colors()
		c[imgui.ColWindowBg].W = 1
		st.SetColors(&c)
	}
}

//export frankenmuxOverlayFrame
func frankenmuxOverlayFrame(w, h C.int) {
	o := &ov
	if !o.inited {
		o.init()
	}
	if o.mode == "off" {
		return
	}
	o.frame++
	io := imgui.CurrentIO()

	C.overlay_lock_take()
	gl3.NewFrame()
	glfwimpl.NewFrame()
	imgui.NewFrame()
	o.applyTheme()
	o.build(int(w), int(h))
	imgui.Render()
	C.overlay_lock_drop()

	// Main draw data and the screenshot come first, with the comparison context made
	// current explicitly: imgui_impl_glfw's CreateWindow leaves a secondary window's
	// context current (review of a302be36), so nothing that targets the main window
	// may run after UpdatePlatformWindows.
	C.overlay_make_main_current()
	gl3.RenderDrawData(imgui.CurrentDrawData())
	shot := o.shotDir != "" && o.shotAt[o.frame]
	if o.shotDir != "" {
		// A scenario asks for a picture by creating <dir>/trigger.
		if _, err := os.Stat(o.shotDir + "/trigger"); err == nil {
			os.Remove(o.shotDir + "/trigger")
			shot = true
		}
	}
	if shot {
		path := C.CString(fmt.Sprintf("%s/shot-%d.ppm", o.shotDir, o.frame))
		C.overlay_screenshot(path, w, h)
		C.free(unsafe.Pointer(path))
	}
	if o.mode == "viewports" {
		// Secondary windows: create/move/destroy under the lock (it serializes with
		// glfwPollEvents), then draw and swap them. The comparison context is saved
		// before and restored after, whatever the backend left current.
		saved := C.overlay_context_save()
		C.overlay_lock_take()
		imgui.UpdatePlatformWindows()
		C.overlay_lock_drop()
		imgui.RenderPlatformWindowsDefault()
		C.overlay_context_restore(saved)
		C.overlay_make_main_current()
	}

	active := io.WantCaptureMouse() || io.WantTextInput() || io.MouseDown()[0] || o.animate ||
		(o.mode == "viewports" && imgui.CurrentPlatformIO().Viewports().Size > 1)
	if active {
		o.idle = 0
	} else if o.idle < 5 {
		o.idle++ // settle hover and nav highlights for a few frames after the last input
	}
	frames := 0
	if o.idle < 5 {
		frames = 1
	}
	// Keyboard arbitration (NOT exclusive, known weak: see docs/spikes/imgui.md): the
	// decision follows the pointer, is published after the frame, and a widget action can
	// reach both ImGui and the player. Text entry always owns the keyboard; otherwise ImGui
	// owns it only while a panel has nav focus and the pointer is over a panel, so the
	// video hotkeys (space, F, arrows, q) keep working after a click on the video.
	kb, mouse := 0, 0
	if io.WantTextInput() || (io.WantCaptureKeyboard() && io.WantCaptureMouse()) {
		kb = 1
	}
	if io.WantCaptureMouse() {
		mouse = 1
	}
	C.overlay_state(C.int(frames), C.int(kb), C.int(mouse))
}

// at positions a panel relative to the main viewport. With viewports enabled the
// coordinates are absolute desktop coordinates, so a literal (24, 24) lands outside the
// window and immediately becomes its own OS window.
func at(x, y float32) imgui.Vec2 {
	mv := imgui.MainViewport()
	return imgui.NewVec2(mv.Pos().X+x, mv.Pos().Y+y)
}

func (o *overlay) build(w, h int) {
	io := imgui.CurrentIO()
	o.logNow = time.Since(o.lastLog) >= time.Second
	if o.logNow {
		o.lastLog = time.Now()
		fmt.Fprintf(os.Stderr, "imgui: status mouse=%v wantkb=%v wanttext=%v wantmouse=%v display=%v fb=%v scale=%.2f scheme=%d fps=%.1f checked=%v combo=%d slider=%.2f\n",
			imgui.MousePos(), io.WantCaptureKeyboard(), io.WantTextInput(), io.WantCaptureMouse(), io.DisplaySize(), io.DisplayFramebufferScale(), o.glfwScale, o.scheme.Load(), io.Framerate(), o.checked, o.combo, o.slider)
	}
	if sig := fmt.Sprintf("checked=%v combo=%d slider=%.2f", o.checked, o.combo, o.slider); sig != o.lastSig {
		o.lastSig = sig
		fmt.Fprintf(os.Stderr, "imgui: change %s\n", sig)
	}
	if o.text != o.lastText {
		o.lastText = o.text
		fmt.Fprintf(os.Stderr, "imgui: text=%q bytes=% x\n", o.text, []byte(o.text))
	}
	if o.mode == "dock" || o.mode == "viewports" {
		// The central node passes input through to the video underneath.
		imgui.DockSpaceOverViewportV(0, imgui.MainViewport(), imgui.DockNodeFlagsPassthruCentralNode, dockClass)
	}
	imgui.SetNextWindowPosV(at(24, 24), imgui.CondFirstUseEver, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(380, 330), imgui.CondFirstUseEver)
	visSettings := imgui.BeginV("Settings", nil, imgui.WindowFlagsNoFocusOnAppearing)
	o.logWindow("Settings")
	if visSettings {
		imgui.Text("File path (UTF-8, any script):")
		imgui.InputTextWithHint("##path", "/path/to/file.mkv", &o.text, 0, nil)
		imgui.Text(fmt.Sprintf("%d bytes, %d runes", len(o.text), len([]rune(o.text))))
		imgui.Checkbox("Follow system theme", &o.checked)
		imgui.SliderFloatV("Wipe", &o.slider, 0, 1, "%.2f", 0)
		items := "Timestamp\x00Anchored (same cadence)\x00Anchored (unequal cadence)\x00"
		imgui.ComboStrV("Sync mode", &o.combo, items, -1)
		if imgui.Button("Apply") {
			o.text += "!"
		}
		imgui.SameLine()
		imgui.Button("Cancel")
	}
	imgui.End()

	if o.detach {
		// Born outside the main window: with viewports enabled it gets its own OS window.
		mv := imgui.MainViewport()
		imgui.SetNextWindowPosV(imgui.NewVec2(mv.Pos().X+mv.Size().X+60, mv.Pos().Y+40), imgui.CondFirstUseEver, imgui.NewVec2(0, 0))
	} else {
		imgui.SetNextWindowPosV(at(24, 380), imgui.CondFirstUseEver, imgui.NewVec2(0, 0))
	}
	imgui.SetNextWindowSizeV(imgui.NewVec2(380, 160), imgui.CondFirstUseEver)
	visQueue := imgui.BeginV("Queue", nil, imgui.WindowFlagsNoFocusOnAppearing)
	o.logWindow("Queue")
	if visQueue {
		for i := 0; i < 5; i++ {
			imgui.SelectableBoolV(fmt.Sprintf("job %d — compare A/B", i), i == 1, 0, imgui.NewVec2(0, 0))
		}
	}
	imgui.End()

	imgui.SetNextWindowPosV(at(430, 24), imgui.CondFirstUseEver, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(340, 240), imgui.CondFirstUseEver)
	visComponents := imgui.BeginV("Components", nil, imgui.WindowFlagsNoFocusOnAppearing)
	o.logWindow("Components")
	if visComponents {
		if imgui.BeginTable("c", 3) {
			imgui.TableSetupColumn("Kind")
			imgui.TableSetupColumn("Source")
			imgui.TableSetupColumn("Pick")
			imgui.TableHeadersRow()
			for i, k := range []string{"video", "audio", "subs"} {
				imgui.TableNextColumn()
				imgui.Text(k)
				imgui.TableNextColumn()
				imgui.Text([]string{"A", "B", "A"}[i])
				imgui.TableNextColumn()
				imgui.Checkbox(fmt.Sprintf("##p%d", i), &o.checked)
			}
			imgui.EndTable()
		}
	}
	imgui.End()

	// Diagnostics for the spike itself.
	imgui.SetNextWindowPosV(at(430, 290), imgui.CondFirstUseEver, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(420, 250), imgui.CondFirstUseEver)
	visSpike := imgui.BeginV("Spike", nil, imgui.WindowFlagsNoFocusOnAppearing)
	o.logWindow("Spike")
	if visSpike {
		imgui.Text(fmt.Sprintf("backend: %s", io.BackendPlatformName()))
		imgui.Text(fmt.Sprintf("display %v fb scale %v glfw scale %.2f", io.DisplaySize(), io.DisplayFramebufferScale(), o.glfwScale))
		imgui.Text(fmt.Sprintf("scheme %d  fps %.1f", o.scheme.Load(), io.Framerate()))
		imgui.Text(fmt.Sprintf("WantKeyboard %v WantText %v WantMouse %v", io.WantCaptureKeyboard(), io.WantTextInput(), io.WantCaptureMouse()))
		if o.mode == "viewports" {
			imgui.Text(fmt.Sprintf("viewports: %d", imgui.CurrentPlatformIO().Viewports().Size))
		}
		imgui.Text(fmt.Sprintf("docked: %v", imgui.IsWindowDocked()))
	}
	imgui.End()

}

// logWindow prints one panel's placement (viewport, docking) once a second.
func (o *overlay) logWindow(name string) {
	if !o.logNow {
		return
	}
	vp := imgui.WindowViewport()
	fmt.Fprintf(os.Stderr, "imgui: panel=%s viewport=%x pos=%v size=%v main=%v docked=%v dockid=%x viewports=%d wpos=%v wsize=%v mainpos=%v\n", name, vp.ID(), vp.Pos(), vp.Size(),
		vp.ID() == imgui.MainViewport().ID(), imgui.IsWindowDocked(), imgui.WindowDockID(), imgui.CurrentPlatformIO().Viewports().Size, imgui.WindowPos(), imgui.WindowSize(), imgui.MainViewport().Pos())
}
