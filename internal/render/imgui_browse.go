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

// The drawing of the list of titles (browse.go), which fills the window: the row at the top, the
// table and the line below it. imgui_side.go has what is at the right, and imgui_forms.go the forms.
// Only the rows in sight are drawn, so thousands of titles cost no more than ten.

// Sizes at 100% display scaling, in a window of 1920 x 1080 (pageScale).
const (
	edgeWide    = 20
	topHigh     = 62
	barHigh     = 42 // The groups and the choice of titles.
	headHigh    = 34 // The names of the columns.
	titleHigh   = 44 // One row.
	sectionHigh = 47 // The heading over the easy ones and the others.
	footHigh    = 54
	sideWide    = 450
	sideGap     = 20
	browseLeast = 1630
)

// titleList is the drawing's side of the list. Render owner only, but for the atomics.
type titleList struct {
	browseState
	revealed  int
	fresh     bool    // The list was not shown in the last frame.
	scroll    float32 // Where it was scrolled to.
	anchor    string  // The title that stays where it is on the screen when others come or go,
	anchorTop float32 // and where it was, at 100%.
	explained float32 // How high the explanation of the columns is, in pixels.

	search0  string // What is in the search field,
	found    int    // the finding it last got the keys for,
	searched bool   // and whether it had them in the last frame.

	forms formDrawing
	files filesDrawing

	dropDown bool // One is open in this frame,
	dropped  bool // and in the last one.
	covered  bool // A form, a dialog or a drop-down is open.
	stage    int  // What the dialog for deleting showed in the last frame.
	typing   bool // The keys are for one of these or the search.

	help  string // What is under the mouse, in this frame.
	still stillTexture
	about map[string][2]string // By file: what sourcesText and versionFacts say.
	seen  string               // The title whose versions were listed in the last frame.

	page  atomic.Int64
	on    atomic.Pointer[string] // What was clicked.
	asked atomic.Pointer[string] // The search.
}

var titlesShown titleList

// showTitles sets what the list shows. It runs on the render owner.
func showTitles(s browseState) {
	l := &titlesShown
	moved := float32(0)
	if l.anchor != "" && s.reveal == l.reveal {
		for i := range s.titles {
			if s.titles[i].Key == l.anchor {
				top := s.rowTop(i)
				moved, l.anchorTop = top-l.anchorTop, top
				break
			}
		}
	}
	l.browseState = s
	if moved != 0 {
		l.scroll += moved * rowScale
		l.fresh = true
	}
	ov.settle = 4
	C.overlay_dirty()
}

// rowScale is k of the last frame.
var rowScale float32 = 1

// sections reports whether there are headings over the easy ones and the others.
func (s *browseState) sections() bool { return s.easy > 0 && s.easy < len(s.titles) }

// rowTop is where a row begins, or with the number of titles where the last one ends, at 100%.
func (s *browseState) rowTop(i int) float32 {
	top := float32(i) * titleHigh
	if s.sections() {
		top += sectionHigh
		if i >= s.easy {
			top += sectionHigh
		}
	}
	return top
}

// rowAt is the row at a height of the list, or the next one.
func (s *browseState) rowAt(top float32) int {
	if s.sections() {
		if top -= sectionHigh; top >= float32(s.easy)*titleHigh {
			top = max(float32(s.easy)*titleHigh, top-sectionHigh)
		}
	}
	return max(0, min(int(top/titleHigh), len(s.titles)))
}

// clickOn asks for something about what, which clickedOn is then.
func clickOn(key int, what string) {
	titlesShown.on.Store(&what)
	click(key)
}

func clickedOn() string {
	if p := titlesShown.on.Load(); p != nil {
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
	l.fresh, l.searched, l.typing, l.covered, l.dropped, l.stage = true, false, false, false, false, 0
	l.forms.forget()
}

// helped is the button b, wide pixels wide or as wide as it needs. The line at the lower edge says what it does while
// the mouse is on it.
func (o *overlay) helped(b barButton, wide float32, help string) bool {
	pressed := o.button(b, wide)
	helps(help)
	return pressed
}

// about is such a button for something that the click is on.
func (o *overlay) about(b barButton, wide float32, help, what string) {
	key := b.key
	b.key = 0
	if o.helped(b, wide, help) {
		clickOn(key, what)
	}
}

// helps has the line at the lower edge explain the last thing while the mouse is on it.
func helps(s string) {
	if s != "" && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		titlesShown.help = s
	}
}

