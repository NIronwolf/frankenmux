// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestPeek(t *testing.T) {
	var p peek
	now := time.Unix(100, 0)
	step := func(what string, held time.Duration, down, up bool) {
		t.Helper()
		p.press(now)
		if p.on != down {
			t.Errorf("%s: %t while pressed, want %t", what, p.on, down)
		}
		now = now.Add(held)
		p.release(now)
		if p.on != up {
			t.Errorf("%s: %t after it, want %t", what, p.on, up)
		}
		now = now.Add(time.Second)
	}
	step("a tap shows", 80*time.Millisecond, true, true)
	step("a tap hides", 80*time.Millisecond, true, false)
	step("held", time.Second, true, false)
	step("a tap after that", 80*time.Millisecond, true, true)
	step("held while they are shown", time.Second, true, false)
}

func TestClock(t *testing.T) {
	for _, c := range []struct {
		at, long float64
		want     string
	}{
		{0, 90, "0:00"}, {61.9, 90, "1:01"}, {61.9, 3600, "0:01:01"}, {7325, 7400, "2:02:05"},
		{math.NaN(), 90, "0:00"}, {-1, 90, "0:00"}, {math.Inf(1), 90, "16666:40"},
	} {
		if got := clock(c.at, c.long); got != c.want {
			t.Errorf("%g of %g: %q, want %q", c.at, c.long, got, c.want)
		}
	}
}

// The newest place wins, and a clicked button comes before it.
func TestBarSeek(t *testing.T) {
	for _, v := range []float64{1, 2, 3} {
		barSeek.Store(&barPlace{at: v})
	}
	buttonKeys <- 32
	if k := clickedKey(); k != 32 {
		t.Errorf("first %d, want the button", k)
	}
	if k := clickedKey(); k != keySeekTo {
		t.Errorf("then %d, want the bar", k)
	}
	if to := barSeek.Swap(nil); to == nil || to.at != 3 {
		t.Errorf("the bar asks for %v, want 3", to)
	}
	if k := clickedKey(); k != 0 {
		t.Errorf("at last %d, want nothing", k)
	}
}

func TestRowButtons(t *testing.T) {
	shape := func(b barState) (s string) {
		left, right := rowButtons(b)
		for _, x := range append(left, right...) {
			s += x.shortcut + " "
		}
		return
	}
	for _, c := range []struct {
		b    barState
		want string
	}{
		{barState{}, ", Space . Y M F11 ? "},
		{barState{manual: true}, ", Space . Enter M F11 ? "},
		{barState{sound: true}, ", Space . M F11 ? "},
	} {
		if got := shape(c.b); got != c.want {
			t.Errorf("%+v: %q, want %q", c.b, got, c.want)
		}
	}
}

// The short list has no key whose button is on screen, and has it once that is gone.
func TestKeysWithoutButton(t *testing.T) {
	list := func(b barState, panel bool) string {
		var s []string
		for _, k := range keysWithoutButton(b, panel) {
			s = append(s, k.keys)
		}
		return "|" + strings.Join(s, "|") + "|"
	}
	for _, c := range []struct {
		b           barState
		panel       bool
		has, hasNot []string
	}{
		{barState{}, true, []string{"Down / Up", "Shift+Y", "1 to 9", "Alt+1 to 3", "- / =", "I", "Q"}, []string{"X", "C", "Tab", "T", "M", "Y", "?"}},
		{barState{}, false, []string{"X", "C", "Tab", "G / Shift+G"}, []string{"T"}},
		{barState{sound: true}, true, []string{"Down / Up", "Shift / Alt", "Left / Right", "Shift"}, []string{"T", "- / =", "G", "X"}},
		{barState{sound: true}, false, []string{"T", "- / =", "G"}, []string{"X"}},
		{barState{manual: true}, true, []string{"Shift", "1 to 9", "- / =", "I", "Q"}, []string{"Left / Right", "D", "PgUp / PgDn", "Tab"}},
		{barState{full: true}, false, []string{"X", "I", "Q"}, []string{"C", "Alt+4"}},
	} {
		got := list(c.b, c.panel)
		for _, k := range c.has {
			if !strings.Contains(got, "|"+k+"|") {
				t.Errorf("%+v, panel %t: %q is missing in %s", c.b, c.panel, k, got)
			}
		}
		for _, k := range c.hasNot {
			if strings.Contains(got, "|"+k+"|") {
				t.Errorf("%+v, panel %t: %q is in %s", c.b, c.panel, k, got)
			}
		}
	}
}
