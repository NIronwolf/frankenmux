// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"fmt"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The drawing of what cleanup.go has: the buttons of a version, the line about a move, the
// page with the marked files, and the dialogs.

var (
	markPointed atomic.Pointer[string]          // The marked file whose button the mouse is on.
	marksDrawn  atomic.Pointer[[]titles.Marked] // Those in the page when its button was pressed.
)

func pointedMark() string {
	if p := markPointed.Load(); p != nil {
		return *p
	}
	return ""
}

func drawnMarks() []titles.Marked {
	if p := marksDrawn.Load(); p != nil {
		return *p
	}
	return nil
}

// tip explains the last button while the mouse is on it.
func tip(s string) {
	if s == "" || !imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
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

// careLine is the last line of a version in the panel, wide units wide: where it is, and
// the buttons for marking and moving it.
func (o *overlay) careLine(i int, wide float32) {
	r := o.panel.rows[i]
	c := r.care
	from := imgui.CursorScreenPos()
	style := imgui.CurrentStyle()
	mark := barButton{label: "Mark for deletion", key: keyMarkFile + i, room: "Mark for deletion", name: fmt.Sprint("Mark ", i)}
	help := "Marks it for deletion. Nothing is deleted yet: that is done with the button Marked files below."
	if r.marked {
		mark.label, mark.bad, help = "Marked", true, "Marked for deletion. A click takes the mark away."
	}
	if i == o.panel.sides[1] {
		mark.shortcut = "Del"
	}
	off := c.off
	if off == "" && !r.marked {
		off = r.kept
	}
	if off != "" {
		help = off
	}
	mark.dead = off != ""
	move := barButton{label: "Move to main library", key: keyMoveFile + i, name: fmt.Sprint("Move ", i), dead: c.off != ""}
	if move.space().X+style.ItemSpacing().X+mark.space().X > wide {
		move.label = "Move to main"
	}
	size := mark.space().X
	at := from.X + wide - size
	imgui.SetCursorScreenPos(imgui.NewVec2(at, from.Y))
	o.button(mark, size)
	tip(help)
	imgui.SetCursorScreenPos(imgui.NewVec2(from.X, from.Y+style.FramePadding().Y))
	switch {
	case c.main:
		mainWord()
	case r.marked:
	case c.moving != "":
		text(textBright, c.moving)
	case c.move:
		imgui.SetCursorScreenPos(from)
		o.button(move, 0)
		tip(cmp.Or(c.off, "Moves this file to the main library"))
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

// movingBox is that below the panel: x, y, w, h.
func (o *overlay) movingBox(x, y, w, h float32) {
	o.lowBox("moving", x, y, w, h, func(wide float32) { o.movingLine(o.bar.moving, wide) })
}

// say writes a sentence over the top of the picture, in as many lines as it needs. The
// mouse goes through it.
func (o *overlay) say(x, y, w, k float32) {
	k = setScale(k)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(14*k, 10*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, hairline())
	imgui.PushStyleVarFloat(imgui.StyleVarWindowRounding, cardRound*k)
	defer imgui.PopStyleVarV(3)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, infoBack)
	imgui.PushStyleColorVec4(imgui.ColBorder, infoLine)
	defer imgui.PopStyleColorV(2)
	wrap := min(w*.9-28*k, 620*k)
	// Below the line that the sync and the like are told in.
	imgui.SetNextWindowPosV(imgui.NewVec2(x+w/2, y+104*k), imgui.CondAlways, imgui.NewVec2(.5, 0))
	imgui.BeginV("message", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsAlwaysAutoResize|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoInputs|imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	imgui.PushTextWrapPosV(imgui.CursorPosX() + wrap)
	faceTitle.push()
	text(textBright, o.bar.message)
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

// markedPage is the marked files, in the place of the titles. foot is the height below it.
func (o *overlay) markedPage(foot, k float32) {
	l := &titlesShown
	gap := imgui.CurrentStyle().ItemSpacing().X
	marks, size := l.inPage()
	back := barButton{label: "Titles", key: keyMarkedBack, name: "Marked back"}
	if l.compared {
		back.label = "Back to the comparison"
	}
	o.button(back, 0)
	imgui.SameLineV(0, 2*gap)
	textIn(faceHeading, imgui.FrameHeight(), textBright, "Files marked for deletion")
	if l.only.key != "" {
		all := barButton{label: "Show all titles", key: keyMarkedAll, name: "Marked all"}
		imgui.AlignTextToFramePadding()
		room := imgui.ContentRegionAvail().X - all.space().X - 2*gap
		text(textBright, shorten("Only this title is shown: "+l.only.name, func(s string) bool { return imgui.CalcTextSize(s).X <= room }))
		imgui.SameLineV(0, 2*gap)
		o.button(all, 0)
	}
	imgui.BeginChildStrV("marks", imgui.NewVec2(0, -foot-imgui.FrameHeight()-2*gap), 0, 0)
	for _, m := range marks {
		o.markedFile(m, k)
	}
	if len(marks) == 0 {
		text(textDim, "None")
	}
	o.takeScrollBar()
	imgui.EndChild()

	o.button(barButton{label: "Delete for good...", key: keyDeleteAsk, name: "Delete for good", bad: true, dead: len(marks) == 0}, 0)
	if imgui.IsItemActivated() { // What was in sight at the press is what is meant, whatever is marked before the release.
		marksDrawn.Store(&marks)
	}
	if len(marks) > 0 {
		imgui.SameLineV(0, 2*gap)
		text(textBright, "Together "+filesText(len(marks), size))
	}
}

// markedFile is one of them.
func (o *overlay) markedFile(m titles.Marked, k float32) {
	imgui.PushIDStr(m.Path)
	defer imgui.PopID()
	unmark := barButton{label: "Unmark", key: keyUnmarkFile, name: "Unmark " + m.Path}
	at, wide, pad := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, 10*k
	size := unmark.space()
	left := pad
	n := versionNumber(m.Path)
	if n > 0 {
		left += (ticketSmall + 10) * k
	}
	inner := wide - size.X - 2*pad - left
	name := m.Name
	if m.Year > 0 {
		name += fmt.Sprintf(" (%d)", m.Year)
	}
	facts := spaceText(m.Size) + "; " + staysText(m)
	color := textOnRed
	if len(m.Stays) == 0 {
		color = textBright
	}
	line := imgui.CurrentStyle().ItemSpacing().Y / 2
	high := imgui.CalcTextSizeV(name, false, inner).Y + imgui.CalcTextSizeV(m.Path, false, inner).Y + imgui.CalcTextSizeV(facts, false, inner).Y + 2*line + pad
	box(imgui.WindowDrawList(), at, imgui.NewVec2(at.X+wide, at.Y+high), markedBack, markedFill, cardRound)
	if n > 0 {
		ticket(imgui.WindowDrawList(), n, at.X+pad, at.Y+(high-ticketHigh(ticketSmall))/2, ticketSmall*k)
	}
	y := at.Y + pad/2
	for _, p := range []struct {
		color imgui.Vec4
		s     string
	}{{textBright, name}, {textOnRed, m.Path}, {color, facts}} {
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+left, y))
		imgui.PushTextWrapPosV(imgui.CursorPosX() + inner)
		text(p.color, p.s)
		imgui.PopTextWrapPos()
		y += imgui.CalcTextSizeV(p.s, false, inner).Y + line
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X+wide-pad-size.X, at.Y+(high-size.Y)/2))
	o.button(unmark, 0)
	if imgui.IsItemHovered() || imgui.IsItemActive() {
		markPointed.Store(&m.Path)
	}
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(wide, high))
}
