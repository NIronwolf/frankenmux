// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"math"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The drawing of View files (viewfiles.go).

const (
	filesWide    = 1720
	fileTicket   = 70
	fileText     = 92  // Where the words begin,
	fileTracks   = 94  // and from there the tracks.
	fileButton   = 187 // Each of the four.
	fileButtons  = 2*fileButton + 6
	tagRow       = tagHigh + tagGap
	fileLeast    = 150
	trackTagWide = 175 // More than most of them need.
)

// fileDrawn is a row with its tags in place.
type fileDrawn struct {
	*fileRow
	tags, sounds, subtitles []tagPlace
	tagsHigh, soundHigh     float32
	high                    float32
}

// placeFile puts the tags of a row in place, for words that have room for wide. Before the tracks are read
// there is already room for them, so that no button moves when they come.
func placeFile(r *fileRow, wide, k float32) fileDrawn {
	d := fileDrawn{fileRow: r}
	tags, left := r.tags, wide
	if len(tags) > 0 && tags[0].kind == tagGroup {
		left -= faceGroupLarge.wide(tags[0].text) + 14*k
		tags = tags[1:]
	}
	var tall [3]float32
	d.tags, tall[0] = placeTags(tags, max(200*k, left), k)
	room := wide - fileTracks*k
	d.sounds, tall[1] = placeTags(r.sounds, room, k)
	d.subtitles, tall[2] = placeTags(r.subtitles, room, k)
	sounds, subtitles := 0, 0
	if r.Facts != nil {
		for _, t := range r.Facts.Tracks {
			if t.Sound {
				sounds++
			} else {
				subtitles++
			}
		}
	}
	least := func(n int) float32 {
		perLine := max(1, math.Floor(float64(room/(trackTagWide*k))))
		return float32(max(1, math.Ceil(float64(n)/perLine))) * tagRow * k
	}
	d.tagsHigh, d.soundHigh = max(tall[0], tagRow*k), max(tall[1], least(sounds))
	d.high = max(fileLeast*k, 61*k+d.tagsHigh+d.soundHigh+max(tall[2], least(subtitles))+11*k)
	return d
}

// undoKeys passes on the keys for undo and redo, for what has the keys while it is open.
func undoKeys() {
	switch io := imgui.CurrentIO(); {
	case !io.KeyCtrl() || io.KeyAlt():
	case imgui.IsKeyPressedBoolV(imgui.KeyZ, false):
		click(map[bool]int{true: keyDoAgain, false: keyTakeBack}[io.KeyShift()])
	case imgui.IsKeyPressedBoolV(imgui.KeyY, false):
		click(keyDoAgain)
	}
}

