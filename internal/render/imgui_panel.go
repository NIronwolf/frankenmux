// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

// #include "native.h"
import "C"

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
)

// The panel: the names of its three pages and where it is, the versions, and what is chosen for the
// final file. It is a row above or below the film, or a column beside it and in a window of its own.
//
// Every part has the same place and size in every state: what does not apply is off, not gone, a
// button is as wide as its longest word, and longer text goes to the help line.

// place is where something is, in pixels.
type place struct{ x, y, w, h float32 }

func (p place) from() imgui.Vec2 { return imgui.NewVec2(p.x, p.y) }
func (p place) to() imgui.Vec2   { return imgui.NewVec2(p.x+p.w, p.y+p.h) }

// in is it without the edges.
func (p place) in(left, top, right, bottom float32) place {
	return place{p.x + left, p.y + top, max(1, p.w-left-right), max(1, p.h-top-bottom)}
}

// Sizes at 100%.
const (
	panelGap    = 9
	panelEdge   = 14
	railWide    = 142
	cardWide    = 330 // At least.
	cardHigh    = 240 // In a row.
	cardColumn  = 202 // In a column, where all of its buttons are in one line.
	chosenWide  = 380
	chosenHigh  = 262
	chosenLow   = 80 // Without the film.
	buildsWide  = 104
	cardPad     = 12
	cardHead    = 56 // The ticket and the name.
	buttonHigh  = 29
	buttonSmall = 25
	trackHigh   = 64
	// The panel's own size as a row and as a column.
	panelTopHigh  = C.panel_top_units
	panelSideWide = C.panel_side_units
)

const panelFlags = imgui.WindowFlagsNoDecoration | imgui.WindowFlagsNoMove | imgui.WindowFlagsNoSavedSettings |
	imgui.WindowFlagsNoNav | imgui.WindowFlagsNoBringToFrontOnFocus | imgui.WindowFlagsNoFocusOnAppearing

// hint has the help line say s while the mouse is on the last item.
func (o *overlay) hint(s string) {
	if s != "" && imgui.IsItemHoveredV(imgui.HoveredFlagsAllowWhenDisabled) {
		o.hinted = s
	}
}

// buttonsHigh has the buttons that follow be so high, until the returned function is called.
func buttonsHigh(high, pad float32) func() {
	k := look.k
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(pad*k, (high*k-imgui.FontSize())/2))
	return imgui.PopStyleVar
}

// put draws a button at x, y, wide pixels wide.
func (o *overlay) put(b barButton, x, y, wide float32, help string) {
	imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
	o.button(b, wide)
	o.hint(help)
}

// beginArea begins a window of the layer that has nothing but what is drawn at places in it.
func (o *overlay) beginArea(name string, p place) (end func()) {
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(0, 0))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(0, 0))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowMinSize, imgui.NewVec2(1, 1))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	imgui.SetNextWindowPosV(p.from(), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(p.w, p.h), imgui.CondAlways)
	imgui.BeginV(name, nil, panelFlags)
	o.cover(p.x, p.y, p.x+p.w, p.y+p.h)
	return func() {
		imgui.End()
		imgui.PopStyleVarV(4)
	}
}

// buildPanel draws the panel in its place. row is that it is above or below the film.
func (o *overlay) buildPanel(p place, row bool, top, k float32) {
	k = setScale(k)
	defer o.beginArea("panel", p)()
	placed("panel", p.from(), p.to())
	defer func() { o.dimmed("panel", p, o.panelLight) }()
	n := len(o.panel.rows)
	if n == 0 {
		return
	}
	gap := panelGap * k
	if row {
		in := p.in(panelEdge*k, top*k, panelEdge*k, panelEdge*k)
		o.rail(place{in.x, in.y, railWide * k, in.h})
		chosen := min(chosenWide*k, in.w*.3)
		o.chosen(place{in.x + in.w - chosen, in.y, chosen, in.h})
		// The scroll bar is in the edge below, so that it takes nothing from the cards.
		o.cards(place{in.x + railWide*k + gap, in.y, in.w - railWide*k - chosen - 2*gap, in.h + (panelEdge-2)*k}, true, in.h)
		return
	}
	edge := cardPad * k
	in := p.in(edge, 11*k, edge, panelEdge*k)
	high := float32(chosenHigh * k)
	if in.h < 620*k { // A low window needs the room for the list.
		high = chosenLow * k
	}
	list := in.y + 79*k
	o.head(in)
	o.chosen(place{in.x, in.y + in.h - high, in.w, high})
	o.cards(place{in.x, list, in.w, in.y + in.h - high - gap - list}, false, cardColumn*k)
}

