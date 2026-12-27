// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"cmp"
	"math"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"
)

// The drawing of what card.go has, and the title at the top of the panel.

// tagPlace is a tag as it is drawn, from the upper left corner of all of them.
type tagPlace struct {
	cardTag
	x, y, wide float32
}

// room is the width of a tag with the word s.
func (t cardTag) room(s string) float32 {
	if t.kind == tagGroup {
		return groupWide(s) + 2*look.k
	}
	return faceTag.wide(s) + 2*tagPad*look.k
}

// placeTags puts the tags in as many lines as they need within wide, and returns how high
// they are with the gap below.
func placeTags(tags []cardTag, wide, k float32) (out []tagPlace, tall float32) {
	if len(tags) == 0 {
		return nil, 0
	}
	gap := float32(tagGap * k)
	all := -gap
	for _, t := range tags {
		all += t.room(t.text) + gap
	}
	x, y := float32(0), float32(0)
	for _, t := range tags {
		if all > wide && t.less != "" {
			t.of, t.text = cmp.Or(t.of, t.text), t.less
		}
		if short := shorten(t.text, func(s string) bool { return t.room(s) <= wide }); short != t.text {
			t.says, t.text = t.about(), short
		}
		w := t.room(t.text)
		if x > 0 && x+w > wide {
			x, y = 0, y+tagHigh*k+gap
		}
		out = append(out, tagPlace{t, x, y, w})
		x += w + gap
	}
	return out, y + tagHigh*k + gap
}

// drawTags draws them from x, y on. On a red ground all of them are dark. strong is how much
// they stand out, 1 for all they can.
func drawTags(tags []tagPlace, x, y float32, red bool, strong float32) {
	draw := imgui.WindowDrawList()
	x, y = float32(math.Round(float64(x))), float32(math.Round(float64(y)))
	for _, t := range tags {
		left, top := x+float32(math.Round(float64(t.x))), y+float32(math.Round(float64(t.y)))
		from, to := imgui.NewVec2(left, top), imgui.NewVec2(left+t.wide, top+float32(math.Round(float64(tagHigh*look.k))))
		middle := (from.Y + to.Y) / 2
		if t.kind == tagGroup {
			writeGroup(draw, left, middle, faint(textGroup, strong), t.text)
			continue
		}
		none := faint(black, 0)
		ground, line := tagFills[t.kind], none
		switch t.kind {
		case tagRate, tagPlain, tagObjectsSaid:
			ground, line = none, plainLine
		case tagObjects:
			ground = tagFills[tagSound]
		}
		if red && line == none {
			ground = onMarked
		}
		box(draw, from, to, faint(ground, strong), faint(line, strong), tagRound)
		faceTag.write(draw, left+tagPad*look.k, middle, faint(textBright, strong), t.text)
	}
}

// tagTip is what there is to say about the tag that the mouse is on, of those drawn at x, y.
func tagTip(tags []tagPlace, x, y float32) string {
	for _, t := range tags {
		if imgui.IsMouseHoveringRect(imgui.NewVec2(x+t.x, y+t.y), imgui.NewVec2(x+t.x+t.wide, y+t.y+tagHigh*look.k)) {
			var lines []string
			for _, l := range t.about() {
				lines = append(lines, l.String())
			}
			return strings.Join(lines, "\n")
		}
	}
	return ""
}

// shorten is s, or as much of its start as fits.
func shorten(s string, fits func(string) bool) string {
	if fits(s) {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && !fits(string(r)+"...") {
		r = r[:len(r)-1]
	}
	return strings.TrimRight(string(r), " ") + "..."
}

// heading is the title that is compared, at the top of both panels: in two lines at most,
// or in one if there is no room.
func (o *overlay) heading(room bool) {
	title := o.panel.title
	if title == "" {
		return
	}
	faceTitle.push()
	defer imgui.PopFont()
	wide, most := imgui.ContentRegionAvail().X, imgui.TextLineHeight()*1.5
	if room {
		most = imgui.TextLineHeight() * 2.5
	}
	shown := shorten(title, func(s string) bool { return imgui.CalcTextSizeV(s, false, wide).Y < most })
	imgui.PushTextWrapPosV(0)
	text(textBright, shown)
	imgui.PopTextWrapPos()
	placed("title", imgui.ItemRectMin(), imgui.ItemRectMax())
	if shown != title {
		tip(title)
	}
}

// nameTip shows the whole name of a file once the mouse has rested on its card.
func (o *overlay) nameTip(name string) {
	if imgui.IsItemHoveredV(imgui.HoveredFlagsStationary | imgui.HoveredFlagsDelayNormal) {
		tip(name)
	} else {
		o.settle = max(o.settle, 2) // Nothing else draws while the mouse rests.
	}
}
