// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The right side of the list of titles: the selected title, the folders in their groups, and the
// files that are marked for deletion.

const (
	sidePad     = 16
	boxGap      = 12
	foldersHigh = 265
	marksHigh   = 73
	versionHigh = 50
	groupHigh   = 35
	folderHigh  = 31
)

// sideBox is the ground of a part.
func sideBox(x, y, wide, bottom float32) {
	box(imgui.WindowDrawList(), imgui.NewVec2(x, y), imgui.NewVec2(x+wide, bottom), sideBack, faint(black, 0), cardRound)
}

// side is all of it, from y to bottom. What is being built or moved takes its room from the list
// of versions, and nothing else moves.
func (o *overlay) side(x, y, wide, bottom, k float32) {
	top := bottom - marksHigh*k
	o.marksBox(x, top, wide, bottom, k)
	bottom, top = top-boxGap*k, top-(boxGap+foldersHigh)*k
	o.foldersBox(x, top, wide, bottom, k)
	o.titleBox(x, y, wide, o.sideWork(x, top-boxGap*k, wide, k), k)
}

// sideWork is the boxes about a build and a move, if there is one, above bottom. It returns where
// what is above them ends.
func (o *overlay) sideWork(x, bottom, wide, k float32) float32 {
	l, pad := &titlesShown, sidePad*k
	if l.moving != "" {
		top := bottom - imgui.FrameHeight() - 2*pad
		sideBox(x, top, wide, bottom)
		imgui.SetCursorPos(imgui.NewVec2(x+pad, top+pad))
		o.movingLine(l.moving, wide-2*pad)
		bottom = top - boxGap*k
	}
	if buildShown.list.sign.text != "" {
		top := bottom - signHigh()
		imgui.SetCursorPos(imgui.NewVec2(x, top))
		o.signLine(wide)
		helps("Opens the list of the final files of this session.")
		bottom = top - boxGap*k
	}
	return bottom
}

// titleBox is the selected title: what is chosen of it, what can be done with it, and its versions.
func (o *overlay) titleBox(x, y, wide, bottom, k float32) {
	l := &titlesShown
	sideBox(x, y, wide, bottom)
	if l.at >= len(l.titles) {
		return
	}
	t := &l.titles[l.at]
	draw := imgui.WindowDrawList()
	x, wide = x+sidePad*k, wide-2*sidePad*k
	files := t.Files()

	year := ""
	if t.Year > 0 {
		year = fmt.Sprint(t.Year)
	}
	// A long title gets smaller letters first, and dots only then.
	part, gap := float32(1), 6*k
	if all := faceSelected.wide(t.Name) + gap + faceSelectedLight.wide(year); all > wide {
		part = max(.67, wide/all)
	}
	name := faceSelected.fit(t.Name, wide/part-gap-faceSelectedLight.wide(year))
	faceSelected.sized(draw, x, y+33*k, part, textBright, name)
	faceSelectedLight.sized(draw, x+(faceSelected.wide(name)+gap)*part, y+33*k, part, textDim, year)
	placed("Selected title", imgui.NewVec2(x, y+16*k), imgui.NewVec2(x+wide, y+50*k))

	facts := counted(t.Count(), "version") + ", " + spaceText(t.Size)
	for _, f := range files {
		if f.Facts != nil && f.Facts.Seconds > 0 {
			facts = clock(f.Facts.Seconds, f.Facts.Seconds) + ", " + facts
			break
		}
	}
	faceText.line(draw, x, y+63*k, wide, textDim, facts)
	faceStrong.line(draw, x, y+92*k, wide, textBright, l.aside.text())
	l.aside.frame.draw(draw, x, y+108*k, wide, &l.still)
	placed("Film", imgui.NewVec2(x, y+108*k), imgui.NewVec2(x+wide, y+(108+126)*k))

	at := y + 297*k
	imgui.SetCursorPos(imgui.NewVec2(x, at))
	end := tall(38)
	o.helped(barButton{label: "Compare the " + counted(len(files), "version"), shortcut: "Enter", key: keyEnter, cap: true, main: true, name: "Compare"}, wide, "Opens the comparison.")
	end()
	at += 46 * k
	half := (wide - 8*k) / 2
	imgui.SetCursorPos(imgui.NewVec2(x, at))
	o.helped(barButton{label: "View files", shortcut: "V", key: keyView, cap: true, name: "View files"}, half, viewHelp)
	done := barButton{label: "Mark as done", shortcut: "D", key: keyDone, cap: true, on: t.Done, kept: true, name: "Done"}
	help := "Says that you have finished with this title. Changes no file."
	if t.Done {
		done.label, help = "Done", "Takes the word Done back. Changes no file."
	}
	imgui.SetCursorPos(imgui.NewVec2(x+half+8*k, at))
	o.helped(done, half, help)

	at += imgui.FrameHeight() + 14*k
	draw.AddRectFilled(imgui.NewVec2(x, at), imgui.NewVec2(x+wide, at+hairline()), imgui.ColorU32Vec4(sideLine))
	imgui.SetCursorPos(imgui.NewVec2(x, at+hairline()))
	imgui.BeginChildStrV("versions", imgui.NewVec2(wide+10*k, bottom-at-sidePad*k), 0, 0)
	if l.seen != t.Key {
		l.seen = t.Key
		imgui.SetScrollYFloat(0)
	}
	o.versions(t, files, wide-6*k, k)
	o.takeScrollBar()
	imgui.EndChild()
}