func (o *overlay) filesDialog(w, h, k float32) {
	l := &titlesShown
	f := &l.browseState.files
	o.dialog("Files###files", f.id != 0, filesWide, w, h, k, func(fresh bool) {
		k := look.k
		pressed := func(key imgui.Key) bool { return !fresh && imgui.IsKeyPressedBoolV(key, false) }
		onButton := l.files.onButton
		l.files.onButton = false
		switch {
		case imgui.CurrentIO().KeyCtrl():
			undoKeys()
		case pressed(imgui.KeyEscape) || pressed(imgui.KeyV):
			click(keyFilesClose)
		case !onButton && (pressed(imgui.KeyEnter) || pressed(imgui.KeyKeypadEnter)):
			click(keyEnter)
		}
		// Beside the word in the title bar.
		t, draw := &f.title, imgui.WindowDrawList()
		about := headingText(t.Name, t.Year) + ", " + counted(t.Count(), "version") + ", " + spaceText(t.Size)
		at := imgui.WindowPos()
		x := at.X + 16*k + faceHeading.wide("Files") + 10*k
		draw.PushClipRectV(at, imgui.NewVec2(at.X+imgui.WindowWidth(), at.Y+60*k), false)
		faceHeadingLight.line(draw, x, at.Y+8*k+faceHeading.pixels(k)*roleLooks[faceHeading].middle, at.X+imgui.WindowWidth()-16*k-x, textDim, about)
		draw.PopClipRect()

		wide := imgui.ContentRegionAvail().X
		inner := wide - 14*k
		words := inner - (fileText+fileButtons+8+24)*k
		var rows []fileDrawn
		all := float32(0)
		for i := range f.rows {
			d := placeFile(&f.rows[i], words, k)
			rows = append(rows, d)
			all += d.high
		}
		if len(rows) == 0 {
			all = float32(t.Count()) * fileLeast * k
		}
		imgui.BeginChildStrV("files", imgui.NewVec2(wide, min(all, h*.95-190*k)), 0, 0)
		if fresh {
			imgui.SetScrollYFloat(0)
		}
		for _, d := range rows {
			o.fileRow(d, inner, words, k)
		}
		o.takeScrollBar()
		imgui.EndChild()

		y := imgui.CursorPosY() + 8*k
		imgui.SetCursorPosY(y)
		text(textDim, faceText.fit(cmp.Or(l.help, "Point at a button to read what it does."), wide))
		imgui.SetCursorPosY(y + 40*k)
		done := tall(38)
		defer done()
		cancel := barButton{label: "Close", shortcut: "Esc", key: keyFilesClose, cap: true, name: "Files close"}
		open := barButton{label: "Compare the " + counted(t.Count(), "version"), shortcut: "Enter", key: keyEnter, cap: true, main: true, name: "Files compare"}
		undo, redo, undoHelp, redoHelp := l.offers.buttons()
		undo.cap, redo.cap = true, true
		o.helped(undo, 0, undoHelp)
		l.files.focused()
		imgui.SameLineV(0, 8*k)
		o.helped(redo, 0, redoHelp)
		l.files.focused()
		from, end := 16*k+undo.space().X+8*k+redo.space().X+16*k, imgui.WindowWidth()-16*k-open.space().X-8*k-cancel.space().X
		// What was done is said here too: the line under the list is in the dark behind this.
		imgui.SetCursorPos(imgui.NewVec2(from, y+40*k+(imgui.FrameHeight()-imgui.TextLineHeight())/2))
		text(textBright, faceText.fit(l.line, end-16*k-from))
		imgui.SetCursorPos(imgui.NewVec2(end, y+40*k))
		o.button(cancel, 0)
		l.files.focused()
		imgui.SameLineV(0, 8*k)
		o.button(open, 0)
		l.files.focused()
	})
}

// filesDrawing is what the drawing keeps of it.
type filesDrawing struct {
	onButton bool // A button has the keys, and shows it: Enter is for that one.
}

func (f *filesDrawing) focused() {
	f.onButton = f.onButton || hasKeys()
}

