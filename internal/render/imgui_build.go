// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

/*
#include "native.h"
*/
import "C"

import (
	"fmt"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
)

// The drawing of what build.go has: the button in the panel, the form for the final file, the
// sign about the builds and their list.

// buildDrawing is the drawing's side of it. Render owner only, but for entered.
type buildDrawing struct {
	form buildForm
	list buildList

	name, folder string  // What is in the fields,
	nameField    int     // and their numbers: new ones for a text that did not come from there.
	folderField  int     //
	focus        bool    // The name is to get the keys.
	onButton     bool    // A button had them in the last frame.
	high         float32 // What the rows of the form and of the list needed in it.
	listHigh     float32

	entered atomic.Pointer[[2]string]
}

var buildShown buildDrawing

func showBuildForm(f buildForm) {
	b := &buildShown
	fresh := f.id != b.form.id
	if fresh || f.named != b.form.named {
		b.name = f.name
		b.nameField++
	}
	if fresh || f.foldered != b.form.foldered {
		b.folder = f.folder
		b.folderField++
	}
	if fresh {
		b.high, b.onButton = 0, false
	}
	b.form = f
	b.store()
	ov.settle = 4
	C.overlay_dirty()
}

func showBuilds(l buildList) {
	buildShown.list = l
	ov.settle = 4
	C.overlay_dirty()
}

func (b *buildDrawing) store() { b.entered.Store(&[2]string{b.name, b.folder}) }

func enteredBuild() (name, folder string) {
	if e := buildShown.entered.Load(); e != nil {
		return e[0], e[1]
	}
	return "", ""
}

// dialogOpen reports whether a dialog over the comparison is open.
func (o *overlay) dialogOpen() bool {
	return o.bar.asking || buildShown.form.id != 0 || buildShown.list.open
}