// tall is a frame padding with which buttons and fields are high units high.
func tall(high float32) func() {
	pad := (high*look.k - imgui.FontSize()) / 2
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(11*look.k, max(0, pad)))
	return func() { imgui.PopStyleVar() }
}

// buildBrowse is the whole window, w x h.
func (o *overlay) buildBrowse(w, h, scale float32) {
	l := &titlesShown
	k := setScale(min(pageScale(w, h, scale), w/browseLeast))
	rowScale = k
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(11*k, 4.8*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(0, 0))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(8*k, 6*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(4)
	const flags = imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoMove | imgui.WindowFlagsNoSavedSettings |
		imgui.WindowFlagsNoNav | imgui.WindowFlagsNoBringToFrontOnFocus | imgui.WindowFlagsNoFocusOnAppearing
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV("titles", nil, flags)
	defer imgui.End()
	o.cover(0, 0, w, h)

	l.typing, l.dropDown, l.help = false, false, ""
	switch {
	case buildShown.open(): // It covers all of this.
	case l.cleaning:
		o.markedPage(w, h, k)
	case l.empty():
		o.topBar(w, k)
		o.noFolders(w, h, k)
		o.sideWork(w-(edgeWide+sideWide)*k, h-edgeWide*k, sideWide*k, k)
	default:
		o.topBar(w, k)
		wide := w - (2*edgeWide+sideWide+sideGap)*k
		o.listBar(edgeWide*k, topHigh*k, wide, k)
		top, bottom := (topHigh+barHigh+headHigh)*k, h-footHigh*k
		o.tableHead(edgeWide*k, (topHigh+barHigh)*k, wide, k)
		l.explained = explainHigh(wide-14*k, k)
		imgui.SetCursorPos(imgui.NewVec2(edgeWide*k, top))
		imgui.BeginChildStrV("list", imgui.NewVec2(wide, bottom-top), 0, 0)
		o.rows(k)
		imgui.EndChild()
		o.explain(edgeWide*k, bottom, wide-14*k, k)
		o.shortcuts(edgeWide*k, bottom, wide-14*k, k)
		o.side(w-(edgeWide+sideWide)*k, topHigh*k, sideWide*k, h-(footHigh+1)*k, k)
	}
	foot := h - footHigh*k/2
	draw := imgui.WindowDrawList()
	right := w - (2*edgeWide+sideWide+sideGap)*k
	if l.work != "" && !l.cleaning && !buildShown.open() {
		wide := faceText.wide(l.work)
		right -= wide + 14*k
		faceText.write(draw, right+edgeWide*k, foot, textDim, l.work)
	}
	said, color := l.line, textBright
	if said == "" {
		said, color = l.help, textDim
	}
	if said == "" && l.cleaning {
		said = "Read down the left side. Nothing is deleted before you confirm."
	} else if said == "" && len(l.titles) > 0 {
		said = "Up and Down select a title, Enter opens the comparison."
	}
	if !buildShown.open() {
		faceText.line(draw, 34*k, foot, right-34*k, color, said)
	}
	placed("line", imgui.NewVec2(34*k, foot-10*k), imgui.NewVec2(right, foot+10*k))

	o.folderDialog(w, h, k)
	o.groupDialog(w, h, k)
	o.filesDialog(w, h, k)
	o.deleteDialog(l.deletion, w, h, k)
	o.buildPage(w, h, scale)
	setScale(k)
	o.connectDialog(l.connect, w, h, k)
	o.quitDialog(l.asking, l.moving, l.builds, w, h, k)
	l.dropped = l.dropDown
	l.covered = l.dropDown || l.form.id != 0 || l.group.id != 0 || l.dialog() || buildShown.open()
	if l.covered { // A press anywhere is for it, or closes it.
		l.typing = true
		o.items = append(o.items, pixelRect(0, 0, w, h))
	}
}

// topBar is the row at the top: the name of the program, the search, and what is not about a title.
func (o *overlay) topBar(w, k float32) {
	l := &titlesShown
	draw, middle := imgui.WindowDrawList(), float32(31)*k
	x := edgeWide * k
	x += brand(draw, x, 12*k, 38*k) + 12*k
	faceBrand.write(draw, x, middle, textBright, "frankenmux")
	x += faceBrand.wide("frankenmux") + 32*k

	files := barButton{label: "Open files...", key: keyOpenFiles, name: "Open files", dead: l.choosing}
	settings := barButton{label: "Settings...", key: keySettings, name: "Settings"}
	help := barButton{label: "Shortcuts", shortcut: "?", key: keyHelp, cap: true, on: o.bar.help}
	at, high := w-edgeWide*k, imgui.FrameHeight()
	put := func(b barButton, says string) {
		at -= b.space().X
		imgui.SetCursorPos(imgui.NewVec2(at, middle-high/2))
		o.helped(b, 0, says)
		at -= 12 * k
	}
	put(help, "Shows what each key does here.")
	if l.settable {
		put(settings, "Opens the settings.")
	}
	put(files, "Opens videos right away, without a folder in the list. Changes no file.")
	back, again, backHelp, againHelp := l.offers.buttons()
	back.cap, again.cap = true, true
	put(again, againHelp)
	put(back, backHelp)
	if !l.empty() {
		defer tall(32)()
		imgui.SetCursorPos(imgui.NewVec2(x, middle-imgui.FrameHeight()/2))
		o.search(min(460*k, .24*w, at-x), k)
	}
}

// noFolders is the list before there is a folder.
func (o *overlay) noFolders(w, h, k float32) {
	y := centered(imgui.WindowDrawList(), w/2, h/2-80*k, w*.9, strings.Split(titlesShown.middle, "\n")...) + 12*k
	add := barButton{label: "Add folder...", key: keyAddFolder, name: "Add folder", main: true}
	group := barButton{label: "Add group...", key: keyAddGroup, name: "Add group"}
	gap := imgui.CurrentStyle().ItemSpacing().X
	imgui.SetCursorPos(imgui.NewVec2((w-add.space().X-gap-group.space().X)/2, y))
	o.helped(add, 0, addFolderHelp)
	imgui.SameLine()
	o.helped(group, 0, addGroupHelp)
}

const (
	addFolderHelp = "Opens a form to add a folder with videos. Changes no file."
	addGroupHelp  = "Opens a form for a new group of folders. Changes no file."
)

// segment is one of several joined buttons, of which one is chosen.
type segment struct {
	label, name, help string
	wide              float32
	on                bool
	do                func()
}

// joined draws them from the cursor on, and returns their width.
func (o *overlay) joined(k float32, parts ...segment) float32 {
	from, high := imgui.CursorScreenPos(), imgui.FrameHeight()
	draw, x := imgui.WindowDrawList(), from.X
	for i, p := range parts {
		at, to := imgui.NewVec2(x, from.Y), imgui.NewVec2(x+p.wide, from.Y+high)
		imgui.SetCursorScreenPos(at)
		if imgui.InvisibleButton("##"+p.name, imgui.NewVec2(p.wide, high)) {
			p.do()
		}
		o.take(at, to)
		placed(p.name, at, to)
		helps(p.help)
		corners := imgui.DrawFlagsRoundCornersNone
		switch {
		case len(parts) == 1:
			corners = imgui.DrawFlagsRoundCornersAll
		case i == 0:
			corners = imgui.DrawFlagsRoundCornersLeft
		case i == len(parts)-1:
			corners = imgui.DrawFlagsRoundCornersRight
		}
		switch {
		case p.on:
			draw.AddRectFilledV(at, to, imgui.ColorU32Vec4(stateFill), buttonRound*k, corners)
		case imgui.IsItemHovered():
			draw.AddRectFilledV(at, to, imgui.ColorU32Vec4(faint(white, .08)), buttonRound*k, corners)
		}
		if i > 0 {
			draw.AddRectFilled(at, imgui.NewVec2(at.X+hairline(), to.Y), imgui.ColorU32Vec4(buttonLine))
		}
		if hasKeys() {
			draw.AddRectV(imgui.NewVec2(at.X+k, at.Y+k), imgui.NewVec2(to.X-k, to.Y-k), imgui.ColorU32Vec4(white), buttonRound*k, 2*k, 0)
		}
		word := faceButton.fit(p.label, p.wide-10*k)
		faceButton.write(draw, at.X+(p.wide-faceButton.wide(word))/2, at.Y+high/2, textBright, word)
		x = to.X
	}
	box(draw, from, imgui.NewVec2(x, from.Y+high), faint(black, 0), buttonLine, buttonRound)
	return x - from.X
}

// listBar is the choice of the group and of the titles.
func (o *overlay) listBar(x, y, wide, k float32) {
	l := &titlesShown
	imgui.SetCursorPos(imgui.NewVec2(x, y))
	x += o.joined(k,
		segment{l.last.Name, "Last group", "Shows the titles of " + l.last.Name + " only.", 150 * k, l.how.Group != "", func() { clickOn(keyGroupShow, l.last.ID) }},
		segment{"All groups", "All groups", "Shows the titles of all groups in one list.", 150 * k, l.how.Group == "", func() { clickOn(keyGroupShow, "") }}) + 16*k
	imgui.SetCursorPos(imgui.NewVec2(x, y))
	// The numbers change while the person works, and must not move anything.
	room := faceButton.wide(strings.Repeat("0", len(fmt.Sprint(l.several))))
	var parts []segment
	for s, help := range []string{"Shows every title with more than one version.", "Shows the titles that were never opened and are not done: what is left to do.", "Shows the titles that you marked as done."} {
		word := titles.Show(s).String()
		parts = append(parts, segment{fmt.Sprintf("%s %d", word, l.counts[s]), "Show " + word, help, faceButton.wide(word+" ") + room + 24*k, l.how.Show == titles.Show(s), func() { click(keyShowOnly + s) }})
	}
	o.joined(k, parts...)
}

// column is one of the table, x0 to x1 from the left edge of a row.
type column struct{ x0, x1 float32 }

const (
	columnTitle = iota
	columnVersions
	columnSize
	columnStatus
	columnEasy
	columnFiles
)

// columnsOf shares out a row that is wide.
func columnsOf(wide, k float32) (c [6]column) {
	const pad, gap = 14, 16
	least, share, at := [6]float32{260, 230, 90, 145, 180, 105}, [6]float32{1.15, 1, 0, 0, .8, 0}, float32(pad)
	fixed, all := float32(2*pad+5*gap), float32(0)
	for i := range least {
		if share[i] == 0 {
			fixed += least[i]
		}
		all += share[i]
	}
	each := max(0, wide/k-fixed) / all
	for i := range c {
		w := least[i]
		if share[i] > 0 {
			w = max(w, share[i]*each)
		}
		c[i] = column{at * k, (at + w) * k}
		at += w + gap
	}
	return c
}

// listWideOf is how wide the rows are in a list that is wide: beside them is the scroll bar, there or not.
func listWideOf(wide, k float32) float32 { return wide - 14*k }

var columnNames = [...]string{"Title", "Versions", "Size", "Status", "Easy note"}

// tableHead is the names of the columns. A click on one sorts by it.
func (o *overlay) tableHead(x, y, wide, k float32) {
	l := &titlesShown
	wide = listWideOf(wide, k)
	draw, middle, bottom := imgui.WindowDrawList(), y+16.5*k, y+headHigh*k
	draw.AddRectFilled(imgui.NewVec2(x, bottom-hairline()), imgui.NewVec2(x+wide, bottom), imgui.ColorU32Vec4(headLine))
	columns := columnsOf(wide, k)
	for i, c := range columns[:len(columnNames)] {
		by, name := titles.Columns[i], columnNames[i]
		sorted := l.how.By == by
		what := [...]string{"title", "the number of versions", "size", "status", "the easy ones"}[i]
		help := "Click to sort by " + what + "."
		switch {
		case sorted && !l.how.Down:
			help = "Click again for the other direction."
		case sorted:
			help = "Click again to stop sorting. The easy ones come first then."
		}
		word, asks := faceColumn.wide(name), float32(0)
		if by == titles.ByStatus || by == titles.ByEasy {
			asks = 23 * k
		}
		all := word + asks + 17*k
		left := x + c.x0
		if by == titles.BySize { // The numbers below end at the right.
			left = x + c.x1 - word - 17*k
		}
		imgui.SetCursorPos(imgui.NewVec2(left-6*k, y+2*k))
		if imgui.InvisibleButton("sort "+name, imgui.NewVec2(all+8*k, (headHigh-5)*k)) {
			click(keySortBy + i)
		}
		from, to := imgui.ItemRectMin(), imgui.ItemRectMax()
		o.take(from, to)
		placed("Sort "+name, from, to)
		color := textDim
		if hovered := imgui.IsItemHovered(); hovered || sorted {
			color = textBright
		}
		helps(help)
		faceColumn.write(draw, left, middle, color, name)
		if asks > 0 {
			at := imgui.NewVec2(left+word+14*k, middle)
			draw.AddCircleV(at, 8*k, imgui.ColorU32Vec4(color), 0, max(1, 1.2*k))
			faceNote.write(draw, at.X-faceNote.wide("?")/2, middle, color, "?")
			if imgui.IsItemHovered() {
				o.columnTip(by, k)
			}
		}
		arrow := func(up, on bool) {
			strong := float32(.3)
			if sorted {
				if strong = .2; on {
					strong = 1
				}
			}
			cx, cy, s := left+word+asks+11*k, middle+2*k, float32(1)
			if up {
				cy, s = middle-2*k, -1
			}
			a, b, c := imgui.NewVec2(cx-3.8*k, cy), imgui.NewVec2(cx+3.8*k, cy), imgui.NewVec2(cx, cy+s*5*k)
			draw.AddTriangleFilled(a, b, c, imgui.ColorU32Vec4(faint(textBright, strong)))
		}
		arrow(true, !l.how.Down)
		arrow(false, l.how.Down)
	}
}

// explained is a word of the table and what it means. status is that of its sign, or -1.
type explained struct {
	status      int
	word, means string
}

var (
	statusMeans = []explained{
		{0, "Not looked at", "You never opened it."},
		{1, "Looked at", "You opened it at least once. The app sets this."},
		{2, "Done", "You say so, with D. It leaves the list \"Not looked at\"; no file is touched. A new version of the film opens it again."},
	}
	easyMeans = []explained{
		{-1, "\"1 and 2 look the same\"", "Same size, and the same content in the places that were compared."},
		{-1, "\"2 is lower than 1\"", "In resolution and bit rate, and it has nothing that 1 lacks."},
	}
)

const easyIs = "Says why little has to be decided. It chooses nothing."

// meaningsHigh is how high meanings gets.
func meaningsHigh(list []explained, wide, k float32) (high float32) {
	words := float32(0)
	for _, e := range list {
		words = max(words, faceText.wide(e.word))
	}
	if list[0].status >= 0 { // All of them have a sign, or none.
		words += 24 * k
	}
	font, size := faceText.font()
	for _, e := range list {
		high += font.CalcTextSizeA(size, math.MaxFloat32, wide-words-13*k, e.means).Y + 3*k
	}
	return high
}

// explainWides are the widths of the two parts of the explanation, in a box this wide.
func explainWides(wide, k float32) (left, right float32) {
	left = (wide - 30*k) / 2
	return left, left - 24*k - explainGot.space().X - 14*k
}

// explainHigh is the height of that box, for all its lines at this width.
func explainHigh(wide, k float32) float32 {
	left, right := explainWides(wide, k)
	line, gap := imgui.TextLineHeight(), imgui.CurrentStyle().ItemSpacing().Y
	return line + gap + max(meaningsHigh(statusMeans, left, k), line+gap+meaningsHigh(easyMeans, right, k)) + 26*k
}

var explainGot = barButton{label: "Got it", key: keyGotIt, name: "Got it"}

// meanings writes them in two columns within wide, from the cursor on.
func meanings(list []explained, wide, k float32) {
	words := float32(0)
	for _, e := range list {
		words = max(words, faceText.wide(e.word))
	}
	at, draw := imgui.CursorScreenPos(), imgui.WindowDrawList()
	line := imgui.TextLineHeight()
	for _, e := range list {
		x := at.X
		if e.status >= 0 {
			lamp(draw, e.status, x+8*k, at.Y+line*parkMiddle, textBright, k)
			x += 24 * k
		}
		faceText.write(draw, x, at.Y+line*parkMiddle, textBright, e.word)
		x += words + 13*k
		imgui.SetCursorScreenPos(imgui.NewVec2(x, at.Y))
		imgui.PushTextWrapPosV(imgui.CursorPosX() + at.X + wide - x)
		text(textBright, e.means)
		imgui.PopTextWrapPos()
		at.Y += max(line, imgui.ItemRectMax().Y-imgui.ItemRectMin().Y) + 3*k
	}
	imgui.SetCursorScreenPos(at)
}

// columnTip explains a column at the mouse.
func (o *overlay) columnTip(by titles.Column, k float32) {
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(14*k, 11*k))
	imgui.PushStyleVarFloat(imgui.StyleVarPopupBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, buttonRound*k)
	imgui.PushStyleColorVec4(imgui.ColPopupBg, infoBack)
	imgui.PushStyleColorVec4(imgui.ColBorder, infoLine)
	defer func() { imgui.PopStyleColorV(2); imgui.PopStyleVarV(3) }()
	imgui.SetNextWindowSizeV(imgui.NewVec2(520*k, 0), imgui.CondAlways)
	if !imgui.BeginTooltip() {
		return
	}
	if by == titles.ByStatus {
		meanings(statusMeans, 490*k, k)
	} else {
		text(textBright, easyIs)
		meanings(easyMeans, 490*k, k)
	}
	imgui.Dummy(imgui.NewVec2(1, 0))
	imgui.EndTooltip()
}

