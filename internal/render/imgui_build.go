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
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
)

// The drawing of what build.go has: the sign about the builds, and the build page. It has the parts of
// the final file in a block at the left, with the form below them, how the build goes, or what is left
// to do when it is done, and at the right the film of those parts (imgui_reel.go). The block is as high
// in all of these, so nothing moves when one follows the other.

// buildDrawing is the drawing's side of it. Render owner only, but for entered.
type buildDrawing struct {
	form buildForm
	list buildList

	name, folder string // What is in the fields,
	nameField    int    // and their numbers: new ones for a text that did not come from there.
	folderField  int
	onButton     bool // A button had the keys in the last frame.

	entered atomic.Pointer[[2]string]

	pictures stills
	film     reelDrawing
	seen     buildSeen
	said     saying    // In the last frame,
	saidAt   time.Time // and since when it waits for the files.
	hot      int       // The part that the mouse is on, or -1.
}

// buildSeen is what the page was in the last frame, and how far its film is.
type buildSeen struct {
	open  bool
	id    int            // The build, 0 for the form.
	state building.State // Of that.
	since time.Time      // When that has changed.
	at    time.Time      // The last frame.
	done  float64        // reelView.done
	live  float32

	onButton bool // buildDrawing.onButton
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
		b.onButton = false
	}
	b.form = f
	b.store()
	ov.settle = 4
	C.overlay_dirty()
}

func showBuilds(l buildList) {
	if buildShown.list = l; ov.running {
		return // The next picture of the film is soon enough. More of them would take from the build.
	}
	ov.settle = 4
	C.overlay_dirty()
}

func showReel(s stills) {
	buildShown.pictures = s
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

// open reports whether the build page is shown: the form, or a build.
func (b *buildDrawing) open() bool { return b.form.id != 0 || b.list.open }

// dialogOpen reports whether something over the comparison has the mouse and the keys.
func (o *overlay) dialogOpen() bool { return o.bar.asking || buildShown.open() }

// signHigh is the height of signLine: always two lines, so that nothing moves.
func signHigh() float32 { return imgui.FrameHeight() + imgui.TextLineHeight() }

// signLine says how the builds are going, and below it the title, wide units wide. A click
// opens the page with them.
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
	tip(s.text + ": " + s.title + "\nClick to see the build")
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

// flow puts what is wide units wide beside the last thing, or below it where the panel is
// too narrow for that.
func flow(wide float32) {
	style := imgui.CurrentStyle()
	if end := imgui.WindowPos().X + imgui.WindowWidth() - style.WindowPadding().X; imgui.ItemRectMax().X+style.ItemSpacing().X+wide <= end {
		imgui.SameLine()
	}
}

// wrapped is a sentence in as many lines as it needs.
func wrapped(color imgui.Vec4, s string) {
	imgui.PushTextWrapPosV(0)
	text(color, s)
	imgui.PopTextWrapPos()
}

// Sizes of the build page at 100% display scaling, in a window of 1920 x 1080.
const (
	buildLeast = 1700 // It is made smaller in a window that is less wide.
	buildFilm  = 820
	buildBlock = 1000
	buildHead  = 62
	buildLine  = 42 // A part.
	buildRule  = 11 // The line above the picture, the sound and the subtitles, with the room around it.
	buildSlot  = 58 // The message,
	buildAsk   = 120
	buildEnd   = 53 // and the row of buttons.

	partIcon, partTicket, partName = 14, 150, 201 // Within a row.

	// So long after another state has come a click is meant for what was there before.
	buildSettles = 500 * time.Millisecond
)

// buildPage draws one frame of the page.
type buildPage struct {
	*overlay
	k     float32
	block place // All that is at the left.
	list  place // The parts,
	low   float32
	row   *buildRow // nil for the form.
	about *aboutBuild
	parts []buildPart
	quiet bool // Clicks and keys do nothing: a dialog is over it, or it has just changed.
	// asking is whether a dialog is over it.
	asking bool
	hot    int // The part that the mouse is on in this frame.
	said   string
}

// buildPage is the page, over all of the window of w x h.
func (o *overlay) buildPage(w, h, k float32) {
	b := &buildShown
	if !b.open() {
		b.seen.open = false
		return
	}
	k = setScale(min(pageScale(w, h, k), w/buildLeast))
	p := buildPage{overlay: o, k: k, hot: -1, about: &aboutBuild{}}
	if b.form.id != 0 {
		p.parts = b.form.parts
	} else if p.row = b.list.row(); p.row != nil {
		p.about = aboutOf(p.row.Build)
		p.parts = p.about.parts
	}
	asking := o.bar.asking || titlesShown.asking || b.list.stopping
	p.quiet, p.asking = p.settle() || asking, asking

	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(11*k, 4.8*k))
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(0, 0))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(8*k, 6*k))
	imgui.PushStyleVarFloat(imgui.StyleVarWindowBorderSize, 0)
	defer imgui.PopStyleVarV(4)
	imgui.SetNextWindowPosV(imgui.NewVec2(0, 0), imgui.CondAlways, imgui.NewVec2(0, 0))
	imgui.SetNextWindowSizeV(imgui.NewVec2(w, h), imgui.CondAlways)
	if !b.seen.open {
		imgui.SetNextWindowFocus()
	}
	b.seen.open = true
	imgui.BeginV("build", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings)
	defer imgui.End()
	o.cover(0, 0, w, h)
	o.items = append(o.items, pixelRect(0, 0, w, h)) // A press anywhere is for it.

	wide := min(buildFilm*k, .41*w)
	film := place{w - 40*k - wide, 0, wide, h}
	p.filmHit(film)
	rows := float32(0)
	for _, g := range partGroups(p.parts) {
		rows += buildRule + float32(len(g.parts))*buildLine
	}
	const fixed = buildHead + buildSlot + buildAsk + buildEnd
	room := film.x - 60*k
	p.block.w = min(buildBlock*k, room)
	p.block.x = 26*k + (room-p.block.w)/2
	above := float32(30)
	all := h/k - above - 70
	rows = max(buildLine+buildRule, min(rows, all-fixed))
	p.block.y = float32(math.Round(float64((above + max(0, all-fixed-rows)/2) * k)))
	p.block.h = (fixed + rows) * k
	p.list = place{p.block.x, p.block.y + buildHead*k, p.block.w, rows * k}
	p.low = p.list.y + p.list.h

	b.onButton = false
	switch {
	case p.row == nil && b.form.id == 0:
		p.head("Final files of this session", "")
		p.back(p.end())
	case p.row == nil:
		p.head("Build the final file", b.form.title)
		p.partList(p.list, true)
		p.form(&b.form)
	default:
		p.head(buildHeading(p.row.State), p.row.Title)
		if p.row.State == building.Done {
			p.done()
		} else {
			p.partList(p.list, false)
			p.building()
		}
	}
	p.film(film)
	p.help(w, h, film.x)
	b.hot = p.hot
	o.stopDialog(w, h, k)
}