// lowBox is a window at the lower end of the panel: x, y, w, h.
func (o *overlay) lowBox(name string, x, y, w, h float32, fill func(wide float32)) {
	imgui.SetNextWindowPosV(imgui.NewVec2(x, y), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	imgui.BeginV(name, nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	o.cover(x, y, x+w, y+h)
	fill(imgui.ContentRegionAvail().X)
}

// buildButton opens the form.
func (o *overlay) buildButton(wide float32) {
	off := o.panel.build.off
	o.button(barButton{label: "Build final file...", key: keyBuild, name: "Build", main: true, dead: off != ""}, wide)
	if off == "" {
		off = "Makes one file of the picked picture and the tracks that are kept"
	}
	tip(off)
}

// signHigh is the height of signLine: always two lines, so that nothing moves.
func signHigh() float32 { return imgui.FrameHeight() + imgui.TextLineHeight() }

// signLine says how the builds are going, and below it the title, wide units wide. A click
// opens their list.
func (o *overlay) signLine(wide float32) {
	s := buildShown.list.sign
	pad, high := imgui.CurrentStyle().FramePadding(), signHigh()
	at := imgui.CursorScreenPos()
	to := imgui.NewVec2(at.X+wide, at.Y+high)
	if imgui.InvisibleButton("builds", imgui.NewVec2(wide, high)) {
		click(keyBuilds)
	}
	o.take(at, to)
	placed("Builds", at, to)
	draw := imgui.WindowDrawList()
	back := cardBack
	if imgui.IsItemHovered() {
		back = cardHover
	}
	box(draw, at, to, back, faint(black, 0), buttonRound)
	tip(s.text + ": " + s.title + "\nClick for the list of the builds")
	color := textDim
	switch {
	case s.bad:
		color = textBad
	case s.clean:
		color = textBright
	}
	for i, line := range []string{s.text, s.title} {
		line = shorten(line, func(s string) bool { return imgui.CalcTextSize(s).X <= wide-2*pad.X })
		draw.AddTextVec2(imgui.NewVec2(at.X+pad.X, at.Y+pad.Y+float32(i)*imgui.TextLineHeight()), imgui.ColorU32Vec4(color), line)
	}
	if s.percent >= 0 {
		thick := 3 * look.k
		percentBar(draw, imgui.NewVec2(at.X, to.Y-thick), wide, thick, float32(s.percent)/100)
	}
}

// wrapped is a sentence in as many lines as it needs.
func wrapped(color imgui.Vec4, s string) {
	imgui.PushTextWrapPosV(0)
	text(color, s)
	imgui.PopTextWrapPos()
}

// buildDialog is the form, over a window of w x h.
func (o *overlay) buildDialog(w, h, k float32) {
	b := &buildShown
	f := &b.form
	o.dialog("Build the final file###form", f.id != 0, 900, w, h, k, func(fresh bool) {
		enter := !fresh && !b.onButton && f.ready && (imgui.IsKeyPressedBoolV(imgui.KeyEnter, false) || imgui.IsKeyPressedBoolV(imgui.KeyKeypadEnter, false))
		if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
			click(keyBuildCancel)
		}
		b.onButton = false
		button := func(p barButton, off bool) {
			p.dead = off
			o.button(p, 0)
			b.onButton = b.onButton || imgui.IsItemFocused()
		}
		textIn(faceTitle, imgui.TextLineHeight(), textBright, f.title)
		imgui.BeginChildStrV("parts", imgui.NewVec2(0, max(imgui.FrameHeight(), min(b.high, h*.42))), 0, 0)
		top := imgui.CursorPosY()
		for i := range f.parts {
			o.buildPart(i, k, button)
		}
		if high := imgui.CursorPosY() - top; high != b.high {
			b.high = high
			o.settle = max(o.settle, 3)
		}
		o.takeScrollBar()
		imgui.EndChild()

		if f.noSound != "" {
			notice(true, f.noSound)
			if f.playing != "" {
				button(barButton{label: "Add playing track", key: keyBuildPlaying, name: "Add playing"}, false)
				imgui.SameLine()
				imgui.AlignTextToFramePadding()
				wrapped(textBright, f.playing)
			}
		}
		if f.noSubtitles != "" {
			notice(false, f.noSubtitles)
		}

		labels := 90 * k
		field := func(label, id string, value *string, side barButton, off bool, key int) {
			imgui.AlignTextToFramePadding()
			text(textBright, label)
			imgui.SameLineV(labels, 0)
			from := imgui.CursorScreenPos()
			wide := imgui.ContentRegionAvail().X - side.space().X - imgui.CurrentStyle().ItemSpacing().X
			pushField(k)
			imgui.SetNextItemWidth(wide)
			edited := imgui.InputTextWithHint(id, "", value, 0, nil)
			popField()
			placed(label, from, imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight()))
			if edited {
				b.store()
				click(key)
			}
			imgui.SameLine()
			button(side, off)
		}
		below := func(color imgui.Vec4, s string) {
			if s != "" {
				imgui.SetCursorPosX(labels)
				wrapped(color, s)
			}
		}
		warn := func(stops bool, s string) {
			if s != "" {
				imgui.SetCursorPosX(labels)
				notice(stops, s)
			}
		}
		field("Name", fmt.Sprint("##name", b.nameField), &b.name, barButton{label: "Use proposed name", key: keyBuildProposed, name: "Proposed"}, false, keyBuildName)
		warn(true, f.nameNo)
		field("Folder", fmt.Sprint("##folder", b.folderField), &b.folder, barButton{label: "Browse...", key: keyBuildBrowse, name: "Browse folder"}, f.choosing, keyBuildFolder)
		warn(true, f.folderNo)
		warn(false, f.folderNote)
		if f.stagingNo != "" {
			notice(true, f.stagingNo)
			button(barButton{label: "Browse for another one...", key: keyBuildStaging, name: "Browse staging"}, f.choosing)
			imgui.SameLine()
			imgui.AlignTextToFramePadding()
			text(textDim, "It is kept in the settings.")
		}
		facts := f.size
		if facts != "" && f.free != "" {
			facts += ".  "
		}
		if facts += f.free; facts != "" {
			below(textDim, facts)
		}
		for _, s := range append(append([]string{}, f.warnings...), f.space...) {
			warn(false, s)
		}
		warn(true, f.problem)
		below(textDim, f.state)

		build, cancel := barButton{label: "Build", key: keyBuildGo, name: "Build go", main: true}, barButton{label: "Cancel", key: keyBuildCancel, name: "Build cancel"}
		gap := imgui.CurrentStyle().ItemSpacing().X
		imgui.SetCursorPosX(imgui.CursorPosX() + imgui.ContentRegionAvail().X - build.space().X - gap - cancel.space().X)
		button(build, !f.ready)
		imgui.SameLine()
		button(cancel, false)
		if enter {
			click(keyBuildGo)
		}
	})
}

