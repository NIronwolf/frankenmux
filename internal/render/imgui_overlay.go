// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

// The buttons in the window, drawn with Dear ImGui in the player's own GL context just
// before the swap (ADR 0002, item 7): the row under the film, those of manual sync mode,
// and the panel with the releases beside the picture.
//
// The player must not notice the layer. ImGui gets no keys but for text and forms in the
// list of titles, and of the mouse only what happens on a button group or the panel: everything else is the player's, as
// without it. A drag that begins there is the layer's until the button is released.
// With nothing to show no ImGui code runs, and a shown button is only drawn again when
// the picture is, when the pointer is on it, or while its face changes.

/*
#cgo CFLAGS: -DFRANKENMUX_IMGUI
#include "native.h"
#include "imgui_platform.h"
#define GLFW_INCLUDE_NONE
#include <GLFW/glfw3.h>
*/
import "C"

import (
	"cmp"
	"fmt"
	"math"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
)

const barBuilt = true

// Sizes at 100% display scaling.
const (
	barFont      = 18
	panelFont    = 15
	barSidesWide = 300 // The two pairs of step buttons next to each other.
	barRowWide   = 900 // Those and the middle group.
	barRates     = 150 // Added to both by the rate buttons in the same row.
	barLine      = 44  // The height of one more row of buttons.
)

// barRect is a button group's place in window coordinates.
type barRect struct{ x0, y0, x1, y1 float64 }

func (r barRect) has(x, y float64) bool { return x >= r.x0 && x < r.x1 && y >= r.y0 && y < r.y1 }

// stepButton is a button whose key is down for as long as it is pressed.
type stepButton struct {
	barRect
	key int
}

type overlay struct {
	// Render owner only.
	ctx     *imgui.Context
	window  bool // This is the panel in its own window (imgui_popout.go).
	bar     barState
	glReady bool
	failed  bool
	hidden  bool // The last frame had nothing to show.
	settle  int  // Frames still to draw, for layout and hover to come to rest.
	placed  []barRect
	items   []barRect

	panel panelState
	show  int // The release to scroll to, plus one; 0 for none.
	drag  int // The release being dragged, plus one; 0 for none.

	shownTrack int     // The track last scrolled to, plus one.
	shownHigh  float32 // How high its row was then.
	below      float32 // The height of what is below the list, in the last frame.

	low      bool // The versions' numbers are in the lower corners of the picture, out of the loupe's way.
	pos      position
	fade     float32 // How far the faces have turned into their shortcuts, 0 to 1,
	fadeAt   time.Time
	pausedAt time.Time // For the outline.

	stepAt []stepButton // The step buttons in this frame.

	dragging  atomic.Bool // drag, for the playback loop.
	cancelled atomic.Bool // The press that began the drag no longer counts.

	typing   atomic.Bool // A text, a form or an open drop-down has the keys.
	browsing atomic.Bool // The list of titles is shown, or a dialog: keys go there.
	asked    bool        // A dialog over the comparison was drawn in the last frame.

	groups  atomic.Pointer[[]barRect] // Where the groups are; nil when nothing is shown.
	taken   atomic.Pointer[[]barRect] // What takes a press in them; the rest is open, and moves the window.
	beside  atomic.Pointer[barRect]   // Where the panel is.
	input   atomic.Bool               // Events came in since the last frame.
	shifted atomic.Bool               // Shift was down at the last press,
	alted   atomic.Bool               // or Alt.
	steps   atomic.Pointer[[]stepButton]
	moved   atomic.Int64               // When the mouse last moved,
	at      atomic.Pointer[[2]float64] // where it is; nil outside the window,
	held    atomic.Bool                // and whether it is pressed on a button.

	// Startup thread only.
	x, y            float64
	inside, pressed bool
	stepping        int // The key of the step button being pressed, 0 for none.
}

var ov = overlay{pos: position{aim: -1}}

func overlayMode() string { return "" }

func (o *overlay) closed() {
	ov = overlay{pos: position{aim: -1}}
	titlesShown.fresh = true
}

