// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"math"
	"sync/atomic"
)

// The loupe (issue 196): a part of one of the two pictures, enlarged, at the mouse. Both
// pictures lie in the same canvas, which is as large as the larger file, and the split
// shows the same place of either; so does the loupe. imgui_loupe.go has the drawing.

const keyLoupe = 76 // L

// loupeLook is how the person has set it. Zero is the usual.
type loupeLook struct {
	Times int `json:"times,omitempty"` // A pixel of the canvas is this many pixels of the screen wide.
	Size  int `json:"size,omitempty"`  // Its width and height at 100% display scaling.
}

// loupeNow is the look in force: written by the window thread, read by the render owner.
var loupeNow atomic.Pointer[loupeLook]

func init() { loupeNow.Store(&loupeLook{}) }

const (
	loupeTimes                = 3
	loupeSize                 = 320
	loupeLeastSize, loupeMost = 160, 1200
)

// loupeSteps are the magnifications. Only whole ones have every pixel as wide as the next.
var loupeSteps = []int{1, 2, 3, 4, 5, 6, 8, 10, 12, 16}

// fit is the look with the usual for what is not set, and within the limits.
func (l loupeLook) fit() loupeLook {
	if l.Times <= 0 {
		l.Times = loupeTimes
	}
	if l.Size <= 0 {
		l.Size = loupeSize
	}
	i := 0
	for i+1 < len(loupeSteps) && loupeSteps[i+1] <= l.Times {
		i++
	}
	return loupeLook{loupeSteps[i], max(loupeLeastSize, min(loupeMost, l.Size))}
}

// turned is the look after the wheel went on by so many steps, up being more.
func (l loupeLook) turned(steps int, size bool) loupeLook {
	l = l.fit()
	for ; steps != 0; steps -= sign(steps) {
		if size {
			l.Size = max(loupeLeastSize, min(loupeMost, l.Size+sign(steps)*40))
			continue
		}
		for i, t := range loupeSteps {
			if t == l.Times {
				l.Times = loupeSteps[max(0, min(len(loupeSteps)-1, i+sign(steps)))]
				break
			}
		}
	}
	return l
}

func sign(n int) int {
	if n < 0 {
		return -1
	}
	return 1
}

// filmPixels is where the picture is in the window, in its pixels from the upper left.
type filmPixels struct{ x, y, w, h int }

// canvasPixel is the pixel of the canvas that the window shows at x, y. It counts the rows from
// below and turns them over, as the shader of the picture does (window_open in native.c): where the
// picture is smaller than the canvas, the two ways round to different rows.
func (f filmPixels) canvasPixel(x, y float64, canvas [2]int) (at [2]int, ok bool) {
	u, v := (math.Floor(x)+.5-float64(f.x))/float64(f.w), (float64(f.y+f.h)-math.Floor(y)-.5)/float64(f.h)
	if f.w <= 0 || f.h <= 0 || u < 0 || u >= 1 || v < 0 || v >= 1 {
		return at, false
	}
	return [2]int{int(u * float64(canvas[0])), canvas[1] - 1 - int(v*float64(canvas[1]))}, true
}

// loupeSpan is which pixels of the canvas, which is n wide, the loupe shows around the one at
// at: the first, that after the last, and where these two are in the loupe, which is size pixels
// wide. They can lie a little outside of it. Beyond the canvas there is nothing.
func loupeSpan(at, n, times, size int) (from, to, left, right int) {
	half := size/2/times + 1
	from, to = max(0, at-half), min(n, at+half+1)
	middle := size/2 - times/2 // Where the pixel at at begins.
	return from, to, middle + (from-at)*times, middle + (to-at)*times
}

// How close the loupe comes to a number in a corner of the picture before both go to the
// other corners, and how far it must be for them to come back, at 100% display scaling.
const ticketNear, ticketFar = 16, 60

// ticketsLow is whether the numbers are in the lower corners, for a loupe at l. upper and lower
// are their places in the upper and the lower corners. A loupe near to both leaves them where they are.
func ticketsLow(low bool, l area, upper, lower [2]area, k float64) bool {
	gap := func(places [2]area) float64 {
		return min(l.gap(places[0]), l.gap(places[1]))
	}
	switch {
	case !low:
		return gap(upper) < ticketNear*k && gap(lower) >= ticketNear*k
	default:
		return gap(upper) < ticketFar*k
	}
}

// gap is the distance between two areas, 0 if they touch. An empty one is far from all.
func (a area) gap(b area) float64 {
	if a == (area{}) || b == (area{}) {
		return math.Inf(1)
	}
	return math.Hypot(max(0, a.x0-b.x1, b.x0-a.x1), max(0, a.y0-b.y1, b.y0-a.y1))
}