// explain is the same for both columns, over the lower end of the list, until the person has read it.
func (o *overlay) explain(x, bottom, wide, k float32) {
	l := &titlesShown
	if l.how.Explained || len(l.titles) == 0 || o.fade > 0 {
		return
	}
	high := l.explained
	imgui.SetCursorPos(imgui.NewVec2(x, bottom-high-6*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(15*k, 13*k))
	defer imgui.PopStyleVar()
	imgui.PushStyleVarFloat(imgui.StyleVarChildRounding, cardRound*k)
	defer imgui.PopStyleVar()
	imgui.PushStyleColorVec4(imgui.ColChildBg, dialogBack)
	imgui.BeginChildStrV("explain", imgui.NewVec2(wide, high), imgui.ChildFlagsAlwaysUseWindowPadding, imgui.WindowFlagsNoScrollbar|imgui.WindowFlagsNoScrollWithMouse)
	imgui.PopStyleColor()
	at := imgui.WindowPos()
	box(imgui.WindowDrawList(), at, imgui.NewVec2(at.X+wide, at.Y+high), faint(black, 0), dialogLine, cardRound)
	got, inner := explainGot, wide-30*k
	left, right := explainWides(wide, k)
	start := imgui.CursorScreenPos()
	line := imgui.TextLineHeight()
	textIn(faceSection, line, textBright, "Status")
	meanings(statusMeans, left, k)
	second := start.X + left + 24*k
	imgui.SetCursorScreenPos(imgui.NewVec2(second, start.Y))
	textIn(faceSection, line, textBright, "Easy note")
	imgui.SetCursorScreenPos(imgui.NewVec2(second, imgui.CursorScreenPos().Y))
	text(textBright, easyIs)
	imgui.SetCursorScreenPos(imgui.NewVec2(second, imgui.CursorScreenPos().Y))
	meanings(easyMeans, right, k)
	imgui.SetCursorScreenPos(imgui.NewVec2(start.X+inner-got.space().X, start.Y))
	o.helped(got, 0, "Hides these lines. Point at the head of a column to read them again.")
	imgui.EndChild()
}

// shortcuts is what the keys do here, over the lower end of the list. The mouse goes through it.
func (o *overlay) shortcuts(x, bottom, wide, k float32) {
	if o.fade <= 0 {
		return
	}
	keys := keysWithoutButton(barState{browse: true}, false)
	const across, line = 3, 31
	high := float32((len(keys)+across-1)/across*line+62) * k
	imgui.SetCursorPos(imgui.NewVec2(x, bottom-high-6*k))
	imgui.PushStyleVarFloat(imgui.StyleVarAlpha, o.fade)
	defer imgui.PopStyleVar()
	imgui.BeginChildStrV("shortcuts", imgui.NewVec2(wide, high), 0, imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoScrollbar)
	defer imgui.EndChild()
	draw, at := imgui.WindowDrawList(), imgui.WindowPos()
	to := imgui.NewVec2(at.X+wide, at.Y+high)
	box(draw, at, to, faint(overFilm, o.fade), faint(dialogLine, o.fade), cardRound)
	placed("keys", at, to)
	end := faceSection.wide("Shortcuts")
	faceSection.write(draw, at.X+15*k, at.Y+26*k, faint(textBright, o.fade), "Shortcuts")
	faceText.write(draw, at.X+15*k+end+12*k, at.Y+26*k, faint(textDim, o.fade), "List of titles")
	each := (wide - 30*k) / across
	for i, key := range keys {
		left, y := at.X+15*k+float32(i%across)*each, at.Y+(46+float32(i/across)*line+line/2)*k
		most := left + each - 12*k
		for _, one := range strings.Split(key.keys, " / ") {
			keyCap(draw, left, y, faint(textBright, o.fade), one)
			left += capWide(one) + 4*k
		}
		faceText.line(draw, left+6*k, y, most-left-6*k, faint(textBright, o.fade), key.edge)
	}
}

// lamp is the sign of a status, with its middle at x, y.
func lamp(draw *imgui.DrawList, status int, x, y float32, color imgui.Vec4, k float32) {
	at, col := imgui.NewVec2(x, y), imgui.ColorU32Vec4(color)
	switch status {
	case 2:
		draw.AddCircleFilledV(at, 6.6*k, col, 0)
		for _, p := range [][2]float32{{-3.1, .3}, {-.9, 2.7}, {3.1, -2.4}} {
			draw.PathLineTo(imgui.NewVec2(x+p[0]*k, y+p[1]*k))
		}
		draw.PathStrokeV(imgui.ColorU32Vec4(pageBack), 1.8*k, 0)
	case 1:
		draw.PathArcTo(at, 5.6*k, -math.Pi/2, math.Pi/2)
		draw.PathFillConvex(col)
		fallthrough
	default:
		draw.AddCircleV(at, 5.6*k, col, 0, 1.4*k)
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
	pushField(k)
	from := imgui.CursorScreenPos()
	imgui.SetNextItemWidth(wide)
	edited := imgui.InputTextWithHint("##find", "Find a title or a year", &l.search0, imgui.InputTextFlagsEscapeClearsAll, nil)
	popField()
	to := imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight())
	o.take(from, to)
	placed("Find", from, to)
	helps("Shows the titles that have these words in them. Escape empties it.")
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
	if l.searched = imgui.IsItemActive(); !l.searched && l.search0 == "" {
		keyCap(imgui.WindowDrawList(), to.X-9*k-capWide("F"), (from.Y+to.Y)/2, textDim, "F")
	}
	l.typing = l.typing || l.searched
}

// pushField has fields and drop-downs look like places to put something in.
func pushField(k float32) {
	imgui.PushStyleVarFloat(imgui.StyleVarFrameBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarFrameRounding, buttonRound*k)
}

func popField() { imgui.PopStyleVarV(2) }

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
		if imgui.SelectableBoolV(fmt.Sprint(s, "##", i), i == at, 0, imgui.NewVec2(0, 0)) {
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

// rows is the table, in a child window of its own.
func (o *overlay) rows(k float32) {
	l := &titlesShown
	at, size := imgui.WindowPos(), imgui.WindowSize()
	if l.middle != "" {
		centered(imgui.WindowDrawList(), at.X+size.X/2, at.Y+size.Y/3, size.X*.9, strings.Split(l.middle, "\n")...)
	}
	all := l.rowTop(len(l.titles)) * k
	if len(l.titles) > 0 {
		all += 14 * k
		if !l.how.Explained {
			all += l.explained + 34*k
		}
	}
	if l.fresh {
		l.fresh = false
		imgui.SetScrollYFloat(max(0, min(l.scroll, all-size.Y)))
		o.settle = 4
	}
	scroll, room := imgui.ScrollY(), size.Y
	if !l.how.Explained {
		room -= l.explained + 6*k
	}
	if l.revealed != l.reveal {
		l.revealed = l.reveal
		from := l.rowTop(l.at) * k
		to := max(0, min(scroll, from), from+titleHigh*k-room)
		if l.at == 0 {
			to = 0 // With its heading.
		}
		if to != scroll {
			imgui.SetScrollYFloat(to)
			scroll = to
			o.settle = 4
		}
	}
	l.scroll = scroll
	l.page.Store(int64(room/(titleHigh*k)) - 1)
	first, last := l.rowAt(scroll/k), min(len(l.titles), l.rowAt((scroll+size.Y)/k)+1)
	l.anchor = ""
	draw, wide := imgui.WindowDrawList(), listWideOf(size.X, k)
	top := at.Y - scroll
	if l.sections() {
		for _, s := range []struct {
			top  float32
			name string
			n    int
		}{{0, "Easy ones", l.easy}, {l.rowTop(l.easy) - sectionHigh, "The others", len(l.titles) - l.easy}} {
			y := top + (s.top+sectionHigh-17)*k
			faceSection.write(draw, at.X+14*k, y, textBright, s.name)
			faceNote.write(draw, at.X+14*k+faceSection.wide(s.name)+10*k, y, textDim, fmt.Sprint(s.n))
			under := top + (s.top+sectionHigh)*k
			draw.AddRectFilled(imgui.NewVec2(at.X, under-hairline()), imgui.NewVec2(at.X+wide, under), imgui.ColorU32Vec4(sideLine))
		}
	}
	hint := !l.how.Explained && imgui.MousePos().Y > at.Y+room // The mouse is on the explanation.
	for i := first; i < last; i++ {
		y := l.rowTop(i)
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X, top+y*k))
		hovered := o.title(i, wide, hint, k)
		if hovered || l.anchor == "" && (l.chosen && i == l.at || scroll > 0 && y*k >= scroll) {
			l.anchor, l.anchorTop = l.titles[i].Key, y
		}
	}
	imgui.SetCursorPosY(0)
	imgui.Dummy(imgui.NewVec2(1, all))
	o.takeScrollBar()
}