const viewHelp = "Shows every file of this title: full name, folder, facts, tracks, size and date. Changes no file."

// versions is the list in it.
func (o *overlay) versions(t *titles.Title, files []titles.File, wide, k float32) {
	l, draw := &titlesShown, imgui.WindowDrawList()
	if t.Easy != "" {
		imgui.Dummy(imgui.NewVec2(1, 2*k))
		imgui.PushTextWrapPosV(wide)
		text(textBright, sentence(fmt.Errorf("%s", t.Easy)))
		imgui.PopTextWrapPos()
	}
	at := imgui.CursorScreenPos()
	for i := range files {
		f := &files[i]
		y, high := at.Y+float32(i)*versionHigh*k, versionHigh*k
		marked := cleanup.IsMarked(f.Path)
		dim, line := textDim, sideLine
		if marked {
			dim, line = textOnRed, markedBack
			draw.AddRectFilled(imgui.NewVec2(at.X, y), imgui.NewVec2(at.X+wide, y+high), imgui.ColorU32Vec4(markedBack))
		}
		draw.AddRectFilled(imgui.NewVec2(at.X, y+high-hairline()), imgui.NewVec2(at.X+wide, y+high), imgui.ColorU32Vec4(line))
		ticket(draw, f.Number, at.X+2*k, y+(high-ticketHigh(ticketSmall))/2, ticketSmall*k)

		word, face, color := "", faceText, dim
		switch {
		case marked:
			word, face, color = "Marked for deletion", faceStrong, textBright
		case l.inMain(f.Path):
			word = "Main folder"
		}
		right, first, second := at.X+wide-5*k, y+15*k, y+34*k
		size, sizeAt := spaceText(f.Size), y+high/2
		if word != "" {
			sizeAt = first
			face.write(draw, right-face.wide(word), second, color, word)
		}
		faceText.write(draw, right-faceText.wide(size), sizeAt, textBright, size)
		x := at.X + 51*k
		room := func(taken string, r role) float32 { return right - r.wide(taken) - 10*k - x }
		if g := titles.ReadName(f.Path).Group; g != "" {
			writeGroup(draw, x, first, textGroup, shorten(g, func(s string) bool { return groupWide(s) <= room(size, faceText) }))
		} else {
			faceText.line(draw, x, first, room(size, faceText), textBright, baseName(f.Path))
		}
		faceText.line(draw, x, second, room(word, face), dimmed(marked), versionFacts(*f))
	}
	imgui.Dummy(imgui.NewVec2(1, float32(len(files))*versionHigh*k))
}

func dimmed(marked bool) imgui.Vec4 {
	if marked {
		return textOnRed
	}
	return textBright
}

