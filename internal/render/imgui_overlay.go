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
	"strings"
	"sync/atomic"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
	gl3 "github.com/AllenDang/cimgui-go/impl/opengl3"
)

const barBuilt = true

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
	fonts   fonts
	window  bool // This is the panel in its own window (imgui_popout.go).
	bar     barState
	glReady bool
	failed  bool
	hidden  bool // The last frame had nothing to show.
	settle  int  // Frames still to draw, for layout and hover to come to rest.
	running bool // The film of a build runs, and needs nothing but its own frames.
	placed  []barRect
	items   []barRect

	panel panelState
	show  int // The release to scroll to, plus one; 0 for none.
	drag  int // The release being dragged, plus one; 0 for none.

	shownTrack int     // The track last scrolled to, plus one.
	k          float32 // The size of things in the comparison.
	place      C.int   // Where the panel is in the main window.
	still      stillTexture
	scrolls    bool // The mouse is on a list inside a card of the row.

	hinted   string // What the thing under the mouse does, in this frame,
	hintAway string // and that from the panel's own window.
	awayOver bool   // The mouse is there.
	saidLast string // What the help line said last of what was done,
	saidOver string // and what the mouse was on then.

	lightAt                               time.Time
	barLight, panelLight, helpLight, over float32 // How bright they are, and how much of the controls is there.

	saidFits bool

	areaLight float32 // How much the empty parts and the bars are shown, for Info,
	areaAt    time.Time
	areas     [2]area // and what they were last.
	bars      [2]blackBars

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

func newOverlay() overlay {
	return overlay{pos: position{aim: -1}, barLight: 1, panelLight: 1, helpLight: 1}
}

var ov = newOverlay()

func overlayMode() string { return "" }

