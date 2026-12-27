// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"strings"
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

	raw bool // The choice for the loupe.

	entered    atomic.Pointer[radarr.Config]
	enteredRaw atomic.Bool
}

var connectShown connectDrawing

func enteredConnect() radarr.Config {
	if c := connectShown.entered.Load(); c != nil {
		return *c
	}
	return radarr.Config{}
}

func enteredRaw() bool { return connectShown.enteredRaw.Load() }

func (o *overlay) connectDialog(f connectForm, w, h, k float32) {
	c := &connectShown
	if f.id != c.id {
		c.id, c.config, c.key, c.raw = f.id, f.config, string(f.config.Key), f.raw
		c.enteredRaw.Store(f.raw)
		c.reveal, c.focus, c.onButton = false, f.id != 0, false
		c.entered.Store(nil)
	}
	o.dialog("Settings###settings", f.id != 0, 600, w, h, k, func(fresh bool) {
		enter := !fresh && !c.onButton && (imgui.IsKeyPressedBoolV(imgui.KeyEnter, false) || imgui.IsKeyPressedBoolV(imgui.KeyKeypadEnter, false))
		was, wasRaw := c.config.On, c.raw
		if imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
			click(keySettingsCancel)
		}
		c.onButton = false
		button := func(b barButton, off bool) {
			b.dead = off
			o.button(b, 0)
			c.onButton = c.onButton || imgui.IsItemFocused()
		}
		textIn(faceTitle, imgui.TextLineHeight(), textBright, "Radarr")
		wrapped(textDim, "Says whether Radarr would replace the file that you chose with another version. It changes nothing in Radarr until you press the button for that, which sets this one film to unmonitored. When this program has changed a file in the main library, it asks Radarr to rescan that film.")
		labels := 90 * k
		from := imgui.CursorScreenPos()
		pushField(k)
		imgui.Checkbox("Ask Radarr", &c.config.On)
		popField()
		placed("Ask Radarr", from, imgui.ItemRectMax())
		if enter { // It may have changed the box too, if that has the keys.
			c.config.On, c.raw = was, wasRaw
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
		gap := imgui.NewVec2(0, 6*k)
		imgui.Dummy(gap)
		textIn(faceTitle, imgui.TextLineHeight(), textBright, "Loupe")
		wrapped(textDim, "For a file with a smaller picture than the other one, which is scaled up beside it. While the film plays it is always as in the picture.")
		choice := func(label string, raw bool) {
			at := imgui.CursorScreenPos()
			pushField(k)
			if imgui.RadioButtonBool(label, c.raw == raw) && !enter {
				c.raw = raw
			}
			popField()
			placed(label, at, imgui.ItemRectMax())
		}
		choice("As in the picture", false)
		imgui.SameLineV(0, 20*k)
		choice("Raw pixels, while paused", true)
		imgui.Dummy(gap)
		c.enteredRaw.Store(c.raw)
		c.config.Key = radarr.Secret(c.key)
		now := c.config
		c.entered.Store(&now) // Before a click.
		test := barButton{label: "Test", key: keySettingsTest, name: "Settings test"}
		save, cancel := barButton{label: "Save", key: keySettingsSave, name: "Settings save", main: true}, barButton{label: "Cancel", key: keySettingsCancel, name: "Settings cancel"}
		button(test, f.busy)
		imgui.SameLineV(imgui.WindowWidth()-16*k-save.space().X-imgui.CurrentStyle().ItemSpacing().X-cancel.space().X, 0)
		button(save, false)
		imgui.SameLine()
		button(cancel, false)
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

// radarrHigh is how high radarrLines is.
func (o *overlay) radarrHigh(wide float32) float32 {
	a, gap := o.panel.radarr, imgui.CurrentStyle().ItemSpacing().Y
	high := ticketHigh(ticketSmall) + gap + imgui.CalcTextSizeV(a.Text, false, wide).Y
	if len(a.Details) > 0 {
		high += gap + imgui.CalcTextSizeV(a.Details[0], false, wide).Y
	}
	if a.Failed != "" {
		high += gap + imgui.CalcTextSizeV(a.Failed, false, wide).Y
	}
	if a.State == radarr.Replaces {
		high += gap + imgui.FrameHeight()
	}
	return high
}

// radarrLines is what the panel says about the version in the main library.
func (o *overlay) radarrLines(float32) {
	a := o.panel.radarr
	at, high := imgui.CursorScreenPos(), ticketHigh(ticketSmall)
	right := ticket(imgui.WindowDrawList(), a.number, at.X, at.Y, ticketSmall*look.k).X
	imgui.SetCursorScreenPos(imgui.NewVec2(right+9*look.k, at.Y+(high-imgui.TextLineHeight())/2))
	mainWord()
	imgui.SetCursorScreenPos(at)
	imgui.Dummy(imgui.NewVec2(1, high))
	wrapped(radarrColor(a.Answer), a.Text)
	placed("Radarr", imgui.ItemRectMin(), imgui.ItemRectMax())
	tip(strings.Join(a.Details, "\n\n"))
	if len(a.Details) > 0 { // The others are in the tip.
		wrapped(textDim, a.Details[0])
		tip(strings.Join(a.Details, "\n\n"))
	}
	if a.Failed != "" {
		wrapped(textBad, a.Failed)
	}
	if a.State == radarr.Replaces {
		o.stopRadarr(a.Answer, keyStopRadarr)
	}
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
