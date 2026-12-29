// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// The keyboard has the keys that act on a page, and no others.
func TestBoardKeys(t *testing.T) {
	for _, c := range []struct {
		name        string
		b           barState
		alone       bool
		title       string
		has, hasNot string
	}{
		{"picture", barState{titles: true}, false, "Picture panel", "X G Y L B C I M Q 0 9 Space Tab Enter Backspace Shift", "T F H O A D Esc"},
		{"one file", barState{}, true, "Picture panel", "G L C I", "X Y B Enter Backspace T"},
		{"sound", barState{sound: true}, false, "Sound panel", "T G F H Backspace Tab", "X Y O Enter"},
		{"subtitles", barState{sound: true, subtitles: true}, false, "Subtitles panel", "T G F H O Backspace", "X Y Enter"},
		{"by hand", barState{manual: true, titles: true}, false, "Sync by hand", "A D J L Enter Esc Y 0 C I M", "S K X G B T Space Tab , ."},
		{"by hand, two rates", barState{manual: true, rates: [2]float64{24, 25}}, false, "Sync by hand", "S K", "X"},
	} {
		rows, others := boardKeys(c.b, c.alone)
		does, title := map[string]string{}, ""
		for i, row := range rows {
			var wide float32
			for _, k := range row {
				if k.wide < 0 {
					title = k.name
				} else if k.name != "" {
					does[k.name] = k.does
				}
				wide += float32(math.Abs(float64(k.wide)))
			}
			// All rows end at the same place, more or less: the gaps between keys are not in here.
			if wide < 11 || wide > 15 {
				t.Errorf("%s: row %d is %.2f keys wide", c.name, i, wide)
			}
		}
		if title != c.title {
			t.Errorf("%s: the title is %q", c.name, title)
		}
		for _, k := range strings.Fields(c.has) {
			if does[k] == "" {
				t.Errorf("%s: %s does nothing", c.name, k)
			}
		}
		for _, k := range strings.Fields(c.hasNot) {
			if does[k] != "" {
				t.Errorf("%s: %s says %q", c.name, k, does[k])
			}
		}
		if n := strings.Count(fmt.Sprint(others), "Ctrl+"); n != map[bool]int{true: 0, false: 2}[c.b.manual] {
			t.Errorf("%s: %d keys for undo and redo", c.name, n)
		}
		for _, k := range others {
			if k.name == "Del" && c.title != "Picture panel" {
				t.Errorf("%s has Del", c.name)
			}
		}
	}
	_, full := boardKeys(barState{full: true}, false)
	for _, k := range full {
		if strings.HasPrefix(k.name, "Alt+") {
			t.Errorf("full screen has %s, which does nothing there", k.name)
		}
	}
}