func (o *overlay) closed() {
	ov = newOverlay()
	titlesShown = titleList{fresh: true} // Its texture went with the window too,
	buildShown.film = reelDrawing{}      // and these.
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

// frankenmuxOverlayTaken is whether a press at a place is for something in the layer.
//
//export frankenmuxOverlayTaken
func frankenmuxOverlayTaken(x, y C.double) C.int {
	return glfwBool(hit(&ov.taken, float64(x), float64(y)))
}

func hit(places *atomic.Pointer[[]barRect], x, y float64) bool {
	rects := places.Load()
	return rects != nil && slices.ContainsFunc(*rects, func(r barRect) bool { return r.has(x, y) })
}

// The layer is drawn in pixels, and ImGui knows nothing else. The mouse, and so all that says where
// something can be pressed, is in units of the window, which on Wayland are larger ones.

// pixelRect is a place in pixels.
func pixelRect(x0, y0, x1, y1 float32) barRect {
	u := float64(look.unit)
	return barRect{float64(x0) / u, float64(y0) / u, float64(x1) / u, float64(y1) / u}
}

// cover notes that a window of the layer is there.
func (o *overlay) cover(x0, y0, x1, y1 float32) {
	o.placed = append(o.placed, pixelRect(x0, y0, x1, y1))
}

// take notes that a press from here to there is for something in the current ImGui
// window, as far as it is not scrolled out of sight.
func (o *overlay) take(from, to imgui.Vec2) {
	at, size := imgui.WindowPos(), imgui.WindowSize()
	r := pixelRect(max(from.X, at.X), max(from.Y, at.Y), min(to.X, at.X+size.X), min(to.Y, at.Y+size.Y))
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
	if !gl3.InitV("#version 330") {
		fmt.Fprintln(os.Stderr, "buttons unavailable: ImGui's OpenGL part did not start; the keys still work")
		imgui.DestroyContext()
		o.failed = true
		return
	}
	o.fonts = startLook()
	startOverlayPlatform(false)
	platform.pixels = true
	o.glReady = true
}

// frankenmuxOverlayFrame draws the layer over the window that is laid out as l says.
//
//export frankenmuxOverlayFrame
func frankenmuxOverlayFrame(l *C.layout) {
	o := &ov
	if l.place == C.place_none {
		o.drop()
	}
	// Controls that come and go need the layer before there is anything to show: it sees the mouse.
	if !o.glReady && !o.failed && o.bar.over {
		o.init()
	}
	shown := o.bar.row || o.over > 0
	if o.fading(); o.failed || !o.dialogOpen() && o.said() == "" && !o.bar.manual && !shown && !o.bar.empty && !o.bar.browse && o.bar.info == ([2]releaseInfo{}) && o.areaLight == 0 && o.bar.loupe == ([2]int{}) && o.outlined() == 0 && o.fade == 0 && l.place == C.place_none {
		o.pos.letGo()
		o.groups.Store(nil)
		o.taken.Store(nil)
		o.steps.Store(nil)
		o.beside.Store(nil)
		o.hidden = true
		o.lightAt = time.Now()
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
	scale := overlayPlatformFrame(io, int(l.w), int(l.h), false)
	gl3.NewFrame()
	imgui.NewFrame()
	look.fonts, look.unit = o.fonts, max(1e-3, float32(l.w)/max(1, float32(platform.main.seen.geom.width)))
	io.SetMouseDragThreshold(6 * look.unit)
	setScale(scale)
	o.placed, o.items, o.stepAt, o.hinted, o.running = nil, nil, nil, "", false
	if o.bar.browse {
		// All of the window is the list's.
		o.beside.Store(&barRect{})
		o.buildBrowse(float32(l.w), float32(l.h), scale)
		o.pos.letGo()
	} else {
		o.compare(l, scale)
		o.ask(float32(l.w), float32(l.h), scale)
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
	want := min(1, o.settle)
	if want == 0 && o.running {
		want = 2
	}
	C.overlay_want(C.int(want))
	readFrame(frameHook, int(l.w), int(l.h))
}

func placeOf(r C.rect) place {
	return place{float32(r.x), float32(r.y), float32(r.w), float32(r.h)}
}

func (p place) units() barRect { return pixelRect(p.x, p.y, p.x+p.w, p.y+p.h) }

// compare draws all that belongs to the comparison. scale is that of the display.
func (o *overlay) compare(l *C.layout, scale float32) {
	k := float32(l.k)
	film, room, bar, panel := placeOf(l.film), placeOf(l.room), placeOf(l.bar), placeOf(l.panel)
	o.k, o.place = k, l.place
	beside := panel.units()
	o.beside.Store(&beside)
	if buildShown.open() { // It covers all of this.
		o.drop()
		o.pos.letGo()
		return
	}
	o.lights(bar.units(), beside)
	free := room // What the controls leave of it.
	if l.over != 0 {
		free.h -= bar.h
	}
	row := l.place == C.place_bottom || l.place == C.place_top
	o.buildAreas(film, room, k)
	o.buildOutline(film, k)
	o.buildInfo(free, k) // The loupe goes over the cards.
	o.buildLoupe(filmPixels{int(l.film.x), int(l.film.y), int(l.film.w), int(l.film.h)}, film.y+film.h-min(film.y+film.h, free.y+free.h), k)
	if l.place != C.place_none && !(row && o.fade == 1) {
		top := float32(2)
		if l.place == C.place_top {
			top = 10
		}
		o.buildPanel(panel, row, top, k)
	}
	if o.bar.empty {
		buildEmpty(film.x, film.y, film.w, film.h, scale)
	}
	if o.bar.manual {
		o.build(free, k)
	}
	if o.fade > 0 {
		at := panel
		if !row {
			high := float32(keysHigh)
			if free.w < keysOneRow*k {
				high = keysHighest
			}
			at = place{free.x, 0, free.w, min(high*k, free.h)}
			if at.y = free.y + free.h - at.h; o.bar.manual { // Its buttons are down there.
				at.y = free.y
			}
		}
		o.keyboard(at, row, l.place == C.place_top, k)
	}
	switch {
	case l.over == 0:
		o.buildControls(bar, k)
	case o.over > 0:
		imgui.PushStyleVarFloat(imgui.StyleVarAlpha, o.over)
		o.buildControls(bar, k)
		imgui.PopStyleVar()
	default:
		o.pos.letGo()
	}
	// Where the help line is not to be read, or too short, it is said over the picture.
	if s := o.said(); s != "" && (l.bar.h == 0 || l.over != 0 && o.over < 1 || o.helpLight < 1 && o.barLight < 1 || !o.saidFits) {
		o.say(s, film.x, film.y, film.w, k)
	}
	if !o.window && l.place != C.place_none {
		o.film(film.x, film.y, film.w, film.h, k)
	}
}

// ask is the question before quitting and the build page, over the comparison in a window of w x h.
func (o *overlay) ask(w, h, k float32) {
	if !o.dialogOpen() && !o.asked {
		return
	}
	o.asked = o.dialogOpen()
	o.buildPage(w, h, k)
	k = setScale(k)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(10*k, 5*k))
	defer imgui.PopStyleVar()
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(1, 1), imgui.CondAlways)
	imgui.BeginV("ask", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoBackground|imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoSavedSettings)
	o.quitDialog(o.bar.asking, o.bar.moving, o.bar.builds, w, h, k)
	imgui.End()
	if o.asked { // A press anywhere is for it.
		all := pixelRect(0, 0, w, h)
		o.placed, o.items = append(o.placed, all), append(o.items, all)
	}
}

// keys says whether the layer has the keyboard from now on.
func (o *overlay) keys(typing bool) {
	o.browsing.Store(o.bar.browse || o.dialogOpen())
	o.typing.Store(typing)
	C.set_typing(glfwBool(typing))
}

// build places the button groups of manual sync mode in the lower corners and the middle of p.
func (o *overlay) build(p place, k float32) {
	const side, middle, high, edge = 280, 300, 116, 14
	k = setScale(min(k, p.w/(2*side+middle+4*edge)))
	y := p.y + p.h - (high+edge)*k
	for i, steps := range barSides {
		box := place{p.x + edge*k, y, side * k, high * k}
		if i == 1 {
			box.x = p.x + p.w - (side+edge)*k
		}
		o.stepBox(i, steps, box)
	}
	box := place{p.x + (p.w-middle*k)/2, y + 24*k, middle * k, (high - 24) * k}
	end := o.beginBox("middle", box)
	defer end()
	line := cmp.Or(o.bar.moved, "Not moved")
	if o.bar.rates[0] > 0 {
		line += ". " + paceText(o.bar.pace, o.bar.rates)
	}
	draw := imgui.WindowDrawList()
	if short := shorten(line, func(s string) bool { return faceText.wide(s) <= box.w-20*k }); short != line {
		if imgui.IsWindowHovered() {
			o.hinted = line + "."
		}
		line = short
	}
	faceText.write(draw, box.x+(box.w-faceText.wide(line))/2, box.y+22*k, textBright, line)
	defer buttonsHigh(buttonHigh, 10)()
	cancel, lock := barMiddle[1], barMiddle[0]
	cancel.cap, lock.cap, lock.main = true, true, true
	left := (box.w - 34*k) * .4
	o.put(cancel, box.x+12*k, box.y+box.h-41*k, left, "Leaves the sync as it was before.")
	o.put(lock, box.x+12*k+left+10*k, box.y+box.h-41*k, box.w-34*k-left, "These two pictures are the same moment: the whole film is matched by them.")
}

// beginBox begins a box over the picture. What is behind it shows through a little.
func (o *overlay) beginBox(name string, p place) (end func()) {
	imgui.PushStyleColorVec4(imgui.ColWindowBg, overFilm)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, cardRound*look.k)
	done := o.beginArea(name, p)
	placed(name, p.from(), p.to())
	return func() {
		done()
		imgui.PopStyleVar()
		imgui.PopStyleColor()
	}
}

