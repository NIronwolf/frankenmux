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
	"slices"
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

	search0  string // What is in the search field,
	found    int    // the finding it last got the keys for,
	searched bool   // and whether it had them in the last frame.

	edit      folderForm // What is in the form,
	pathField int        // the number of its text field, which is a new one for another path,
	focus     bool       // that is to get the keys,
	onButton  bool       // and whether a button had them in the last frame.

	dropDown bool // One is open in this frame,
	dropped  bool // and in the last one.
	covered  bool // The form, a dialog or a drop-down is open.
	stage    int  // What the dialog for deleting showed in the last frame.
	typing   bool // The keys are for one of these or the search.

	page    atomic.Int64
	pointed atomic.Pointer[string] // The title that was clicked.
	asked   atomic.Pointer[string] // The search.
	entered atomic.Pointer[titles.Folder]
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

func searchText() string {
	if p := titlesShown.asked.Load(); p != nil {
		return *p
	}
	return ""
}

// enteredForm is what the person has put into the form.
func enteredForm() titles.Folder {
	if p := titlesShown.entered.Load(); p != nil {
		return *p
	}
	return titles.Folder{}
}

func titlesInPage() int { return max(1, int(titlesShown.page.Load())) }

// forgetTitle drops what was shown of a title that is closed. Render owner only.
func forgetTitle() {
	o := &ov
	o.bar, o.panel = barState{}, panelState{}
	pop.o.bar, pop.o.panel, pop.o.show, pop.o.shownTrack, pop.o.settle = barState{}, panelState{}, 0, 0, 4
	o.pos = position{aim: -1}
	buildShown.form = buildForm{}
	o.show, o.shownTrack = 0, 0
	o.drop()
	barSeek.Store(nil)
	l := &titlesShown
	l.fresh, l.edit, l.searched, l.typing, l.covered, l.dropped, l.stage = true, folderForm{}, false, false, false, false, 0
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
	imgui.PushStyleColorVec4(imgui.ColPopupBg, imgui.NewVec4(.1, .1, .1, 1))
	defer imgui.PopStyleColorV(2)
	const flags = imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoMove | imgui.WindowFlagsNoSavedSettings |
		imgui.WindowFlagsNoNav | imgui.WindowFlagsNoBringToFrontOnFocus | imgui.WindowFlagsNoFocusOnAppearing
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV("titles", nil, flags)
	defer imgui.End()
	o.placed = append(o.placed, barRect{0, 0, float64(w), float64(h)})

	l.typing, l.dropDown = false, false
	gap, line := imgui.CurrentStyle().ItemSpacing().X, imgui.FrameHeight()
	foot := line + gap
	if l.moving != "" {
		foot += line + gap
		here := imgui.CursorPos()
		imgui.SetCursorPos(imgui.NewVec2(10*k, h-8*k-2*line-gap))
		o.movingLine(l.moving, w-20*k)
		imgui.SetCursorPos(here)
	}
	if buildShown.list.sign.text != "" {
		here := imgui.CursorPos()
		imgui.SetCursorPos(imgui.NewVec2(10*k, h-8*k-foot-signHigh()))
		foot += signHigh() + gap
		o.signLine(w - 20*k)
		imgui.SetCursorPos(here)
	}
	switch {
	case l.cleaning:
		o.markedPage(foot, k)
	case len(l.browseState.folders) == 0:
		o.noFolders(w, h, k)
	default:
		o.listTools(k)
		side := foldersWide * k
		top := imgui.CursorPosY()
		imgui.BeginChildStrV("list", imgui.NewVec2(w-side-30*k, -foot), 0, 0)
		o.titles(k)
		imgui.EndChild()

		imgui.SetCursorPos(imgui.NewVec2(w-side-10*k, top))
		imgui.AlignTextToFramePadding()
		text(textBright, "Folders")
		add := barButton{label: "Add folder...", key: keyAddFolder, name: "Add folder"}
		imgui.SetCursorPos(imgui.NewVec2(w-10*k-add.space().X, top))
		o.button(add, 0)
		imgui.SetCursorPos(imgui.NewVec2(w-side-10*k, top+line+gap))
		imgui.BeginChildStrV("folders", imgui.NewVec2(side, -foot), 0, 0)
		o.folders(k)
		imgui.EndChild()
	}

	low := h - 8*k - line
	settings := barButton{label: "Settings...", key: keySettings, name: "Settings"}
	files := barButton{label: "Open files...", key: keyOpenFiles, name: "Open files"}
	marked := barButton{label: markedLabel(len(l.marks), l.size), key: keyMarkedFiles, name: "Marked files"}
	help, full := barButton{label: "?", shortcut: "?", key: keyHelp}, barButton{glyph: glyphFull, shortcut: "F11", key: keyFullscreen}
	at := w - 10*k - help.space().X - gap - full.space().X
	if l.settable {
		at -= settings.space().X + gap
	}
	imgui.SetCursorPos(imgui.NewVec2(10*k, low))
	imgui.AlignTextToFramePadding()
	imgui.PushClipRect(imgui.NewVec2(0, 0), imgui.NewVec2(at-3*gap-files.space().X-marked.space().X, h), true)
	text(textDim, l.line)
	imgui.PopClipRect()
	if len(l.browseState.folders) > 0 && !l.cleaning {
		imgui.SetCursorPos(imgui.NewVec2(at-2*gap-files.space().X-marked.space().X, low))
		imgui.BeginDisabledV(len(l.marks) == 0)
		o.button(marked, 0)
		imgui.EndDisabled()
		imgui.SetCursorPos(imgui.NewVec2(at-gap-files.space().X, low))
		imgui.BeginDisabledV(l.choosing)
		o.button(files, 0)
		imgui.EndDisabled()
	}
	imgui.SetCursorPos(imgui.NewVec2(at, low))
	if l.settable {
		o.button(settings, 0)
		imgui.SameLine()
	}
	o.button(full, 0)
	imgui.SameLine()
	o.button(help, 0)

	o.form(w, h, k)
	o.deleteDialog(l.deletion, w, h, k)
	o.buildsDialog(w, h, k)
	o.connectDialog(l.connect, w, h, k)
	o.quitDialog(l.asking, l.moving, l.builds, w, h, k)
	l.dropped = l.dropDown
	l.covered = l.dropDown || l.browseState.form.id != 0 || l.deletion.id != 0 || l.asking || buildShown.list.open || l.connect.id != 0
	if l.covered { // A press anywhere is for it, or closes it.
		l.typing = true
		o.items = append(o.items, barRect{0, 0, float64(w), float64(h)})
	}
}