var panelPages = [3]struct {
	name string
	sign glyph
	help string
}{
	{"Picture", glyphPicture, "The versions beside each other, to pick the picture of the final file."},
	{"Sound", glyphSound, "All sound tracks, to hear them and to keep the ones for the final file."},
	{"Subtitles", glyphSubtitles, "All subtitles, to see them and to keep the ones for the final file."},
}

func (o *overlay) page() int {
	switch {
	case o.panel.sound:
		return panelSound
	case o.panel.subtitles:
		return panelSubtitles
	}
	return panelPicture
}

// tab is the button of page i. Tab goes to the next one.
func (o *overlay) tab(i int, x, y, wide float32) {
	now := o.page()
	b := barButton{label: panelPages[i].name, glyph: panelPages[i].sign, name: panelPages[i].name, on: now == i, key: keyOpenPanel + i, cap: true, spread: true}
	if i == (now+1)%panelCount {
		b.shortcut = "Tab"
	}
	o.put(b, x, y, wide, panelPages[i].help)
}

var panelPlaces = [5]struct {
	sign       glyph
	key        int
	name, help string
}{
	{glyphBelow, keyPanelBelow, "Panel below", "Puts the panel below the picture."},
	{glyphRight, keyPanelRight, "Panel right", "Puts the panel at the right of the picture."},
	{glyphLeft, keyPanelLeft, "Panel left", "Puts the panel at the left of the picture."},
	{glyphAbove, keyPanelTop, "Panel above", "Puts the panel above the picture."},
	{glyphOut, keyPullPanel, "Pull panel out", "Gives the panel a window of its own."},
}

// placeButtons are those for where the panel is, spread over wide.
func (o *overlay) placeButtons(x, y, wide, high float32) {
	k := look.k
	defer buttonsHigh(high, 0)()
	each := (wide - 4*4*k) / 5
	for i, p := range panelPlaces {
		on := int(o.place) == i+1
		if p.key == keyPullPanel {
			on = o.window
		}
		o.put(barButton{glyph: p.sign, name: p.name, key: p.key, on: on}, x+float32(i)*(each+4*k), y, each, p.help)
	}
}

func (o *overlay) markedButton(x, y, wide float32) {
	m := o.panel.marks
	help := "No file of this title is marked for deletion."
	if m.n > 0 {
		help = "Opens the list of the marked files of this title: " + filesText(m.n, m.size) + ". Nothing is deleted yet."
	}
	o.put(barButton{label: "Marked files...", key: keyMarkedHere, name: "Marked files here", dead: m.n == 0}, x, y, wide, help)
}

func (o *overlay) hideButton(x, y, wide float32) {
	o.put(barButton{label: "Hide panel", shortcut: "C", key: keyPanel, cap: true}, x, y, wide, "Gives the picture the room of the panel. C brings it back.")
}

// rail is that at the left end of a row.
func (o *overlay) rail(p place) {
	k := look.k
	func() {
		defer buttonsHigh(34, 10)()
		for i := range panelPages {
			o.tab(i, p.x, p.y+float32(i)*39*k, p.w)
		}
	}()
	o.placeButtons(p.x, p.y+p.h-93*k, p.w, 24)
	defer buttonsHigh(buttonHigh, 10)()
	o.markedButton(p.x, p.y+p.h-64*k, p.w)
	o.hideButton(p.x, p.y+p.h-29*k, p.w)
}