// settle moves the film on, and reports whether clicks are not to count yet.
func (p *buildPage) settle() (early bool) {
	b := &buildShown
	now, was := time.Now(), b.seen
	s := buildSeen{open: true, onButton: b.onButton, at: now, since: was.since, done: was.done, live: was.live}
	if p.row != nil {
		s.id, s.state = p.row.ID, p.row.State
	}
	if s.id != was.id || s.state.Ended() != was.state.Ended() || !was.open {
		s.since = now
	}
	live := p.row != nil && s.state != building.Waiting && !s.state.Ended()
	if !was.open || s.id != was.id && was.id != 0 { // Nothing was seen of it, so nothing moves to there.
		s.since = time.Time{}
		s.done, s.live = 0, 0
		if live {
			s.done, s.live = p.row.Done, 1
		}
	} else if s.id != was.id {
		s.done = 0
	}
	passed := float32(min(.1, now.Sub(was.at).Seconds()))
	turn := passed / .4
	aim := s.done
	if live {
		aim = max(aim, p.row.Done)
		s.live = min(1, s.live+turn)
	} else {
		// The film looks the same after each turn, so it rests at the next one.
		const turns = reelFrames / reelShots
		aim = math.Ceil(s.done*turns-1e-6) / turns
		s.live = max(0, s.live-turn)
	}
	if s.done += (aim - s.done) * float64(min(1, passed*4)); math.Abs(aim-s.done) < 2e-5 {
		s.done = aim
	}
	b.seen = s
	early = now.Sub(s.since) < buildSettles
	p.running = live && s.live == 1 && !early
	if s.done != aim && !p.running || s.live > 0 && s.live < 1 || early {
		p.overlay.settle = max(p.overlay.settle, 2)
	}
	return early
}

// press is whether a key of the page was pressed.
func (p *buildPage) press(keys ...imgui.Key) bool {
	for _, key := range keys {
		if !p.quiet && imgui.IsKeyPressedBoolV(key, false) {
			return true
		}
	}
	return false
}

// leave is whether to go back. That loses nothing, so it needs no wait after a change.
func (p *buildPage) leave() bool {
	return !p.asking && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false)
}

func (p *buildPage) enter() bool { return p.press(imgui.KeyEnter, imgui.KeyKeypadEnter) }

// button draws one at x, y, wide pixels wide or as wide as it needs. It returns its width.
func (p *buildPage) button(b barButton, x, y, wide float32, help string) float32 {
	if p.quiet {
		b.key = 0
	}
	if wide == 0 {
		wide = b.space().X
	}
	p.put(b, x, y, wide, help)
	buildShown.onButton = buildShown.onButton || hasKeys()
	return wide
}

// right does so with x as its right end, and returns where the next one can end.
func (p *buildPage) right(b barButton, x, y, wide float32, help string) float32 {
	if wide == 0 {
		wide = b.space().X
	}
	p.button(b, x-wide, y, wide, help)
	return x - wide - 12*p.k
}

func (p *buildPage) rule(y float32) {
	imgui.WindowDrawList().AddRectFilled(imgui.NewVec2(p.block.x, y), imgui.NewVec2(p.block.x+p.block.w, y+hairline()), imgui.ColorU32Vec4(ruleLine))
}

