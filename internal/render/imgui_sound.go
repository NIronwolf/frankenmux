// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The pages of the sound and the subtitles in the panel: a card for each version with its tracks.
// The buttons that act on the one in use are in the row under the film (imgui_transport.go).

// placeHook receives where a button or a track of the panel is in the window.
// Internal GUI regression seam; nil in the executable.
var placeHook func(name string, at barRect)

func placed(name string, from, to imgui.Vec2) {
	if placeHook != nil {
		placeHook(name, pixelRect(from.X, from.Y, to.X, to.Y))
	}
}

// trackCard has the tracks of version i. In a column it is as high as they need, and sets c.h.
func (o *overlay) trackCard(i int, c *place, row bool) {
	p, k := &o.panel, look.k
	r := p.rows[i]
	var tracks []int
	now := -1
	for j, t := range p.tracks {
		if t.release == i {
			tracks = append(tracks, j)
			if t.now {
				now = j
			}
		}
	}
	head := cardHead * k
	if !row {
		c.h = head + float32(max(1, len(tracks)))*trackHigh*k + 8*k
	}
	from, to := c.from(), c.to()
	draw := imgui.WindowDrawList()
	dim := o.versionBox(draw, i, from, to, false, false)
	placed(fmt.Sprint("version ", i), from, to)
	right := c.x + c.w - cardPad*k
	middle := c.y + 10*k + ticketHigh(ticketNormal)/2
	room := float32(0)
	if r.marked {
		const word = "Marked for deletion"
		room = faceStrong.wide(word)
		faceStrong.write(draw, right-room, middle, textBright, word)
	} else if r.said.Source != "" {
		tags, _ := placeTags([]cardTag{{kind: tagSource, text: r.said.Source}}, c.w/2, k)
		room = tags[0].wide
		drawTags(tags, right-room, middle-tagHigh*k/2, false, 1)
		if tip := tagTip(tags, right-room, middle-tagHigh*k/2); tip != "" && imgui.IsWindowHovered() {
			o.hinted = tip
		}
	}
	o.cardName(draw, i, *c, room+8*k)
	if imgui.IsMouseHoveringRect(from, imgui.NewVec2(right-room, c.y+head)) && imgui.IsWindowHovered() {
		o.hinted = r.fileHelp()
	}
	list := place{c.x + 2*k, c.y + head, c.w - 4*k, c.h - head - 8*k}
	if len(tracks) == 0 {
		word := map[bool]string{false: "No sound in this file.", true: "No subtitles in this file."}[p.subtitles]
		if r.facts == "" {
			word = "Reading..."
		}
		faceText.write(draw, c.x+19*k, list.y+17*k, dim, word)
		imgui.SetCursorScreenPos(from)
		imgui.Dummy(imgui.NewVec2(c.w, c.h))
		return
	}
	if !row {
		for n, j := range tracks {
			o.track(j, place{list.x, list.y + float32(n*trackHigh)*k, list.w, trackHigh * k}, r.marked, dim)
		}
		imgui.SetCursorScreenPos(from)
		imgui.Dummy(imgui.NewVec2(c.w, c.h))
		if now >= 0 && o.shownTrack != now+1 {
			o.shownTrack = now + 1
			at := place{c.x, list.y, c.w, trackHigh * k}
			for n, j := range tracks {
				if j == now {
					at.y += float32(n*trackHigh) * k
				}
			}
			window, high := imgui.WindowPos().Y, imgui.WindowSize().Y
			if at.y < window || at.y+at.h > window+high {
				imgui.SetScrollFromPosYFloatV(at.y+at.h/2-window, .5)
				o.settle = max(o.settle, 3)
			}
		}
		return
	}
	imgui.SetCursorScreenPos(list.from())
	fresh := now >= 0 && o.shownTrack != now+1
	if fresh { // The card itself first, if it is out of sight.
		o.intoSightX(c.x, c.w)
	}
	imgui.BeginChildStrV(fmt.Sprint("tracks ", i), imgui.NewVec2(list.w, list.h), 0, imgui.WindowFlagsNoNav)
	at := imgui.CursorScreenPos()
	wide := list.w
	if float32(len(tracks))*trackHigh*k > list.h {
		wide -= 9 * k
	}
	for n, j := range tracks {
		t := place{at.X, at.Y + float32(n*trackHigh)*k, wide, trackHigh * k}
		o.track(j, t, r.marked, dim)
		if fresh && j == now {
			o.shownTrack = now + 1
			if t.y < list.y || t.y+t.h > list.y+list.h {
				imgui.SetScrollFromPosYFloatV(t.y+t.h/2-imgui.WindowPos().Y, .5)
			}
			o.settle = max(o.settle, 3)
		}
	}
	if imgui.ScrollMaxY() > 0 && imgui.IsWindowHovered() {
		o.scrolls = true
	}
	o.takeScrollBar()
	imgui.EndChild()
}

// intoSightX scrolls a row of cards so that what is x and wide is there.
func (o *overlay) intoSightX(x, wide float32) {
	at, size := imgui.WindowPos().X, imgui.WindowSize().X
	if x < at || x+wide > at+size {
		imgui.SetScrollFromPosXFloatV(x+wide/2-at, .5)
		o.settle = max(o.settle, 3)
	}
}

