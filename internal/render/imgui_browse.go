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
	"strings"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The drawing of the list of titles (browse.go). It fills the window. Only the rows in
// sight are drawn, so thousands of titles cost no more than ten.

// Sizes at 100% display scaling.
const (
	titleHigh   = 50  // One row.
	foldersWide = 300 // The folders, at the right.
	browseLeast = 760 // A narrower window gets a smaller list.
)

// titleList is the drawing's side of the list. Render owner only, but for the atomics.
type titleList struct {
	browseState
	revealed int
	fresh    bool    // The list was not shown in the last frame.
	scroll   float32 // Where it was scrolled to.
	anchor   string  // The title that stays where it is on the screen when others come or go,
	anchorAt int     // and its row.

	page    atomic.Int64
	pointed atomic.Pointer[string] // The title that was clicked.
}

var titlesShown titleList

// showTitles sets what the list shows. It runs on the render owner.
func showTitles(s browseState) {
	l := &titlesShown
	moved := 0
	if l.anchor != "" && s.reveal == l.reveal && l.anchorAt < len(l.titles) {
		for i := range s.titles {
			if s.titles[i].Key == l.anchor {
				moved = i - l.anchorAt
				l.anchorAt = i
				break
			}
		}
	}
	l.browseState = s
	if moved != 0 {
		l.scroll += float32(moved) * l.rowHigh()
		l.fresh = true
	}
	ov.settle = 4
	C.overlay_dirty()
}

// rowScale is k of the last frame.
var rowScale float32 = 1

func (l *titleList) rowHigh() float32 { return titleHigh * rowScale }

func clickedTitle() string {
	if p := titlesShown.pointed.Load(); p != nil {
		return *p
	}
	return ""
}

func titlesInPage() int { return max(1, int(titlesShown.page.Load())) }

// forgetTitle drops what was shown of a title that is closed. Render owner only.
func forgetTitle() {
	o := &ov
	o.bar, o.panel = barState{}, panelState{}
	o.pos = position{aim: -1}
	o.show, o.shownTrack = 0, 0
	o.drop()
	barSeek.Store(nil)
	titlesShown.fresh = true
}

// buildBrowse is the whole window, w x h.
func (o *overlay) buildBrowse(w, h, k float32) {
	l := &titlesShown
	if k <= 0 {
		k = 1
	}
	k = min(k, w/browseLeast)
	rowScale = k
	small := k * panelFont / barFont
	imgui.CurrentStyle().SetFontScaleDpi(small)
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(8*k, 4*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(10*k, 8*k))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(6*k, 6*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(4)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, panelBack)
	defer imgui.PopStyleColor()
	const flags = imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoMove | imgui.WindowFlagsNoSavedSettings |
		imgui.WindowFlagsNoNav | imgui.WindowFlagsNoBringToFrontOnFocus | imgui.WindowFlagsNoFocusOnAppearing
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV("titles", nil, flags)
	defer imgui.End()
	o.placed = append(o.placed, barRect{0, 0, float64(w), float64(h)})

	side := foldersWide * k
	wide := w - side - 30*k // Of the list.
	find := barButton{shortcut: "F", key: keyFind, name: "Find"}
	order := barButton{label: l.order.String(), shortcut: "S", key: keyOrder}
	show := barButton{label: l.show.String(), shortcut: "V", key: keyShow}
	gap := imgui.CurrentStyle().ItemSpacing().X
	o.field(find, l.search, "Find by title or year", l.typing == typeSearch, wide-order.space().X-show.space().X-2*gap, k)
	imgui.SameLine()
	o.button(order, 0)
	imgui.SameLine()
	o.button(show, 0)

	foot := imgui.FrameHeight() + gap
	imgui.BeginChildStrV("list", imgui.NewVec2(wide, -foot), 0, 0)
	o.titles(k)
	imgui.EndChild()
	imgui.AlignTextToFramePadding()
	text(textDim, l.line)

	imgui.SetCursorPos(imgui.NewVec2(w-side-10*k, 8*k))
	imgui.BeginChildStrV("folders", imgui.NewVec2(side, -foot), 0, 0)
	o.folders(k)
	imgui.EndChild()
	help, full := barButton{label: "?", shortcut: "?", key: keyHelp}, barButton{glyph: glyphFull, shortcut: "F11", key: keyFullscreen}
	imgui.SetCursorPos(imgui.NewVec2(w-10*k-help.space().X-gap-full.space().X, h-8*k-imgui.FrameHeight()))
	o.button(full, 0)
	imgui.SameLine()
	o.button(help, 0)
}