// buildPart is one part in the form.
func (o *overlay) buildPart(i int, k float32, button func(barButton, bool)) {
	p := buildShown.form.parts[i]
	at, wide, pad := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, 8*k
	line, small := imgui.FrameHeight(), ticketHigh(ticketSmall)
	leave := barButton{label: "Leave out", key: p.key, room: "Leave out", name: fmt.Sprint("Leave out ", i)}
	if p.out {
		leave.label = "Put back"
	}
	space := float32(0)
	if p.no != "" || p.out {
		space = leave.space().X + pad
	}
	nameAt, ticketAt := at.X+pad+95*k, at.X+wide*.56
	tagsAt := ticketAt + (ticketSmall+9)*k
	var tags []cardTag
	if p.format != "" {
		tags = append(tags, cardTag{kind: p.formatKind(), text: p.format})
	}
	if p.group != "" {
		tags = append(tags, cardTag{kind: tagGroup, text: p.group})
	}
	if p.first {
		tags = append(tags, cardTag{kind: tagState, text: "Default"})
	}
	places, tall := placeTags(tags, at.X+wide-pad-space-tagsAt, k)
	name := imgui.CalcTextSizeV(p.name, false, ticketAt-pad-nameAt).Y
	high := max(line+4*k, small+8*k, name+6*k, tall+4*k)
	type more struct {
		color imgui.Vec4
		s     string
	}
	lines := []more{{textDim, p.nudge}, {textBright, p.note}, {textBright, p.no}}
	if p.out {
		lines = []more{{textDim, "Left out of this file"}}
	}
	inner := at.X + wide - pad - space - nameAt
	all := high
	for _, m := range lines {
		if m.s != "" {
			all += imgui.CalcTextSizeV(m.s, false, inner).Y + 3*k
		}
	}
	all += 4 * k
	draw := imgui.WindowDrawList()
	to := imgui.NewVec2(at.X+wide, at.Y+all)
	ground, edge, strong := cardBack, faint(black, 0), float32(1)
	if p.no != "" && !p.out {
		ground, edge = markedBack, noLine
	}
	if p.out {
		strong = .45
	}
	box(draw, at, to, ground, edge, buttonRound)
	write := func(color imgui.Vec4, s string, x, y, room float32) {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
		imgui.PushTextWrapPosV(imgui.CursorPosX() + room)
		text(color, s)
		imgui.PopTextWrapPos()
	}
	y := at.Y + (high-imgui.TextLineHeight())/2
	if name > imgui.TextLineHeight()*1.5 {
		y = at.Y + (high-name)/2
	}
	write(faint(textDim, strong), p.kind, at.X+pad, y, 95*k)
	write(faint(textBright, strong), p.name, nameAt, y, ticketAt-pad-nameAt)
	ticket(draw, p.number, ticketAt, at.Y+(high-small)/2, ticketSmall*k)
	top := at.Y + (high-tall+tagGap*k)/2
	drawTags(places, tagsAt, top, p.no != "" && !p.out, strong)
	if imgui.IsMouseHoveringRect(at, to) && imgui.IsWindowHovered() {
		if says := tagTip(places, tagsAt, top); says != "" {
			imgui.SetCursorScreenPos(at)
			imgui.Dummy(imgui.NewVec2(wide, all))
			o.nameTip(says)
		}
	}
	y = at.Y + high + 2*k
	for _, m := range lines {
		if m.s != "" {
			write(m.color, m.s, nameAt, y, inner)
			y += imgui.CalcTextSizeV(m.s, false, inner).Y + 3*k
		}
	}
	if space > 0 {
		imgui.SetCursorScreenPos(imgui.NewVec2(to.X-pad/2-leave.space().X, at.Y+3*k))
		button(leave, false)
	}
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(wide, all-4*k))
}