// fileRow is one version, wide pixels wide, with room for words at the left.
func (o *overlay) fileRow(d fileDrawn, wide, words, k float32) {
	l, r := &titlesShown, d.fileRow
	imgui.PushIDStr(r.Path)
	defer imgui.PopID()
	draw, at := imgui.WindowDrawList(), imgui.CursorScreenPos()
	to := imgui.NewVec2(at.X+wide, at.Y+d.high)
	dim, line := textDim, sideLine
	ground := faint(black, 0)
	switch {
	case r.marked:
		ground, dim, line = markedBack, textOnRed, markedFill
	case r.picked:
		ground, line = pickedBack, pickedLine
	}
	draw.AddRectFilled(at, to, imgui.ColorU32Vec4(ground))
	draw.AddRectFilled(at, imgui.NewVec2(to.X, at.Y+hairline()), imgui.ColorU32Vec4(line))
	placed("file "+r.Path, at, to)
	ticket(draw, r.Number, at.X+8*k, at.Y+12*k, fileTicket*k)
	x := at.X + fileText*k
	for _, s := range []struct {
		face  role
		y     float32
		color imgui.Vec4
		s     string
	}{{faceFile, 22, textBright, r.name}, {faceText, 43, dim, r.folder}} {
		shown := s.face.fit(s.s, words)
		if s.s == r.folder {
			shown = shortPath(s.s, func(s string) bool { return faceText.wide(s) <= words })
		}
		s.face.write(draw, x, at.Y+s.y*k, s.color, shown)
		if shown != s.s {
			imgui.SetCursorScreenPos(imgui.NewVec2(x, at.Y+(s.y-10)*k))
			imgui.Dummy(imgui.NewVec2(words, 20*k))
			tip(s.s)
		}
	}
	y, left := at.Y+61*k, x
	if tags := r.tags; len(tags) > 0 && tags[0].kind == tagGroup {
		faceGroupLarge.write(draw, x, y+tagHigh*k/2, textGroup, tags[0].text)
		left += faceGroupLarge.wide(tags[0].text) + 14*k
	}
	tipped := ""
	put := func(tags []tagPlace, x, y float32) {
		drawTags(tags, x, y, r.marked, 1)
		tipped = cmp.Or(tipped, tagTip(tags, x, y))
	}
	put(d.tags, left, y)
	y += d.tagsHigh
	for _, s := range []struct {
		name string
		tags []tagPlace
		high float32
	}{{"Sound", d.sounds, d.soundHigh}, {"Subtitles", d.subtitles, 0}} {
		faceText.write(draw, x, y+tagHigh*k/2, dim, s.name)
		word := ""
		switch {
		case r.broken:
			word = "Cannot be read"
		case !r.read:
			word = "Reading..."
		case len(s.tags) == 0:
			word = "None"
		}
		faceText.write(draw, x+fileTracks*k, y+tagHigh*k/2, textBright, word)
		put(s.tags, x+fileTracks*k, y)
		y += s.high
	}
	if imgui.IsWindowHovered() {
		tipHere(tipped)
	}

	right := to.X - 8*k
	size := spaceText(r.Size)
	end := right - faceFile.wide(size)
	middle := at.Y + 24*k
	faceFile.write(draw, end, middle, textBright, size)
	end -= 16*k + faceText.wide(r.date)
	faceText.write(draw, end, middle, dim, r.date)
	if r.care.main {
		end -= 16*k + faceStrong.wide("Main folder")
		faceStrong.write(draw, end, middle, textBright, "Main folder")
		star(draw, end-13*k, middle, 7*k, white)
		end -= 20 * k
	}
	if r.picked {
		end -= 16*k + faceStrong.wide("Picked")
		faceStrong.write(draw, end, middle, textBright, "Picked")
		for _, p := range [][2]float32{{-19, 0}, {-14.5, 4.5}, {-7, -5}} {
			draw.PathLineTo(imgui.NewVec2(end+p[0]*k, middle+p[1]*k))
		}
		draw.PathStrokeV(imgui.ColorU32Vec4(white), 1.8*k, 0)
	}

	mark := barButton{label: "Mark for deletion", key: keyFileMark, name: "File mark " + r.Path, dead: r.markOff() != ""}
	help := "Marks it for deletion. Nothing is deleted yet: that is done with the button Marked files."
	if r.marked {
		mark.label, mark.bad, help = "Marked", true, "Marked for deletion. A click takes the mark away."
	}
	for i, b := range []struct {
		barButton
		help string
	}{
		{barButton{label: "Show right", key: keyFileRight, name: "File right " + r.Path}, "Opens the comparison with this version on the right."},
		{barButton{label: "Show in file manager", key: keyFileReveal, name: "File reveal " + r.Path}, "Opens its folder in the file manager. Changes no file."},
		{barButton{label: "Move to main folder", key: keyFileMove, name: "File move " + r.Path, dead: r.moveOff() != ""}, cmp.Or(r.moveOff(), "Moves this file to the main folder of its group.")},
		{mark, cmp.Or(r.markOff(), help)},
	} {
		imgui.SetCursorScreenPos(imgui.NewVec2(right-fileButtons*k+float32(i%2)*(fileButton+6)*k, at.Y+(46+35*float32(i/2))*k))
		o.about(b.barButton, fileButton*k, b.help, r.Path)
		l.files.focused()
	}
	if r.care.moving != "" {
		faceNote.write(draw, right-fileButtons*k, at.Y+128*k, textBright, r.care.moving)
	}
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(wide, d.high-imgui.CurrentStyle().ItemSpacing().Y))
}
