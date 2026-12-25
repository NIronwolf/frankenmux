// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include "brightness.h"
*/
import "C"
import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// brightOwner is the render owner's half of the brightness measurement. A nil one
// is switched off.
type brightOwner struct {
	guard brightGuard
	queue [2][]brightRaw
	cost  float64 // Time not yet attributed to a picture.
}

func (r *renderOwner) openBrightness() (err error) {
	r.call(func() {
		p := r.panels[0]
		if e := C.bright_open(p); e != 0 {
			err = fmt.Errorf("brightness measurement unavailable: %d", int(e))
			return
		}
		b := &brightOwner{guard: brightGuard{costs: make([]float32, 0, 1<<17)}}
		for i := range b.queue {
			b.queue[i] = make([]brightRaw, 0, brightQueue)
		}
		r.bright = b
	})
	return
}

// closeBrightness frees the GL side. The guard's figures stay for the report.
func (r *renderOwner) closeBrightness() {
	r.call(func() {
		if r.bright != nil {
			r.brightReport = r.bright.guard
			r.bright = nil
			C.bright_close()
		}
	})
}

// draw starts measuring the new picture panel i has just rendered.
func (b *brightOwner) draw(i int, p *C.panel, serial int) {
	if b == nil {
		return
	}
	ok := C.bright_issue(C.int(i), p, C.long(serial)) != 0
	b.cost += float64(C.bright_cost())
	b.guard.picture(b.cost, !ok)
	b.cost = 0
}

// poll collects at most one finished measurement per side and owner tick. Its time
// is charged to the next picture.
func (b *brightOwner) poll() {
	if b == nil {
		return
	}
	for i := range b.queue {
		var s C.bright_sample
		n := C.bright_poll(C.int(i), &s)
		if n < 0 {
			b.guard.reason = "READBACK FAILED"
		}
		if n > 0 && len(b.queue[i]) < brightQueue {
			b.queue[i] = append(b.queue[i], brightRaw{int(s.serial), *(*[autoalign.Blocks * 4]byte)(unsafe.Pointer(&s.rgba))})
		}
	}
	b.cost += float64(C.bright_cost())
}

// measureBrightness files what the last snapshot brought. It returns the number of
// pictures playback dropped during the current run.
func (c *core) measureBrightness() int {
	now := time.Now()
	c.bright.add(c.brightRaw, now)
	c.brightRaw = c.brightRaw[:0]
	return c.bright.settle(c.drops(), now)
}

func (c *core) brightnessSource() timeline.Source {
	return timeline.Source{Frames: c.src.Timeline, IncompleteTiming: c.src.IncompleteTiming, Start: c.startPTS, End: c.duration}
}

// brightnessSide is everything measured of this side so far, for autoalign. rate
// is the file's measured picture rate.
func (c *core) brightnessSide(id string, rate float64) autoalign.Side {
	return c.bright.side(id, c.brightnessSource(), rate, c.isHDR || c.src.HDR)
}

func printBrightness(g brightGuard, cs *[2]core) {
	slices.Sort(g.costs)
	at := func(q float64) float64 {
		if len(g.costs) == 0 {
			return 0
		}
		return 1000 * float64(g.costs[int(q*float64(len(g.costs)-1))])
	}
	fmt.Printf("brightness measured=%d skipped=%d owner_ms_p50=%.3f p99=%.3f max=%.3f limit=%.1f\n", g.measured, g.skipTotal, at(.5), at(.99), at(1), 1000*brightLimit)
	for i := range cs {
		src := cs[i].brightnessSource()
		if len(src.Frames) == 0 {
			fmt.Printf("brightness side=%c pictures=%d covered_s=unknown (no packet index to place them)\n", 'A'+i, cs[i].bright.n)
			continue
		}
		total, spans := cs[i].bright.coverage(src)
		var list strings.Builder
		for k, v := range spans {
			if k == 20 {
				fmt.Fprintf(&list, " and %d more", len(spans)-k)
				break
			}
			fmt.Fprintf(&list, " %.3f-%.3f", v.Start, v.End)
		}
		fmt.Printf("brightness side=%c pictures=%d covered_s=%.3f spans:%s\n", 'A'+i, cs[i].bright.n, total, list.String())
	}
}