// showBar sets what the next frame shows. It runs on the render owner.
func showBar(b barState) {
	if b == ov.bar {
		return
	}
	if b.help != ov.bar.help {
		ov.fadeAt = time.Now()
	}
	if ov.bar.playing && !b.playing {
		ov.pausedAt = time.Now()
	}
	ov.bar, ov.settle = b, 4
	if b.loupe == ([2]int{}) {
		ov.hideLoupe()
	}
	if pop.ctx != nil {
		pop.o.bar, pop.o.settle = b, 4
	}
	C.overlay_dirty()
}

// showPanel sets what the panel lists. It runs on the render owner.
func showPanel(p panelState) {
	ov.setPanel(p)
	if pop.ctx != nil {
		pop.o.setPanel(p)
	}
	C.overlay_dirty()
}

func (o *overlay) setPanel(p panelState) {
	for i := range p.sides {
		at := p.sides[i]
		if len(o.panel.rows) == 0 || at != o.panel.sides[i] || p.rows[at].number != o.panel.rows[at].number {
			o.show = at + 1
		}
	}
	if p.sound != o.panel.sound || p.subtitles != o.panel.subtitles {
		o.shownTrack = 0
	}
	o.panel, o.settle = p, 4
}

// cancelDrag ends the drag of a release without putting it anywhere, if there is one.
func cancelDrag() bool {
	if !ov.dragging.Load() {
		return false
	}
	ov.cancelled.Store(true)
	ov.input.Store(true)
	C.overlay_dirty()
	return true
}

// overlayWants decides on the startup thread whether an event is ImGui's. A press on
// something in a group belongs to it until the release. The split does not follow the mouse on a group or
// in such a drag.
func overlayWants(e overlayEvent) bool {
	o := &ov
	want := false
	switch e.kind {
	case C.ov_char:
		want = o.typing.Load()
	case C.ov_key:
		want = o.browsing.Load()
	case C.ov_cursor:
		if x, y := float64(e.x), float64(e.y); x != o.x || y != o.y {
			o.x, o.y = x, y
			o.moved.Store(time.Now().UnixNano())
		}
		o.at.Store(&[2]float64{o.x, o.y})
		was := o.inside
		o.inside = hit(&o.groups, o.x, o.y)
		want = o.inside || was || o.pressed
	case C.ov_leave:
		want = o.inside
		o.inside = false
		o.at.Store(nil)
	case C.ov_scroll:
		// What is under the mouse can have changed since it moved.
		o.inside = o.at.Load() != nil && hit(&o.groups, o.x, o.y)
		if want = o.inside; !want {
			turnLoupe(float64(e.y))
		}
	case C.ov_button:
		switch {
		case e.a != C.GLFW_MOUSE_BUTTON_LEFT:
		case e.b == C.GLFW_PRESS:
			want = hit(&o.taken, o.x, o.y)
			if want {
				o.shifted.Store(e.mods&C.GLFW_MOD_SHIFT != 0)
				o.alted.Store(e.mods&C.GLFW_MOD_ALT != 0)
				o.pressed = true
				o.held.Store(true)
				if steps := o.steps.Load(); steps != nil {
					for _, b := range *steps {
						if b.has(o.x, o.y) {
							o.stepping = b.key
							C.overlay_key(C.int(b.key), C.GLFW_PRESS, e.mods)
						}
					}
				}
			}
		default:
			want = o.pressed
			o.pressed = false
			o.held.Store(false)
			if o.stepping != 0 {
				C.overlay_key(C.int(o.stepping), C.GLFW_RELEASE, e.mods)
				o.stepping = 0
			}
		}
	}
	switch {
	case o.pressed || hit(&o.taken, o.x, o.y):
		C.overlay_grab(1)
	case o.inside:
		C.overlay_grab(2)
	default:
		C.overlay_grab(0)
	}
	loupeMoved()
	if want {
		o.input.Store(true)
	}
	return want
}

func hit(places *atomic.Pointer[[]barRect], x, y float64) bool {
	rects := places.Load()
	return rects != nil && slices.ContainsFunc(*rects, func(r barRect) bool { return r.has(x, y) })
}

