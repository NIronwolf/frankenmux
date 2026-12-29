// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"sort"
	"strings"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func jumpTarget(digit int, duration float64) (float64, bool) {
	if digit == 0 {
		return 0, true
	}
	if digit < 1 || digit > 9 || duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
		return 0, false
	}
	return duration * (float64(digit) / 10), true
}

// Chapter landings are frame-quantized, so a picture just before a chapter's
// nominal start still counts as that chapter. Going back more than the threshold
// into a chapter returns to its start first, as mpv does.
const (
	chapterLandingTolerance = .25
	chapterBackThreshold    = 5.0
)

// chapterTarget returns the reference-local start of the next or previous
// chapter from pos. Before the first chapter, previous goes home.
func chapterTarget(starts []float64, pos float64, next bool) (float64, bool) {
	if !timeline.Finite(pos) {
		return 0, false
	}
	var s []float64
	for _, v := range starts {
		if timeline.Finite(v) {
			s = append(s, v)
		}
	}
	if len(s) == 0 {
		return 0, false
	}
	sort.Float64s(s)
	if next {
		for _, v := range s {
			if v > pos+chapterLandingTolerance {
				return v, true
			}
		}
		return 0, false
	}
	current := -1
	for i, v := range s {
		if v <= pos+chapterLandingTolerance {
			current = i
		}
	}
	switch {
	case current < 0:
		return 0, true
	case pos-s[current] > chapterBackThreshold:
		return s[current], true
	case current > 0:
		return s[current-1], true
	default:
		return 0, true
	}
}

// repairTargets starts from a paused observation, not an arbitrary seek request.
// Normalize it once before constructing either target: a millisecond-rounded
// observation can be just before its nominal CFR boundary. Strict containment
// of that raw value would move only the reference back by one picture.
func repairTargets(s [2]timeline.Source, alignment *timeline.FrameAlignment, observed float64) [2]float64 {
	reference := s[0].ObservedStart(observed)
	follower, _ := s[1].Target(reference + s[0].Offset)
	if alignment != nil {
		follower, _ = alignment.Target(s, reference)
	}
	return [2]float64{reference, follower}
}

// burstLength limits a forward-step burst to the pictures after index (0-based)
// in a timeline of frames pictures.
func burstLength(want, frames, index int) int {
	return max(0, min(want, frames-1-index))
}

// stepLanding is the encoded ID a single step by delta reaches from id, held
// at the first and last of frames pictures starting at origin.
func stepLanding(id, delta, origin, frames int) int {
	return max(origin, min(origin+frames-1, id+delta))
}

// GLFW key codes stay in the low word; Shift is captured in the queue at press
// time. In particular GLFW_KEY_COMMA is 44, never raw ASCII '<' (60).
func decodeInput(event int) (key, side int) {
	key = event & 0xffff
	if event&0x10000 != 0 {
		side = 1
	}
	return
}

// presentRefresh decides what a present does with one core whose render-owner
// serial (ownerSerial) may have advanced after the control side last
// snapshotted it (snapSerial). It is pure so the interleaving can be tested
// without GL.
//
// refresh reports whether the core must be re-snapshotted before publishing; ok
// reports whether the present may proceed at all. A newer serial is only
// published when the cursor can resolve the PTS of exactly that serial
// (labelled): otherwise the PTS would fall back to the last time-pos event the
// control side drained, which may belong to an older picture, and newer pixels
// would be committed under an older PTS. Withholding changes nothing; the next
// pump snapshots the serial together with freshly drained events.
// refreshAllowed is false where a stale serial is always skipped (Linux).
func presentRefresh(snapSerial, ownerSerial int, labelled, refreshAllowed bool) (refresh, ok bool) {
	if snapSerial == ownerSerial {
		return false, true
	}
	if !refreshAllowed || !labelled {
		return false, false
	}
	return true, true
}

// inputBacklog keeps input events that a bounded wait (quiesce) dequeued so
// the wipe split and quit stay live without reordering controls: the main loop
// dispatches the backlog, in order, before reading new input.
type inputBacklog struct{ events []int }

