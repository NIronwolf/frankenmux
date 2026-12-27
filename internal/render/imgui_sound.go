// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
)

// What the panel has besides the list of releases (imgui_overlay.go): the names of the
// three panels at the top, and the tracks of the sound and the subtitles.

// placeHook receives where a button or a track of the panel is in the window.
// Internal GUI regression seam; nil in the executable.
var placeHook func(name string, at barRect)

func placed(name string, from, to imgui.Vec2) {
	if placeHook != nil {
		placeHook(name, pixelRect(from.X, from.Y, to.X, to.Y))
	}
}

// barHide takes the panel away.
var barHide = barButton{label: "Hide panel", shortcut: "C", key: keyPanel, cap: true}

// These give it a window of its own and end that.
var (
	barPullOut = barButton{label: "Pull panel out", name: "Pull panel out", key: keyPullPanel}
	barPutBack = barButton{label: "Put panel back", name: "Put panel back", key: keyPutPanel}
)

// placeButtons are those for where the panel is, on each of its three pages.
func (o *overlay) placeButtons() {
	o.flowButton(barHide)
	if o.window {
		o.flowButton(barPutBack)
	} else {
		o.flowButton(barPullOut)
	}
}

// high draws what is below a list and returns its height.
func (o *overlay) high(draw func()) float32 {
	top := imgui.CursorPosY()
	draw()
	return imgui.CursorPosY() - top + imgui.CurrentStyle().ItemSpacing().Y
}

// flow puts what is wide units wide beside the last thing, or below it where the panel is
// too narrow for that.
func flow(wide float32) {
	style := imgui.CurrentStyle()
	if end := imgui.WindowPos().X + imgui.WindowWidth() - style.WindowPadding().X; imgui.ItemRectMax().X+style.ItemSpacing().X+wide <= end {
		imgui.SameLine()
	}
}

func (o *overlay) flowButton(b barButton) {
	flow(b.space().X)
	o.button(b, 0)
}

// panelTabs are the names of the panels. The one in use is marked, and Tab goes to the next.
func (o *overlay) panelTabs() {
	now := panelPicture
	switch {
	case o.panel.sound:
		now = panelSound
	case o.panel.subtitles:
		now = panelSubtitles
	}
	for i, name := range []string{"Picture", "Sound", "Subtitles"} {
		if i > 0 {
			imgui.SameLine()
		}
		b := barButton{label: name, name: name, on: now == i, key: keyOpenPanel + i, keyRoom: "Tab"}
		if i == (now+1)%panelCount {
			b.shortcut = "Tab"
		}
		o.button(b, 0)
	}
}

// trackList is the list of the sound or subtitle tracks with the buttons below it. In a low
// window they are at the end of the list and scroll with it.
func (o *overlay) trackList(k float32, low bool) {
	p := &o.panel
	buttons, none := o.soundButtons, "No sound tracks found yet"
	if p.subtitles {
		buttons, none = o.subtitleButtons, "No subtitles found yet"
		off := barButton{label: "Turn subtitles off", shortcut: "O", key: keyNoSubtitles, name: "Off", on: p.noSubtitles, room: "Turn subtitles off", cap: true}
		if p.noSubtitles {
			off.label = "Subtitles off"
		}
		o.button(off, 0)
	}
	below := max(o.below, imgui.FrameHeight())
	if low {
		below = 0
	}
	imgui.BeginChildStrV("tracks", imgui.NewVec2(0, -below), 0, 0)
	if len(p.tracks) == 0 {
		text(textDim, none)
	}
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(6*k, 3*k))
	for i := 0; i < len(p.tracks); {
		if t := p.tracks[i]; t.commentary && (i == 0 || !p.tracks[i-1].commentary) {
			imgui.Dummy(imgui.NewVec2(0, 4*k))
			textIn(faceStrong, imgui.TextLineHeight(), textBright, "Commentary")
			placed("commentary", imgui.ItemRectMin(), imgui.ItemRectMax())
			imgui.Dummy(imgui.NewVec2(0, 2*k))
		}
		o.versionGroup(p.tracks[i].release, k, func() {
			for first := i; i < len(p.tracks) && (i == first || !p.tracks[i].first); i++ {
				o.track(i, k)
			}
		})
	}
	imgui.PopStyleVar()
	if low {
		buttons(k)
	}
	o.takeScrollBar()
	imgui.EndChild()
	if !low {
		o.below = o.high(func() { buttons(k) })
	}
}

