// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
)

// What the panel has besides the list of releases (imgui_overlay.go): the names of the
// two panels at the top, and the sound tracks.

// placeHook receives where a button or a track of the panel is in the window.
// Internal GUI regression seam; nil in the executable.
var placeHook func(name string, at barRect)

func placed(name string, from, to imgui.Vec2) {
	if placeHook != nil {
		placeHook(name, barRect{float64(from.X), float64(from.Y), float64(to.X), float64(to.Y)})
	}
}

// barHide takes the panel away.
var barHide = barButton{label: "Hide", shortcut: "C", key: keyPanel}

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

// panelTabs are the names of the two panels. The one in use is marked.
func (o *overlay) panelTabs() {
	for i, name := range []string{"Picture", "Sound"} {
		if i > 0 {
			imgui.SameLine()
		}
		b := barButton{label: name, name: name, on: o.panel.sound == (i == 1)}
		if !b.on {
			b.shortcut, b.key = "Tab", keyTab
		}
		o.button(b, 0)
	}
}

// soundList is the list of sound tracks with the buttons below it. In a low window they
// are at the end of the list and scroll with it.
func (o *overlay) soundList(k float32, low bool) {
	p := &o.panel
	below := max(o.below, imgui.FrameHeight())
	if low {
		below = 0
	}
	imgui.BeginChildStrV("tracks", imgui.NewVec2(0, -below), 0, 0)
	if len(p.tracks) == 0 {
		text(textDim, "No sound tracks found yet")
	}
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(6*k, k))
	for i := range p.tracks {
		o.track(i, k)
	}
	imgui.PopStyleVar()
	if low {
		o.soundButtons(k)
	}
	o.takeScrollBar()
	imgui.EndChild()
	if !low {
		top := imgui.CursorPosY()
		o.soundButtons(k)
		o.below = imgui.CursorPosY() - top + imgui.CurrentStyle().ItemSpacing().Y
	}
}

func (o *overlay) soundButtons(k float32) {
	text(textDim, "Volume")
	o.flowButton(barButton{label: "-", name: "-", shortcut: "-", key: keyQuieter})
	o.flowButton(barButton{label: "+", shortcut: "=", key: keyLouder})
	level := fmt.Sprintf("%d%%", o.panel.volume)
	if o.panel.muted {
		level += ", off"
	}
	flow(imgui.CalcTextSize(level).X)
	text(textDim, level)
	o.button(barButton{label: "Last two", shortcut: "T", key: keyFlip}, 0)
	o.flowButton(barHide)
	o.nudgeButtons(k)
}

// nudgeButtons are kept small: a nudge is hardly ever needed.
func (o *overlay) nudgeButtons(k float32) {
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(4*k, 0))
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
	text(textDim, "Nudge")
	o.flowButton(barButton{label: "Earlier", shortcut: "F", key: step(keyEarlier, keyEarlierFine)})
	o.flowButton(barButton{label: "Later", shortcut: "H", key: step(keyLater, keyLaterFine)})
	o.flowButton(barButton{label: "None", shortcut: "Backspace", key: keyUndo})
}

// track is one sound track: a click on it plays it.
func (o *overlay) track(i int, k float32) {
	t := o.panel.tracks[i]
	imgui.PushIDInt(int32(i))
	defer imgui.PopID()
	wide, pad := imgui.ContentRegionAvail().X, 7*k
	if t.release != "" {
		if i > 0 {
			imgui.Dummy(imgui.NewVec2(0, 2*k))
		}
		imgui.PushTextWrapPosV(0)
		text(textDim, t.release)
		imgui.PopTextWrapPos()
	}
	// The keys act on the track that is heard.
	keep := barButton{label: "Keep", key: keyMarkTrack + i, on: t.kept, name: fmt.Sprint("Keep ", i)}
	first := barButton{label: "Default", key: keyDefaultTrack + i, on: t.isFirst, room: "Shift+G", name: fmt.Sprint("Default ", i)}
	if t.kept {
		keep.label = "Kept"
	}
	if t.now {
		keep.shortcut, first.shortcut = "G", "Shift+G"
	}
	side := first.space().X
	at, line, gap := imgui.CursorScreenPos(), imgui.FrameHeight(), 3*k
	inner := wide - 3*pad - side
	type part struct {
		color imgui.Vec4
		s     string
	}
	parts := []part{{textBright, t.name}, {textDim, t.facts}, {amber, t.note}, {textDim, t.nudge}}
	high := float32(0)
	for _, p := range parts {
		if p.s != "" {
			high += imgui.CalcTextSizeV(p.s, false, inner).Y + gap
		}
	}
	buttons := line
	if t.kept {
		buttons += line + gap
	}
	high = max(high-gap, buttons) + 2*pad
	imgui.SetNextItemAllowOverlap()
	clicked := imgui.InvisibleButton("track", imgui.NewVec2(wide, high))
	to := imgui.NewVec2(at.X+wide, at.Y+high)
	o.take(at, to)
	placed(fmt.Sprintf("track %d", i), at, to)
	if clicked {
		click(keyPutTrack + i)
	}
	// A row that grows, because a note came, is brought into sight again.
	if t.now && (o.shownTrack != i+1 || high > o.shownHigh) {
		o.shownTrack, o.shownHigh = i+1, high
		if top := imgui.WindowPos().Y; at.Y < top || to.Y > top+imgui.WindowSize().Y {
			imgui.SetScrollHereYV(.5)
		}
	}
	back := panelBack
	switch {
	case imgui.IsItemHovered():
		back = rowHovered
	case t.now:
		back = rowShown
	}
	end := imgui.CursorScreenPos()
	draw := imgui.WindowDrawList()
	draw.AddRectFilledV(at, to, imgui.ColorU32Vec4(back), 4*k, 0)
	if t.now {
		draw.AddRectFilled(at, imgui.NewVec2(at.X+3*k, to.Y), imgui.ColorU32Vec4(amber))
	}
	x, y := at.X+pad, at.Y+pad
	imgui.PushTextWrapPosV(imgui.CursorPosX() + pad + inner)
	for _, p := range parts {
		if p.s == "" {
			continue
		}
		imgui.SetCursorScreenPos(imgui.NewVec2(x, y))
		text(p.color, p.s)
		y += imgui.CalcTextSizeV(p.s, false, inner).Y + gap
	}
	imgui.PopTextWrapPos()
	imgui.SetCursorScreenPos(imgui.NewVec2(to.X-pad-side, at.Y+pad))
	o.button(keep, side)
	if t.kept {
		imgui.SetCursorScreenPos(imgui.NewVec2(to.X-pad-side, at.Y+pad+line+gap))
		o.button(first, side)
	}
	imgui.SetCursorScreenPos(end)
	imgui.Dummy(imgui.NewVec2(0, 0))
}