// head is the heading, and at its right the way to the other builds of this session.
func (p *buildPage) head(s, title string) {
	draw, k, l := imgui.WindowDrawList(), p.k, &buildShown.list
	x, y, end := p.block.x+2*k, p.block.y+24*k, p.block.x+p.block.w
	if n := len(l.rows); p.row != nil && n > 1 {
		done := buttonsHigh(30, 10)
		at := y - imgui.FrameHeight()/2
		end = p.right(barButton{label: "Later", key: keyBuildLater, name: "Later build", dead: p.row.ID == n}, end, at, 0, "Shows the next build of this session.")
		count := fmt.Sprintf("%d of %d", p.row.ID, n)
		wide := faceFigures.wide(fmt.Sprintf("%d of %d", n, n))
		end -= wide
		faceFigures.write(draw, end+(wide-faceFigures.wide(count))/2, y, textDim, count)
		end = p.right(barButton{label: "Earlier", key: keyBuildEarlier, name: "Earlier build", dead: p.row.ID == 1}, end-12*k, at, 0, "Shows the build before this one.")
		done()
	}
	facePage.write(draw, x, y, textBright, s)
	x += facePage.wide(s) + 10*k
	facePageLight.line(draw, x, y, end-x, textDim, title)
	placed("Build heading", imgui.NewVec2(p.block.x, p.block.y), imgui.NewVec2(p.block.x+p.block.w, p.block.y+buildHead*k))
}

// partGroup is the parts of a kind by their places. The commentaries are with the sound.
type partGroup struct {
	kind  string
	sign  glyph
	parts []int
}