func (o *overlay) subtitleButtons(k float32) {
	o.button(barButton{label: "Flip last two", shortcut: "T", key: keyFlip, cap: true}, 0)
	o.placeButtons()
	o.nudgeButtons(k)
}

func (o *overlay) soundButtons(k float32) {
	imgui.AlignTextToFramePadding()
	text(textDim, "Volume")
	o.flowButton(barButton{label: "-", name: "-", shortcut: "-", key: keyQuieter})
	o.flowButton(barButton{label: "+", shortcut: "=", key: keyLouder, cap: true})
	level := fmt.Sprintf("%d%%", o.panel.volume)
	if o.panel.muted {
		level += ", off"
	}
	flow(imgui.CalcTextSize(level).X)
	text(textDim, level)
	o.button(barButton{label: "Flip last two", shortcut: "T", key: keyFlip, cap: true}, 0)
	o.placeButtons()
	o.nudgeButtons(k)
}

// nudgeButtons are kept small: a nudge is hardly ever needed.
func (o *overlay) nudgeButtons(k float32) {
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(6*k, 1*k))
	defer imgui.PopStyleVar()
	step := func(plain, fine int) int {
		switch {
		case o.alted.Load():
			return fine
		case o.shifted.Load():
			return plain | 0x10000
		}
		return plain
	}
	imgui.AlignTextToFramePadding()
	text(textDim, "Nudge")
	o.flowButton(barButton{label: "Earlier", shortcut: "F", key: step(keyEarlier, keyEarlierFine)})
	o.flowButton(barButton{label: "Later", shortcut: "H", key: step(keyLater, keyLaterFine)})
	o.flowButton(barButton{label: "Reset", shortcut: "Backspace", key: keyUndo})
}

// What a version's tracks are listed with: versionGroup has the
// ground and the head, trackItem is one track.

// versionGroup draws what belongs to version i on one ground: a head that says which version
// it is, as its card in the other panel does, and the content below.
func (o *overlay) versionGroup(i int, k float32, content func()) {
	r := o.panel.rows[i]
	at, wide, pad := imgui.CursorScreenPos(), imgui.ContentRegionAvail().X, 8*k
	draw := imgui.WindowDrawList()
	draw.ChannelsSplit(2) // The ground is drawn last, when its height is known, and lies below.
	draw.ChannelsSetCurrent(1)
	line, gap := max(imgui.FrameHeight(), ticketHigh(ticketSmall)), 4*k

	x, y := at.X+pad, at.Y+6*k
	next := ticket(draw, r.number, x, y+(line-ticketHigh(ticketSmall))/2, ticketSmall*k).X + 7*k
	add := func(word string, ground imgui.Vec4) {
		next += chip(word, ground, next, y+(line-imgui.FrameHeight())/2) + 5*k
	}
	for side, word := range []string{"Left", "Right"} {
		if o.panel.pair[side] == i && !o.panel.alone {
			add(word, stateFill)
		}
	}
	if o.panel.picked == i && !r.marked {
		add("Picked", pickedFill)
	}
	if r.marked {
		add("Marked", markedFill)
	}
	if r.care.main {
		star(draw, next+6*k, y+line/2, 6*k, textBright)
		next += 18 * k
	}
	dim, ground, edge := textDim, cardBack, faint(black, 0)
	if r.marked {
		dim, ground, edge = textOnRed, markedBack, markedFill
	}
	// The tags go beside that, or below it where they would not all fit.
	tags := r.groupTags()
	top := y + (line-tagHigh*k)/2
	places, tall := placeTags(tags, at.X+wide-pad-next, k)
	end := y + line + gap
	if len(places) > 0 && places[len(places)-1].y > 0 {
		next, top = x, end
		places, tall = placeTags(tags, wide-2*pad, k)
		end += tall
	}
	drawTags(places, next, top, r.marked, 1)
	if r.named {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, end))
		imgui.PushTextWrapPosV(imgui.CursorPosX() + wide - 2*pad)
		text(dim, r.name)
		imgui.PopTextWrapPos()
		end = imgui.ItemRectMax().Y + gap
	}
	if imgui.IsMouseHoveringRect(at, imgui.NewVec2(at.X+wide, end)) && imgui.IsWindowHovered() {
		imgui.SetCursorScreenPos(at)
		imgui.Dummy(imgui.NewVec2(wide, end-at.Y))
		o.nameTip(cmp.Or(tagTip(places, next, top), r.file))
	}
	placed(fmt.Sprint("version ", i), at, imgui.NewVec2(at.X+wide, end))
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X, end))
	imgui.IndentV(4 * k)
	content()
	imgui.UnindentV(4 * k)
	to := imgui.NewVec2(at.X+wide, imgui.CursorScreenPos().Y+4*k)

	draw.ChannelsSetCurrent(0)
	box(draw, at, to, ground, edge, cardRound)
	draw.ChannelsMerge()
	imgui.SetCursorScreenPos(imgui.NewVec2(at.X, to.Y+7*k))
	imgui.Dummy(imgui.NewVec2(0, 0))
}

