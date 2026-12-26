// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"math"
	"strings"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// The drawing of what card.go has, and the title at the top of the panel.

// tagColors are the grounds of the tags. Amber, dark green and red mean something else here:
// the main library, what is kept, and what is marked for deletion.
var tagColors = map[tagKind]imgui.Vec4{
	tagSource:   imgui.NewVec4(.13, .33, .60, 1),
	tagEdition:  imgui.NewVec4(.44, .25, .62, 1),
	tagPicture:  imgui.NewVec4(.33, .37, .43, 1),
	tagHDR:      imgui.NewVec4(.62, .20, .34, 1),
	tagSound:    imgui.NewVec4(.06, .40, .44, 1),
	tagLossless: imgui.NewVec4(.36, .84, .84, 1), // Dark words on this one.
	tagLossy:    imgui.NewVec4(.13, .31, .34, 1),
	tagObjects:  imgui.NewVec4(.76, .63, 1, 1), // And on this one.
	tagChannels: imgui.NewVec4(.33, .37, .43, 1),

	tagCommentary: imgui.NewVec4(.44, .25, .62, 1),
	tagForced:     imgui.NewVec4(.44, .25, .62, 1),
	tagSDH:        imgui.NewVec4(.13, .33, .60, 1),
}

// tagPlace is a tag as it is drawn, from the upper left corner of all of them.
type tagPlace struct {
	cardTag
	x, y, wide, high float32
}

// placeTags puts the tags in as many lines as they need within wide, and returns how high
// they are with the gap below.
func placeTags(tags []cardTag, wide, k float32) (out []tagPlace, tall float32) {
	if len(tags) == 0 {
		return nil, 0
	}
	font, size := imgui.CurrentFont(), imgui.FontSize()*tagFont
	pad, gap, high := 5*k, 4*k, size+4*k
	measure := func(s string) float32 { return font.CalcTextSizeA(size, math.MaxFloat32, 0, s).X }
	all := -gap
	for _, t := range tags {
		all += measure(t.text) + 2*pad + gap
	}
	x, y := float32(0), float32(0)
	for _, t := range tags {
		if all > wide && t.less != "" {
			t.text = t.less
		}
		t.text = shorten(t.text, func(s string) bool { return measure(s) <= wide-2*pad })
		w := measure(t.text) + 2*pad
		if x > 0 && x+w > wide {
			x, y = 0, y+high+gap
		}
		out = append(out, tagPlace{t, x, y, w, high})
		x += w + gap
	}
	return out, y + high + gap
}

const tagFont = .88 // Of the size of the other text.

// drawTags draws them from x, y on. strong is how much they stand out, 1 for all they can.
func drawTags(tags []tagPlace, x, y, k, strong float32) {
	draw := imgui.WindowDrawList()
	for _, t := range tags {
		from, to := imgui.NewVec2(x+t.x, y+t.y), imgui.NewVec2(x+t.x+t.wide, y+t.y+t.high)
		ground, ink := tagColors[t.kind], textBright
		if t.kind == tagLossless || t.kind == tagObjects {
			ink = textDark
		}
		ground.W, ink.W = strong, .3+.7*strong
		if t.kind == tagGroup || t.kind == tagSeparate || t.kind == tagRate || t.kind == tagObjectsSaid || t.text == kindNames[media.KindSDR] { // Only an outline.
			line := textDim
			line.W = .6 * strong
			if t.kind == tagObjectsSaid {
				line = tagColors[tagObjects]
				line.W = .8 * strong
			}
			draw.AddRectV(from, to, imgui.ColorU32Vec4(line), 3*k, max(1, k), 0)
		} else {
			draw.AddRectFilledV(from, to, imgui.ColorU32Vec4(ground), 3*k, 0)
		}
		draw.AddTextFontPtr(imgui.CurrentFont(), imgui.FontSize()*tagFont, imgui.NewVec2(from.X+5*k, from.Y+2*k), imgui.ColorU32Vec4(ink), t.text)
	}
}

// tagTip is what there is to say about the tag that the mouse is on, of those drawn at x, y.
func tagTip(tags []tagPlace, x, y float32) string {
	for _, t := range tags {
		if imgui.IsMouseHoveringRect(imgui.NewVec2(x+t.x, y+t.y), imgui.NewVec2(x+t.x+t.wide, y+t.y+t.high)) {
			return t.tip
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