func partGroups(parts []buildPart) []partGroup {
	all := []partGroup{{kind: "Picture", sign: glyphPicture}, {kind: "Sound", sign: glyphSound}, {kind: "Subtitles", sign: glyphSubtitles}}
	for i, p := range parts {
		at := 1
		if p.id.trackID == noTrack {
			at = 0
		} else if p.id.subtitles {
			at = 2
		}
		all[at].parts = append(all[at].parts, i)
	}
	var out []partGroup
	for _, g := range all {
		if len(g.parts) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// partList lists the parts in at, and scrolls if they have more than that. With choose each can be left out.
func (p *buildPage) partList(at place, choose bool) {
	imgui.SetCursorScreenPos(at.from())
	imgui.BeginChildStrV("parts", imgui.NewVec2(at.w, at.h), imgui.ChildFlagsNavFlattened, 0)
	from := imgui.CursorScreenPos()
	end := p.partRows(from.X, from.Y, at.w, choose)
	imgui.SetCursorScreenPos(from)
	imgui.Dummy(imgui.NewVec2(1, end-from.Y))
	imgui.EndChild()
	placed("Parts", at.from(), at.to())
}

func (p *buildPage) partRows(x, y, wide float32, choose bool) float32 {
	draw, k := imgui.WindowDrawList(), p.k
	if imgui.ScrollMaxY() > 0 {
		wide -= 18 * k
	}
	for _, g := range partGroups(p.parts) {
		draw.AddRectFilled(imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+hairline()), imgui.ColorU32Vec4(ruleLine))
		y += (buildRule + 1) / 2 * k
		middle := y + buildLine*k/2
		g.sign.draw(draw, x+partIcon*k, middle, iconSize*k, imgui.ColorU32Vec4(textBright))
		facePartKind.write(draw, x+(partIcon+17)*k, middle, textBright, g.kind)
		for _, i := range g.parts {
			p.part(i, x, y, wide, choose)
			y += buildLine * k
		}
		y += (buildRule - 1) / 2 * k
	}
	return y
}

// partTags are the tags of a part.
func partTags(p buildPart) (tags []cardTag) {
	if p.format != "" {
		tags = append(tags, cardTag{kind: p.formatKind(), text: p.format})
	}
	if p.group != "" {
		tags = append(tags, cardTag{kind: tagGroup, text: p.group})
	}
	if p.first {
		tags = append(tags, cardTag{kind: tagState, text: "Default"})
	}
	if p.kind == "Commentary" {
		tags = append(tags, cardTag{kind: tagOther, text: "Commentary"})
	}
	return tags
}

// words is all there is to say about a part.
func (p buildPart) words() string {
	s := fmt.Sprintf("%s of version %d: %s", p.kind, p.number, p.name)
	for _, more := range []string{p.format, p.nudge} {
		if more != "" {
			s += ", " + more
		}
	}
	s += "."
	if note := p.remark(); note != "" {
		s += " " + strings.TrimSuffix(note, ".") + "."
	}
	return s
}

// remark is what is the matter with it.
func (p buildPart) remark() string {
	switch {
	case p.out:
		return "Left out of this file"
	case p.no != "":
		return p.no
	}
	return p.note
}

// part is one of them. All rows are as high, whatever there is to say about one.
func (p *buildPage) part(i int, x, y, wide float32, choose bool) {
	draw, k, part := imgui.WindowDrawList(), p.k, p.parts[i]
	from, to := imgui.NewVec2(x+(partTicket-8)*k, y), imgui.NewVec2(x+wide, y+buildLine*k)
	middle := y + buildLine*k/2
	bad := part.no != "" && !part.out
	if !p.quiet && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(from, to) {
		p.hot = i
		p.said = part.words()
	}
	switch {
	case bad:
		in := 2 * k
		box(draw, imgui.NewVec2(from.X, from.Y+in), imgui.NewVec2(to.X, to.Y-in), markedBack, noLine, buttonRound)
	case buildShown.hot == i:
		box(draw, from, to, partHover, faint(black, 0), buttonRound)
	}
	strong, ink := float32(1), textBright
	if part.out {
		strong, ink = .45, textDim
	}
	ticket(draw, part.number, x+partTicket*k, middle-ticketHigh(ticketSmall)/2, ticketSmall*k)
	end := to.X - 8*k
	if choose && part.id.trackID != noTrack {
		done := buttonsHigh(28, 11)
		leave := barButton{label: "Leave out", room: "Leave out", key: part.key, name: fmt.Sprint("Leave out ", i)}
		help := "Leaves this one out of the file. What you kept stays as it is."
		if part.out {
			leave.label, help = "Put back", "Has it in the file again."
		}
		end = p.right(leave, end, middle-imgui.FrameHeight()/2, 0, help)
		done()
	}
	at := x + partName*k
	tags, _ := placeTags(partTags(part), 1e6, k)
	tagged := float32(0)
	if n := len(tags); n > 0 {
		tagged = tags[n-1].x + tags[n-1].wide + 14*k
	}
	remark := part.remark()
	if remark == "" {
		remark = part.nudge
	}
	room := end - at
	for _, r := range []float32{tagged, min(220*k, facePart.wide(remark))} {
		room -= r
	}
	name := facePart.fit(part.name, max(80*k, room))
	facePart.write(draw, at, middle, ink, name)
	long := facePart.wide(name)
	if part.out {
		draw.AddRectFilled(imgui.NewVec2(at, middle), imgui.NewVec2(at+long, middle+hairline()), imgui.ColorU32Vec4(ink))
	}
	at += long + 14*k
	top := middle - tagHigh*k/2
	drawTags(tags, at, top, bad, strong)
	if says := tagTip(tags, at, top); says != "" && !p.quiet && imgui.IsWindowHovered() {
		imgui.SetCursorScreenPos(imgui.NewVec2(at, top))
		imgui.Dummy(imgui.NewVec2(max(1, tagged), tagHigh*k))
		p.nameTip(says)
	}
	at += tagged
	if remark != "" && end-at > 40*k {
		color := textDim
		if bad {
			color = textBright
		}
		facePart.line(draw, at, middle, end-at, color, remark)
	}
	placed(fmt.Sprint("Part ", i), from, to)
}

// form is what is below the parts: the one message, the name and the folder, and the buttons.
func (p *buildPage) form(f *buildForm) {
	b, k := &buildShown, p.k
	x, wide := p.block.x, p.block.w
	entered := !b.onButtonBefore() && p.enter()

	says := f.says()
	ready := f.ready
	if says.kind == sayWait && says.text == readingFiles && b.said.text != "" {
		// It mostly takes a moment only, and the message would come and go.
		if b.saidAt.IsZero() {
			b.saidAt = time.Now()
		}
		if time.Since(b.saidAt) < 300*time.Millisecond {
			says, ready = b.said, b.said.kind < sayWait
			p.overlay.settle = max(p.overlay.settle, 2)
		}
	} else {
		b.saidAt = time.Time{}
	}
	b.said = says
	p.message(says, x, p.low+4*k, wide)

	y := p.low + buildSlot*k
	p.rule(y)
	y += 13 * k
	side := func(b barButton, middle float32, help string) float32 {
		defer buttonsHigh(38, 14)()
		return p.right(b, x+wide, middle-imgui.FrameHeight()/2, 0, help)
	}
	// field has a red line around it when what is in it cannot be used.
	field := func(name, no string, high, end float32, draw func(size imgui.Vec2) bool, key int, help string) {
		pushField(k)
		if no != "" {
			imgui.PushStyleColorVec4(imgui.ColBorder, noLine)
			defer imgui.PopStyleColor()
		}
		facePart.push()
		from := imgui.NewVec2(x, y)
		imgui.SetCursorScreenPos(from)
		edited := draw(imgui.NewVec2(end-x, high))
		imgui.PopFont()
		popField()
		p.hint(help)
		placed(name, from, imgui.NewVec2(end, y+high))
		if edited {
			b.store()
			click(key)
		}
	}
	const nameHigh = 58
	end := side(barButton{label: "Use proposed name", key: keyBuildProposed, name: "Proposed", dead: f.proposed}, y+nameHigh*k/2, "Puts the name back that is proposed for these parts.")
	field("Name", f.nameNo, nameHigh*k, end, func(size imgui.Vec2) bool {
		pad := (size.Y - 2*imgui.FontSize()) / 2
		imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(11*k, pad))
		defer imgui.PopStyleVar()
		// A name can be as long as two lines, but has none of its own.
		one := func(data imgui.InputTextCallbackData) int {
			if c := data.EventChar(); c == '\n' || c == '\r' {
				return 1
			}
			return 0
		}
		return imgui.InputTextMultiline(fmt.Sprint("##name", b.nameField), &b.name, size, imgui.InputTextFlagsWordWrap|imgui.InputTextFlagsCtrlEnterForNewLine|imgui.InputTextFlagsCallbackCharFilter, one)
	}, keyBuildName, "The name of the new file. It ends with .mkv.")
	if b.name == "" {
		facePart.line(imgui.WindowDrawList(), x+12*k, y+18*k, end-x-24*k, textDim, f.nameHint)
	}
	y += (nameHigh + 9) * k
	end = side(barButton{label: "Browse...", key: keyBuildBrowse, name: "Browse folder", dead: f.choosing}, y+19*k, "Opens the system's window to choose another folder.")
	field("Folder", f.folderNo, 38*k, end, func(size imgui.Vec2) bool {
		imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(11*k, (size.Y-imgui.FontSize())/2))
		defer imgui.PopStyleVar()
		imgui.SetNextItemWidth(size.X)
		return imgui.InputTextWithHint(fmt.Sprint("##folder", b.folderField), "", &b.folder, 0, nil)
	}, keyBuildFolder, "The folder that the new file goes to. It is made if it is not there yet.")

	y = p.end()
	done := tall(38)
	at := p.right(barButton{label: "Build final file", shortcut: "Enter", key: keyBuildGo, cap: true, main: true, name: "Build go", dead: !ready}, x+wide, y, 220*k, "Builds the new file in the background. The other files stay as they are.")
	at = p.right(barButton{label: "Cancel", shortcut: "Esc", key: keyBuildCancel, cap: true, name: "Build cancel"}, at, y, 0, "Goes back to the comparison. What you chose stays.")
	done()
	facts := f.size
	if facts != "" && f.free != "" {
		facts += ".  "
	}
	faceText.line(imgui.WindowDrawList(), x, y+19*k, at-x, textDim, facts+f.free)
	if entered && f.ready {
		click(keyBuildGo)
	}
	if p.leave() {
		click(keyBuildCancel)
	}
}

