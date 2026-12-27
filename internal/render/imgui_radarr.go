// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
)

// The drawing of what radarr.go has: the settings form, and what Radarr would do with a file.

// connectDrawing is the form's side. Render owner only, but for entered.
type connectDrawing struct {
	id       int
	config   radarr.Config // What is in the fields.
	key      string
	reveal   bool // The key can be read.
	focus    bool
	onButton bool // A button had the keys in the last frame.

	look settingsLook

	entered     atomic.Pointer[radarr.Config]
	enteredLook atomic.Pointer[settingsLook]
	still       stillTexture
}

var connectShown connectDrawing

func enteredConnect() radarr.Config {
	if c := connectShown.entered.Load(); c != nil {
		return *c
	}
	return radarr.Config{}
}

func enteredLook() settingsLook {
	if l := connectShown.enteredLook.Load(); l != nil {
		return *l
	}
	return settingsLook{}
}

// lightPart is how much light the controls keep while the film plays, with what it looks like.
func (c *connectDrawing) lightPart(o *overlay, button func(barButton, bool), k float32) {
	textIn(faceSection, imgui.TextLineHeight(), textBright, "While the film plays")
	text(textDim, "The controls and the panel fade until the mouse is over them.")
	usual := barButton{label: fmt.Sprintf("Default, %d %%", lightUsual), name: "Default light"}
	right := imgui.WindowWidth() - 16*k
	percent := faceStrong.wide("100 %")
	at, high := imgui.CursorScreenPos(), imgui.FrameHeight()
	draw, middle := imgui.WindowDrawList(), at.Y+high/2
	x := at.X
	for _, s := range []struct {
		color imgui.Vec4
		s     string
	}{{textBright, "Light left"}, {textDim, "Gone"}} {
		faceText.write(draw, x, middle, s.color, s.s)
		x += faceText.wide(s.s) + 12*k
	}
	end := imgui.WindowPos().X + right - usual.space().X - 12*k
	now := fmt.Sprintf("%d %%", c.look.light)
	faceStrong.write(draw, end-faceStrong.wide(now), middle, textBright, now)
	end -= percent + 18*k + faceText.wide("No fade")
	faceText.write(draw, end, middle, textDim, "No fade")
	end -= 12 * k

	// ImGui has the behavior; what is seen is drawn here.
	knob := 13 * k
	imgui.PushStyleVarFloat(imgui.StyleVarGrabMinSize, knob)
	none := faint(black, 0)
	for _, col := range []imgui.Col{imgui.ColFrameBg, imgui.ColFrameBgHovered, imgui.ColFrameBgActive, imgui.ColSliderGrab, imgui.ColSliderGrabActive, imgui.ColNavCursor} {
		imgui.PushStyleColorVec4(col, none)
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(x, at.Y))
	imgui.SetNextItemWidth(end - x)
	light := int32(c.look.light)
	if imgui.SliderIntV("##light", &light, 0, 100, "", imgui.SliderFlagsAlwaysClamp|imgui.SliderFlagsNoInput) {
		c.look.light = int(light)
		o.settle = max(o.settle, 3)
	}
	imgui.PopStyleColorV(6)
	imgui.PopStyleVar()
	placed("Light", imgui.NewVec2(x, at.Y), imgui.NewVec2(end, at.Y+high))
	from, till := x+2+knob/2, end-2-knob/2
	place := from + (till-from)*float32(c.look.light)/100
	line := func(a, b float32, color imgui.Vec4) {
		draw.AddRectFilledV(imgui.NewVec2(a, middle-3*k), imgui.NewVec2(b, middle+3*k), imgui.ColorU32Vec4(color), 3*k, 0)
	}
	line(x, end, filmEmpty)
	line(x, place, textBright)
	draw.AddCircleFilledV(imgui.NewVec2(place, middle), knob/2, imgui.ColorU32Vec4(white), 0)
	if imgui.IsItemFocused() && imgui.CurrentIO().NavVisible() {
		draw.AddCircleV(imgui.NewVec2(place, middle), knob/2+3*k, imgui.ColorU32Vec4(white), 0, 1.5*k)
	}
	imgui.SetCursorScreenPos(imgui.NewVec2(imgui.WindowPos().X+right-usual.space().X, at.Y))
	if button(usual, false); imgui.IsItemDeactivated() && imgui.IsItemHovered() {
		c.look.light = lightUsual
		o.settle = max(o.settle, 3)
	}
	c.preview(right-16*k, k)
}

