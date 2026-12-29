// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The drawing of what cleanup.go has: the buttons of a version, the line about a move, the
// page with the marked files, and the dialogs.

var marksDrawn atomic.Pointer[[]titles.Marked] // Those in the page when its button was pressed.

func drawnMarks() []titles.Marked {
	if p := marksDrawn.Load(); p != nil {
		return *p
	}
	return nil
}

// tip explains the last button while the mouse is on it.
func tip(s string) {
	if s != "" && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		tipHere(s)
	}
}

// tipHere says s at the mouse, unless it is empty.
func tipHere(s string) {
	if s == "" {
		return
	}
	k := look.k
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(10*k, 7*k))
	imgui.PushStyleVarFloat(imgui.StyleVarPopupBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, buttonRound*k)
	imgui.PushStyleColorVec4(imgui.ColPopupBg, infoBack)
	imgui.PushStyleColorVec4(imgui.ColBorder, infoLine)
	faceText.push() // Also for what has another font.
	defer func() { imgui.PopFont(); imgui.PopStyleColorV(2); imgui.PopStyleVarV(3) }()
	if imgui.BeginTooltip() {
		imgui.PushTextWrapPosV(20 * imgui.FontSize())
		text(textBright, s)
		imgui.PopTextWrapPos()
		imgui.EndTooltip()
	}
}

// movingLine is a line about the moves in the current window, wide units wide, with the
// button that cancels the one that runs.
func (o *overlay) movingLine(s string, wide float32) {
	from := imgui.CursorScreenPos()
	cancel := barButton{label: "Cancel", key: keyCancelMove, name: "Cancel move"}
	room := wide - cancel.space().X - imgui.CurrentStyle().ItemSpacing().X
	imgui.AlignTextToFramePadding()
	imgui.PushClipRect(from, imgui.NewVec2(from.X+room, from.Y+imgui.FrameHeight()), true)
	text(textBright, s)
	imgui.PopClipRect()
	imgui.SetCursorScreenPos(imgui.NewVec2(from.X+wide-cancel.space().X, from.Y))
	o.button(cancel, 0)
}

// say writes a sentence over the top of the picture, in as many lines as it needs. The
// mouse goes through it.
func (o *overlay) say(s string, x, y, w, k float32) {
	k = setScale(k)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(14*k, 10*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, cardRound*k)
	defer imgui.PopStyleVarV(3)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, infoBack)
	imgui.PushStyleColorVec4(imgui.ColBorder, infoLine)
	defer imgui.PopStyleColorV(2)
	wrap := min(w*.9-28*k, 620*k)
	imgui.SetNextWindowPosV(imgui.NewVec2(x+w/2, y+24*k), imgui.CondAlways, imgui.NewVec2(.5, 0))
	imgui.BeginV("message", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	imgui.PushTextWrapPosV(imgui.CursorPosX() + wrap)
	faceTitle.push()
	text(textBright, s)
	imgui.PopFont()
	imgui.PopTextWrapPos()
}

// dialog is a dialog in the middle of the window, w x h, over all else. It opens when open
// is set and closes when it no longer is. fill draws what is in it; fresh is that it has
// just opened.
func (o *overlay) dialog(title string, open bool, wide, w, h, k float32, fill func(fresh bool)) {
	if open && !imgui.IsPopupOpenStr(title) {
		imgui.OpenPopupStr(title)
	}
	shown, end := beginDialog(title, wide, w, h, k)
	defer end()
	if !shown {
		return
	}
	if !open {
		imgui.CloseCurrentPopup()
		return
	}
	fill(imgui.IsWindowAppearing())
}

const dialogFlags = imgui.WindowFlagsNoMove | imgui.WindowFlagsNoResize | imgui.WindowFlagsNoCollapse | imgui.WindowFlagsNoSavedSettings

// beginDialog begins a dialog. end ends it, shown or not.
func beginDialog(title string, wide, w, h, k float32) (shown bool, end func()) {
	k = setScale(k)
	imgui.SetNextWindowPosV(imgui.NewVec2(w/2, h/2), imgui.CondAlways, imgui.NewVec2(.5, .5))
	imgui.SetNextWindowSizeV(imgui.NewVec2(min(wide*k, w*.95), 0), imgui.CondAlways)
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, cardRound*k)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(16*k, 14*k))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(8*k, 10*k))
	imgui.PushStyleColorVec4(imgui.ColPopupBg, dialogBack)
	imgui.PushStyleColorVec4(imgui.ColBorder, dialogLine)
	// The title of a dialog is a heading.
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(16*k, 8*k))
	faceHeading.push()
	shown = imgui.BeginPopupModalV(title, nil, dialogFlags)
	imgui.PopFont()
	imgui.PopStyleVar()
	return shown, func() {
		if shown {
			imgui.EndPopup()
		}
		imgui.PopStyleColorV(2)
		imgui.PopStyleVarV(4)
	}
}