// take notes that a press from here to there is for something in the current ImGui
// window, as far as it is not scrolled out of sight.
func (o *overlay) take(from, to imgui.Vec2) {
	at, size := imgui.WindowPos(), imgui.WindowSize()
	r := barRect{float64(max(from.X, at.X)), float64(max(from.Y, at.Y)), float64(min(to.X, at.X+size.X)), float64(min(to.Y, at.Y+size.Y))}
	if r.x0 < r.x1 && r.y0 < r.y1 {
		o.items = append(o.items, r)
	}
}

// takeScrollBar does so for the scroll bar of a list, if it has one.
func (o *overlay) takeScrollBar() {
	if imgui.ScrollMaxY() > 0 {
		at, size := imgui.WindowPos(), imgui.WindowSize()
		o.take(imgui.NewVec2(at.X+size.X-imgui.CurrentStyle().ScrollbarSize(), at.Y), imgui.NewVec2(at.X+size.X, at.Y+size.Y))
	}
}

func (o *overlay) init() {
	o.ctx = imgui.CreateContext()
	io := imgui.CurrentIO()
	io.SetConfigFlags(imgui.ConfigFlagsNoKeyboard)
	io.SetIniFilename("")
	io.SetConfigInputTextCursorBlink(false) // It would have the window drawn all the time.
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
// the picture's upper left corner at px, py, the panel's width on the right, the strip
// at the bottom and the row, which is row pixels high, above it.
//
//export frankenmuxOverlayFrame
func frankenmuxOverlayFrame(w, h, px, py, pw, ph, panel, strip, row C.int) {
	o := &ov
	if panel == 0 {
		o.drop()
	}
	// A row that comes and goes needs the layer before there is anything to show: it sees the mouse.
	if !o.glReady && !o.failed && o.bar.over {
		o.init()
	}
	if o.fading(); o.failed || !o.dialogOpen() && o.bar.message == "" && !o.bar.manual && !o.bar.row && !o.bar.empty && !o.bar.browse && o.bar.info == ([2]releaseInfo{}) && o.bar.loupe == ([2]int{}) && o.outlined() == 0 && o.fade == 0 && panel == 0 {
		o.pos.letGo()
		o.groups.Store(nil)
		o.taken.Store(nil)
		o.steps.Store(nil)
		o.beside.Store(nil)
		o.hidden = true
		o.keys(false)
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
		o.settle = max(o.settle, 4)
		if o.typing.Load() { // ImGui can take one frame for each key.
			platform.Lock()
			o.settle += platform.eventCount
			platform.Unlock()
		}
	}
	if o.hidden { // The pointer has moved unseen since.
		o.hidden = false
		io.AddMousePosEvent(-math.MaxFloat32, -math.MaxFloat32)
	}
	flags := imgui.ConfigFlagsNoKeyboard
	if o.bar.browse || o.dialogOpen() {
		if flags = 0; titlesShown.covered || o.dialogOpen() { // Tab and the arrows go through a form and an open drop-down.
			flags = imgui.ConfigFlagsNavEnableKeyboard
		}
	} else {
		clear(platform.keyOwners)
	}
	io.SetConfigFlags(flags)
	scale := overlayPlatformFrame(io, int(w), int(h), false)
	gl3.NewFrame()
	imgui.NewFrame()
	// Window units are pixels on Windows and X11, and scaled already on Wayland.
	unit := io.DisplayFramebufferScale().X
	o.placed, o.items, o.stepAt = nil, nil, nil
	x, y, wide, high := float32(px)/unit, float32(py)/unit, float32(pw)/unit, float32(ph)/unit
	if o.bar.browse {
		// All of the window is the list's.
		x, y, wide, high = 0, 0, float32(w)/unit, float32(h)/unit
		panel = 0
		o.buildBrowse(wide, high, scale/unit)
	}
	beside := barRect{}
	if panel > 0 {
		beside = barRect{float64(w-panel) / float64(unit), 0, float64(w) / float64(unit), float64(h) / float64(unit)}
	}
	o.beside.Store(&beside)
	if panel > 0 {
		o.buildPanel(float32(panel)/unit, float32(h-strip)/unit, x, y, wide, high, io.DisplaySize(), scale/unit)
	}
	if o.bar.empty {
		buildEmpty(x, y, wide, high, scale/unit)
	}
	tall, low := float32(row)/unit, float32(0)
	if o.bar.over {
		low = tall // Clear of the row, there or not.
	}
	o.buildOutline(x, y, wide, high, scale/unit)
	o.buildLoupe(filmPixels{int(px), int(py), int(pw), int(ph)}, low, unit, scale/unit)
	o.buildInfo(x, y, wide, high, low, scale/unit)
	if o.fade > 0 {
		o.buildList(x, y, wide, high, scale/unit, panel > 0 || pop.ctx != nil)
	}
	if o.bar.manual {
		o.build(x, y, wide, high-low, scale/unit)
	}
	switch {
	case o.bar.row && o.bar.over:
		o.buildRow(x, y+high-tall, wide, tall, scale/unit)
	case o.bar.row:
		o.buildRow(0, float32(h-strip-row)/unit, float32(w-panel)/unit, tall, scale/unit)
	default:
		o.pos.letGo()
	}
	if o.bar.message != "" && !o.bar.browse {
		o.say(x, y, wide, scale/unit)
	}
	if !o.bar.browse {
		o.ask(float32(w)/unit, float32(h)/unit, scale/unit)
	}
	o.keys(o.bar.browse && titlesShown.typing || o.dialogOpen())
	if o.typing.Load() && len(platform.keyOwners) > 0 {
		o.settle = max(o.settle, 2) // A key that is held repeats.
	}
	placed, items := o.placed, o.items
	o.taken.Store(&items)
	o.groups.Store(&placed)
	steps := o.stepAt
	o.steps.Store(&steps)
	imgui.Render()
	gl3.RenderDrawData(imgui.CurrentDrawData())
	o.settle = max(0, o.settle-1)
	if !o.fadeDone() {
		o.settle = max(o.settle, 1)
	}
	C.overlay_want(C.int(min(1, o.settle)))
	readFrame(int(w), int(h))
}

// ask is the question before quitting, the form for the final file and the list of builds, over
// the comparison in a window of w x h.
func (o *overlay) ask(w, h, k float32) {
	if !o.dialogOpen() && !o.asked {
		return
	}
	o.asked = o.dialogOpen()
	if k <= 0 {
		k = 1
	}
	imgui.CurrentStyle().SetFontScaleDpi(k * panelFont / barFont)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(8*k, 4*k))
	defer imgui.PopStyleVar()
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(1, 1), imgui.CondAlways)
	imgui.BeginV("ask", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoBackground|imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoSavedSettings)
	o.buildDialog(w, h, k)
	o.buildsDialog(w, h, k)
	o.quitDialog(o.bar.asking, o.bar.moving, o.bar.builds, w, h, k)
	imgui.End()
	if o.asked { // A press anywhere is for it.
		all := barRect{0, 0, float64(w), float64(h)}
		o.placed, o.items = append(o.placed, all), append(o.items, all)
	}
}