// head is the same at the top of a column.
func (o *overlay) head(p place) {
	k := look.k
	func() {
		defer buttonsHigh(32, 9)()
		each := (p.w - 2*5*k) / 3
		for i := range panelPages {
			o.tab(i, p.x+float32(i)*(each+5*k), p.y, each)
		}
	}()
	y := p.y + 40*k
	o.placeButtons(p.x, y+2*k, min(136*k, p.w*.32), 25)
	defer buttonsHigh(buttonHigh, 9)()
	hide := min(118*k, p.w*.28)
	marked := min(112*k, p.w*.28)
	o.markedButton(p.x+(p.w-hide+min(136*k, p.w*.32)-marked)/2, y, marked)
	o.hideButton(p.x+p.w-hide, y, hide)
}

// chosen is what goes into the final file so far.
func (o *overlay) chosen(p place) {
	k := look.k
	draw := imgui.WindowDrawList()
	box(draw, p.from(), p.to(), cardBack, faint(black, 0), cardRound)
	placed("chosen", p.from(), p.to())
	in := p.in(cardPad*k, 0, cardPad*k, 11*k)
	o.builds(draw, in.x+in.w-buildsWide*k, p.y+9*k, buildsWide*k)
	right := in.x + in.w - (buildsWide+8)*k
	size := faceButton.wide(o.panel.about)
	faceButton.write(draw, right-size, p.y+21*k, textDim, o.panel.about)
	faceHeadingSmall.write(draw, in.x, p.y+21*k, textBright, shorten("Final file so far", func(s string) bool { return faceHeadingSmall.wide(s) <= right-size-8*k-in.x }))
	if p.h > 180*k {
		wide := min(in.w, (p.h-(40+buttonHigh+2*11)*k)*filmWide/filmRoom)
		o.panel.film.draw(draw, in.x, p.y+40*k, wide, &o.still)
		from := imgui.NewVec2(in.x, p.y+40*k)
		to := imgui.NewVec2(in.x+wide, from.Y+o.panel.film.high()*wide/filmWide)
		placed("film", from, to)
		if imgui.IsMouseHoveringRect(from, to) && imgui.IsWindowHovered() {
			o.hinted = "The picture, the sound tracks at its left and the subtitles below it, each with the number of its version."
		}
	}
	defer buttonsHigh(buttonHigh, 10)()
	pick := barButton{label: "Pick the best", shortcut: "P", key: keyPickBest, cap: true, name: "Pick the best"}
	build := barButton{label: "Build final file...", shortcut: "Ctrl+B", key: keyBuild, cap: true, name: "Build", main: true}
	y, gap := p.y+p.h-(11+buttonHigh)*k, 8*k
	if pick.space().X+gap+build.space().X > in.w { // No room for the keys, in any state.
		pick.shortcut, build.shortcut = "", ""
	}
	left := min(pick.space().X, in.w*.45)
	pick.label = shorten(pick.label, func(s string) bool { return faceButton.wide(s) <= left-8*k })
	o.put(pick, in.x, y, left, "Picks what is clearly ahead: resolution and HDR, lossless sound and channels. What you chose stays, and nothing is marked.")
	off := o.panel.build.off
	if !o.panel.build.shown {
		off = noStaging
	}
	help := "Opens the form for the final file: the picked picture and the kept tracks. Changes no file."
	if off != "" {
		build.dead, build.shortcut, help = true, "", off+"."
	}
	o.put(build, in.x+left+gap, y, in.w-left-gap, help)
}

// builds is the button that says how the builds are going and opens their page.
func (o *overlay) builds(draw *imgui.DrawList, x, y, wide float32) {
	k, sign := look.k, buildShown.list.sign
	defer buttonsHigh(buttonSmall, 6)()
	b := barButton{label: cmp.Or(sign.text, "Builds"), key: keyBuilds, name: "Builds", dead: sign.text == "", bad: sign.bad}
	b.label = shorten(b.label, func(s string) bool { return faceButton.wide(s) <= wide-10*k })
	help := "No final file is being built."
	if sign.text != "" {
		help = sign.text + ": " + sign.title + ". A click opens the list of the builds."
	}
	o.put(b, x, y, wide, help)
	if sign.percent >= 0 && sign.text != "" {
		percentBar(draw, imgui.NewVec2(x+4*k, y+(buttonSmall-5)*k), wide-8*k, 3*k, float32(sign.percent)/100)
	}
}