// answers are the buttons at the lower right of a dialog. The last one has the keys at
// first, so that Enter is the harmless one, and Escape is the same.
func (o *overlay) answers(fresh bool, buttons ...barButton) {
	wide := float32(0)
	for _, b := range buttons {
		wide += b.space().X + imgui.CurrentStyle().ItemSpacing().X
	}
	imgui.SetCursorPosX(imgui.CursorPosX() + imgui.ContentRegionAvail().X - wide + imgui.CurrentStyle().ItemSpacing().X)
	for i, b := range buttons {
		if i > 0 {
			imgui.SameLine()
		}
		if fresh && i == len(buttons)-1 {
			imgui.SetKeyboardFocusHere()
			imgui.SetNavCursorVisible(true)
			o.settle = max(o.settle, 4)
		}
		o.button(b, 0)
	}
	if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		click(buttons[len(buttons)-1].key)
	}
}

// quitDialog is the question before quitting while a file is being moved or built.
func (o *overlay) quitDialog(open bool, moving string, building bool, w, h, k float32) {
	title := "A file is still being moved###quit"
	if building {
		title = "A final file is still being built###quit"
	}
	o.dialog(title, open, 520, w, h, k, func(fresh bool) {
		imgui.PushTextWrapPosV(0)
		if building {
			text(textBright, buildShown.list.sign.text+": "+buildShown.list.sign.title)
			text(textDim, "If you stop it, nothing is left of the new file, and what you chose is still there.")
		}
		if moving != "" {
			text(textBright, moving)
			text(textDim, "If you stop it, the file stays where it was, and what was copied so far is removed.")
		}
		imgui.PopTextWrapPos()
		o.answers(fresh, barButton{label: "Stop and quit", key: keyStopQuit, name: "Stop and quit"}, barButton{label: "Keep going", key: keyGoOn, name: "Keep going"})
	})
}

// deleteDialog is the question before deleting, the progress and the result.
func (o *overlay) deleteDialog(d deletion, w, h, k float32) {
	l := &titlesShown
	stage := d.id * 4
	switch {
	case d.ended:
		stage += 2
	case d.running:
		stage++
	}
	fresh := l.stage != stage
	l.stage = stage
	o.dialog("Delete for good###delete", d.id != 0, 560, w, h, k, func(appearing bool) {
		fresh = fresh || appearing
		imgui.PushTextWrapPosV(0)
		defer imgui.PopTextWrapPos()
		// lines is a list that scrolls when it is long.
		type line struct {
			color imgui.Vec4
			s     string
		}
		lines := func(id string, list []line) {
			if len(list) == 0 {
				return
			}
			gap, high := 3*k, 4*k
			for _, l := range list {
				high += imgui.CalcTextSizeV(l.s, false, imgui.ContentRegionAvail().X-20*k).Y + gap
			}
			imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(gap, gap))
			imgui.BeginChildStrV(id, imgui.NewVec2(0, min(high, h*.5)), 0, 0)
			imgui.PushTextWrapPosV(0)
			for _, l := range list {
				text(l.color, l.s)
			}
			imgui.PopTextWrapPos()
			imgui.EndChild()
			imgui.PopStyleVar()
		}
		switch {
		case d.ended:
			done, not := d.result()
			text(textBright, done)
			var list []line
			for _, s := range not {
				list = append(list, line{textBad, s})
			}
			lines("not", list)
			o.answers(fresh, barButton{label: "Close", key: keyDeleteNo, name: "Delete close"})
		case d.running:
			n := min(len(d.out)+1, len(d.files))
			s := fmt.Sprintf("Deleting file %d of %d", n, len(d.files))
			if d.stopping {
				s = "Stopping after this file..."
			}
			text(textBright, s)
			wide := imgui.ContentRegionAvail().X
			percentBar(imgui.WindowDrawList(), imgui.CursorScreenPos(), wide, 8*k, float32(len(d.out))/float32(len(d.files)))
			imgui.Dummy(imgui.NewVec2(wide, 8*k))
			o.answers(fresh, barButton{label: "Stop", key: keyDeleteStop, name: "Delete stop"})
		default:
			text(textBright, d.question())
			var list []line
			for _, f := range d.about() {
				list = append(list, line{textBright, f[0]}, line{textDim, "In " + f[1]})
			}
			lines("which", list)
			o.answers(fresh, barButton{label: "Delete", key: keyDeleteYes, name: "Delete yes", bad: true}, barButton{label: "Cancel", key: keyDeleteNo, name: "Delete no"})
		}
	})
}