// trackLook is how one track of a version is listed.
type trackLook struct {
	name    string
	tags    []cardTag
	note    string // What is in the way, or to know.
	more    string
	now     bool        // It is the one in use.
	kept    bool        // It goes into the final file.
	sign    glyph       // Before the name then.
	buttons []barButton // Below each other at the right.
	below   *barButton  // Below all else.
}

// trackItem draws it as id and returns whether it was clicked, and how high it is.
func (o *overlay) trackItem(id string, t trackLook, k float32) (clicked bool, at, to imgui.Vec2) {
	at = imgui.CursorScreenPos()
	wide, padX, padY := imgui.ContentRegionAvail().X-4*k, 7*k, 4*k
	line, gap := imgui.FrameHeight(), 3*k
	side := float32(0)
	for _, b := range t.buttons {
		side = max(side, b.space().X)
	}
	buttons := float32(len(t.buttons))*(line+gap) - gap
	sign := float32(0) // The room for it.
	if t.now && t.sign != noGlyph {
		sign = (iconSize + 9) * k
	}
	inner := wide - 3*padX - side
	name := max(line, imgui.CalcTextSizeV(t.name, false, inner-sign).Y+2*gap)
	// The tags have all of the width if there is no button beside them.
	room := wide - 2*padX
	if len(t.buttons) > 1 {
		room = inner
	}
	tags, tagged := placeTags(t.tags, room, k)
	type part struct {
		color imgui.Vec4
		s     string
	}
	parts := []part{{textBright, t.note}, {textDim, t.more}}
	high := name + tagged
	for _, p := range parts {
		if p.s != "" {
			high += imgui.CalcTextSizeV(p.s, false, room).Y + gap
		}
	}
	if t.below != nil {
		high += line + gap
	}
	high = max(high-gap, buttons) + 2*padY
	imgui.SetNextItemAllowOverlap()
	clicked = imgui.InvisibleButton(id, imgui.NewVec2(wide, high))
	to = imgui.NewVec2(at.X+wide, at.Y+high)
	o.take(at, to)
	placed(id, at, to)
	hovered := imgui.IsItemHovered()
	if tip := tagTip(tags, at.X+padX, at.Y+padY+name); hovered && tip != "" {
		o.nameTip(tip)
	}
	end := imgui.CursorScreenPos()
	draw := imgui.WindowDrawList()
	none := faint(black, 0)
	ground, edge := none, none
	switch {
	case t.kept && t.now:
		ground, edge = pickedNow, pickedLine
	case t.kept:
		ground, edge = pickedBack, pickedLine
	case t.now:
		ground = selectedBack
	}
	box(draw, at, to, ground, edge, buttonRound)
	if hovered {
		box(draw, at, to, faint(white, .06), none, buttonRound)
	}
	x, y := at.X+padX, at.Y+padY
	if t.now {
		draw.AddRectFilledV(at, imgui.NewVec2(at.X+3.5*k, to.Y), imgui.ColorU32Vec4(white), buttonRound*k, imgui.DrawFlagsRoundCornersLeft)
		if t.sign != noGlyph {
			t.sign.draw(draw, x+(iconSize/2+2)*k, y+line/2, iconSize*k, imgui.ColorU32Vec4(textBright))
		}
	}
	write := func(p part, x, y, room float32) {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
		imgui.PushTextWrapPosV(imgui.CursorPosX() + room)
		text(p.color, p.s)
		imgui.PopTextWrapPos()
	}
	write(part{textBright, t.name}, x+sign, y+gap, inner-sign)
	y += name
	drawTags(tags, x, y, false, 1)
	y += tagged
	for _, p := range parts {
		if p.s != "" {
			write(p, x, y, room)
			y += imgui.CalcTextSizeV(p.s, false, room).Y + gap
		}
	}
	for i, b := range t.buttons {
		imgui.SetCursorScreenPos(imgui.NewVec2(to.X-padX-side, at.Y+padY+float32(i)*(line+gap)))
		o.button(b, side)
	}
	if t.below != nil {
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
		o.button(*t.below, 0)
	}
	imgui.SetCursorScreenPos(end)
	imgui.Dummy(imgui.NewVec2(0, 0))
	return
}