// cards is the list: the versions, or their tracks. In a row all of them are high high.
func (o *overlay) cards(p place, row bool, high float32) {
	k, gap := look.k, float32(panelGap*look.k)
	flags := imgui.WindowFlagsNoNav
	if row {
		flags |= imgui.WindowFlagsHorizontalScrollbar | imgui.WindowFlagsNoScrollWithMouse
	}
	imgui.PushStyleVarFloat(imgui.StyleVarScrollbarSize, 9*k)
	defer imgui.PopStyleVar()
	imgui.SetCursorScreenPos(p.from())
	tracks := o.panel.sound || o.panel.subtitles
	name := map[bool]string{false: "list", true: "tracks"}[tracks]
	imgui.BeginChildStrV(name, imgui.NewVec2(p.w, p.h), 0, flags)
	defer imgui.EndChild()
	placed("list", p.from(), imgui.NewVec2(p.x+p.w, p.y+p.h))
	order := inOrder(o.panel.rows)
	n := float32(len(order))
	wide := p.w - 11*k // The scroll bar has its room, there or not.
	if row {
		wide = max(cardWide*k, (p.w-gap*(n-1))/n)
	}
	at := imgui.CursorScreenPos()
	for _, i := range order {
		c := place{at.X, at.Y, wide, high}
		if tracks {
			o.trackCard(i, &c, row)
		} else {
			o.card(i, c, row)
		}
		if row {
			at.X += wide + gap
		} else {
			at.Y += c.h + gap
		}
	}
	imgui.SetCursorScreenPos(imgui.CursorScreenPos())
	imgui.Dummy(imgui.NewVec2(0, 0))
	if row {
		// The wheel goes sideways, where the tracks under the mouse do not scroll.
		if wheel := imgui.CurrentIO().MouseWheel(); wheel != 0 && !o.scrolls && imgui.IsWindowHoveredV(imgui.HoveredFlagsChildWindows) {
			imgui.SetScrollXFloat(imgui.ScrollX() - wheel*wide/2)
		}
		if imgui.ScrollMaxX() > 0 {
			o.take(imgui.NewVec2(p.x, p.y+high), p.to())
		}
	}
	o.scrolls = false
	o.takeScrollBar()
}

// rowHook receives where each version is in the window, scrolled out of sight or not, and
// where the list ends.
// Internal GUI regression seam; nil in the executable.
var rowHook func(i int, at barRect, list barRect)

// versionBox is the ground of version i: green when it is picked, red when it is marked for deletion,
// and with a line around it while it is on screen. It returns the color for what is second in rank there.
func (o *overlay) versionBox(draw *imgui.DrawList, i int, from, to imgui.Vec2, hovered, page bool) imgui.Vec4 {
	ground, line, dim := cardBack, faint(black, 0), textDim
	if page && (i == o.panel.sides[0] || i == o.panel.sides[1]) {
		line = shownLine
	}
	switch {
	case o.panel.rows[i].marked:
		ground, line, dim = markedBack, markedFill, textOnRed
	case page && o.panel.picked == i:
		ground, line = pickedBack, pickedLine
	case hovered:
		ground = cardHover
	}
	box(draw, from, to, ground, line, cardRound)
	if hovered && ground != cardHover {
		box(draw, from, to, faint(white, .04), faint(black, 0), cardRound)
	}
	return dim
}