// field is a place for text. A click has the keys go to it, as its shortcut does.
func (o *overlay) field(b barButton, value, hint string, typing bool, wide, k float32) {
	from := imgui.CursorScreenPos()
	to := imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight())
	if imgui.InvisibleButton("##"+b.name, imgui.NewVec2(wide, imgui.FrameHeight())) {
		click(b.key)
	}
	o.take(from, to)
	placed(b.name, from, to)
	draw := imgui.WindowDrawList()
	draw.AddRectFilledV(from, to, imgui.ColorU32Vec4(imgui.NewVec4(.08, .08, .08, 1)), 3*k, 0)
	edge := imgui.NewVec4(.36, .36, .36, 1)
	if typing {
		edge = amber
	}
	draw.AddRectV(from, to, imgui.ColorU32Vec4(edge), 3*k, max(1, k), 0)
	pad := imgui.CurrentStyle().FramePadding()
	color, s := textBright, value
	switch {
	case typing:
		s += "|"
	case value == "":
		color, s = textDim, hint
	}
	if o.fade > .5 && !typing {
		color, s = amber, b.shortcut
	}
	x := from.X + pad.X
	if over := imgui.CalcTextSize(s).X - (wide - 2*pad.X); over > 0 {
		x -= over // The end is what is being typed.
	}
	draw.PushClipRectV(imgui.NewVec2(from.X+pad.X, from.Y), imgui.NewVec2(to.X-pad.X, to.Y), true)
	draw.AddTextVec2(imgui.NewVec2(x, from.Y+pad.Y), imgui.ColorU32Vec4(color), s)
	draw.PopClipRect()
}

// titles is the rows, in a child window of their own.
func (o *overlay) titles(k float32) {
	l := &titlesShown
	at, size := imgui.WindowPos(), imgui.WindowSize()
	if l.middle != "" {
		y := at.Y + size.Y/2 - 40*k
		draw, font := imgui.WindowDrawList(), imgui.CurrentFont()
		all := imgui.NewVec4(at.X, at.Y, at.X+size.X, at.Y+size.Y)
		for i, s := range strings.Split(l.middle, "\n") {
			letter, color := 1*barFont*k, textDim
			if i == 0 {
				letter, color = 1.5*barFont*k, textBright
			}
			box := font.CalcTextSizeA(letter, math.MaxFloat32, size.X*.9, s)
			draw.AddTextFontPtrV(font, letter, imgui.NewVec2(at.X+max(0, size.X-box.X)/2, y), imgui.ColorU32Vec4(color), s, size.X*.9, &all)
			y += box.Y + 8*k
		}
	}
	high := l.rowHigh()
	all := high * float32(len(l.titles))
	if l.fresh {
		l.fresh = false
		imgui.SetScrollYFloat(max(0, min(l.scroll, all-size.Y)))
		o.settle = 4
	}
	scroll := imgui.ScrollY()
	if l.revealed != l.reveal {
		l.revealed = l.reveal
		from := high * float32(l.at)
		to := max(0, min(scroll, from), from+high-size.Y)
		if from >= scroll && from+high <= scroll+size.Y {
			to = scroll
		}
		if to != scroll {
			imgui.SetScrollYFloat(to)
			scroll = to
			o.settle = 4
		}
	}
	l.scroll = scroll
	l.page.Store(int64(size.Y/high) - 1)
	first := max(0, int(scroll/high))
	last := min(len(l.titles), int((scroll+size.Y)/high)+1)
	start := imgui.CursorPosY()
	l.anchor = ""
	for i := first; i < last; i++ {
		imgui.SetCursorPosY(start + high*float32(i))
		if o.title1(i, k) || l.anchor == "" && l.chosen && i == l.at {
			l.anchor, l.anchorAt = l.titles[i].Key, i
		}
	}
	imgui.SetCursorPosY(start)
	imgui.Dummy(imgui.NewVec2(1, all))
	o.takeScrollBar()
}