// stepBox has the three keys of a side, as they lie on the keyboard.
func (o *overlay) stepBox(side int, steps [2]barButton, p place) {
	k := look.k
	defer o.beginBox([]string{"left", "right"}[side], p)()
	draw := imgui.WindowDrawList()
	at := o.panel.sides[side]
	x := p.x + 12*k
	if at < len(o.panel.rows) {
		x = ticket(draw, o.panel.rows[at].number, x, p.y+9*k, ticketSmall*k).X + 9*k
	}
	word := [2]string{"Left picture", "Right picture"}[side]
	faceStrong.write(draw, x, p.y+9*k+ticketHigh(ticketSmall)/2, textBright, word)
	defer buttonsHigh(62, 4)()
	each := (p.w - 24*k - 12*k) / 3
	rate := rateButton(side, o.bar.rates)
	rate.on = o.bar.pace == paceLeft+pace(side) && o.bar.rates[0] > 0
	help := "Both videos at the picture rate of this one. Again: each at its own speed."
	if o.bar.rates[0] == 0 {
		rate.label, rate.dead, help = "Same rate", true, "Both videos have the same picture rate."
	}
	steps[0].label, steps[1].label = "Back", "Forward"
	for i, b := range []barButton{steps[0], rate, steps[1]} {
		b.tall = true
		s := help
		if i != 1 {
			s = "Moves only the " + strings.ToLower(word) + " by one. Shift: one second."
		}
		o.put(b, p.x+12*k+float32(i)*(each+6*k), p.y+p.h-73*k, each, s)
	}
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

// buildEmpty is the window without a video, x, y, w, h.
func buildEmpty(x, y, w, h, k float32) {
	setScale(k)
	centered(imgui.BackgroundDrawList(), x+w/2, y+h/2-20*look.k, w*.9, "Drop files or a folder here", "The versions of one title that you want to compare")
}

// tag is a word on a dark ground at x, y.
func tag(draw *imgui.DrawList, s string, x, y, k float32) {
	size := imgui.CalcTextSize(s)
	x = max(8*k, min(x, imgui.CurrentIO().DisplaySize().X-size.X-8*k))
	box(draw, imgui.NewVec2(x-8*k, y-4*k), imgui.NewVec2(x+size.X+8*k, y+size.Y+4*k), infoBack, infoLine, buttonRound)
	draw.AddTextVec2(imgui.NewVec2(x, y), imgui.ColorU32Vec4(textBright), s)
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