// onButtonBefore is that a button had the keys in the last frame, so that Enter is for it.
func (b *buildDrawing) onButtonBefore() bool { return b.seen.onButton }

// message is what the form says, at x, y.
func (p *buildPage) message(s saying, x, y, wide float32) {
	draw, k := imgui.WindowDrawList(), p.k
	from, to := imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+44*k)
	middle, end := y+22*k, to.X-12*k
	color := textBright
	switch s.kind {
	case sayStop:
		box(draw, from, to, markedBack, noLine, buttonRound)
		warnSign(draw, x+20*k, middle, 15*k, textBright)
	case sayNote:
		box(draw, from, to, noteBack, faint(black, 0), buttonRound)
		warnSign(draw, x+20*k, middle, 15*k, textBright)
	case sayFine:
		color = textDim
		tick(draw, x+20*k, middle, 15*k, textDim)
	default:
		color = textDim
	}
	if s.button.key != 0 {
		done := buttonsHigh(30, 11)
		end = p.right(s.button, to.X-8*k, middle-imgui.FrameHeight()/2, 0, s.text)
		done()
	}
	if n := len(s.more); n > 0 {
		word := fmt.Sprintf("and %d more", n)
		end -= faceText.wide(word)
		faceText.write(draw, end, middle, textDim, word)
		end -= 12 * k
	}
	if !p.quiet && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(from, to) {
		p.said = strings.Join(append([]string{s.text}, s.more...), "\n")
	}
	faceText.line(draw, x+40*k, middle, end-x-40*k, color, s.text)
	placed("Message", from, to)
}

// warnSign and tick are drawn around x, y.
func warnSign(draw *imgui.DrawList, x, y, size float32, color imgui.Vec4) {
	at := func(px, py float32) imgui.Vec2 { return imgui.NewVec2(x+px*size/10, y+py*size/10) }
	ink := imgui.ColorU32Vec4(color)
	draw.AddTriangleV(at(0, -4.8), at(5.2, 4.4), at(-5.2, 4.4), ink, max(1, size*.09))
	draw.AddRectFilled(at(-.5, -1.8), at(.5, 1.6), ink)
	draw.AddRectFilled(at(-.5, 2.4), at(.5, 3.4), ink)
}

func tick(draw *imgui.DrawList, x, y, size float32, color imgui.Vec4) {
	draw.PathLineTo(imgui.NewVec2(x-.42*size, y+.02*size))
	draw.PathLineTo(imgui.NewVec2(x-.12*size, y+.34*size))
	draw.PathLineTo(imgui.NewVec2(x+.44*size, y-.32*size))
	draw.PathStrokeV(imgui.ColorU32Vec4(color), max(1, size*.11), 0)
}

// end is where the row of buttons at the lower edge of the block is.
func (p *buildPage) end() float32 { return p.block.y + p.block.h - 38*p.k }

// back is the way out of the page.
func (p *buildPage) back(y float32) {
	l := &buildShown.list
	defer tall(38)()
	b := barButton{label: "Back to the comparison", shortcut: "Esc", key: keyBuildsClose, cap: true, name: "Builds close"}
	if !l.compared {
		b.label = "Titles"
	}
	p.button(b, p.block.x, y, 0, "Leaves this page. What is being built goes on in the background.")
	if p.leave() {
		click(keyBuildsClose)
	}
}

