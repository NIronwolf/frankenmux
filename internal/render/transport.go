// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"sync/atomic"
	"time"
)

// The row of controls under the film, and the shortcuts that every button's face turns
// into (issue 120). This file has the parts that need no window; imgui_transport.go has
// the drawing.

const (
	// fadeTime is how long a face takes to turn into its shortcut, and back.
	fadeTime = 150 * time.Millisecond
	// peekTime is how long ? must be down for its release to put the faces back.
	peekTime = 300 * time.Millisecond
	// rowLinger is how long the row stays in full screen after the mouse has moved.
	rowLinger = 2 * time.Second
)

// Events that are no GLFW key. They lie between Alt+digit and the panel's own.
const (
	keyHelpUp = 1400 // The release of ?, HELP_UP in input_queue.h.
	keySeekTo = 1500 // The position bar; barSeek has the place.
)

// peek is whether the shortcuts are shown. A tap switches them; a press that is held
// shows them until it is let go.
type peek struct {
	on, was bool
	at      time.Time
}

func (p *peek) press(now time.Time) { p.was, p.on, p.at = p.on, true, now }

func (p *peek) release(now time.Time) {
	if p.was || now.Sub(p.at) >= peekTime {
		p.on = false
	}
}

// barPlace is a place in the left film that the position bar asks for.
type barPlace struct {
	at    float64
	rough bool // The bar is still being dragged: a picture near it will do.
}

// barSeek is the place that the position bar was last moved to. Only
// the newest one counts, and the playback loop takes the next when it is done with the
// one before, so a drag never piles up seeks.
var barSeek atomic.Pointer[barPlace]

// clock is a time as people write it, with hours if long has them.
func clock(seconds, long float64) string {
	if !(seconds > 0) { // Not a number, too.
		seconds = 0
	}
	s := int(math.Min(seconds, 1e6))
	if long >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// glyph is a face that is drawn, for what everyone knows by its sign.
type glyph int

const (
	noGlyph glyph = iota
	glyphPlay
	glyphPause
	glyphStepBack
	glyphStep
	glyphSound
	glyphMuted
	glyphFull
	glyphWindow
	glyphSwap
	glyphOpen   // The sync is not locked,
	glyphLocked // and it is.
)

func lockGlyph(locked bool) glyph {
	if locked {
		return glyphLocked
	}
	return glyphOpen
}

// rowButtons are the buttons of the row, left and right of the position bar.
func rowButtons(b barState) (left, right []barButton) {
	play, sound, full := glyphPlay, glyphSound, glyphFull
	if b.playing {
		play = glyphPause
	}
	if b.muted {
		sound = glyphMuted
	}
	if b.full {
		full = glyphWindow
	}
	if b.titles {
		left = append(left, barButton{label: "Titles", shortcut: "B", key: keyBack, off: b.manual})
	}
	left = append(left, []barButton{
		{glyph: glyphStepBack, shortcut: ",", key: keyStepBack, off: b.manual},
		{glyph: play, shortcut: "Space", key: 32, off: b.manual},
		{glyph: glyphStep, shortcut: ".", key: keyForward, off: b.manual},
	}...)
	if !b.sound && !b.subtitles {
		// In the mode the button locks the pair, as Enter does.
		sync := barButton{label: "Sync", glyph: lockGlyph(b.locked), shortcut: "Y", key: keyManualSync, room: "Sync", keyRoom: "Enter"}
		if b.manual {
			sync.label, sync.shortcut, sync.key = "Lock", "Enter", keySetAnchor
		}
		right = append(right, sync)
	}
	return left, append(right,
		barButton{glyph: sound, shortcut: "M", key: keyMute},
		barButton{glyph: full, shortcut: "F11", key: keyFullscreen},
		barButton{label: "?", shortcut: "?", key: keyHelp})
}

// The comma and period keys. Holding one steps on or plays, so their buttons pass on the
// press and the release themselves, as those of manual sync mode do.
const (
	keyStepBack = 44
	keyForward  = 46
)