// cardName is the ticket of version i and its release group, or as much of the file's name as tells it from the
// others, in the head of its card. room is what the right side of the head needs.
func (o *overlay) cardName(draw *imgui.DrawList, i int, c place, room float32) {
	k, r := look.k, o.panel.rows[i]
	x, y := c.x+cardPad*k, c.y+10*k
	next := ticket(draw, r.number, x, y, ticketNormal*k).X + 11*k
	middle, wide := y+ticketHigh(ticketNormal)/2, c.x+c.w-cardPad*k-room-next
	if r.said.Group != "" && !r.named {
		name := shorten(r.said.Group, func(s string) bool { return faceGroupCard.groupWide(s) <= wide })
		faceGroupCard.writeGroup(draw, next, middle, textGroup, name)
	} else {
		faceStrong.write(draw, next, middle, textGroup, shorten(r.name, func(s string) bool { return faceStrong.wide(s) <= wide }))
	}
}

func (r panelRow) fileHelp() string {
	s := filepath.Base(r.file)
	if r.is.count != "" {
		s += ", " + r.is.count
	}
	return s
}

// card is version i on the page of the picture: a click puts it on a side, a drag begins with it.
func (o *overlay) card(i int, c place, row bool) {
	r, k := o.panel.rows[i], look.k
	imgui.PushIDInt(int32(i))
	defer imgui.PopID()
	from, to := c.from(), c.to()
	if rowHook != nil {
		at, size := imgui.WindowPos(), imgui.WindowSize()
		rowHook(i, pixelRect(from.X, from.Y, to.X, to.Y), pixelRect(at.X, at.Y, at.X+size.X, at.Y+size.Y))
	}
	imgui.SetCursorScreenPos(from)
	imgui.SetNextItemAllowOverlap()
	clicked := imgui.InvisibleButton("row", imgui.NewVec2(c.w, c.h))
	o.take(from, to)
	hovered := imgui.IsItemHovered()
	if imgui.IsItemActive() && imgui.IsMouseDraggingV(imgui.MouseButtonLeft, 6*look.unit) && !o.window && !o.cancelled.Load() {
		o.drag = i + 1
		o.dragging.Store(true)
	}
	if o.show == i+1 {
		o.show = 0
		o.intoSight(from, to, row)
	}
	if clicked && o.drag == 0 && !o.cancelled.Load() {
		side := 1
		if o.shifted.Load() {
			side = 0
		}
		click(keyPutRelease + i | side<<16)
	}
	draw := imgui.WindowDrawList()
	dim := o.versionBox(draw, i, from, to, hovered && o.drag == 0 || o.drag == i+1, true)

	x, inner := c.x+cardPad*k, c.w-2*cardPad*k
	var tags []cardTag
	for _, t := range r.tags() {
		if t.kind != tagGroup {
			tags = append(tags, t)
		}
	}
	placedTags, _ := placeTags(tags, inner, k)
	for j, t := range placedTags {
		if t.y > (tagHigh+tagGap+1)*k { // There is room for two lines.
			placedTags = placedTags[:j]
			break
		}
	}
	top := c.y + cardHead*k
	drawTags(placedTags, x, top, r.marked, 1)
	if hovered && o.drag == 0 {
		about := r.fileHelp()
		if !o.panel.alone {
			about += ". Click: on the right. Shift+click: on the left."
		}
		o.hinted = cmp.Or(tagTip(placedTags, x, top), about)
	}

	// The figures are below each other in all cards.
	figure := func(y float32, left, after, right string, part float32, better bool) {
		faceFigures.write(draw, x, y, textBright, left)
		faceFigures.write(draw, x+faceFigures.wide(left), y, dim, after)
		wide := faceFigures.wide(right)
		faceFigures.write(draw, x+inner-wide, y, textBright, right)
		if better {
			underline(draw, x+inner-wide, y+9*k, wide, textBright)
		}
		if part > 0 {
			meter(draw, x+109*k, y, inner-(109+89)*k, part)
		}
	}
	most := weight{1, 1}
	for _, other := range o.panel.rows {
		most.rate, most.size = max(most.rate, other.rate), max(most.size, other.size)
	}
	y := c.y + (cardHead+2*tagHigh+tagGap+15)*k
	switch {
	case r.facts == "":
		faceText.write(draw, x, y, dim, "Reading...")
	case r.is.time == "" && r.is.fps == "": // There is no picture in it, or it could not be read.
		faceText.write(draw, x, y, textBright, shorten(r.facts, func(s string) bool { return faceText.wide(s) <= inner }))
	default:
		figure(y, r.is.time, r.is.pictures, r.is.bits, float32(r.rate)/float32(most.rate), r.best.rate)
		figure(y+23*k, r.is.fps, "", r.is.disk, float32(r.size)/float32(most.size), false)
	}

	defer buttonsHigh(buttonHigh, 8)()
	gap, right := 6*k, x+inner
	show := func(side int, x, y, wide float32) {
		word := [2]string{"left", "right"}[side]
		b := barButton{label: "Show " + word, key: keyPutRelease + i | side<<16, name: fmt.Sprint([2]string{"Left ", "Right "}[side], i), dead: o.panel.alone}
		help := "Shows this version on the " + word + " half of the picture."
		if o.panel.sides[side] == i && !o.panel.alone {
			b.label, b.on, help = "On "+word, true, "This version is on the "+word+" half of the picture."
		}
		if o.panel.alone {
			help = "Drop another file or a folder on the window to compare with this one."
		}
		o.put(b, x, y, wide, help)
	}
	pick := barButton{label: "Pick", key: keyMarkRelease + i, on: o.panel.picked == i, kept: true, cap: true, name: fmt.Sprint("Pick ", i)}
	pickHelp := "Takes the picture of this version for the final file. Changes no file."
	if pick.on {
		pick.label, pickHelp = "Picked", "The final file gets the picture of this version. A click takes that back."
	}
	switch i {
	case o.panel.sides[1]:
		pick.shortcut = "G"
	case o.panel.sides[0]:
		pick.shortcut = "Shift+G"
	}
	if row {
		main := 118 * k
		o.cardName(draw, i, c, main+8*k)
		o.mainPart(i, right-main, c.y+14*k, main)
		half := (inner - gap) / 2
		show(0, x, c.y+c.h-76*k, half)
		show(1, right-half, c.y+c.h-76*k, half)
		wide := float32(math.Round(float64(inner * .4)))
		o.put(pick, x, c.y+c.h-40*k, wide, pickHelp)
		o.markButton(i, x+wide+gap, c.y+c.h-40*k, inner-wide-gap)
		return
	}
	each := min(85*k, inner*.21)
	o.cardName(draw, i, c, 2*each+gap+8*k)
	show(0, right-2*each-gap, c.y+14*k, each)
	show(1, right-each, c.y+14*k, each)
	below := c.y + c.h - 40*k
	wide, mark := inner*.28, inner*.405
	o.put(pick, x, below, wide, pickHelp)
	o.mainPart(i, x+wide+gap, below, inner-wide-mark-2*gap)
	o.markButton(i, right-mark, below, mark)
}

