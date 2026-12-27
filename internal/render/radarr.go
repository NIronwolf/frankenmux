// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/merge"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
)

// What Radarr would do with a file (issue 154), and the settings form for it. internal/radarr
// asks it; this file has the keys and decisions, and imgui_radarr.go the drawing.

const (
	keyStopRadarr = 1450 // In the panel: about the file in the main library.

	keySettings       = 9040 // Open the form. Its buttons; what is in it is enteredConnect.
	keySettingsSave   = 9041
	keySettingsTest   = 9042
	keySettingsCancel = 9043
)

// radarrView is what the panel says about the version in the main library.
type radarrView struct {
	number int
	radarr.Answer
}

// inMainLibrary is the version there that is not marked, or -1. Of several it is a final file,
// which its originals are still beside, else the first.
func inMainLibrary(rows []panelRow) int {
	at := -1
	for _, i := range inOrder(rows) {
		switch r := rows[i]; {
		case !r.care.main || r.marked:
		case strings.EqualFold(r.said.Group, merge.Group):
			return i
		case at < 0:
			at = i
		}
	}
	return at
}

// connectForm is the settings form.
type connectForm struct {
	id     int           // 0 while there is none. Each time it opens it is another.
	config radarr.Config // As it opens.
	look   settingsLook  // As it opens.
	busy   bool          // Being tested.
	said   string        // What came of it,
	bad    bool          // if that is not good.
}

// settingsLook is what is set about the comparison.
type settingsLook struct {
	raw   bool // The loupe with raw pixels.
	light int  // lightNow.
}

// connectTest is what came of a test for form id.
type connectTest struct {
	id   int
	said string
	err  error
}

func (b *browser) openConnect(c radarr.Config) {
	if c.Address == "" {
		c.On = true // Whoever opens it for the first time wants that.
	}
	b.forms++
	b.connect = connectForm{id: b.forms, config: c, look: settingsLook{loupeNow.Load().Raw, int(lightNow.Load())}}
}

// testConnect reports whether c is to be tested now.
func (b *browser) testConnect(c radarr.Config) (radarr.Config, bool) {
	f := &b.connect
	if f.id == 0 || f.busy {
		return c, false
	}
	f.busy, f.said, f.bad = true, "Asking Radarr...", false
	return c, true
}

func (b *browser) testedConnect(t connectTest) {
	f := &b.connect
	if t.id != f.id {
		return // Closed since.
	}
	if f.busy, f.said, f.bad = false, t.said, t.err != nil; f.bad {
		f.said = t.err.Error()
	}
}

// saveSettings saves what is in the form. If nothing was changed about Radarr, its part stays as it is,
// and does not have to be filled in. Nothing is saved while there is something wrong with it.
func (b *browser) saveSettings(c radarr.Config, look settingsLook, save func(radarr.Config) error) {
	if changed := look != b.connect.look; !changed || c != b.connect.config {
		if b.savedConnect(c, save(c)); b.connect.id != 0 {
			return
		}
	} else {
		b.connect = connectForm{}
		b.say(time.Now(), "Saved.")
	}
	loupe := *loupeNow.Load()
	loupe.Raw = look.raw
	loupeNow.Store(&loupe)
	setLight(look.light)
}

func (b *browser) savedConnect(c radarr.Config, err error) {
	if err != nil {
		b.connect.said, b.connect.bad = err.Error(), true
		return
	}
	b.connect = connectForm{}
	if c.On {
		b.say(time.Now(), "Saved. Radarr is asked about the files in the main folders.")
	} else {
		b.say(time.Now(), "Saved. Radarr is not asked.")
	}
}