// keys says whether the layer has the keyboard from now on.
func (o *overlay) keys(typing bool) {
	o.browsing.Store(o.bar.browse || o.dialogOpen())
	o.typing.Store(typing)
	C.set_typing(glfwBool(typing))
}

// build places the button groups. k is the size of things against 100%.
func (o *overlay) build(x, y, w, h, k float32) {
	if k <= 0 {
		k = 1
	}
	k = min(k, w/barSidesWide) // A small window gets small buttons.
	imgui.CurrentStyle().SetFontScaleDpi(k)
	pad := imgui.NewVec2(10*k, 6*k)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, pad)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, pad)
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, pad)
	defer imgui.PopStyleVarV(3)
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
		o.button(b, 0)
	}
	p, s := imgui.WindowPos(), imgui.WindowSize()
	o.placed = append(o.placed, barRect{float64(p.X), float64(p.Y), float64(p.X + s.X), float64(p.Y + s.Y)})
	imgui.End()
}

// drop ends a drag.
func (o *overlay) drop() {
	o.drag = 0
	o.dragging.Store(false)
}

func click(event int) {
	select {
	case buttonKeys <- event:
	default:
	}
}

var (
	panelBack  = imgui.NewVec4(.145, .145, .145, 1)
	rowShown   = imgui.NewVec4(.24, .24, .24, 1)
	rowHovered = imgui.NewVec4(.3, .3, .3, 1)
	textBright = imgui.NewVec4(.93, .93, .93, 1)
	textDim    = imgui.NewVec4(.72, .72, .72, 1)
	textDark   = imgui.NewVec4(0, 0, 0, 1)
	amber      = imgui.NewVec4(1, .75, .2, 1)
	gold       = imgui.NewVec4(.96, .72, .22, 1) // The main library,
	keptGreen  = imgui.NewVec4(.08, .40, .19, 1) // the ground of what is kept for the final file,
	markedRed  = imgui.NewVec4(.72, .11, .11, 1) // and that of what is marked for deletion.
)