// intoSight scrolls the list so that a card is there with all of itself.
func (o *overlay) intoSight(from, to imgui.Vec2, row bool) {
	at, size := imgui.WindowPos(), imgui.WindowSize()
	switch {
	case row && (from.X < at.X || to.X > at.X+size.X):
		imgui.SetScrollHereXV(.5)
	case !row && (from.Y < at.Y || to.Y > at.Y+size.Y):
		imgui.SetScrollHereYV(.5)
	}
	o.settle = max(o.settle, 3)
}

// markButton marks version i for deletion.
func (o *overlay) markButton(i int, x, y, wide float32) {
	r := o.panel.rows[i]
	c := r.care
	mark := barButton{label: "Mark for deletion", key: keyMarkFile + i, cap: true, name: fmt.Sprint("Mark ", i)}
	help := "Marks this file for deletion. Nothing is deleted yet: that is done with Marked files."
	if r.marked {
		mark.label, mark.bad, help = "Marked", true, "This file is marked for deletion. A click takes the mark away."
	}
	if i == o.panel.sides[1] {
		mark.shortcut = "Del"
	}
	off := c.off
	switch {
	case !c.shown:
		off = "It is not in the list of titles"
	case off == "" && !r.marked:
		off = r.kept
	}
	if off != "" {
		mark.dead, help = true, off+"."
	}
	if mark.dead { // A key that does nothing is not on it.
		mark.shortcut = ""
	}
	o.put(mark, x, y, wide, help)
}

