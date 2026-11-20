// SPDX-License-Identifier: GPL-3.0-or-later
//go:build cgo && mpvgl

package render

import (
	"math"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// The same decision through the real core: labelsSerial must agree with what
// framePTS will report once the serial is installed, and an unlabelled serial
// is exactly the case where framePTS would fall back to the stale presentedPTS.
func TestLabelsSerialMatchesFramePTS(t *testing.T) {
	starts := make([]float64, 24)
	for i := range starts {
		starts[i] = float64(i) / 24
	}
	frames, err := timeline.New(starts, 1)
	if err != nil {
		t.Fatal(err)
	}
	newCore := func(cursor timeline.Cursor) *core {
		c := &core{fps: 24, duration: 1, presentedPTS: starts[2]}
		c.src.Timeline = frames
		c.serial = 12
		c.cursor = cursor
		return c
	}
	c := newCore(timeline.Landing(0, 10, 0))
	if !c.labelsSerial(13) {
		t.Fatal("valid cursor must label the newer serial")
	}
	c.serial = 13
	if got := c.framePTS(); got != starts[3] || got == c.presentedPTS {
		t.Fatalf("framePTS %v, want the cursor label %v, not the cached %v", got, starts[3], c.presentedPTS)
	}
	for name, cur := range map[string]timeline.Cursor{
		"zero cursor":    {},
		"invalid anchor": timeline.Landing(math.NaN(), 10, 0),
		"past timeline":  timeline.Landing(0, -100, 0),
	} {
		c := newCore(cur)
		if c.labelsSerial(13) {
			t.Errorf("%s: labelled a serial the cursor cannot resolve", name)
			continue
		}
		c.serial = 13
		if c.framePTS() != c.presentedPTS {
			t.Errorf("%s: expected the presentedPTS fallback, which present must therefore never rely on", name)
		}
	}
}