// building is what is below the parts of a build that is not done: how it goes, or why it does not.
func (p *buildPage) building() {
	r, k, draw := p.row, p.k, imgui.WindowDrawList()
	x, y, wide := p.block.x, p.low, p.block.w
	p.rule(y)
	switch {
	case r.State == building.Waiting:
		faceLeft.write(draw, x+4*k, y+34*k, textBright, "Another final file is being built first.")
		faceText.line(draw, x+4*k, y+66*k, wide, textDim, "This one begins by itself after that.")
	case r.State == building.Failed:
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y+12*k))
		imgui.PushItemWidth(wide)
		p.reason(r.Why, x, y+12*k, wide, 60*k)
		imgui.PopItemWidth()
		faceText.line(draw, x+4*k, y+88*k, wide, textDim, "Nothing is left of the new file. What you chose is still there.")
	case r.State == building.Cancelled:
		faceLeft.write(draw, x+4*k, y+34*k, textBright, "It was stopped, and nothing is left of the new file.")
		faceText.line(draw, x+4*k, y+66*k, wide, textDim, "What you chose is still there.")
	default:
		part := fmt.Sprintf("%d %%", r.Percent)
		facePercent.write(draw, x+4*k, y+34*k, textBright, part)
		faceLeft.write(draw, x+4*k+facePercent.wide("00 %")+18*k, y+42*k, textBright, leftText(r.Done, r.Left))
		bar := imgui.NewVec2(x+4*k, y+66*k)
		percentBar(draw, bar, wide-8*k, 12*k, float32(r.Done))
		placed("Build bar", bar, imgui.NewVec2(bar.X+wide-8*k, bar.Y+12*k))
		facts, phase := spaceText(int64(float64(r.Size)*r.Written))+" of "+spaceText(r.Size), buildPhase(r.State)
		faceText.write(draw, x+4*k, y+93*k, textDim, facts)
		faceText.write(draw, x+wide-4*k-faceText.wide(phase), y+93*k, textDim, phase)
	}
	p.named(r, x+4*k, y+112*k, wide-8*k, false)

	at := p.end()
	p.back(at)
	defer tall(38)()
	if r.State.Ended() {
		return
	}
	end := x + wide
	if l := &buildShown.list; l.compared && l.titles {
		end = p.right(barButton{label: "Titles", shortcut: "B", key: keyBuildTitles, cap: true, main: true, name: "Build titles"}, end, at, 0, "Goes to the list of titles. The build goes on in the background.")
		if p.press(imgui.KeyB) {
			click(keyBuildTitles)
		}
	}
	p.right(barButton{label: "Stop building...", key: keyBuildAskStop, name: fmt.Sprint("Stop build ", r.ID)}, end, at, 0, "Asks whether to stop it. The other files stay as they are.")
}

// reason is why something went wrong, in at most high pixels.
func (p *buildPage) reason(s string, x, y, wide, high float32) {
	draw, k := imgui.WindowDrawList(), p.k
	from, to := imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+high)
	box(draw, from, to, markedBack, noLine, buttonRound)
	lines := foldText(faceText, s, wide-28*k, 2)
	for i, line := range lines {
		faceText.write(draw, x+14*k, y+high/2+(float32(i)-float32(len(lines)-1)/2)*21*k, textBright, line)
	}
	if !p.quiet && imgui.IsMouseHoveringRect(from, to) {
		p.said = s
	}
}

// foldText is s in at most so many lines, the last one with dots if there is more.
func foldText(r role, s string, wide float32, most int) (lines []string) {
	runes := []rune(s)
	for len(runes) > 0 {
		if len(lines) == most-1 {
			return append(lines, r.fit(string(runes), wide))
		}
		n := len(runes)
		for low := 0; low < n; {
			if at := (low + n + 1) / 2; r.wide(string(runes[:at])) <= wide {
				low = at
			} else {
				n = at - 1
			}
		}
		n = max(1, n)
		if n < len(runes) { // At a space, a bracket or a dot, if there is one not far back. "mkv" does not stand alone.
			for at := n; at > n/2; at-- {
				if len(runes)-at < 6 {
					continue
				}
				if strings.ContainsRune(" ])}._-", runes[at-1]) || runes[at] == '[' || runes[at] == ' ' {
					n = at
					break
				}
			}
		}
		lines = append(lines, strings.TrimRight(string(runes[:n]), " "))
		runes = []rune(strings.TrimLeft(string(runes[n:]), " "))
	}
	return lines
}

// named is the name of the new file and its folder. It returns where they end.
func (p *buildPage) named(r *buildRow, x, y, wide float32, strong bool) float32 {
	draw, k := imgui.WindowDrawList(), p.k
	face, folder := faceText, r.Folder
	if strong {
		face, folder = faceStrong, folder+", "+spaceText(r.Size)
	}
	from := imgui.NewVec2(x, y)
	for _, line := range foldText(face, r.Name, wide, 2) {
		face.write(draw, x, y+10*k, textBright, line)
		y += 21 * k
	}
	faceText.write(draw, x, y+11*k, textDim, shortPath(folder, func(s string) bool { return faceText.wide(s) <= wide }))
	y += 23 * k
	if !p.quiet && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(from, imgui.NewVec2(x+wide, y)) {
		p.said = r.Path()
	}
	return y
}

