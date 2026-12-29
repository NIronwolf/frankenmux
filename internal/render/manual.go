// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Manual sync mode (issue 109): the two pictures are stepped separately until they
// match, and the pair shown is locked as the match for the whole film. This file has
// its keys, buttons and words; render.go has what they do to the players.

// Keys of the mode, as GLFW codes. D and Enter mean something else outside it.
const (
	keyLeftRate     = 83 // S
	keyRightRate    = 75 // K
	keyLeftBack     = 65 // A
	keyLeftForward  = 68 // D
	keyRightBack    = 74 // J
	keyRightForward = 76 // L
)

// manualStep is what one of the four step keys does. Shift makes it a second.
func manualStep(key int) (side int, back, ok bool) {
	switch key {
	case keyLeftBack:
		return 0, true, true
	case keyLeftForward:
		return 0, false, true
	case keyRightBack:
		return 1, true, true
	case keyRightForward:
		return 1, false, true
	}
	return 0, false, false
}

// isStepKey reports whether a key steps or jumps again and again for as long as it is held
// down. The period key plays instead.
func isStepKey(key int, manual bool) bool {
	if manual {
		_, _, ok := manualStep(key)
		return ok
	}
	return key == keyStepBack || key == 262 || key == 263
}

// manualSync is the state of the mode while it is on, with what Cancel restores.
type manualSync struct {
	on      bool
	before  syncRelation
	from    timeline.TimeMap // What the correction so far is counted from.
	at      float64          // A's picture when the mode was turned on.
	playing bool
	undo    *syncRelation // What Backspace went back to, and whether an automatic
	auto    bool          // sync was still wanted, when the mode was turned on.
}

// timeMap is the relation as a map over the whole film, whatever mode made it.
// offsetA is A's content offset.
func (r syncRelation) timeMap(offsetA float64) timeline.TimeMap {
	scale, shift := 1., offsetA-r.offsetB
	if a := r.alignment; a != nil {
		if a.Kind == timeline.WholeFilm {
			return *a.Map
		}
		scale = a.Speed()
		shift = a.Anchors[1] - scale*a.Anchors[0]
	}
	return timeline.TimeMap{Scale: scale, Segments: []timeline.Segment{{Shift: shift}}}
}

// Two films at different picture rates can be matched picture for picture, both then
// playing at the rate of one of them, or by time, each at its own speed. Which one is
// a speed of the map and, for picture for picture, who gives the rate.
type pace int

const (
	paceOwn   pace = iota // Each at its own speed: the same running time.
	paceLeft              // Picture for picture at A's rate.
	paceRight             // Picture for picture at B's rate.
)

// paceOf is the pace of a relation of this scale; rates are the two picture rates.
func paceOf(scale float64, rateOfB bool, rates [2]float64) pace {
	switch {
	case math.Abs(scale*rates[1]/rates[0]-1) > 1e-4:
		return paceOwn
	case rateOfB:
		return paceRight
	}
	return paceLeft
}

// relation is the scale, and whose rate counts, that p stands for.
func (p pace) relation(rates [2]float64) (scale float64, rateOfB bool) {
	if p == paceOwn {
		return 1, false
	}
	return rates[0] / rates[1], p == paceRight
}

// likelyPace is what the running times point to, as in the automatic search.
func likelyPace(durations, rates [2]float64) pace {
	if math.Abs(durations[1]-durations[0]*rates[0]/rates[1]) < math.Abs(durations[1]-durations[0]) {
		return paceLeft
	}
	return paceOwn
}

// atScale is m with another speed. The jumps between its segments stay as they are.
func atScale(m timeline.TimeMap, scale float64) timeline.TimeMap {
	if math.Abs(m.Scale/scale-1) > 1e-4 {
		m = m.Shifted(0)
		m.Scale = scale
	}
	return m
}

// speeds are the two players' speeds under the relation.
func (r syncRelation) speeds() [2]float64 {
	s := syncSpeed(r.alignment)
	if r.rateOfB {
		return [2]float64{1 / s, 1}
	}
	return [2]float64{1, s}
}

// rateName is a picture rate as people write it: 23.976, 25.
func rateName(fps float64) string {
	return strconv.FormatFloat(math.Round(fps*1000)/1000, 'f', -1, 64)
}

// paceText says what p does.
func paceText(p pace, rates [2]float64) string {
	if p == paceOwn {
		return "Each video at its own speed"
	}
	return "Both at " + rateName(rates[p-paceLeft]) + " fps - picture for picture"
}

// notBeforeFirst is the picture shown at p. Before the first step a file can still
// report time zero while its first picture, which starts later, is on screen.
func notBeforeFirst(s timeline.Source, p float64) float64 {
	if len(s.Frames) > 0 {
		return max(p, s.Frames[0].Start)
	}
	return p
}