// buildsDialog is the list of the builds of this session.
func (o *overlay) buildsDialog(w, h, k float32) {
	b := &buildShown
	l := &b.list
	o.dialog("Final files of this session###builts", l.open, 760, w, h, k, func(fresh bool) {
		if fresh {
			b.listHigh = 0
		}
		imgui.BeginChildStrV("builds", imgui.NewVec2(0, max(imgui.FrameHeight(), min(b.listHigh, h*.65))), 0, 0)
		top := imgui.CursorPosY()
		if len(l.rows) == 0 {
			text(textDim, "None")
		}
		for i := len(l.rows) - 1; i >= 0; i-- { // The latest first.
			o.listedBuild(l.rows[i], k)
		}
		if high := imgui.CursorPosY() - top; high != b.listHigh {
			b.listHigh = high
			o.settle = max(o.settle, 3)
		}
		o.takeScrollBar()
		imgui.EndChild()
		if l.note != "" {
			notice(false, l.note)
		}
		o.answers(fresh, barButton{label: "Close", key: keyBuildsClose, name: "Builds close"})
	})
}

func (o *overlay) listedBuild(r buildRow, k float32) {
	imgui.PushIDInt(int32(r.ID))
	defer imgui.PopID()
	at, wide, pad := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, 10*k
	draw := imgui.WindowDrawList()
	draw.ChannelsSplit(2)
	draw.ChannelsSetCurrent(1)
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X+pad, at.Y+pad*.7))
	imgui.BeginGroup()
	inner := wide - 2*pad
	wrap := func(color imgui.Vec4, s string) {
		imgui.PushTextWrapPosV(imgui.CursorPosX() + inner)
		text(color, s)
		imgui.PopTextWrapPos()
	}
	// atRight puts a button at the right end of a line that begins at y.
	atRight := func(b barButton, y float32) float32 {
		size := b.space().X
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+wide-pad-size, y))
		o.button(b, 0)
		return size
	}
	y := imgui.CursorScreenPos().Y
	back := func(y float32) { imgui.SetCursorScreenPos(imgui.NewVec2(at.X+pad, y)) }
	switch {
	case r.State == building.Done:
		atRight(barButton{label: "Play", key: keyPlayBuild + r.ID, name: fmt.Sprint("Play ", r.ID), main: true}, y)
	case !r.State.Ended():
		atRight(barButton{label: "Cancel", key: keyStopBuild + r.ID, name: fmt.Sprint("Stop build ", r.ID)}, y)
	}
	back(y)
	textIn(faceTitle, imgui.FrameHeight(), textBright, r.Title)
	imgui.SameLineV(0, 14*k)
	imgui.AlignTextToFramePadding()
	color := textDim
	switch r.State {
	case building.Failed:
		color = textBad
	case building.Done:
		color = textBright
	}
	text(color, stateText(r.Build))
	if !r.State.Ended() && r.State != building.Waiting {
		percentBar(draw, imgui.CursorScreenPos(), inner, 6*k, float32(r.Percent)/100)
		imgui.Dummy(imgui.NewVec2(inner, 6*k))
	}
	wrap(textBright, r.Name)
	wrap(textDim, "In "+r.Folder)
	if r.Why != "" {
		wrap(textBad, r.Why)
	}
	o.radarrOfBuild(r, wrap)
	switch {
	case r.State != building.Done:
	case !r.listed:
		wrap(textDim, "It is in none of your folders, so the originals cannot be marked in its favor.")
	case len(r.originals) > 0:
		wrap(textDim, "The other versions. You can play the new file first. Marked ones are deleted only when you say so, in the list that Delete marked files opens.")
		// Both are always there and as wide: a double click must not hit what has moved under it.
		both := func(b barButton, help string, marked bool) {
			b.room = b.label + " (99, 999.9 GB)..."
			n, size := countOriginals(r.originals, marked)
			if n > 0 {
				b.label += fmt.Sprintf(" (%d, %s)", n, spaceText(size))
			}
			b.dead = n == 0 || buildShown.list.busy
			if marked {
				b.label += "..."
				b.bad = true
				flow(b.space().X)
			}
			o.button(b, 0)
			tip(help)
		}
		// The number is in the name too: if the files change under the mouse, that press is for nothing.
		both(barButton{label: "Mark all others for deletion", key: keyMarkOriginal + r.all, name: fmt.Sprint("Mark all ", r.all)},
			"Marks all files that are listed below. Nothing is deleted yet.", false)
		both(barButton{label: "Delete marked files", key: keyDeleteOf + r.ID, name: fmt.Sprint("Delete marked ", r.ID)},
			"Opens the list of the marked files of this title. It asks before it deletes.", true)
		for i := range r.originals {
			f := r.originals[i]
			mark := barButton{label: "Mark for deletion", key: keyMarkOriginal + f.id, name: "Mark original " + f.Path}
			line, high := imgui.FrameHeight(), imgui.FrameHeight()+6*k
			from := imgui.CursorScreenPos()
			dim := textDim
			if f.marked { // The marks are taken away in the list of the marked files.
				dim = textOnRed
				box(draw, from, imgui.NewVec2(from.X+inner, from.Y+high), markedBack, markedFill, buttonRound)
			}
			y := from.Y + (high-line)/2
			size := mark.space().X
			if f.marked {
				const word = "Marked"
				chip(word, markedFill, at.X+wide-pad-8*k-faceTag.wide(word)-2*tagPad*k, y)
			} else {
				imgui.PushIDInt(int32(i))
				imgui.SetCursorScreenPos(imgui.NewVec2(at.X+wide-pad-size, y))
				o.button(mark, 0)
				imgui.PopID()
			}
			left := from.X + 8*k
			if n := versionNumber(f.Path); n > 0 {
				left = ticket(draw, n, left, from.Y+(high-ticketHigh(ticketSmall))/2, ticketSmall*k).X + 9*k
			}
			facts := spaceText(f.Size)
			room := inner - (left - from.X) - size - faceFigures.wide(facts) - 34*k
			if f.main {
				room -= 24 * k
			}
			name := shorten(baseName(f.Path), func(s string) bool { return imgui.CalcTextSize(s).X <= room })
			imgui.SetCursorScreenPos(imgui.NewVec2(left, y))
			imgui.AlignTextToFramePadding()
			text(textBright, name)
			tip(f.Path)
			next, middle := imgui.ItemRectMax().X+12*k, y+line/2
			if f.main {
				star(draw, next+6*k, middle, 6*k, textBright)
				next += 20 * k
			}
			faceFigures.write(draw, next, middle, dim, facts)
			imgui.SetCursorScreenPos(from)
			imgui.Dummy(imgui.NewVec2(inner, high))
		}
	}
	imgui.EndGroup()
	end := imgui.ItemRectMax().Y + pad*.7
	draw.ChannelsSetCurrent(0)
	box(draw, at, imgui.NewVec2(at.X+wide, end), cardBack, faint(black, 0), cardRound)
	draw.ChannelsMerge()
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(wide, end-at.Y))
}