// title is one row. It reports whether the mouse is on it.
func (o *overlay) title(i int, wide float32, hint bool, k float32) bool {
	l := &titlesShown
	f := &l.titles[i]
	imgui.PushIDStr(f.Key)
	defer imgui.PopID()
	at, high := imgui.CursorScreenPos(), titleHigh*k
	to := imgui.NewVec2(at.X+wide, at.Y+high)
	c := columnsOf(wide, k)
	files := barButton{label: "View files", key: keyViewTitle, name: "View files " + f.Key}
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X+c[columnFiles].x0, at.Y+(high-imgui.FrameHeight())/2))
	draw := imgui.WindowDrawList()
	hovered := !l.covered && !hint && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(at, to)
	line := hairline()
	switch {
	case i == l.at:
		draw.AddRectFilled(at, to, imgui.ColorU32Vec4(selectedBack))
		draw.AddRectFilled(at, imgui.NewVec2(at.X+3.5*k, to.Y), imgui.ColorU32Vec4(white))
	case hovered:
		draw.AddRectFilled(at, to, imgui.ColorU32Vec4(rowHover))
	}
	draw.AddRectFilled(imgui.NewVec2(at.X, to.Y-line), to, imgui.ColorU32Vec4(rowLine))
	o.about(files, c[columnFiles].x1-c[columnFiles].x0, "Shows every file of this title: full name, folder, facts, tracks, size and date. Changes no file.", f.Key)

	// The row itself is behind its button.
	imgui.SetCursorScreenPos(at)
	if imgui.InvisibleButton("title", imgui.NewVec2(c[columnFiles].x0-8*k, high-line)) {
		if imgui.CurrentIO().MouseClickedLastCount()[0] >= 2 {
			clickOn(keyOpenTitle, f.Key)
		} else {
			clickOn(keySelectTitle, f.Key)
		}
	}
	o.take(at, imgui.NewVec2(at.X+c[columnFiles].x0-8*k, to.Y))
	placed("title "+f.Key, at, imgui.NewVec2(at.X+c[columnFiles].x0-8*k, to.Y))
	if f.Easy != "" {
		helps(f.Easy + ". A double click opens the comparison.")
	} else {
		helps("A click selects this title, a double click or Enter opens the comparison.")
	}

	bright, dim, y := textBright, textDim, at.Y+high/2
	if f.Done {
		bright = textDone
	}
	cell := func(n int) (x, room float32) { return at.X + c[n].x0, c[n].x1 - c[n].x0 }
	x, room := cell(columnTitle)
	year := ""
	if f.Year > 0 {
		year = fmt.Sprint(f.Year)
		room -= faceYear.wide(year) + 6*k
	}
	x = faceTitle.line(draw, x, y, room, bright, f.Name)
	faceYear.write(draw, x+6*k, y, dim, year)
	x, room = cell(columnVersions)
	n := fmt.Sprint(f.Count())
	faceText.write(draw, x, y, bright, n)
	n += " "
	faceText.line(draw, x+faceText.wide(n), y, room-faceText.wide(n), dim, l.sources(f))
	x, room = cell(columnSize)
	size := spaceText(f.Size)
	faceText.write(draw, x+room-faceText.wide(size), y, bright, size)
	x, room = cell(columnStatus)
	status := f.Status()
	lamp(draw, status, x+8*k, y, bright, k)
	faceText.write(draw, x+24*k, y, bright, statusMeans[status].word)
	x, room = cell(columnEasy)
	faceNote.line(draw, x, y, room, textNote, f.Note)
	return hovered
}

// sources is sourcesText, which is slow, kept for as long as the files are the same.
func (l *titleList) sources(f *titles.Title) string {
	key := f.Key
	mark := fmt.Sprint(f.Size, f.Count(), len(f.Marked))
	for i := range f.Versions {
		if f.Versions[i].Facts != nil {
			mark += "f"
		}
	}
	if was, ok := l.about[key]; ok && was[0] == mark {
		return was[1]
	}
	if l.about == nil || len(l.about) > 2000 {
		l.about = map[string][2]string{}
	}
	s := sourcesText(f.Files())
	l.about[key] = [2]string{mark, s}
	return s
}