// track is one sound or subtitle track: a click on it plays or shows it.
func (o *overlay) track(i int, k float32) {
	t := o.panel.tracks[i]
	imgui.PushIDInt(int32(i))
	defer imgui.PopID()
	// The keys act on the track in use.
	keep := barButton{label: "Keep", key: keyMarkTrack + i, on: t.kept, kept: true, room: "Kept", name: fmt.Sprint("Keep ", i)}
	first := barButton{label: "Make default", key: keyDefaultTrack + i, on: t.isFirst, room: "Make default", name: fmt.Sprint("Default ", i)}
	if t.isFirst {
		first.label = "Default"
	}
	if t.now {
		keep.shortcut, first.shortcut = "G", "Shift+G"
	}
	look := trackLook{name: t.name, tags: t.format.tags(), note: t.note, more: t.nudge, now: t.now, kept: t.kept, sign: glyphSound}
	if t.kept {
		keep.label = "Kept"
	}
	if look.buttons = []barButton{keep}; t.kept && !t.commentary {
		look.buttons = append(look.buttons, first)
	}
	switch {
	case o.panel.subtitles:
		look.tags, look.sign = t.sub.tags(), noGlyph
	case t.commentary:
		look.tags = append([]cardTag{{kind: tagOther, text: "Commentary"}}, look.tags...)
	}
	// Only on the one that is heard: that is how to know, and the others stay short.
	if t.now && o.panel.sound {
		look.below = &barButton{label: "Mark as commentary", key: keyCommentaryTrack + i, name: fmt.Sprint("Commentary ", i)}
		if t.commentary {
			look.below.label = "Unmark as commentary"
		}
	}
	clicked, at, to := o.trackItem(fmt.Sprintf("track %d", i), look, k)
	if clicked {
		click(keyPutTrack + i)
	}
	// A row that grows, because a note came, is brought into sight again.
	if high := to.Y - at.Y; t.now && (o.shownTrack != i+1 || high > o.shownHigh) {
		o.shownTrack, o.shownHigh = i+1, high
		if top := imgui.WindowPos().Y; at.Y < top || to.Y > top+imgui.WindowSize().Y {
			imgui.SetScrollHereYV(.5)
		}
	}
}