// Sizes of the page with the marked files at 100% display scaling, in a window of 1920 x 1080.
const (
	marksEdge     = 26
	marksHead     = 98  // What is above the list,
	marksFoot     = 118 // and below it.
	markCard      = 83
	staysCard     = 63
	markGap       = 7
	marksTitle    = 46 // From the line above a title to its cards.
	marksUnder    = 17
	marksLeftPart = .5455 // Of the room for both columns.
)

// markedTitle is the marked files of a title, and what stays of it.
type markedTitle struct {
	marks []titles.Marked
	high  float32
}

// markedTitles are those of all the files, which are in the order of the titles.
func markedTitles(marks []titles.Marked) (out []markedTitle) {
	for i, m := range marks {
		if i == 0 || marks[i-1].Key != m.Key {
			out = append(out, markedTitle{})
		}
		t := &out[len(out)-1]
		t.marks = append(t.marks, m)
	}
	for i := range out {
		t := &out[i]
		left, right := len(t.marks)*(markCard+markGap), max(1, len(t.marks[0].Stays))*(staysCard+markGap)
		t.high = marksTitle + float32(max(left, right)) - markGap + marksUnder
	}
	return out
}

// markedPage is the marked files instead of the titles: at the left what is marked, at the right
// what stays.
func (o *overlay) markedPage(w, h, k float32) {
	l, draw := &titlesShown, imgui.WindowDrawList()
	marks, size := l.inPage()
	edge := marksEdge * k
	back := barButton{label: "Titles", shortcut: "Esc", key: keyMarkedBack, cap: true, name: "Marked back"}
	help := "Goes back to the list of titles."
	if l.compared {
		back.label, help = "Back to the comparison", "Goes back to the comparison."
	}
	at := w - 20*k - back.space().X
	imgui.SetCursorPos(imgui.NewVec2(at, 21*k))
	o.helped(back, 0, help)
	undo, redo, undoHelp, redoHelp := l.offers.buttons()
	undo.cap, redo.cap = true, true
	at -= redo.space().X + 12*k
	imgui.SetCursorPos(imgui.NewVec2(at, 21*k))
	o.helped(redo, 0, redoHelp)
	at -= undo.space().X + 12*k
	imgui.SetCursorPos(imgui.NewVec2(at, 21*k))
	o.helped(undo, 0, undoHelp)
	of := "All titles"
	if l.only.key != "" {
		of = l.only.name
		all := barButton{label: fmt.Sprintf("Show all titles (%d)", len(l.marks)), key: keyMarkedAll, name: "Marked all"}
		at -= all.space().X + 12*k
		imgui.SetCursorPos(imgui.NewVec2(at, 21*k))
		o.helped(all, 0, "Shows the marked files of all titles.")
	}
	x := 21 * k
	faceHeading.write(draw, x, 37*k, textBright, "Marked files")
	x += faceHeading.wide("Marked files") + 10*k
	faceHeadingLight.line(draw, x, 37*k, at-20*k-x, textDim, of)

	wide := w - 2*edge
	left := (wide - 24*k) * marksLeftPart
	right := left + 24*k // Where the second column begins.
	faceColumn.write(draw, edge, 79*k, textDim, "Marked for deletion")
	faceColumn.write(draw, edge+right, 79*k, textDim, "Stays")
	draw.AddRectFilled(imgui.NewVec2(0, marksHead*k-hairline()), imgui.NewVec2(w, marksHead*k), imgui.ColorU32Vec4(headLine))

	bottom := h - marksFoot*k
	imgui.SetCursorPos(imgui.NewVec2(edge, marksHead*k))
	imgui.BeginChildStrV("marks", imgui.NewVec2(w-edge, bottom-marksHead*k), 0, 0)
	list, from, scroll, room := imgui.WindowDrawList(), imgui.CursorScreenPos(), imgui.ScrollY(), imgui.WindowHeight()
	y := float32(0)
	for _, t := range markedTitles(marks) {
		if y+t.high*k >= scroll && y <= scroll+room {
			o.markedTitle(list, t, from.X, from.Y+y, left, right, wide, k)
		}
		y += t.high * k
	}
	if len(marks) == 0 {
		faceText.write(list, from.X, from.Y+30*k, textDim, "No file is marked.")
	}
	imgui.SetCursorScreenPos(from)
	imgui.Dummy(imgui.NewVec2(1, y))
	o.takeScrollBar()
	imgui.EndChild()

	middle := h - 73*k
	done := tall(38)
	defer done()
	ask := barButton{label: "Delete for good...", key: keyDeleteAsk, name: "Delete for good", dead: len(marks) == 0}
	end := w - edge - ask.space().X
	imgui.SetCursorPos(imgui.NewVec2(end, middle-imgui.FrameHeight()/2))
	o.helped(ask, 0, "Lists these files once more and asks before it deletes them.")
	if imgui.IsItemActivated() { // What was in sight at the press is what is meant, whatever is marked before the release.
		marksDrawn.Store(&marks)
	}
	if len(marks) > 0 {
		s := counted(len(marks), "file") + ", " + spaceText(size) + ". "
		faceStrong.write(draw, edge, middle, textBright, s)
		x := edge + faceStrong.wide(s)
		faceText.line(draw, x, middle, end-20*k-x, textDim, "Each title keeps at least one version. Deleted files do not go to the trash.")
	}
}

