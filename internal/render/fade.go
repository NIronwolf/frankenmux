// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"sync/atomic"
	"time"
)

// While the film plays, the controls and the panel fade, each on its own, and come back while the
// mouse is over them. imgui_fade.go has the drawing.

const (
	lightUsual = 42 // Percent.
	dimTime    = 700 * time.Millisecond
	// overTime is how long the controls take to come and go over the film, as in full screen.
	overTime = 500 * time.Millisecond
	areaTime = 400 * time.Millisecond // For the hatching of Info.
)

// lightNow is how much light the controls and the panel keep while the film plays, in percent: at 0 they are gone, at
// 100 they do not fade. Any thread reads it.
var lightNow atomic.Int32

func init() { lightNow.Store(lightUsual) }

// setLight changes it, and has it remembered with the panel's place (panelPlace).
func setLight(percent int) {
	percent = max(0, min(100, percent))
	if int(lightNow.Swap(int32(percent))) != percent {
		rememberLight(percent)
	}
}

// light is what is saved, or the usual.
func (p panelPlace) light() int {
	if p.Light == nil || *p.Light < 0 || *p.Light > 100 {
		return lightUsual
	}
	return *p.Light
}

// towards moves a strength from 0 to 1 on to its goal, by the time that has passed of all.
func towards(now, goal float32, passed, all time.Duration) float32 {
	step := float32(passed) / float32(all)
	if now < goal {
		return min(goal, now+step)
	}
	return max(goal, now-step)
}