// noFolders is the list before there is a folder.
func (o *overlay) noFolders(w, h, k float32) {
	l := &titlesShown
	y := o.middle(0, h/2-80*k, w, k) + 12*k
	add := barButton{label: "Add folder...", key: keyAddFolder, name: "Add folder"}
	files := barButton{label: "Open files...", key: keyOpenFiles, name: "Open files"}
	gap := imgui.CurrentStyle().ItemSpacing().X
	imgui.SetCursorPos(imgui.NewVec2((w-add.space().X-gap-files.space().X)/2, y))
	o.button(add, 0)
	imgui.SameLine()
	imgui.BeginDisabledV(l.choosing)
	o.button(files, 0)
	imgui.EndDisabled()
}

// middle writes what there is instead of titles, around the middle of a place that is wide
// and begins at x. It returns where it ends.
func (o *overlay) middle(x, y, wide, k float32) float32 {
	draw, font := imgui.WindowDrawList(), imgui.CurrentFont()
	clip := imgui.NewVec4(x, 0, x+wide, imgui.CurrentIO().DisplaySize().Y)
	for i, s := range strings.Split(titlesShown.browseState.middle, "\n") {
		letter, color := 1*barFont*k, textDim
		if i == 0 {
			letter, color = 1.5*barFont*k, textBright
		}
		box := font.CalcTextSizeA(letter, math.MaxFloat32, wide*.9, s)
		draw.AddTextFontPtrV(font, letter, imgui.NewVec2(x+max(0, wide-box.X)/2, y), imgui.ColorU32Vec4(color), s, wide*.9, &clip)
		y += box.Y + 8*k
	}
	return y
}

// pushField has fields and drop-downs look like places to put something in.
func pushField(k float32) {
	imgui.PushStyleVarFloat(imgui.StyleVarFrameBorderSize, max(1, k))
	imgui.PushStyleVarFloat(imgui.StyleVarFrameRounding, 3*k)
	imgui.PushStyleColorVec4(imgui.ColBorder, imgui.NewVec4(.4, .4, .4, 1))
	imgui.PushStyleColorVec4(imgui.ColFrameBg, imgui.NewVec4(.08, .08, .08, 1))
	imgui.PushStyleColorVec4(imgui.ColFrameBgHovered, imgui.NewVec4(.18, .18, .18, 1))
	imgui.PushStyleColorVec4(imgui.ColFrameBgActive, imgui.NewVec4(.08, .08, .08, 1))
}

func popField() {
	imgui.PopStyleVarV(2)
	imgui.PopStyleColorV(4)
}