func text(color imgui.Vec4, s string) {
	imgui.PushStyleColorVec4(imgui.ColText, color)
	imgui.TextUnformatted(s) // Names can hold anything, so never a format.
	imgui.PopStyleColor()
}

// panelStyle is how the panel looks, w wide at the scale k. It returns the scale that fits and
// the space at the edges; done ends it.
func panelStyle(w, k float32) (fit float32, pad imgui.Vec2, done func()) {
	if k <= 0 {
		k = 1
	}
	k = min(k, w/200) // A small window gets small text.
	imgui.CurrentStyle().SetFontScaleDpi(k * panelFont / barFont)
	pad = imgui.NewVec2(8*k, 6*k)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(7*k, 3*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, pad)
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(6*k, 4*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, panelBack)
	return k, pad, func() { imgui.PopStyleColor(); imgui.PopStyleVarV(4) }
}

// beginPanel begins the ImGui window of the panel, w x h from left on.
func (o *overlay) beginPanel(left, w, h float32) {
	imgui.SetNextWindowPosV(imgui.NewVec2(left, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV("releases", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoNav|imgui.WindowFlagsNoBringToFrontOnFocus|imgui.WindowFlagsNoFocusOnAppearing)
	o.placed = append(o.placed, barRect{float64(left), 0, float64(left + w), float64(h)})
}

// buildPanel is the list of releases, w x h at the window's right edge. The picture is
// at fx, fy.
func (o *overlay) buildPanel(w, h, fx, fy, fw, fh float32, window imgui.Vec2, k float32) {
	left := window.X - w
	k, pad, done := panelStyle(w, k)
	defer done()
	if o.bar.moving != "" {
		high := imgui.FrameHeight() + 2*pad.Y
		h -= high
		o.movingBox(left, h, w, high)
	}
	if buildShown.list.sign.text != "" {
		high := signHigh() + pad.Y
		h -= high
		o.lowBox("sign", left, h, w, high+pad.Y, o.signLine)
	}
	if o.panel.radarr.State != radarr.Off {
		high := o.radarrHigh(w-2*pad.X) + 2*pad.Y
		h -= high
		o.lowBox("radarr", left, h, w, high, o.radarrLines)
	}
	if o.panel.build.shown {
		high := imgui.FrameHeight() + 2*pad.Y
		h -= high
		o.lowBox("build", left, h, w, high, o.buildButton)
	}
	if m := o.panel.marks; m.n > 0 {
		high := imgui.FrameHeight() + pad.Y
		h -= high
		o.lowBox("marked", left, h, w, high+pad.Y, func(wide float32) {
			o.button(barButton{label: markedLabel(m.n, m.size), key: keyMarkedHere, name: "Marked files here"}, wide)
			tip("The files of this title that are marked for deletion. They can be deleted there.")
		})
	}
	o.beginPanel(left, w, h)
	defer imgui.End()

	o.heading(h > 300*k)
	o.panelTabs()
	if o.panel.sound || o.panel.subtitles {
		o.trackList(k, h <= 300*k)
		return
	}
	imgui.PushTextWrapPosV(0)
	switch {
	case o.panel.alone:
		text(textBright, "Drop another file or a folder on the window to compare with this one.")
	case h > 300*k: // A low window needs the room for the list.
		help := "Click: on the right. Shift+click: on the left."
		if !o.window { // The mouse cannot take one from there to the other window.
			help += " Or drag one onto the picture."
		}
		text(textDim, help)
	}
	imgui.PopTextWrapPos()
	buttons := max(o.below, imgui.FrameHeight()+imgui.CurrentStyle().ItemSpacing().Y)
	imgui.BeginChildStrV("list", imgui.NewVec2(0, -buttons), 0, 0)
	for _, i := range inOrder(o.panel.rows) {
		o.row(i, k)
	}
	o.takeScrollBar()
	imgui.EndChild()
	o.below = o.high(func() {
		o.button(barButton{glyph: glyphSwap, shortcut: "X", key: keySwapSides}, 0)
		o.placeButtons()
	})
	if !o.window {
		o.film(fx, fy, fw, fh, k)
	}
}

// buildEmpty is the window without a video, x, y, w, h.
func buildEmpty(x, y, w, h, k float32) {
	if k <= 0 {
		k = 1
	}
	draw, font := imgui.BackgroundDrawList(), imgui.CurrentFont()
	y += h/2 - 1.6*barFont*k
	for i, s := range []string{"Drop files or a folder here", "The versions of one title that you want to compare"} {
		size, color := []float32{1.6, 1}[i]*barFont*k, []imgui.Vec4{textBright, textDim}[i]
		at := imgui.NewVec2(x+(w-font.CalcTextSizeA(size, math.MaxFloat32, 0, s).X)/2, y)
		draw.AddTextFontPtr(font, size, at, imgui.ColorU32Vec4(color), s)
		y += 1.4 * size
	}
}

// rowHook receives where each release is in the window, scrolled out of sight or not, and
// where the list ends.
// Internal GUI regression seam; nil in the executable.
var rowHook func(i int, at barRect, bottom float64)

// row is one release: a click puts it on a side, a drag begins with it.
func (o *overlay) row(i int, k float32) {
	r := o.panel.rows[i]
	rest := r.is.rest
	switch {
	case r.facts == "":
		rest = "Reading..."
	case rest == "": // There is no picture in it, or it could not be read.
		rest = r.facts
	}
	imgui.PushIDInt(int32(i))
	defer imgui.PopID()
	at, wide, pad := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, 7*k
	inner := wide - 2*pad
	line, gap := imgui.FrameHeight(), 3*k
	name := float32(0)
	if r.named {
		name = imgui.CalcTextSizeV(r.name, false, inner).Y + gap
	}
	tags, tagged := placeTags(r.tags(), inner, k)
	high := line + gap + name + tagged + imgui.CalcTextSizeV(rest, false, inner).Y + 2*pad
	below := at.Y + high - pad + gap // Where the line about the file is, if there is one.
	if r.care.shown {
		high += line + gap
	}
	bright, dim, strong := textBright, textDim, float32(1)
	if r.marked {
		bright, dim, strong = imgui.NewVec4(.55, .55, .55, 1), imgui.NewVec4(.45, .45, .45, 1), .45
	}

	if rowHook != nil {
		rowHook(i, barRect{float64(at.X), float64(at.Y), float64(at.X + wide), float64(at.Y + high)}, float64(imgui.WindowPos().Y+imgui.WindowHeight()))
	}
	imgui.SetNextItemAllowOverlap()
	clicked := imgui.InvisibleButton("row", imgui.NewVec2(wide, high))
	o.take(at, imgui.NewVec2(at.X+wide, at.Y+high))
	hovered := imgui.IsItemHovered()
	if hovered && o.drag == 0 {
		about := r.file
		if r.is.count != "" {
			about += "\n" + r.is.count
		}
		o.nameTip(cmp.Or(tagTip(tags, at.X+pad, at.Y+pad+line+gap+name), about))
	}
	if imgui.IsItemActive() && imgui.IsMouseDraggingV(imgui.MouseButtonLeft, 6*k) && !o.window && !o.cancelled.Load() {
		o.drag = i + 1
		o.dragging.Store(true)
	}
	if o.show == i+1 {
		o.show = 0
		if top := imgui.WindowPos().Y; at.Y < top || at.Y+high > top+imgui.WindowSize().Y {
			imgui.SetScrollHereYV(.5)
		}
	}
	if clicked && o.drag == 0 && !o.cancelled.Load() {
		side := 1
		if o.shifted.Load() {
			side = 0
		}
		click(keyPutRelease + i | side<<16)
	}
	end := imgui.CursorScreenPos()
	back := panelBack
	switch {
	case o.drag == i+1 || hovered && o.drag == 0:
		back = rowHovered
	case i == o.panel.sides[0] || i == o.panel.sides[1]:
		back = rowShown
	}
	imgui.WindowDrawList().AddRectFilledV(at, imgui.NewVec2(at.X+wide, at.Y+high), imgui.ColorU32Vec4(back), 4*k, 0)
	if r.care.main {
		mainEdge(at, imgui.NewVec2(at.X+wide, at.Y+high), k)
	}

	x, y := at.X+pad, at.Y+pad
	imgui.SetCursorScreenPos(imgui.NewVec2(x, y+imgui.CurrentStyle().FramePadding().Y))
	text(textDim, fmt.Sprint(r.number))
	for side, word := range []string{"Left", "Right"} {
		if o.panel.sides[side] != i || o.panel.alone {
			continue
		}
		imgui.SameLine()
		chip(word, textBright, textDark, imgui.CursorScreenPos().X, y, k)
	}
	pick := barButton{label: "Pick", key: keyMarkRelease + i, on: o.panel.picked == i, kept: true, room: "Shift+G", name: fmt.Sprint("Pick ", i)}
	if pick.on {
		pick.label = "Picked"
	}
	switch i {
	case o.panel.sides[1]:
		pick.shortcut = "G"
	case o.panel.sides[0]:
		pick.shortcut = "Shift+G"
	}
	size := pick.space().X
	// The running times are below each other, in all cards.
	// The pictures after the full seconds have their place even where they are not known.
	time, pictures := imgui.CalcTextSize(r.is.time).X, imgui.CalcTextSize(":00").X
	if from := at.X + wide - pad - size - 8*k - pictures; imgui.ItemRectMax().X+4*k+time < from {
		top := y + imgui.CurrentStyle().FramePadding().Y
		imgui.SetCursorScreenPos(imgui.NewVec2(from-time, top))
		text(bright, r.is.time)
		imgui.SetCursorScreenPos(imgui.NewVec2(from, top))
		text(dim, r.is.pictures)
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X+wide-pad-size, y))
	o.button(pick, size)
	imgui.PushTextWrapPosV(imgui.CursorPosX() + pad + inner)
	y += line + gap
	if r.named {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
		text(bright, r.name)
		y += name
	}
	drawTags(tags, x, y, k, strong)
	imgui.SetCursorScreenPos(imgui.NewVec2(x, y+tagged))
	text(dim, rest)
	imgui.PopTextWrapPos()
	if r.care.shown {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, below))
		o.careLine(i, inner)
	}
	imgui.SetCursorScreenPos(end)
	imgui.Dummy(imgui.NewVec2(0, 0))
}

