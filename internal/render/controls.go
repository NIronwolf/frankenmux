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

// keyQuit is the decoded key code for quit: Q, or the window's close button.
const keyQuit = 81

// keyEscape gets out of an action in progress, which is a release being dragged or manual
// sync mode; otherwise it does nothing.
const keyEscape = 256

// keyAltDigit is Alt+0, and Alt+1 to Alt+9 follow it. The queue gives them codes of
// their own (ALT_DIGIT in input_queue.h), so they are never taken for a plain digit.
const keyAltDigit = 1000

// Keys for the controls that never touch a core's picture.
const (
	keyDumpOptions = 68  // D
	keyFullscreen  = 300 // F11
	keySizeHalf    = keyAltDigit + 1
	keySizeFull    = keyAltDigit + 2
	keySizeDouble  = keyAltDigit + 3
	keySizeFit     = keyAltDigit + 4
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

// naturalSize is the size of the comparison canvas when A is shown at 100%. The
// canvas has the shape of the larger file, and A lies in it as large as fits.
func naturalSize(a, canvas [2]int) [2]int {
	if a[0] <= 0 || a[1] <= 0 {
		return canvas
	}
	s := math.Max(float64(a[0])/float64(canvas[0]), float64(a[1])/float64(canvas[1]))
	return [2]int{int(math.Round(float64(canvas[0]) * s)), int(math.Round(float64(canvas[1]) * s))}
}

// windowSize is the window content that shows a picture of size natural at scale
// (0: as large as fits) with strip pixels below it and the panel beside it, within
// room. A scale that does not fit becomes the largest that does. The panel is that many
// pixels wide, or a third of the window if that is less (beside in native.c).
func windowSize(natural [2]int, scale float64, room [2]int, strip, panel int) [2]int {
	wide := max(room[0]-panel, room[0]*2/3)
	fit := math.Min(float64(wide)/float64(natural[0]), float64(room[1]-strip)/float64(natural[1]))
	if scale == 0 || scale > fit {
		scale = fit
	}
	w := max(1, int(math.Round(float64(natural[0])*scale)))
	return [2]int{w + min(panel, w/2), max(1, int(math.Round(float64(natural[1])*scale))) + strip}
}

// isUIKey reports whether a control only prints or changes the window, so it
// commutes with every frame-affecting control and may run while a pause
// transaction (quiesce) is still settling. Everything else waits in the input
// backlog so its order against other controls is kept.
func isUIKey(key int) bool {
	_, size := sizeKey(key)
	return size || key == keyDumpOptions || key == keyFullscreen || key == keyPanel || isSoundLevelKey(key) || isHelpKey(key)
}

// keyHelp is the slash key, which with Shift types '?' on a US layout. It is matched by
// code alone, so both '/' and '?' show and hide the keys.
const keyHelp = 47

// isHelpKey reports whether a decoded key code asks for the list of keys.
func isHelpKey(key int) bool { return key == keyHelp }

// glossaryPath is where the help text sends the reader for the meaning of the
// terms in the status line and window title.
const glossaryPath = "docs/status-glossary.md"

// hotkey is one line of the list of keys.
type hotkey struct{ keys, action string }

// keySection is the keys of one panel or mode.
type keySection struct {
	title string
	keys  []hotkey
}

// The one list of keys, which the window shows and helpText prints. Keep it in step with
// dispatchControl in render.go and with docs/build.md.
var (
	pictureKeys = keySection{"Picture panel", []hotkey{
		{"Down / Up", "next / previous release on the right (Shift: on the left)"},
		{"X", "swap left and right"},
		{"G / Shift+G", "pick the right / left release, or take the mark away"},
		{"Mouse on the list", "click: to the right (Shift: to the left); or drag onto either half of the film"},
		{"Mouse on the film", "move the split between left and right"},
		{"Y", "manual sync: step the two pictures until they match"},
		{"Shift+Y", "find the automatic sync again"},
		{"Backspace", "undo the automatic or locked sync"},
		{"Enter", "take the two pictures shown as matching (while paused)"},
		{"Shift+Left / Shift+Right", "right film alone back / forward 5 seconds"},
		{"Shift+, / Shift+.", "right film alone back / forward one picture"},
	}}
	soundKeys = keySection{"Sound panel", []hotkey{
		{"Down / Up", "hear the next / previous sound track (or click it)"},
		{"T", "flip between the last two tracks"},
		{"G", "keep the track, or let it go"},
		{"Shift+G", "make the track the default"},
		{"F / H", "nudge the track 10 ms earlier / later (Shift: 100 ms, Alt: 1 ms)"},
		{"Backspace", "remove the nudge"},
	}}
	manualKeys = keySection{"Manual sync", []hotkey{
		{"A / D", "left picture back / forward one (Shift: one second)"},
		{"J / L", "right picture back / forward one (Shift: one second)"},
		{"S / K", "both at the left / right film's picture rate; again: each at its own speed"},
		{"0 to 9", "jump, keeping the correction so far"},
		{"Enter / Escape", "lock the pair shown for the whole film / cancel"},
	}}
	commonKeys = keySection{"Everywhere", []hotkey{
		{"Tab", "change between the picture panel and the sound panel"},
		{"Space", "pause / resume"},
		{"Left / Right", "back / forward 5 seconds (left film alone with --no-auto-sync)"},
		{", / .", "back / forward one picture; hold . to play (left film alone with --no-auto-sync)"},
		{"0", "back to the start"},
		{"1 to 9", "jump to 10% to 90% of the film"},
		{"PgUp / PgDn", "previous / next chapter"},
		{"M", "sound off / on"},
		{"- / =", "quieter / louder"},
		{"F11", "full screen on / off (picture only)"},
		{"Alt+1 / Alt+2 / Alt+3", "window for a picture at 50% / 100% / 200%, or what fits"},
		{"Alt+4", "window for the largest picture that fits the display"},
		{"C", "show / hide the panel"},
		{"D", "print all mpv options to the console (not in manual sync)"},
		{"?", "show / hide these keys"},
		{"Escape", "get out of manual sync or of dragging a release"},
		{"Q", "quit"},
	}}
)

// keySections is the list of keys with those in use first.
func keySections(manual, sound bool) []keySection {
	switch {
	case manual:
		return []keySection{manualKeys, commonKeys, pictureKeys, soundKeys}
	case sound:
		return []keySection{soundKeys, commonKeys, pictureKeys, manualKeys}
	}
	return []keySection{pictureKeys, commonKeys, soundKeys, manualKeys}
}

// helpText is printed to stdout by the help key where the window cannot show the keys.
func helpText(manual, sound bool) string {
	var b strings.Builder
	b.WriteString("frankenmux wipe hotkeys\n")
	for _, s := range keySections(manual, sound) {
		fmt.Fprintf(&b, "%s\n", s.title)
		for _, h := range s.keys {
			fmt.Fprintf(&b, "  %-26s %s\n", h.keys, h.action)
		}
	}
	fmt.Fprintf(&b, "Terms in the status line and title are explained in %s\n", glossaryPath)
	return b.String()
}