// movedText says how far B's shown picture is from the one the sync before the mode
// names for A's: seconds is that distance and fps B's picture rate.
func movedText(seconds, fps float64) string {
	n := int(math.Round(math.Abs(seconds) * fps))
	if !timeline.Finite(seconds) || n == 0 {
		return "Not moved"
	}
	way, pictures := "later", "pictures"
	if seconds < 0 {
		way = "earlier"
	}
	if n == 1 {
		pictures = "picture"
	}
	return fmt.Sprintf("B %d %s %s (%.3f s)", n, pictures, way, math.Abs(seconds))
}

// barState is what the buttons in the window need to know.
type barState struct {
	row     bool // The row under the film is there.
	over    bool // It comes and goes over the lower edge of the film: in full screen, and in a window that is all film.
	full    bool // In full screen.
	playing bool
	muted   bool
	locked  bool // A sync of the whole film is in force.

	manual bool       // The mode is on: its buttons are over the picture.
	moved  string     // movedText, while the mode is on.
	rates  [2]float64 // The two picture rates when they differ, so that there is a pace to choose.
	pace   pace

	help  bool // Every button shows its shortcut.
	sound bool // The sound panel is the one in use,

	subtitles bool // or that of the subtitles.

	empty  bool // There is no file yet: only a word about dropping some.
	browse bool // The list of titles is shown.
	titles bool // There is a list to go back to.

	moving  string // movingText.
	asking  bool   // The question before quitting is open,
	builds  bool   // and a final file is being built.
	message string // A sentence over the picture.
	offers  offers

	areas [2]area // What the left and right file cover of the film; empty for no outline.

	bars [2]blackBars // In those files.

	loupe      [2]int // The numbers of the versions it can show, left and right; both zero without it.
	loupeFiles [2]loupeFile

	picture string  // What is said about the picture for a moment.
	fps     float64 // Pictures per second of the left one, 0 if that is not known.

	info [2]releaseInfo // Shown over the left and right half of the film; empty for no.
}

// barButton is a button and the key it stands for. Its face is a sign, a word or both. The key is
// beside that, or it takes its place while the shortcuts are shown.
type barButton struct {
	label    string
	glyph    glyph
	shortcut string // "" for a button that no key stands for now.
	key      int    // 0 does nothing.
	on       bool   // Marked as the choice in force.
	kept     bool   // That is one for the final file.
	main     bool   // The one that goes on, of those together.
	bad      bool   // It deletes, or says that something is marked for that.
	off      bool   // Its key does nothing at the moment.
	dead     bool   // It cannot be pressed at all.
	below    bool   // On a row of its own, for want of room.
	cap      bool   // There is room for the key.
	room     string // Another word it can have: there is always room for it,
	keyRoom  string // and for this key.
	name     string // For the GUI tests, where the shortcut does not name it.
	spread   bool   // The face is at the left end, and the key at the right one.
	tall     bool   // The word is above the key.
	short    bool   // Its sign can do without the word.
}

var (
	barSides = [2][2]barButton{
		{{glyph: glyphStepBack, shortcut: "A", key: keyLeftBack}, {glyph: glyphStep, shortcut: "D", key: keyLeftForward}},
		{{glyph: glyphStepBack, shortcut: "J", key: keyRightBack}, {glyph: glyphStep, shortcut: "L", key: keyRightForward}},
	}
	barMiddle = [2]barButton{{label: "Lock this pair", shortcut: "Enter", key: keySetAnchor}, {label: "Cancel", shortcut: "Esc", key: keyEscape}}
)

// rateButton is the button for the rate of one side's film.
func rateButton(side int, rates [2]float64) barButton {
	return barButton{
		label:    rateName(rates[side]) + " fps",
		shortcut: [2]string{"S", "K"}[side],
		key:      [2]int{keyLeftRate, keyRightRate}[side],
	}
}

// textLine is the mode in one line over the picture, for a build without buttons.
func (b barState) textLine() string {
	s := "Manual sync - " + b.moved
	if b.rates[0] > 0 {
		text, _, _ := strings.Cut(paceText(b.pace, b.rates), " - ")
		s += " - " + text
	}
	return strings.ToUpper(s + " - Enter locks - Escape cancels")
}

// buttonKeys carries clicked buttons, as the key events they stand for, from the
// thread that draws to the playback loop.
var buttonKeys = make(chan int, 16)

// clickedKey is the next clicked button's key event, 0 for none.
func clickedKey() int {
	select {
	case k := <-buttonKeys:
		return k
	default:
	}
	if barSeek.Load() != nil {
		return keySeekTo
	}
	return 0
}
