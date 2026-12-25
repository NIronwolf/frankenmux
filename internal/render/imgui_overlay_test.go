// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"testing"
	"time"
)

// The buttons take the mouse only where they are, and keys never.
func TestOverlayWants(t *testing.T) {
	const key, char, button, cursor, leave, scroll = 0, 1, 2, 3, 4, 5 // overlay_event_kind
	ov = overlay{}
	defer func() { ov = overlay{} }()
	check := func(what string, e overlayEvent, want bool) {
		t.Helper()
		if got := overlayWants(e); got != want {
			t.Errorf("%s: wanted=%t", what, got)
		}
	}
	press, release := overlayEvent{kind: button, b: 1}, overlayEvent{kind: button}
	check("pointer with nothing shown", overlayEvent{kind: cursor, x: 15, y: 15}, false)
	check("press with nothing shown", press, false)
	check("release with nothing shown", release, false)
	ov.groups.Store(&[]barRect{{10, 10, 20, 20}})
	check("key", overlayEvent{kind: key, a: 'M', b: 1}, false)
	check("character", overlayEvent{kind: char, a: 'M'}, false)
	check("wheel", overlayEvent{kind: scroll, y: 1}, false)
	check("pointer elsewhere", overlayEvent{kind: cursor, x: 5, y: 5}, false)
	check("press elsewhere", press, false)
	check("the split dragged across a button", overlayEvent{kind: cursor, x: 15, y: 15}, true)
	check("its release there", release, false)
	check("press on a button", overlayEvent{kind: button, b: 1, mods: 1}, true)
	if !ov.shifted.Load() {
		t.Error("Shift was not seen")
	}
	check("pointer off it, still pressed", overlayEvent{kind: cursor, x: 50, y: 50}, true)
	check("release off it", release, true)
	check("pointer elsewhere again", overlayEvent{kind: cursor, x: 60, y: 50}, false)
	check("other mouse button", overlayEvent{kind: button, a: 1, b: 1}, false)
}

func buttonGroups() int {
	if g := ov.groups.Load(); g != nil {
		return len(*g)
	}
	return 0
}

func init() {
	// The groups are left, right and middle; a point in each button, as parts of its group.
	places := map[int][3]float64{
		keyLeftBack: {0, .2, .5}, keyLeftForward: {0, .8, .5},
		keyRightBack: {1, .2, .5}, keyRightForward: {1, .8, .5},
		keySetAnchor: {2, .25, .75}, keyEscape: {2, .9, .75},
		keyLeftRate: {0, .85, .5}, keyRightRate: {1, .85, .5},
	}
	clickButton = func(r anchorRig, key, mods int) error {
		g, p := ov.groups.Load(), places[key]
		if g == nil || len(*g) != 3 {
			return fmt.Errorf("the buttons are not there: %v", g)
		}
		b := (*g)[int(p[0])]
		if (key == keyLeftRate || key == keyRightRate) && (b.y1-b.y0)*4 > b.x1-b.x0 {
			p[1], p[2] = .2, .75 // In a second row.
		}
		x, y := b.x0+p[1]*(b.x1-b.x0), b.y0+p[2]*(b.y1-b.y0)
		injectMouse(x, y, true, mods)
		if e := r.drive(100 * time.Millisecond); e != nil {
			return e
		}
		injectMouse(x, y, false, mods)
		if e := r.drive(100 * time.Millisecond); e != nil {
			return e
		}
		got, side := decodeInput(nextInput())
		if got != key || side != mods {
			return fmt.Errorf("a click for key %d (mods %d) came back as %d (%d)", key, mods, got, side)
		}
		return errFirst(r.dispatch(got, side), r.drive(100*time.Millisecond))
	}
}