// mainPart says that version i is in the main library, or moves it there. What Radarr would do
// with that file, and stopping a move, have the same place.
func (o *overlay) mainPart(i int, x, y, wide float32) {
	r, k := o.panel.rows[i], look.k
	c := r.care
	switch {
	case c.main:
		a := o.panel.radarr
		help := "This file is in the main folder."
		about := a.number == r.number && a.State != radarr.Off
		if about {
			help += " " + a.Text
			for _, s := range append(a.Details, a.Failed) {
				if s != "" {
					help += " " + s
				}
			}
		}
		if about && a.State == radarr.Replaces {
			star(imgui.WindowDrawList(), x+8*k, y+buttonHigh*k/2, 7*k, textBright)
			b := barButton{label: "Stop Radarr", key: keyStopRadarr, name: "Stop Radarr", dead: a.Stopping}
			o.put(b, x+19*k, y, wide-19*k, a.Text+" "+stopHelp)
		} else {
			from := imgui.NewVec2(x+max(0, wide-mainWordWide()), y+(buttonHigh*k-imgui.TextLineHeight())/2)
			imgui.SetCursorScreenPos(from)
			mainWord()
			if imgui.IsMouseHoveringRect(imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+buttonHigh*k)) && imgui.IsWindowHovered() {
				o.hinted = help
			}
		}
		if about {
			placed("Radarr", imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+buttonHigh*k))
		}
	case c.moving == movingNow:
		o.put(barButton{label: "Cancel move", key: keyCancelMove, name: "Cancel move"}, x, y, wide, "Stops the move. The file stays where it was.")
	case c.moving != "":
		o.put(barButton{label: "Waiting", name: fmt.Sprint("Move ", i), dead: true}, x, y, wide, "It is moved to the main folder after the one before it.")
	case r.marked && c.move:
		o.put(barButton{label: "Move to main", name: fmt.Sprint("Move ", i), dead: true}, x, y, wide, "It is marked for deletion.")
	case c.move:
		help := "Moves this file to the main folder."
		if c.off != "" {
			help = c.off + "."
		}
		o.put(barButton{label: "Move to main", key: keyMoveFile + i, name: fmt.Sprint("Move ", i), dead: c.off != ""}, x, y, wide, help)
	}
}

// film shows where a dragged version would go, and puts it there when it is let go.
func (o *overlay) film(x, y, w, h, k float32) {
	down := imgui.IsMouseDown(imgui.MouseButtonLeft)
	if o.cancelled.Load() {
		o.drop()
		if !down {
			o.cancelled.Store(false)
		}
	}
	if o.drag == 0 {
		return
	}
	k = setScale(k)
	p := imgui.MousePos()
	side := -1
	if p.X >= x && p.X < x+w && p.Y >= y && p.Y < y+h {
		side = 0
		if p.X >= x+w/2 {
			side = 1
		}
	}
	if !down {
		if side >= 0 {
			click(keyPutRelease + o.drag - 1 | side<<16)
		}
		o.drop()
		return
	}
	draw := imgui.ForegroundDrawListViewportPtr()
	for i, word := range []string{"Left", "Right"} {
		alpha := float32(.1)
		if i == side {
			alpha = .35
		}
		from := imgui.NewVec2(x+w/2*float32(i)+2*k, y+2*k)
		to := imgui.NewVec2(x+w/2*float32(i+1)-2*k, y+h-2*k)
		draw.AddRectFilled(from, to, imgui.ColorU32Vec4(faint(white, alpha)))
		tag(draw, word, (from.X+to.X-imgui.CalcTextSize(word).X)/2, (from.Y+to.Y)/2, k)
	}
	ticket(draw, o.panel.rows[o.drag-1].number, p.X+14*k, p.Y+10*k, ticketNormal*k)
}