// done is the page of a file that is built: it can be played, and the other versions be marked.
func (p *buildPage) done() {
	r, k, l := p.row, p.k, &buildShown.list
	x, wide := p.block.x, p.block.w
	imgui.SetCursorScreenPos(p.list.from())
	imgui.BeginChildStrV("built", imgui.NewVec2(wide, p.low+(buildSlot+buildAsk)*k-p.list.y), imgui.ChildFlagsNavFlattened, 0)
	draw, from := imgui.WindowDrawList(), imgui.CursorScreenPos()
	if imgui.ScrollMaxY() > 0 {
		wide -= 18 * k
	}
	y := from.Y
	line := func() {
		draw.AddRectFilled(imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+hairline()), imgui.ColorU32Vec4(ruleLine))
	}
	line()
	y += 16 * k
	high := tall(38)
	play := barButton{label: "Play the final file", glyph: glyphPlay, shortcut: "Enter", key: keyPlayBuild + r.ID, cap: true, main: true, name: fmt.Sprint("Play ", r.ID), dead: l.busy}
	end := p.right(play, x+wide-4*k, y+4*k, 0, "Opens the new file, beside the version that its picture is from.")
	high()
	if p.enter() && !buildShown.onButtonBefore() && !l.busy {
		click(play.key)
	}
	if !p.quiet {
		undoKeys()
	}
	number := versionNumber(r.Path())
	at := x + 4*k
	if number > 0 {
		at = ticket(draw, number, at, y+2*k, ticketNormal*k).X + 14*k
	}
	y = max(y+56*k, p.named(r, at, y, end-10*k-at, true)) + 10*k

	if r.radarr.State != radarr.Off {
		p.radarr(r, x, y, wide)
		y += 52 * k
	}
	line()
	y += 26 * k
	faceSection.write(draw, x+4*k, y, textBright, "The other versions")
	y += 18 * k
	say := func(color imgui.Vec4, s string) {
		if s == "" {
			return
		}
		for _, one := range foldText(faceText, s, wide-8*k, 4) {
			faceText.write(draw, x+4*k, y+13*k, color, one)
			y += 22 * k
		}
	}
	switch {
	case !r.listed:
		say(textDim, "The new file is in none of your folders, so the other versions cannot be marked in its favor.")
	case len(r.originals) == 0:
		say(textDim, "None is left.")
	}
	for i := range r.originals {
		p.original(&r.originals[i], x, y, wide)
		y += 53 * k
	}
	// The parts again, where there is room for them. They are no reason to scroll.
	if y += 12 * k; y+p.list.h <= from.Y+imgui.WindowHeight() {
		y = p.partRows(x, y, wide, false)
	}
	imgui.SetCursorScreenPos(from)
	imgui.Dummy(imgui.NewVec2(1, y-from.Y))
	imgui.EndChild()

	at0 := p.end()
	p.rule(at0 - 15*k)
	p.back(at0)
	defer tall(38)()
	if !r.listed {
		return
	}
	some, size := countOriginals(r.originals, true)
	del := barButton{label: "Delete marked files...", key: keyDeleteOf + r.ID, name: fmt.Sprint("Delete marked ", r.ID), dead: some == 0 || l.busy}
	help := "Opens the list of the marked files of this title. It asks before it deletes."
	if some > 0 {
		help = fmt.Sprintf("%s, %s. %s", counted(some, "marked file"), spaceText(size), help)
	}
	next := p.right(del, x+p.block.w, at0, 0, help)
	// The number of these very files is in the name: if they change under the mouse, that press is for nothing.
	n, size := countOriginals(r.originals, false)
	mark := barButton{label: fmt.Sprintf("Mark all others for deletion (%d, %s)", n, spaceText(size)), key: keyMarkOriginal + r.all, name: fmt.Sprint("Mark all ", r.all), dead: n == 0 || l.busy}
	switch {
	case len(r.originals) == 0:
		mark.label = "No other version is left"
	case n == 0:
		mark.label = "All others are marked"
	}
	p.right(mark, next, at0, 410*k, "Marks all the versions that are listed here. Nothing is deleted yet.")
}

// radarr is what Radarr would do with the new file: always as high, with the reasons in the line of help.
func (p *buildPage) radarr(r *buildRow, x, y, wide float32) {
	a, k, end := r.radarr, p.k, x+wide-4*p.k
	if a.State == radarr.Replaces {
		done := buttonsHigh(30, 11)
		end = p.right(stopButton(a, keyStopFilm+r.ID), end, y+10*k, 0, stopHelp)
		done()
	}
	s, color := a.Text, radarrColor(a)
	if a.Failed != "" {
		s, color = a.Failed, textBad
	}
	lines := foldText(faceText, s, end-x-4*k, 2)
	for i, one := range lines {
		faceText.write(imgui.WindowDrawList(), x+4*k, y+25*k+(float32(i)-float32(len(lines)-1)/2)*21*k, color, one)
	}
	from, to := imgui.NewVec2(x, y), imgui.NewVec2(end, y+50*k)
	if !p.quiet && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(from, to) {
		p.said = strings.Join(append(append([]string{a.Text}, a.Details...), a.Failed), " ")
	}
	placed("Build radarr", from, to)
}