// mainEdge is the edge of a card of the main library.
func mainEdge(from, to imgui.Vec2, k float32) {
	draw := imgui.WindowDrawList()
	draw.AddRectFilledV(from, imgui.NewVec2(from.X+4*k, to.Y), imgui.ColorU32Vec4(gold), 4*k, imgui.DrawFlagsRoundCornersLeft)
	draw.AddRectV(from, to, imgui.ColorU32Vec4(gold), 4*k, max(1, k), 0)
}

// film shows where a dragged release would go, and puts it there when it is let go.
func (o *overlay) film(x, y, w, h, k float32) {
	down := imgui.IsMouseDown(imgui.MouseButtonLeft)
	if o.cancelled.Load() {
		o.drop()
		if !down {
			o.cancelled.Store(false)
		}
	}
	if o.drag == 0 {
		return
	}
	p := imgui.MousePos()
	side := -1
	if p.X >= x && p.X < x+w && p.Y >= y && p.Y < y+h {
		side = 0
		if p.X >= x+w/2 {
			side = 1
		}
	}
	if !down {
		if side >= 0 {
			click(keyPutRelease + o.drag - 1 | side<<16)
		}
		o.drop()
		return
	}
	draw := imgui.ForegroundDrawListViewportPtr()
	for i, word := range []string{"Left", "Right"} {
		alpha := float32(.15)
		if i == side {
			alpha = .45
		}
		from := imgui.NewVec2(x+w/2*float32(i)+2*k, y+2*k)
		to := imgui.NewVec2(x+w/2*float32(i+1)-2*k, y+h-2*k)
		draw.AddRectFilled(from, to, imgui.ColorU32Vec4(imgui.NewVec4(1, .75, .2, alpha)))
		tag(draw, word, (from.X+to.X-imgui.CalcTextSize(word).X)/2, (from.Y+to.Y)/2, k)
	}
	tag(draw, o.panel.rows[o.drag-1].name, p.X+14*k, p.Y+10*k, k)
}