// title1 is one title. It reports whether the mouse is on it.
func (o *overlay) title1(i int, k float32) bool {
	l := &titlesShown
	f := l.titles[i]
	imgui.PushIDStr(f.Key)
	defer imgui.PopID()
	at, wide, high := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, l.rowHigh()
	to := imgui.NewVec2(at.X+wide, at.Y+high-2*k)
	imgui.SetNextItemAllowOverlap()
	clicked := imgui.InvisibleButton("title", imgui.NewVec2(wide, high-2*k))
	o.take(at, to)
	placed("title "+f.Key, at, to)
	hovered := imgui.IsMouseHoveringRect(at, to)
	if hovered {
		l.pointed.Store(&f.Key)
	}
	if clicked {
		click(keyOpenTitle)
	}
	draw, font := imgui.WindowDrawList(), imgui.CurrentFont()
	switch {
	case i == l.at:
		draw.AddRectFilledV(at, to, imgui.ColorU32Vec4(rowHovered), 4*k, 0)
	case hovered:
		draw.AddRectFilledV(at, to, imgui.ColorU32Vec4(rowShown), 4*k, 0)
	}
	if i == l.at {
		draw.AddRectFilled(at, imgui.NewVec2(at.X+3*k, to.Y), imgui.ColorU32Vec4(amber))
	}

	done := barButton{label: "Done", key: keyDoneTitle, on: f.Done, name: "Done " + f.Key}
	if i == l.at {
		done.shortcut = "D"
	}
	box := done.space()
	right := to.X - 8*k - box.X
	imgui.SetCursorScreenPos(imgui.NewVec2(right, at.Y+(high-2*k-box.Y)/2))
	o.button(done, 0)
	state := ""
	if f.Seen && !f.Done {
		state = "Looked at"
	}
	stateWide := imgui.CalcTextSize("Looked at").X
	draw.AddTextVec2(imgui.NewVec2(right-stateWide-10*k, at.Y+(high-2*k-imgui.FontSize())/2), imgui.ColorU32Vec4(textDim), state)

	bright, dim := textBright, textDim
	if f.Done {
		bright, dim = textDim, imgui.NewVec4(.5, .5, .5, 1)
	}
	draw.PushClipRectV(at, imgui.NewVec2(right-stateWide-18*k, to.Y), true)
	defer draw.PopClipRect()
	x, y := at.X+12*k, at.Y+4*k
	draw.AddTextFontPtr(font, barFont*k, imgui.NewVec2(x, y), imgui.ColorU32Vec4(bright), f.Name)
	if f.Year > 0 {
		x += font.CalcTextSizeA(barFont*k, math.MaxFloat32, 0, f.Name).X + 8*k
		draw.AddTextFontPtr(font, barFont*k, imgui.NewVec2(x, y), imgui.ColorU32Vec4(dim), fmt.Sprint(f.Year))
	}
	x, y = at.X+12*k, y+22*k
	facts := fmt.Sprintf("%d versions, %s", len(f.Versions), spaceText(f.Size))
	draw.AddTextVec2(imgui.NewVec2(x, y), imgui.ColorU32Vec4(dim), facts)
	if f.Easy != "" {
		color := amber
		if f.Done {
			color = dim
		}
		draw.AddTextVec2(imgui.NewVec2(x+max(150*k, imgui.CalcTextSize(facts).X+14*k), y), imgui.ColorU32Vec4(color), f.Easy)
	}
	return hovered
}

// folders is the folders that are searched, in a child window of their own.
func (o *overlay) folders(k float32) {
	l := &titlesShown
	text(textBright, "Folders")
	for i, f := range l.browseState.folders[:min(mostFolders, len(l.browseState.folders))] {
		imgui.Dummy(imgui.NewVec2(0, 2*k))
		imgui.PushTextWrapPosV(0)
		text(textBright, folderName(f))
		text(textDim, f.Path)
		color := textDim
		if f.Problem {
			color = amber
		}
		text(color, folderText(f))
		imgui.PopTextWrapPos()
		kind := barButton{label: "Movies", room: "Generic", key: keyFolderKind + i, name: fmt.Sprint("Kind ", i)}
		if f.Kind == titles.Generic {
			kind.label, kind.room = "Generic", "Movies"
		}
		o.button(kind, 0)
		imgui.SameLine()
		o.button(barButton{label: "Main library", key: keyFolderMain + i, on: f.Main, name: fmt.Sprint("Main ", i)}, 0)
		imgui.SameLine()
		o.button(barButton{label: "Remove", key: keyFolderDrop + i, name: fmt.Sprint("Remove ", i)}, 0)
	}
	imgui.Dummy(imgui.NewVec2(0, 4*k))
	o.field(barButton{shortcut: "A", key: keyAdd, name: "Add"}, l.path, "Drop a folder, or type its path", l.typing == typePath, imgui.ContentRegionAvail().X, k)
	o.takeScrollBar()
}