// preview is the film with the controls below it, as they are while it plays.
func (c *connectDrawing) preview(wide, k float32) {
	const film, row = 130, 46
	draw, at := imgui.WindowDrawList(), imgui.CursorScreenPos()
	to := imgui.NewVec2(at.X+wide, at.Y+(film+row)*k)
	box(draw, at, to, black, faint(black, 0), buttonRound)
	low := imgui.NewVec2(to.X, at.Y+film*k)
	if s := titlesShown.aside.frame.still; s != nil {
		part := film * k / (wide * float32(s.high) / float32(s.wide)) / 2
		draw.AddImageV(*c.still.show(s), at, low, imgui.NewVec2(0, .5-part), imgui.NewVec2(1, .5+part), imgui.ColorU32Vec4(white))
	} else {
		draw.AddRectFilled(at, low, imgui.ColorU32Vec4(previewLight))
	}
	high := imgui.FrameHeight()
	x, y := at.X+13*k, low.Y+(row*k-high)/2
	put := func(b barButton) {
		size := b.space().X
		b.draw(imgui.NewVec2(x, y), imgui.NewVec2(x+size, y+high), 0, false, false)
		x += size + 8*k
	}
	put(barButton{label: "Titles"})
	put(barButton{label: "Pause"})
	faceFigures.write(draw, x+6*k, y+high/2, textBright, "0:48:17")
	picked, marked := barButton{label: "Picked", on: true, kept: true}, barButton{label: "Marked", bad: true}
	x = to.X - 13*k - picked.space().X - marked.space().X - 2*ticketSmall*k - 24*k
	for i, b := range []barButton{picked, marked} {
		ticket(draw, i+1, x, y+(high-ticketHigh(ticketSmall))/2, ticketSmall*k)
		x += (ticketSmall + 8) * k
		put(b)
	}
	// Less light is more black over them.
	draw.AddRectFilled(imgui.NewVec2(at.X, low.Y), to, imgui.ColorU32Vec4(faint(black, 1-float32(c.look.light)/100)))
	placed("Preview", at, to)
	imgui.Dummy(imgui.NewVec2(wide, (film+row)*k))
}