// original is one of the other versions.
func (p *buildPage) original(f *original, x, y, wide float32) {
	draw, k := imgui.WindowDrawList(), p.k
	from, to := imgui.NewVec2(x, y), imgui.NewVec2(x+wide, y+52*k)
	dim, ground, edge := textDim, faint(black, 0), faint(black, 0)
	if f.marked {
		dim, ground, edge = textOnRed, markedBack, markedFill
	}
	box(draw, from, to, ground, edge, buttonRound)
	middle := y + 26*k
	imgui.PushIDInt(int32(f.id))
	done := buttonsHigh(30, 11)
	mark := barButton{label: "Mark for deletion", key: keyMarkOriginal + f.id, room: "Mark for deletion", name: "Mark original " + f.Path}
	help := "Marks this version. Nothing is deleted yet."
	if f.marked {
		mark.label, mark.bad, mark.key = "Marked", true, 0
		help = "It is marked. Delete marked files opens the list, where the mark can be taken away too."
	}
	end := p.right(mark, to.X-8*k, middle-imgui.FrameHeight()/2, 0, help)
	done()
	imgui.PopID()
	size := spaceText(f.Size)
	end -= max(70*k, faceFigures.wide(size))
	faceFigures.write(draw, end+max(70*k, faceFigures.wide(size))-faceFigures.wide(size), middle, textBright, size)
	end -= 14 * k
	at := x + 8*k
	if n := versionNumber(f.Path); n > 0 {
		at = ticket(draw, n, at, middle-ticketHigh(ticketNormal)/2, ticketNormal*k).X + 14*k
	}
	facts := versionFacts(f.File)
	if facts == "" {
		facts = filepath.Dir(f.Path)
	}
	faceText.line(draw, at, y+16*k, end-at, textBright, baseName(f.Path))
	next := faceText.line(draw, at, y+37*k, end-at, dim, facts)
	if f.main {
		star(draw, next+16*k, y+37*k, 6*k, textBright)
		faceText.write(draw, next+27*k, y+37*k, dim, "main folder")
	}
	if p.said == "" && !p.quiet && imgui.IsWindowHovered() && imgui.IsMouseHoveringRect(from, imgui.NewVec2(end, to.Y)) {
		p.said = f.Path
	}
}

// filmHit finds the part that the mouse is on, on the film.
func (p *buildPage) filmHit(at place) {
	b := &buildShown
	mouse := imgui.MousePos()
	if p.quiet || mouse.X < at.x || mouse.X >= at.x+at.w || mouse.Y < 0 || mouse.Y >= at.h || !imgui.IsWindowHovered() {
		return
	}
	s := at.w / filmWide
	high := at.h / s
	if b.seen.live > 0 && mouse.Y >= at.h*reelGate {
		return // Nothing is there yet.
	}
	r := layReel(p.parts, high)
	if i := r.at((mouse.X-at.x)/s, mouse.Y/s+r.offset(b.seen.done, high)); i >= 0 {
		p.hot = i
		p.said = p.parts[i].words()
	}
}

// film is the strip at the right.
func (p *buildPage) film(at place) {
	b := &buildShown
	v := reelView{done: b.seen.done, live: b.seen.live, hot: p.hot}
	if p.row != nil && v.live > 0 && p.about.seconds > 0 {
		v.time = clock(p.about.seconds*p.row.Written, p.about.seconds)
	}
	pictures := b.pictures
	if p.row != nil && !p.row.State.Ended() {
		pictures = pictures.filled()
	}
	b.film.draw(imgui.WindowDrawList(), at, p.parts, pictures, v)
	placed("Reel", at.from(), at.to())
}

// help is the line at the lower edge. It has more lines where there is more to say, upwards.
func (p *buildPage) help(w, h, end float32) {
	b, k := &buildShown, p.k
	s, color := p.hinted, textDim
	switch {
	case b.list.undone != "": // Also over a button: the mouse mostly still is on the one that was wrong.
		s, color = b.list.undone, textBright
	case s != "":
	case p.said != "":
		s = p.said
	case b.form.id == 0 && b.list.note != "":
		s, color = b.list.note, textBright
	case p.row == nil:
		s = "Point at a part to see it on the film."
	case p.row.State == building.Done:
		s = "Nothing is deleted before you say so in the list that Delete marked files opens."
	case !p.row.State.Ended():
		s = "You can go on with other titles meanwhile. This goes on in the background."
	}
	var lines []string
	for _, part := range strings.Split(s, "\n") {
		lines = append(lines, foldText(faceHelp, part, end-26*k-34*k, 3)...)
	}
	lines = lines[:min(3, len(lines))]
	for i, line := range lines {
		faceHelp.write(imgui.WindowDrawList(), 26*k, h-(28+21*float32(len(lines)-1-i))*k, color, line)
	}
	placed("Build help", imgui.NewVec2(26*k, h-70*k), imgui.NewVec2(end, h))
}

// stopDialog asks before a build is stopped.
func (o *overlay) stopDialog(w, h, k float32) {
	l := &buildShown.list
	o.dialog("Stop building?###stop", l.open && l.stopping, 520, w, h, k, func(fresh bool) {
		imgui.PushTextWrapPosV(0)
		if r := l.row(); r != nil {
			text(textBright, r.Title)
		}
		text(textDim, "Nothing of the new file is left then. What you chose is still there, and the other files stay as they are.")
		imgui.PopTextWrapPos()
		o.answers(fresh, barButton{label: "Stop building", key: keyStopBuild + l.at, name: "Stop yes"}, barButton{label: "Go on building", key: keyBuildGoOn, name: "Stop no"})
	})
}