// foldersBox is the groups and their folders.
func (o *overlay) foldersBox(x, y, wide, bottom, k float32) {
	sideBox(x, y, wide, bottom)
	x, wide = x+sidePad*k, wide-2*sidePad*k
	draw := imgui.WindowDrawList()
	faceSection.write(draw, x, y+30*k, textBright, "Folders")
	group, folder := barButton{label: "Add group...", key: keyAddGroup, name: "Add group"}, barButton{label: "Add folder...", key: keyAddFolder, name: "Add folder"}
	at := x + wide - folder.space().X
	imgui.SetCursorPos(imgui.NewVec2(at, y+15*k))
	o.helped(folder, 0, addFolderHelp)
	imgui.SetCursorPos(imgui.NewVec2(at-8*k-group.space().X, y+15*k))
	o.helped(group, 0, addGroupHelp)
	top := y + 54*k
	draw.AddRectFilled(imgui.NewVec2(x, top), imgui.NewVec2(x+wide, top+hairline()), imgui.ColorU32Vec4(sideLine))
	imgui.SetCursorPos(imgui.NewVec2(x, top+hairline()))
	imgui.BeginChildStrV("folders", imgui.NewVec2(wide+10*k, bottom-top-10*k), 0, 0)
	o.folders(wide-6*k, k)
	o.takeScrollBar()
	imgui.EndChild()
}

// folders is the list in it.
func (o *overlay) folders(wide, k float32) {
	l, draw := &titlesShown, imgui.WindowDrawList()
	small := tall(25)
	defer small()
	edit := barButton{label: "Edit..."}
	right := wide - 6*k - edit.space().X
	at := imgui.CursorScreenPos()
	y := at.Y
	// line is a row that chooses a group, or without one all of them.
	line := func(name, facts, id string, room float32) {
		to := imgui.NewVec2(at.X+wide, y+groupHigh*k)
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+36*k, y))
		if imgui.InvisibleButton("group "+id, imgui.NewVec2(room-36*k, groupHigh*k)) {
			clickOn(keyGroupShow, id)
		}
		from, till := imgui.ItemRectMin(), imgui.ItemRectMax()
		o.take(from, till)
		placed("group "+name, from, till)
		switch {
		case l.how.Group == id:
			draw.AddRectFilled(imgui.NewVec2(at.X, y), to, imgui.ColorU32Vec4(groupBack))
			draw.AddRectFilled(imgui.NewVec2(at.X, y), imgui.NewVec2(at.X+3.5*k, to.Y), imgui.ColorU32Vec4(white))
		case imgui.IsItemHovered():
			draw.AddRectFilled(imgui.NewVec2(at.X, y), to, imgui.ColorU32Vec4(rowHover))
		}
		if id == "" {
			helps("Shows the titles of all groups in one list.")
		} else {
			helps("Shows the titles of " + name + " only.")
		}
		facts = faceNote.fit(facts, room)
		x := faceStrong.line(draw, at.X+41*k, y+groupHigh*k/2, room-50*k-faceNote.wide(facts), textBright, name)
		faceNote.write(draw, x+9*k, y+groupHigh*k/2, textDim, facts)
	}
	line("All groups", counted(l.several, "title"), "", wide)
	y += groupHigh * k
	for _, g := range l.groups {
		draw.AddRectFilled(imgui.NewVec2(at.X, y-hairline()), imgui.NewVec2(at.X+wide, y), imgui.ColorU32Vec4(sideLine))
		line(g.Name, kindName(g.Kind)+", "+counted(g.titles, "title"), g.ID, right-6*k)
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+6*k, y+3*k))
		if imgui.InvisibleButton("fold "+g.ID, imgui.NewVec2(29*k, (groupHigh-6)*k)) {
			clickOn(keyGroupFold, g.ID)
		}
		from, to := imgui.ItemRectMin(), imgui.ItemRectMax()
		o.take(from, to)
		placed("fold "+g.Name, from, to)
		color := textDim
		if imgui.IsItemHovered() {
			color = textBright
		}
		cx, cy := at.X+21*k, y+groupHigh*k/2
		points := [3]imgui.Vec2{{X: cx - 5*k, Y: cy - 2.5*k}, {X: cx, Y: cy + 2.5*k}, {X: cx + 5*k, Y: cy - 2.5*k}}
		if g.folded {
			points = [3]imgui.Vec2{{X: cx - 2.5*k, Y: cy - 5*k}, {X: cx + 2.5*k, Y: cy}, {X: cx - 2.5*k, Y: cy + 5*k}}
			helps("Shows the folders of this group.")
		} else {
			helps("Hides the folders of this group.")
		}
		for _, p := range points {
			draw.PathLineTo(p)
		}
		draw.PathStrokeV(imgui.ColorU32Vec4(color), 1.5*k, 0)
		imgui.SetCursorScreenPos(imgui.NewVec2(at.X+right, y+(groupHigh*k-imgui.FrameHeight())/2))
		edit.key, edit.name = keyGroupEdit, "Edit group "+g.Name
		o.about(edit, 0, "Changes the name of this group, or takes it off the list. Changes no file.", g.ID)
		y += groupHigh * k
		for i := range l.browseState.folders {
			f := &l.browseState.folders[i]
			if g.folded || f.Group != g.ID {
				continue
			}
			o.folder(f, at.X, y, right, edit, k)
			y += folderHigh * k
		}
	}
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(1, y-at.Y+2*k))
}