func (b *inputBacklog) push(event int) { b.events = append(b.events, event) }

// next returns the oldest backlog event, or read() when the backlog is empty.
func (b *inputBacklog) next(read func() int) int {
	if len(b.events) == 0 {
		return read()
	}
	e := b.events[0]
	b.events = b.events[1:]
	return e
}

// keyQuit is the decoded key code for quit: Q, or closing the window from the desktop (Alt+F4).
const keyQuit = 81

// keyEscape gets out of an action in progress, which is a release being dragged or manual
// sync mode; otherwise it does nothing.
const keyEscape = 256

// keyAltDigit is Alt+0, and Alt+1 to Alt+9 follow it. The queue gives them codes of
// their own (ALT_DIGIT in input_queue.h), so they are never taken for a plain digit.
const keyAltDigit = 1000

// Keys for the controls that never touch a core's picture.
const (
	keyFullscreen = 300 // F11
	keySizeHalf   = keyAltDigit + 1
	keySizeFull   = keyAltDigit + 2
	keySizeDouble = keyAltDigit + 3
	keySizeFit    = keyAltDigit + 4
)

// sizeKey is the picture scale a window size key asks for; 0 is as large as fits.
func sizeKey(key int) (scale float64, ok bool) {
	switch key {
	case keySizeHalf:
		return .5, true
	case keySizeFull:
		return 1, true
	case keySizeDouble:
		return 2, true
	case keySizeFit:
		return 0, true
	}
	return 0, false
}

// sharedCanvas is the smallest frame that has the whole image of both files, each as large as the larger one.
// Widescreen films are as wide as each other, as in a cinema with a fixed screen width; an older one beside its
// widened version is as high.
func sharedCanvas(shown [2][2]int) [2]int {
	a, b := shown[0], shown[1]
	switch {
	case a[0] <= 0 || a[1] <= 0:
		return b
	case b[0] <= 0 || b[1] <= 0:
		return a
	}
	shape := func(s [2]int) float64 { return float64(s[0]) / float64(s[1]) }
	narrow, wide := a, b
	if shape(a) > shape(b) {
		narrow, wide = b, a
	}
	if shape(narrow) >= 1.5 || shape(wide) >= 1.9 {
		w := max(a[0], b[0])
		return [2]int{w, int(math.Round(float64(w) / shape(narrow)))}
	}
	h := max(a[1], b[1])
	return [2]int{int(math.Round(float64(h) * shape(wide))), h}
}

// naturalSize is the size of the comparison canvas when A is shown at 100%. A lies in it as large as fits.
func naturalSize(a, canvas [2]int) [2]int {
	if a[0] <= 0 || a[1] <= 0 {
		return canvas
	}
	s := math.Max(float64(a[0])/float64(canvas[0]), float64(a[1])/float64(canvas[1]))
	return [2]int{int(math.Round(float64(canvas[0]) * s)), int(math.Round(float64(canvas[1]) * s))}
}

// roomFor is what a window of w x h has for the film. over is that the controls come and go over it.
type roomFor func(w, h int, over bool) (int, int)

// windowSize is the smallest window, within room, that shows a picture of size natural at scale (0: as large as
// fits). A scale that does not fit becomes the largest one that does. Where the
// controls' height would make the picture smaller, over says that they go over it instead.
func windowSize(natural [2]int, scale float64, room [2]int, space roomFor) (size [2]int, over bool) {
	size, fit := sizeWith(natural, scale, room, space, false)
	if scale == 0 || scale > fit {
		if all, more := sizeWith(natural, scale, room, space, true); more > fit {
			return all, true
		}
	}
	return size, false
}

// sizeWith is that with the controls over the picture or not, and the largest scale that fits.
func sizeWith(natural [2]int, scale float64, room [2]int, space roomFor, over bool) (size [2]int, fit float64) {
	w, h := space(room[0], room[1], over)
	fit = math.Min(float64(w)/float64(natural[0]), float64(h)/float64(natural[1]))
	if scale == 0 || scale > fit {
		scale = fit
	}
	film := [2]int{max(1, int(math.Round(float64(natural[0])*scale))), max(1, int(math.Round(float64(natural[1])*scale)))}
	// All that is beside the film gets smaller with the window, so it is found step by step.
	size = film
	for range 40 {
		w, h := space(size[0], size[1], over)
		if w == film[0] && h == film[1] {
			break
		}
		size[0], size[1] = max(1, size[0]+film[0]-w), max(1, size[1]+film[1]-h)
	}
	return [2]int{min(size[0], room[0]), min(size[1], room[1])}, fit
}