// listTools is the search, the sorting and the filter, over the list and the folders.
func (o *overlay) listTools(k float32) {
	l := &titlesShown
	orders, shows := make([]string, titles.Orders), make([]string, titles.Shows)
	for i := range orders {
		orders[i] = titles.Order(i).String()
	}
	for i := range shows {
		shows[i] = titles.Show(i).String()
	}
	gap := imgui.CurrentStyle().ItemSpacing().X
	sort, show := dropDownWide(orders), dropDownWide(shows)
	rest := sort + show + imgui.CalcTextSize("Sort").X + imgui.CalcTextSize("Show").X + 4*gap + 20*k
	o.search(imgui.ContentRegionAvail().X-rest, k)
	imgui.SameLineV(0, gap+10*k)
	text(textDim, "Sort")
	imgui.SameLine()
	if i := o.dropDownList("Sort", orders, int(l.order), sort, k); i != int(l.order) {
		click(keySortBy + i)
	}
	imgui.SameLineV(0, gap+10*k)
	text(textDim, "Show")
	imgui.SameLine()
	if i := o.dropDownList("Show", shows, int(l.show), show, k); i != int(l.show) {
		click(keyShowOnly + i)
	}
}

// search is the field that finds a title. While it has the keys, those that go through
// the list and open a title still do.
func (o *overlay) search(wide, k float32) {
	l := &titlesShown
	if l.found != l.finding {
		l.found = l.finding
		imgui.SetKeyboardFocusHere()
		l.typing = true
	}
	if !l.searched {
		l.search0 = l.browseState.search
	}
	hint := "Find by title or year"
	if o.fade > .5 {
		hint = "F"
	}
	pushField(k)
	from := imgui.CursorScreenPos()
	imgui.SetNextItemWidth(wide)
	edited := imgui.InputTextWithHint("##find", hint, &l.search0, imgui.InputTextFlagsEscapeClearsAll, nil)
	popField()
	to := imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight())
	o.take(from, to)
	placed("Find", from, to)
	if edited {
		now := l.search0
		l.asked.Store(&now)
		click(keySearched)
	}
	if l.searched {
		for _, key := range []struct {
			pressed imgui.Key
			event   int
		}{
			{imgui.KeyEnter, keyEnter}, {imgui.KeyKeypadEnter, keyEnter},
			{imgui.KeyDownArrow, keyNextRelease}, {imgui.KeyUpArrow, keyPrevRelease},
			{imgui.KeyPageDown, keyPageDown}, {imgui.KeyPageUp, keyPageUp},
		} {
			if imgui.IsKeyPressedBoolV(key.pressed, key.event != keyEnter) {
				click(key.event)
			}
		}
	}
	l.searched = imgui.IsItemActive()
	l.typing = l.typing || l.searched
}

// dropDownWide is how wide a drop-down is that has room for each of its choices.
func dropDownWide(choices []string) float32 {
	wide := float32(0)
	for _, s := range choices {
		wide = max(wide, imgui.CalcTextSize(s).X)
	}
	return wide + imgui.FrameHeight() + 2*imgui.CurrentStyle().FramePadding().X + 1
}

// dropDownList is a drop-down with the choice at in force. It returns the one that is now.
func (o *overlay) dropDownList(name string, choices []string, at int, wide, k float32) int {
	from := imgui.CursorScreenPos()
	to := imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight())
	o.take(from, to)
	placed(name, from, to)
	pushField(k)
	imgui.SetNextItemWidth(wide)
	open := imgui.BeginCombo("##"+name, choices[at])
	popField()
	if !open {
		return at
	}
	titlesShown.dropDown = true
	now := at
	for i, s := range choices {
		if imgui.SelectableBoolV(s, i == at, 0, imgui.NewVec2(0, 0)) {
			now = i
		}
		placed(name+": "+s, imgui.ItemRectMin(), imgui.ItemRectMax())
		if i == at {
			imgui.SetItemDefaultFocus()
		}
	}
	imgui.EndCombo()
	return now
}