// track is one sound or subtitle track: a click on it plays or shows it.
func (o *overlay) track(i int, p place, red bool, dim imgui.Vec4) {
	t, k := o.panel.tracks[i], look.k
	imgui.PushIDInt(int32(i))
	defer imgui.PopID()
	from, to := p.from(), p.to()
	id := fmt.Sprintf("track %d", i)
	imgui.SetCursorScreenPos(from)
	imgui.SetNextItemAllowOverlap()
	if imgui.InvisibleButton(id, imgui.NewVec2(p.w, p.h)) {
		click(keyPutTrack + i)
	}
	o.take(from, to)
	placed(id, from, to)
	hovered := imgui.IsItemHovered()
	draw := imgui.WindowDrawList()
	inside := place{p.x + 8*k, p.y, p.w - 16*k, p.h}
	ground := faint(black, 0)
	switch {
	case red:
	case t.kept && t.now:
		ground = pickedNow
	case t.kept:
		ground = pickedBack
	case t.now:
		ground = trackNow
	}
	draw.AddRectFilled(inside.from(), inside.to(), imgui.ColorU32Vec4(ground))
	if hovered {
		draw.AddRectFilled(inside.from(), inside.to(), imgui.ColorU32Vec4(faint(white, .05)))
	}
	draw.AddRectFilled(inside.from(), imgui.NewVec2(inside.x+inside.w, inside.y+hairline()), imgui.ColorU32Vec4(cardLine))
	if t.now {
		draw.AddRectFilled(inside.from(), imgui.NewVec2(inside.x+3.5*k, inside.y+inside.h), imgui.ColorU32Vec4(white))
	}

	x, inner, middle := p.x+17*k, p.w-17*k-10*k, p.y+17*k
	right := x + inner
	tags, said := t.format.tags(), t.format.rate
	if o.panel.subtitles {
		tags, said = t.sub.tags(), ""
	}
	// What is in the way or to know has the place of the bit rate, in as many words as there is room.
	about := t.note
	if t.note != "" {
		said = t.note
	} else if t.nudge != "" {
		said = t.nudge
	}
	room := inner * .42
	said = shorten(said, func(s string) bool { return faceButtonSmall.wide(s) <= room })
	size := faceButtonSmall.wide(said)
	faceButtonSmall.write(draw, right-size, middle, dim, said)
	shown, _ := placeTags(tags, 1e6, k)
	name := faceStrong.wide(t.name)
	for len(shown) > 0 && min(name, 60*k)+7*k+shown[len(shown)-1].x+shown[len(shown)-1].wide > inner-size-8*k {
		shown = shown[:len(shown)-1]
	}
	wide := inner - size - 8*k
	if n := len(shown); n > 0 {
		wide -= shown[n-1].x + shown[n-1].wide + 7*k
	}
	word := shorten(t.name, func(s string) bool { return faceStrong.wide(s) <= wide })
	faceStrong.write(draw, x, middle, textBright, word)
	left := x + faceStrong.wide(word) + 7*k
	drawTags(shown, left, middle-tagHigh*k/2, red, 1)
	if hovered {
		switch tip := tagTip(shown, left, middle-tagHigh*k/2); {
		case tip != "":
			o.hinted = tip
		case about != "":
			o.hinted = t.name + ". " + about
		default:
			facts := t.format.facts()
			if o.panel.subtitles {
				facts = t.sub.facts()
			}
			o.hinted = t.name + ", " + facts + ". " + map[bool]string{false: "A click plays it with the picture.", true: "A click shows them on the picture."}[o.panel.subtitles]
		}
	}

	defer buttonsHigh(buttonSmall, 6)()
	y, gap := p.y+32*k, 5*k
	words := [2]string{"Hear", "Heard"}
	help := "Plays this track with the picture. Changes no file."
	if o.panel.subtitles {
		words, help = [2]string{"Show", "Shown"}, "Shows these subtitles on the picture. Changes no file."
	}
	hear := barButton{label: words[0], key: keyPutTrack + i, name: fmt.Sprint("Hear ", i), on: t.now}
	if t.now {
		hear.label = words[1]
	}
	first, second := inner*.2, inner*.255
	o.put(hear, x, y, first, help)
	keep := barButton{label: "Keep", key: keyMarkTrack + i, on: t.kept, kept: true, cap: true, name: fmt.Sprint("Keep ", i)}
	help = "Puts this track into the final file. Changes no file."
	if t.kept {
		keep.label, help = "Kept", "It goes into the final file. A click takes that back."
	}
	standard := barButton{label: "Make default", key: keyDefaultTrack + i, on: t.isFirst, cap: true, name: fmt.Sprint("Default ", i)}
	if t.now {
		keep.shortcut, standard.shortcut = "G", "Shift+G"
	}
	o.put(keep, x+first+gap, y, second, help)
	x += first + second + 2*gap
	third := right - x
	if t.commentary {
		const word = "Commentary"
		faceButtonSmall.write(draw, x+(third-faceButtonSmall.wide(word))/2, y+buttonSmall*k/2, dim, word)
		placed(fmt.Sprint("Commentary ", i), imgui.NewVec2(x, y), imgui.NewVec2(right, y+buttonSmall*k))
		return
	}
	help = "Players start with this track. It is kept too."
	if t.isFirst {
		standard.label, help = "Default", "Players start with this track."
	}
	o.put(standard, x, y, third, help)
}