func (o *overlay) connectDialog(f connectForm, w, h, k float32) {
	c := &connectShown
	if f.id != c.id {
		c.id, c.config, c.key, c.look = f.id, f.config, string(f.config.Key), f.look
		c.reveal, c.focus, c.onButton = false, f.id != 0, false
		c.entered.Store(nil)
	}
	o.dialog("Settings###settings", f.id != 0, formWide, w, h, k, func(fresh bool) {
		enter := !fresh && !c.onButton && (imgui.IsKeyPressedBoolV(imgui.KeyEnter, false) || imgui.IsKeyPressedBoolV(imgui.KeyKeypadEnter, false))
		was, wasLook := c.config.On, c.look
		if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
			click(keySettingsCancel)
		}
		c.onButton = false
		button := func(b barButton, off bool) {
			b.dead = off
			o.button(b, 0)
			c.onButton = c.onButton || imgui.IsItemFocused()
		}
		gap := imgui.NewVec2(0, 6*k)
		c.lightPart(o, button, k)
		imgui.Dummy(gap)
		textIn(faceSection, imgui.TextLineHeight(), textBright, "Loupe")
		text(textDim, "For a smaller picture, which is scaled up beside the other one. While the film plays it is always as in the picture.")
		pick := func(raw bool) func() { return func() { c.look.raw = raw } }
		each := faceButton.wide("Raw pixels, while paused") + 24*k
		o.joined(k, segment{"As in the picture", "As in the picture", "", each, !c.look.raw, pick(false)}, segment{"Raw pixels, while paused", "Raw pixels, while paused", "", each, c.look.raw, pick(true)})
		imgui.SetCursorPosX(16 * k)
		imgui.Dummy(gap)
		textIn(faceSection, imgui.TextLineHeight(), textBright, "Radarr")
		wrapped(textDim, "Says whether Radarr would replace the file that you chose with another version. It changes nothing in Radarr until you press the button for that, which sets this one film to unmonitored. When this program has changed a file in a main folder, it asks Radarr to rescan that film.")
		labels := formLabels * k
		from := imgui.CursorScreenPos()
		pushField(k)
		imgui.Checkbox("Ask Radarr", &c.config.On)
		popField()
		placed("Ask Radarr", from, imgui.ItemRectMax())
		if enter { // It may have changed the box too, if that has the keys.
			c.config.On, c.look = was, wasLook
		}
		field := func(label, hint string, value *string, wide float32, flags imgui.InputTextFlags) {
			imgui.AlignTextToFramePadding()
			text(textBright, label)
			imgui.SameLineV(labels, 0)
			at := imgui.CursorScreenPos()
			pushField(k)
			imgui.SetNextItemWidth(wide)
			imgui.InputTextWithHint("##"+label, hint, value, flags, nil)
			popField()
			placed(label, at, imgui.NewVec2(at.X+wide, at.Y+imgui.FrameHeight()))
		}
		show := barButton{label: "Show", room: "Show", name: "Show key"}
		if c.reveal {
			show.label = "Hide"
		}
		wide := imgui.WindowWidth() - 16*k - labels
		if c.focus {
			c.focus = false
			imgui.SetKeyboardFocusHere()
		}
		field("Address", "http://localhost:7878", &c.config.Address, wide, 0)
		flags := imgui.InputTextFlagsPassword
		if c.reveal {
			flags = 0
		}
		field("API key", "", &c.key, wide-show.space().X-imgui.CurrentStyle().ItemSpacing().X, flags)
		imgui.SameLine()
		if o.button(show, 0) { // Only the drawing's own matter.
			c.reveal = !c.reveal
			o.settle = max(o.settle, 3)
		}
		c.onButton = c.onButton || imgui.IsItemFocused()
		imgui.SetCursorPosX(labels)
		wrapped(textDim, "In Radarr: Settings, General, Security. It is kept on this computer only.")
		y := imgui.CursorPosY() // There is always room for two lines.
		if f.said != "" {
			color := textBright
			switch {
			case f.bad:
				color = textBad
			case f.busy:
				color = textDim
			}
			wrapped(color, f.said)
		}
		imgui.SetCursorPosY(max(imgui.CursorPosY(), y+2*imgui.TextLineHeight()+12*k))
		chosen := c.look
		c.enteredLook.Store(&chosen)
		c.config.Key = radarr.Secret(c.key)
		now := c.config
		c.entered.Store(&now) // Before a click.
		test := barButton{label: "Test", key: keySettingsTest, name: "Settings test"}
		save, cancel := barButton{label: "Save", key: keySettingsSave, shortcut: "Enter", cap: true, name: "Settings save", main: true}, barButton{label: "Cancel", shortcut: "Esc", cap: true, key: keySettingsCancel, name: "Settings cancel"}
		defer tall(38)()
		button(test, f.busy)
		imgui.SameLineV(imgui.WindowWidth()-16*k-save.space().X-imgui.CurrentStyle().ItemSpacing().X-cancel.space().X, 0)
		button(cancel, false)
		imgui.SameLine()
		button(save, false)
		if enter {
			click(keySettingsSave)
		}
	})
}

func radarrColor(a radarr.Answer) imgui.Vec4 {
	switch a.State {
	case radarr.Keeps, radarr.Replaces:
		return textBright
	}
	return textDim
}

func stopButton(a radarr.Answer, key int) barButton {
	b := barButton{label: "Stop Radarr replacing it", key: key, name: "Stop Radarr", dead: a.Stopping}
	if a.Stopping {
		b.label = "Telling Radarr..."
	}
	return b
}

const stopHelp = "Sets this one film to unmonitored in Radarr. Radarr then fetches nothing more for it by itself."

func (o *overlay) stopRadarr(a radarr.Answer, key int) {
	o.button(stopButton(a, key), 0)
	tip(stopHelp)
}

// radarrOfBuild is that for a file in the list of builds, where there is room for the details.
func (o *overlay) radarrOfBuild(r buildRow, wrap func(imgui.Vec4, string)) {
	a := r.radarr
	if a.State == radarr.Off {
		return
	}
	wrap(radarrColor(a), a.Text)
	for _, s := range a.Details {
		wrap(textDim, s)
	}
	if a.Failed != "" {
		wrap(textBad, a.Failed)
	}
	if a.State == radarr.Replaces {
		o.stopRadarr(a, keyStopFilm+r.ID)
	}
}