// tag is a word on a dark ground at x, y.
func tag(draw *imgui.DrawList, s string, x, y, k float32) {
	size := imgui.CalcTextSize(s)
	x = max(8*k, min(x, imgui.CurrentIO().DisplaySize().X-size.X-8*k))
	draw.AddRectFilled(imgui.NewVec2(x-6*k, y-4*k), imgui.NewVec2(x+size.X+6*k, y+size.Y+4*k), imgui.ColorU32Vec4(panelBack))
	draw.AddTextVec2(imgui.NewVec2(x, y), imgui.ColorU32Vec4(textBright), s)
}

// pushButton has the next button stand out, against white on blue.
func pushButton(ground, ink imgui.Vec4) {
	imgui.PushStyleColorVec4(imgui.ColButton, ground)
	imgui.PushStyleColorVec4(imgui.ColButtonHovered, ground)
	imgui.PushStyleColorVec4(imgui.ColText, ink)
}

// chip is a word on a ground of its own, as high as a button, with its upper left corner at
// x, y. It returns its width.
func chip(word string, ground, ink imgui.Vec4, x, y, k float32) float32 {
	wide := imgui.CalcTextSize(word).X + 8*k
	imgui.WindowDrawList().AddRectFilledV(imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+imgui.FrameHeight()), imgui.ColorU32Vec4(ground), 3*k, 0)
	imgui.SetCursorScreenPos(imgui.NewVec2(x+4*k, y+imgui.CurrentStyle().FramePadding().Y))
	text(ink, word)
	return wide
}