// form is the form for a folder, over the rest of the window, w x h.
func (o *overlay) form(w, h, k float32) {
	l := &titlesShown
	f := &l.browseState.form
	if f.id != l.edit.id {
		if f.id != 0 && l.edit.id == 0 {
			imgui.OpenPopupStr("###form")
		}
		l.edit, l.focus, l.onButton = *f, true, false
		l.pathField++
	}
	if f.given != l.edit.given {
		l.edit.given, l.edit.Path, l.focus = f.given, f.Path, true
		l.pathField++
	}
	title, ok := "Add folder###form", "Add"
	if f.was != "" {
		title, ok = "Edit folder###form", "Save"
	}
	defer pushDialog(560, w, h, k)()
	if !imgui.BeginPopupModalV(title, nil, dialogFlags) {
		return
	}
	defer imgui.EndPopup()
	if f.id == 0 {
		imgui.CloseCurrentPopup()
		return
	}
	// Enter is the button that adds, but on another button it is that one.
	enter := !l.onButton && !l.dropped && !f.busy &&
		(imgui.IsKeyPressedBoolV(imgui.KeyEnter, false) || imgui.IsKeyPressedBoolV(imgui.KeyKeypadEnter, false))
	if !l.dropped && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		click(keyFormCancel)
	}
	was := l.edit.Folder

	labels := 80 * k
	label := func(s string) {
		imgui.AlignTextToFramePadding()
		text(textBright, s)
		imgui.SameLineV(labels, 0)
	}
	label("Folder")
	browse := barButton{label: "Browse...", key: keyBrowseFolder, name: "Browse"}
	wide := imgui.ContentRegionAvail().X - browse.space().X - imgui.CurrentStyle().ItemSpacing().X
	if l.focus {
		l.focus = false
		imgui.SetKeyboardFocusHere()
	}
	from := imgui.CursorScreenPos()
	pushField(k)
	imgui.SetNextItemWidth(wide)
	imgui.InputTextWithHint(fmt.Sprint("##path", l.pathField), "", &l.edit.Path, 0, nil)
	popField()
	placed("Path", from, imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight()))
	imgui.SameLine()
	l.onButton = false
	button := func(b barButton, off bool) {
		imgui.BeginDisabledV(off)
		now := l.edit.Folder
		l.entered.Store(&now) // Before the click.
		o.button(b, 0)
		l.onButton = l.onButton || imgui.IsItemFocused()
		imgui.EndDisabled()
	}
	button(browse, l.choosing || f.busy)

	label("Type")
	kinds := make([]string, len(folderKinds))
	for i, kind := range folderKinds {
		kinds[i] = kindName(kind)
	}
	l.edit.Kind = folderKinds[o.dropDownList("Type", kinds, max(0, slices.Index(folderKinds, l.edit.Kind)), dropDownWide(kinds)+30*k, k)]
	imgui.SameLine()
	text(textDim, kindMeans(l.edit.Kind))

	imgui.SetCursorPosX(labels)
	from = imgui.CursorScreenPos()
	pushField(k)
	imgui.Checkbox("Main library", &l.edit.Main)
	popField()
	placed("Main library", from, imgui.ItemRectMax())
	if enter { // It may have changed the box too, if that has the keys.
		l.edit.Folder = was
	}

	if f.problem != "" || f.busy {
		color, s := amber, f.problem
		if f.busy {
			color, s = textDim, "Looking at the folder..."
		}
		imgui.PushTextWrapPosV(0)
		text(color, s)
		imgui.PopTextWrapPos()
	}
	add, cancel := barButton{label: ok, key: keyFormAdd, name: "Form add"}, barButton{label: "Cancel", key: keyFormCancel, name: "Form cancel"}
	imgui.SetCursorPosX(imgui.WindowWidth() - 16*k - add.space().X - imgui.CurrentStyle().ItemSpacing().X - cancel.space().X)
	button(add, f.busy)
	imgui.SameLine()
	button(cancel, false)
	if enter {
		click(keyFormAdd)
	}
}

// titles is the rows, in a child window of their own.
func (o *overlay) titles(k float32) {
	l := &titlesShown
	at, size := imgui.WindowPos(), imgui.WindowSize()
	if l.browseState.middle != "" {
		o.middle(at.X, at.Y+size.Y/2-40*k, size.X, k)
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
	hovered := !l.covered && imgui.IsMouseHoveringRect(at, to)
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

	done := barButton{label: "Mark as done", key: keyDoneTitle, on: f.Done, room: "Mark as done", name: "Done " + f.Key}
	if f.Done {
		done.label = "Done"
	}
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
	facts := versionsText(f)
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
	for i, f := range l.browseState.folders[:min(mostFolders, len(l.browseState.folders))] {
		imgui.PushTextWrapPosV(0)
		text(textBright, f.Path)
		facts := kindName(f.Kind) + ", "
		if f.Main {
			facts += "Main library, "
		}
		color := textDim
		if f.Problem {
			color = amber
		}
		text(color, facts+folderText(f))
		imgui.PopTextWrapPos()
		o.button(barButton{label: "Edit...", key: keyFolderEdit + i, name: fmt.Sprint("Edit ", i)}, 0)
		imgui.SameLine()
		o.button(barButton{label: "Remove", key: keyFolderDrop + i, name: fmt.Sprint("Remove ", i)}, 0)
		imgui.Dummy(imgui.NewVec2(0, 6*k))
	}
	o.takeScrollBar()
}