// isUIKey reports whether a control only prints or changes the window, so it
// commutes with every frame-affecting control and may run while a pause
// transaction (quiesce) is still settling. Everything else waits in the input
// backlog so its order against other controls is kept.
func isUIKey(key int) bool {
	_, size := sizeKey(key)
	return size || key == keyInfo || key == keyLoupe || key == keyFullscreen || key == keyPanel || key >= keyPullPanel && key <= keyPanelTop || isSoundLevelKey(key) || isHelpKey(key) || key == keyHelpUp
}

// keyHelp is the slash key, which with Shift types '?' on a US layout. It is matched by
// code alone, so both '/' and '?' show and hide the shortcuts.
const keyHelp = 47

// isHelpKey reports whether a decoded key code asks for the shortcuts.
func isHelpKey(key int) bool { return key == keyHelp }

// glossaryPath is where the help text sends the reader for the meaning of the
// terms in the status line and window title.
const glossaryPath = "docs/status-glossary.md"

// hotkey is one line of the list of keys. edge is its line in the short list in the
// window, which has the keys without a button: "" for one that has a button. panel marks
// those whose button is in the panel, and goes with it.
type hotkey struct {
	keys, action string
	edge         string
	panel        bool
	manual       bool // It works in manual sync mode too.
	window       bool // It does nothing in full screen.
}

// keySection is the keys of one panel or mode.
type keySection struct {
	title string
	keys  []hotkey
}

