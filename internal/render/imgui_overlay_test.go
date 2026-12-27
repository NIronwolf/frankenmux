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
	ov.groups.Store(&[]barRect{{10, 10, 30, 20}}) // A button with an open area beside it.
	ov.taken.Store(&[]barRect{{10, 10, 20, 20}})
	check("key", overlayEvent{kind: key, a: 'M', b: 1}, false)
	check("character", overlayEvent{kind: char, a: 'M'}, false)
	check("wheel on a button that came under the resting pointer", overlayEvent{kind: scroll, y: 1}, true)
	check("pointer off it", overlayEvent{kind: cursor, x: 5, y: 5}, true)
	check("wheel elsewhere", overlayEvent{kind: scroll, y: 1}, false)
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
	check("pointer on the open area", overlayEvent{kind: cursor, x: 25, y: 15}, true)
	check("press on the open area", press, false)
	check("its release", release, false)
	check("other mouse button", overlayEvent{kind: button, a: 1, b: 1}, false)
	check("wheel on a button", overlayEvent{kind: scroll, y: 1}, true)
	ov.groups.Store(nil)
	ov.taken.Store(nil)
	check("wheel when the button is gone from under the pointer", overlayEvent{kind: scroll, y: 1}, false)
}

func buttonGroups() int {
	if g := ov.groups.Load(); g != nil {
		return len(*g)
	}
	return 0
}

func init() {
	names := map[int]string{
		keyLeftBack: "A", keyLeftForward: "D", keyRightBack: "J", keyRightForward: "L",
		keySetAnchor: "Enter", keyEscape: "Esc", keyLeftRate: "S", keyRightRate: "K",
	}
	clickButton = func(r anchorRig, key, mods int) error {
		var b barRect
		placeHook = func(name string, at barRect) { // On the render owner; read when it is idle.
			if name == names[key] {
				b = at
			}
		}
		injectMouse(1, 1, false, 0)
		currentRenderer.call(forceRedraw)
		e := r.drive(100 * time.Millisecond)
		currentRenderer.call(func() { placeHook = nil })
		if e != nil || b == (barRect{}) {
			return fmt.Errorf("the button for key %d is not there: %v", key, e)
		}
		x, y := (b.x0+b.x1)/2, (b.y0+b.y1)/2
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