// folder is one of them at x, y, with its button right from there.
func (o *overlay) folder(f *titles.FolderState, x, y, right float32, edit barButton, k float32) {
	draw, middle := imgui.WindowDrawList(), y+folderHigh*k/2
	end := x + right - 11*k
	if f.Main {
		wide := faceButtonSmall.wide("Main") + 31*k
		end -= wide
		box(draw, imgui.NewVec2(end, middle-10.5*k), imgui.NewVec2(end+wide, middle+10.5*k), stateFill, faint(black, 0), tagRound)
		star(draw, end+13*k, middle, 6*k, white)
		faceButtonSmall.write(draw, end+23*k, middle, white, "Main")
		end -= 11 * k
	}
	if s := folderTrouble(*f); s != "" {
		end -= faceNote.wide(s)
		faceNote.write(draw, end, middle, textBad, s)
		end -= 11 * k
	}
	path := shortPath(f.Path, func(s string) bool { return faceText.wide(s) <= end-x-41*k })
	faceText.write(draw, x+41*k, middle, textBright, path)
	imgui.SetCursorScreenPos(imgui.NewVec2(x+41*k, y))
	imgui.Dummy(imgui.NewVec2(end-x-41*k, folderHigh*k))
	helps(f.Path)
	if path != f.Path {
		tip(f.Path)
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(x+right, middle-imgui.FrameHeight()/2))
	edit.key, edit.name = keyFolderEdit, "Edit "+f.Path
	o.about(edit, 0, "Changes this folder: its path, its group and whether it is the main one. Changes no file.", f.Path)
}

func (o *overlay) marksBox(x, y, wide, bottom, k float32) {
	l := &titlesShown
	sideBox(x, y, wide, bottom)
	x, wide = x+sidePad*k, wide-2*sidePad*k
	draw := imgui.WindowDrawList()
	b := barButton{label: "Marked files...", key: keyMarkedFiles, name: "Marked files", dead: len(l.marks) == 0}
	left := x + wide - b.space().X
	faceSection.write(draw, x, y+28*k, textBright, "Marked files")
	s := "No file is marked."
	if len(l.marks) > 0 {
		s = counted(len(l.marks), "file") + ", " + spaceText(l.size) + ". Nothing is deleted yet."
	}
	faceText.line(draw, x, y+48*k, left-10*k-x, textDim, s)
	imgui.SetCursorPos(imgui.NewVec2(left, y+(marksHigh*k-imgui.FrameHeight())/2))
	o.helped(b, 0, "Shows all files that are marked for deletion, beside what stays of each title. Deletes nothing.")
}