// The one list of keys: helpText prints all of it, and the window shows the lines with an
// edge text. Keep it in step with
// dispatchControl in render.go and with docs/build.md.
var (
	pictureKeys = keySection{"Picture panel", []hotkey{
		{keys: "Down / Up", action: "next / previous version on the right (Shift: on the left)", edge: "other version (Shift: left)"},
		{keys: "X", action: "swap left and right", edge: "swap left and right", panel: true},
		{keys: "G / Shift+G", action: "pick the right / left version, or take the mark away", edge: "pick the right / left", panel: true},
		{keys: "Del", action: "mark the right version for deletion, or take the mark away; nothing is deleted yet", edge: "mark for deletion, or not"},
		{keys: "Mouse on the list", action: "click: to the right (Shift: to the left); or drag onto either half of the picture"},
		{keys: "Files dropped", action: "added to the list, a folder's videos too; one file dropped on a half of the picture also goes to that side", edge: "added to the list"},
		{keys: "Mouse on the picture", action: "a click lets the split follow it, another holds the split; a drag moves the window; a double click maximizes or restores it"},
		{keys: "Click picture", edge: "let the split go, or hold it"},
		{keys: "Y", action: "manual sync: step the two pictures until they match"},
		{keys: "Shift+Y", action: "find the automatic sync again", edge: "find the sync again"},
		{keys: "Backspace", action: "undo the automatic or locked sync", edge: "undo the sync"},
		{keys: "Enter", action: "take the two pictures shown as matching (while paused)", edge: "these two match (paused)"},
		{keys: "Shift+, / Shift+.", action: "right video alone back / forward one picture"},
		{keys: "Shift", edge: "with , . the right video alone"},
	}}
	soundKeys = keySection{"Sound panel", []hotkey{
		{keys: "Down / Up", action: "hear the next / previous sound track (or click it)", edge: "other sound track"},
		{keys: "T", action: "flip between the last two tracks", edge: "last two tracks", panel: true},
		{keys: "G", action: "keep the track, or let it go", edge: "keep the track", panel: true},
		{keys: "Shift+G", action: "make the track the default (not a commentary)", edge: "make it the default", panel: true},
		{keys: "F / H", action: "nudge the track 10 ms earlier / later (Shift: 100 ms, Alt: 1 ms)", edge: "sound 10 ms earlier / later"},
		{keys: "Backspace", action: "remove the nudge", edge: "remove the nudge", panel: true},
		{keys: "Shift / Alt", edge: "with F H: 100 / 1 ms instead"},
	}}
	subtitleKeys = keySection{"Subtitles panel", []hotkey{
		{keys: "Down / Up", action: "show the next / previous subtitle track (or click it)", edge: "other subtitles"},
		{keys: "O", action: "off: the picture without subtitles", edge: "subtitles off", panel: true},
		{keys: "T", action: "flip between the last two, off included", edge: "last two", panel: true},
		{keys: "G", action: "keep the track, or let it go", edge: "keep the track", panel: true},
		{keys: "Shift+G", action: "make the track the default, or not any more", edge: "make it the default", panel: true},
		{keys: "F / H", action: "nudge the track 10 ms earlier / later (Shift: 100 ms, Alt: 1 ms)", edge: "10 ms earlier / later"},
		{keys: "Backspace", action: "remove the nudge", edge: "remove the nudge", panel: true},
		{keys: "Shift / Alt", edge: "with F H: 100 / 1 ms instead"},
	}}
	manualKeys = keySection{"Manual sync", []hotkey{
		{keys: "A / D", action: "left picture back / forward one (Shift: one second)"},
		{keys: "J / L", action: "right picture back / forward one (Shift: one second)"},
		{keys: "S / K", action: "both at the left / right video's picture rate; again: each at its own speed"},
		{keys: "0 to 9", action: "jump, keeping the correction so far"},
		{keys: "Enter / Escape", action: "lock the pair shown for the whole video / cancel"},
		{keys: "Shift", edge: "with A D J L: one second"},
	}}
	browserKeys = keySection{"List of titles", []hotkey{
		{keys: "Up / Down", action: "previous / next title", edge: "previous / next title"},
		{keys: "PgUp / PgDn", action: "a page up / down", edge: "a page up / down"},
		{keys: "Home / End", action: "first / last title", edge: "first / last title"},
		{keys: "Enter", action: "compare the title's versions (or double-click it)", edge: "compare the versions"},
		{keys: "V", action: "view the title's files, with all there is to say about each", edge: "view files"},
		{keys: "D", action: "mark the title as done, or take the mark away", edge: "done, or not"},
		{keys: "F / Ctrl+F", action: "find: type a part of the title or the year; Enter opens, Escape empties it", edge: "find by title or year"},
		{keys: "Ctrl+Z", action: "undo: a pick, a kept track, a mark for deletion or Done, of any title", edge: "undo"},
		{keys: "Ctrl+Y / Ctrl+Shift+Z", action: "redo", edge: "redo"},
		{keys: "Escape", action: "show all again after a search, or go back from the marked files", edge: "show all again"},
		{keys: "Files dropped", action: "opened right away; for a folder the form to add it opens", edge: "opened; a folder is added"},
		{keys: "Q", edge: "quit"},
	}}
	commonKeys = keySection{"Everywhere", []hotkey{
		{keys: "B", action: "back to the list of titles (not in manual sync)"},
		{keys: "Tab", action: "next panel: picture, sound, subtitles (Shift: back)", edge: "next panel", panel: true},
		{keys: "P", action: "pick the best: the picture and the sound of each language where one version is clearly ahead; never replaces a choice", edge: "pick the best", panel: true},
		{keys: "Ctrl+B", action: "open the form for the final file", edge: "build the final file", panel: true},
		{keys: "Space", action: "pause / resume"},
		{keys: "Left / Right", action: "back / forward 5 seconds (left video alone with --no-auto-sync)", edge: "back / forward 5 seconds"},
		{keys: "Shift+Left / Shift+Right", action: "the same by 1 minute"},
		{keys: "Shift", edge: "with Left Right: 1 minute"},
		{keys: ", / .", action: "back / forward one picture; held down: , goes on back, . plays (left video alone with --no-auto-sync)"},
		{keys: "Ctrl+Z", action: "undo in this title: a pick, a kept track, a mark for deletion, another version on a side"},
		{keys: "Ctrl+Y / Ctrl+Shift+Z", action: "redo"},
		{keys: "0", action: "back to the start", edge: "back to the start", manual: true},
		{keys: "1 to 9", action: "jump to 10% to 90% of the video", edge: "jump to 10% to 90%", manual: true},
		{keys: "PgUp / PgDn", action: "previous / next chapter", edge: "previous / next chapter"},
		{keys: "M", action: "sound off / on"},
		{keys: "- / =", action: "quieter / louder", edge: "quieter / louder", manual: true},
		{keys: "F11", action: "full screen on / off (picture only)"},
		{keys: "Alt+1 / Alt+2 / Alt+3", action: "window for a picture at 50% / 100% / 200%, or what fits"},
		{keys: "Alt+1 to 3", edge: "picture at 50, 100, 200%", manual: true, window: true},
		{keys: "Alt+Enter / Alt+4", action: "window for the largest picture that fits the display"},
		{keys: "Alt+Enter", edge: "largest that fits", manual: true, window: true},
		{keys: "C", action: "show / hide the panel", edge: "show the panel", panel: true, manual: true, window: true},
		{keys: "I", action: "show / hide which files these are and where they are, over the picture", edge: "what is playing", manual: true},
		{keys: "L", action: "loupe on / off at the mouse (not in manual sync): the right version, the left one while Shift is held", edge: "loupe (Shift: left)"},
		{keys: "Wheel / Ctrl+Wheel", action: "with the loupe: closer or less close / larger or smaller loupe", edge: "loupe: closer / size"},
		{keys: "?", action: "show / hide the shortcuts, as a keyboard where the panel is; hold it to look at them"},
		{keys: "Escape", action: "get out of manual sync or of dragging a version"},
		{keys: "Q", action: "quit", edge: "quit", manual: true},
	}}
)

