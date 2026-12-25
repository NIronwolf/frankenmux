// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"

	"github.com/AllenDang/cimgui-go/imgui"
)

// What the panel has besides the list of releases (imgui_overlay.go): the names of the
// two panels at the top, the sound tracks, and the list of keys over the picture.

// placeHook receives where a button or a track of the panel is in the window.
// Internal GUI regression seam; nil in the executable.
var placeHook func(name string, at barRect)

func placed(name string, from, to imgui.Vec2) {
	if placeHook != nil {
		placeHook(name, barRect{float64(from.X), float64(from.Y), float64(to.X), float64(to.Y)})
	}
}

// panelButton is a button that asks for event.
func panelButton(label string, event int, on bool) {
	if on {
		pushAmber()
	}
	pressed := imgui.Button(label)
	if on {
		imgui.PopStyleColorV(3)
	}
	placed(label, imgui.ItemRectMin(), imgui.ItemRectMax())
	if pressed {
		click(event)
	}
}

// flow puts the next button beside the last one, or below it where the panel is too
// narrow for that.
func flow(label string) {
	style := imgui.CurrentStyle()
	wide := imgui.CalcTextSize(label).X + 2*style.FramePadding().X
	if end := imgui.WindowPos().X + imgui.WindowWidth() - style.WindowPadding().X; imgui.ItemRectMax().X+style.ItemSpacing().X+wide <= end {
		imgui.SameLine()
	}
}

func flowButton(label string, event int, on bool) {
	flow(label)
	panelButton(label, event, on)
}

// panelTabs are the names of the two panels. The one in use is marked.
func (o *overlay) panelTabs() {
	for i, name := range []string{"Picture", "Sound"} {
		event := keyTab
		if o.panel.sound == (i == 1) {
			event = 0
		}
		if i > 0 {
			imgui.SameLine()
		}
		if event != 0 {
			panelButton(name+" [Tab]", event, false)
			continue
		}
		pushAmber()
		imgui.Button(name)
		imgui.PopStyleColorV(3)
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
	imgui.EndChild()
	if !low {
		top := imgui.CursorPosY()
		o.soundButtons(k)
		o.below = imgui.CursorPosY() - top + imgui.CurrentStyle().ItemSpacing().Y
	}
}

func (o *overlay) soundButtons(k float32) {
	mute := "Off [M]"
	if o.panel.muted {
		mute = "Is off [M]"
	}
	text(textDim, "Sound")
	flowButton(mute, keyMute, o.panel.muted)
	flowButton("-", keyQuieter, false)
	flowButton("=", keyLouder, false)
	level := fmt.Sprintf("%d%%", o.panel.volume)
	flow(level)
	text(textDim, level)
	panelButton("Last two [T]", keyFlip, false)
	flowButton("Hide [C]", keyPanel, false)
	flowButton("Keys [?]", keyHelp, false)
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
	flowButton("Earlier [F]", step(keyEarlier, keyEarlierFine), false)
	flowButton("Later [H]", step(keyLater, keyLaterFine), false)
	flowButton("None", keyUndo, false)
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
	keep, first := "Keep", "Default"
	if t.kept {
		keep = "Kept"
	}
	frame := imgui.CurrentStyle().FramePadding()
	side := imgui.CalcTextSize(first).X + 2*frame.X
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
	button := func(label string, y float32, event int, on bool) {
		imgui.SetCursorScreenPos(imgui.NewVec2(to.X-pad-side, y))
		if on {
			pushAmber()
		}
		pressed := imgui.ButtonV(label, imgui.NewVec2(side, 0))
		if on {
			imgui.PopStyleColorV(3)
		}
		placed(fmt.Sprintf("%s %d", label, i), imgui.ItemRectMin(), imgui.ItemRectMax())
		if pressed {
			click(event)
		}
	}
	button(keep, at.Y+pad, keyMarkTrack+i, t.kept)
	if t.kept {
		button(first, at.Y+pad+line+gap, keyDefaultTrack+i, t.isFirst)
	}
	imgui.SetCursorScreenPos(end)
	imgui.Dummy(imgui.NewVec2(0, 0))
}

// buildHelp shows the keys over the picture, which is at x, y. A list that is too long
// for it scrolls.
func (o *overlay) buildHelp(x, y, w, h, k float32) {
	if k <= 0 {
		k = 1
	}
	k = min(k, w/420)
	imgui.CurrentStyle().SetFontScaleDpi(k * panelFont / barFont)
	imgui.PushStyleVarVec2(imgui.StyleVarWindowPadding, imgui.NewVec2(12*k, 10*k))
	imgui.PushStyleVarVec2(imgui.StyleVarItemSpacing, imgui.NewVec2(8*k, 4*k))
	imgui.PushStyleVarVec2(imgui.StyleVarFramePadding, imgui.NewVec2(7*k, 3*k))
	defer imgui.PopStyleVarV(3)
	imgui.PushStyleColorVec4(imgui.ColWindowBg, panelBack)
	defer imgui.PopStyleColor()
	wide := min(w*.96, 760*k)
	imgui.SetNextWindowPosV(imgui.NewVec2(x+w/2, y+h/2), imgui.CondAlways, imgui.NewVec2(.5, .5))
	high := h * .94
	if o.helpHigh > 0 {
		high = min(high, o.helpHigh)
	}
	imgui.SetNextWindowSizeV(imgui.NewVec2(wide, high), imgui.CondAlways)
	imgui.BeginV("keys", nil, imgui.WindowFlagsNoDecoration|imgui.WindowFlagsNoMove|imgui.WindowFlagsNoSavedSettings|
		imgui.WindowFlagsNoNav|imgui.WindowFlagsNoFocusOnAppearing)
	defer imgui.End()
	p, s := imgui.WindowPos(), imgui.WindowSize()
	placed("keys", p, imgui.NewVec2(p.X+s.X, p.Y+s.Y))
	o.placed = append(o.placed, barRect{float64(p.X), float64(p.Y), float64(p.X + s.X), float64(p.Y + s.Y)})
	imgui.BeginChildStrV("list", imgui.NewVec2(0, -imgui.FrameHeight()-8*k), 0, 0)
	first := 200 * k
	imgui.PushTextWrapPosV(0)
	for i, section := range keySections(o.bar.manual, o.bar.sound) {
		if i > 0 {
			imgui.Dummy(imgui.NewVec2(0, 6*k))
		}
		text(amber, section.title)
		for _, key := range section.keys {
			text(textBright, key.keys)
			imgui.SameLineV(first, 0)
			text(textDim, key.action)
		}
	}
	imgui.PopTextWrapPos()
	long := imgui.CursorPosY()
	imgui.EndChild()
	o.helpHigh = long + imgui.FrameHeight() + 32*k
	panelButton("Close [?]", keyHelp, false)
}