// injectMouse puts the pointer at x, y and presses or releases the left button there,
// through the entry of real events. For GUI tests, like injectKey.
func injectMouse(x, y float64, press bool, mods int) {
	onMain(func() {
		frankenmuxOverlayEvent(1, C.ov_cursor, 0, 0, 0, C.double(x), C.double(y))
		frankenmuxOverlayEvent(1, C.ov_button, C.GLFW_MOUSE_BUTTON_LEFT, glfwBool(press), C.int(mods), 0, 0)
	})
}

// injectMove only moves the pointer, whatever is pressed.
func injectMove(x, y float64) {
	onMain(func() { frankenmuxOverlayEvent(1, C.ov_cursor, 0, 0, 0, C.double(x), C.double(y)) })
}

// injectText types s.
func injectText(s string) {
	onMain(func() {
		for _, r := range s {
			frankenmuxOverlayEvent(1, C.ov_char, C.int(r), 0, 0, 0, 0)
		}
	})
}

// injectWheel turns the wheel by lines where the pointer is, for GUI tests.
func injectWheel(lines float64) {
	onMain(func() { frankenmuxOverlayEvent(1, C.ov_scroll, 0, 0, 0, 0, C.double(lines)) })
}

//export frankenmuxOverlayShutdown
func frankenmuxOverlayShutdown() {
	platform.ready.Store(false)
	popoutRelease()
	buildShown.form, buildShown.list = buildForm{}, buildList{}
	if !ov.glReady {
		return
	}
	gl3.Shutdown()
	imgui.DestroyContext()
	platform.renderWindows, platform.keyOwners = nil, nil
	platform.focused, platform.mouseWindow = false, 0
	ov.glReady = false
}