// markedTitle is one title with its cards.
func (o *overlay) markedTitle(draw *imgui.DrawList, t markedTitle, x, y, left, right, wide, k float32) {
	l, first := &titlesShown, &t.marks[0]
	name := faceSection.line(draw, x, y+28*k, wide-80*k, textBright, first.Name)
	if first.Year > 0 {
		faceSectionLight.write(draw, name+5*k, y+28*k, textDim, fmt.Sprint(first.Year))
	}
	top := y + marksTitle*k
	for i := range t.marks {
		o.markedFile(draw, &t.marks[i], x, top+float32(i)*(markCard+markGap)*k, left, k)
	}
	for i, f := range first.Stays {
		at := imgui.NewVec2(x+right, top+float32(i)*(staysCard+markGap)*k)
		to := imgui.NewVec2(x+wide, at.Y+staysCard*k)
		box(draw, at, to, faint(black, 0), plainLine, buttonRound)
		ticket(draw, cmp.Or(f.Number, versionNumber(f.Path)), at.X+12*k, (at.Y+to.Y-ticketHigh(ticketNormal))/2, ticketNormal*k)
		facts := joinedFacts(versionFacts(f), spaceText(f.Size))
		if l.inMain(f.Path) {
			facts += ", main folder"
		}
		inner := to.X - 12*k - at.X - 78*k
		faceText.line(draw, at.X+78*k, at.Y+21*k, inner, textBright, baseName(f.Path))
		faceText.line(draw, at.X+78*k, at.Y+42*k, inner, textDim, facts)
	}
	if len(first.Stays) == 0 {
		faceText.line(draw, x+right, top+staysCard*k/2, wide-right, textBright, "No other version is left, so this file will not be deleted.")
	}
	under := y + t.high*k
	draw.AddRectFilled(imgui.NewVec2(x, under-hairline()), imgui.NewVec2(x+wide, under), imgui.ColorU32Vec4(sideLine))
}

func joinedFacts(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ", ")
}

// markedFile is the card of a marked file.
func (o *overlay) markedFile(draw *imgui.DrawList, m *titles.Marked, x, y, wide, k float32) {
	imgui.PushIDStr(m.Path)
	defer imgui.PopID()
	box(draw, imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+markCard*k), markedBack, markedFill, buttonRound)
	ticket(draw, cmp.Or(m.Number, versionNumber(m.Path)), x+12*k, y+(markCard*k-ticketHigh(ticketNormal))/2, ticketNormal*k)
	unmark := barButton{label: "Unmark", key: keyUnmarkFile, name: "Unmark " + m.Path}
	end := x + wide - 12*k - unmark.space().X
	inner := end - 12*k - x - 78*k
	faceStrong.line(draw, x+78*k, y+21*k, inner, textBright, baseName(m.Path))
	folder := filepath.Dir(m.Path)
	short := shortPath(folder, func(s string) bool { return faceText.wide(s) <= inner })
	faceText.write(draw, x+78*k, y+42*k, textOnRed, short)
	if short != folder || faceStrong.wide(baseName(m.Path)) > inner {
		imgui.SetCursorScreenPos(imgui.NewVec2(x+78*k, y))
		imgui.Dummy(imgui.NewVec2(inner, markCard*k))
		tip(m.Path)
	}
	faceText.line(draw, x+78*k, y+62*k, inner, textBright, joinedFacts(versionFacts(m.File), spaceText(m.Size)))
	imgui.SetCursorScreenPos(imgui.NewVec2(end, y+(markCard*k-imgui.FrameHeight())/2))
	o.about(unmark, 0, "Takes the mark away, so this file stays.", m.Path)
}