// keysWithoutButton is the short list for the panel and mode in use. The panel's own
// buttons are missing where it is not shown.
func keysWithoutButton(b barState, panel bool) []hotkey {
	first := pictureKeys
	if b.browse {
		var out []hotkey
		for _, k := range browserKeys.keys {
			if k.edge != "" {
				out = append(out, k)
			}
		}
		return out
	}
	switch {
	case b.manual:
		first = manualKeys
	case b.sound:
		first = soundKeys
	case b.subtitles:
		first = subtitleKeys
	}
	var out []hotkey
	for i, s := range []keySection{first, commonKeys} {
		for _, k := range s.keys {
			if k.edge == "" || k.panel && panel || i == 1 && b.manual && !k.manual || b.full && k.window {
				continue
			}
			if k.keys == "- / =" && b.sound && panel {
				continue // Buttons of the sound panel.
			}
			out = append(out, k)
		}
	}
	return out
}

// keySections is the list of keys with those in use first.
func keySections(manual, sound, subtitles bool) []keySection {
	switch {
	case manual:
		return []keySection{manualKeys, commonKeys, pictureKeys, soundKeys, subtitleKeys, browserKeys}
	case sound:
		return []keySection{soundKeys, commonKeys, pictureKeys, subtitleKeys, manualKeys, browserKeys}
	case subtitles:
		return []keySection{subtitleKeys, commonKeys, pictureKeys, soundKeys, manualKeys, browserKeys}
	}
	return []keySection{pictureKeys, commonKeys, soundKeys, subtitleKeys, manualKeys, browserKeys}
}

// helpText is printed to stdout by the help key where the window cannot show the keys.
func helpText(manual, sound, subtitles bool) string {
	var b strings.Builder
	b.WriteString("frankenmux hotkeys\n")
	for _, s := range keySections(manual, sound, subtitles) {
		fmt.Fprintf(&b, "%s\n", s.title)
		for _, h := range s.keys {
			if h.action == "" {
				continue
			}
			fmt.Fprintf(&b, "  %-26s %s\n", h.keys, h.action)
		}
	}
	fmt.Fprintf(&b, "Terms in the status line and title are explained in %s\n", glossaryPath)
	return b.String()
}
