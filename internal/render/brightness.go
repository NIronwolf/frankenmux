// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"slices"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Passive brightness measurement (issue 87, docs/design/auto-alignment.md). The
// render owner measures each picture playback renders; this file decides which
// picture of the file each measurement belongs to, and when to stop measuring.
//
// A picture is identified by counting renders from a verified landing, exactly as
// the playback cursor does. Every seek or step ends the run, and the next verified
// landing starts a new one (a new autoalign generation). Whatever cannot be
// identified for certain is dropped.

const (
	// brightHold is how long a measurement waits before it is kept. mpv reports
	// a dropped picture after the fact, and a drop shifts the count, so every
	// measurement still waiting when a drop is reported is discarded.
	brightHold = 500 * time.Millisecond
	// brightMax bounds one side's memory: about 4.6 hours at 24 pictures per
	// second, 120 MB.
	brightMax   = 400_000
	brightChunk = 4096
	// brightQueue bounds what the render owner holds for the control loop.
	brightQueue = 256
	// brightWaiting is how many measurements are kept between landings. Only the
	// landing picture itself, the newest, can belong to the next run.
	brightWaiting = 16
)

// brightRaw is one measurement as read back: mean R, G, B, x per block.
type brightRaw struct {
	serial int
	rgba   [autoalign.Blocks * 4]byte
}

type brightWait struct {
	brightRaw
	at time.Time
}

// brightPicture is a kept measurement. Luma is in 1/256 display codes.
type brightPicture struct {
	run, serial int32
	luma        [autoalign.Blocks]uint16
}

// brightLog is one side's measurements. Control goroutine only. The zero value is
// switched off and ignores everything.
type brightLog struct {
	on      bool
	open    bool              // The current run's count is known to be right.
	dropped bool              // A drop closed the run; playback goes on, so drops still count.
	drops   int               // The drop count last reported while dropped.
	runs    []timeline.Cursor // The landing each run counts from.
	waiting []brightWait
	kept    [][]brightPicture // Chunks, so that growing never copies.
	n       int
}

// end closes the current run: a seek, a step or a dropped picture makes every
// measurement not yet kept uncertain.
func (b *brightLog) end() {
	b.dropped = false
	if b.open {
		b.open = false
		b.waiting = b.waiting[:0]
	}
}

// land starts a run at a verified landing. A landing with no seek since the last
// one (pause and resume) continues the run.
func (b *brightLog) land(c timeline.Cursor) {
	if !b.on || !c.Valid || (b.open && c.Drops == b.runs[len(b.runs)-1].Drops) {
		return
	}
	b.end()
	b.runs = append(b.runs, c)
	b.open = true
}

func (b *brightLog) add(raw []brightRaw, now time.Time) {
	if !b.on {
		return
	}
	for _, r := range raw {
		b.waiting = append(b.waiting, brightWait{r, now})
	}
	if n := len(b.waiting) - brightWaiting; !b.open && n > 0 {
		b.waiting = append(b.waiting[:0], b.waiting[n:]...)
	}
}

// settle keeps the measurements that have waited long enough and returns how many
// pictures were dropped since the last call. Call it with the drop count as of now, after add.
func (b *brightLog) settle(drops int, now time.Time) int {
	if b.on && b.dropped {
		n := max(0, drops-b.drops)
		b.drops = drops
		return n
	}
	if !b.on || !b.open {
		return 0
	}
	run := b.runs[len(b.runs)-1]
	if drops != run.Drops {
		b.end()
		b.dropped, b.drops = true, drops
		return max(0, drops-run.Drops)
	}
	n := 0
	for ; n < len(b.waiting) && now.Sub(b.waiting[n].at) >= brightHold; n++ {
		if w := &b.waiting[n]; w.serial >= run.Serial {
			b.keep(w)
		}
	}
	b.waiting = append(b.waiting[:0], b.waiting[n:]...)
	return 0
}

func (b *brightLog) keep(w *brightWait) {
	if b.n >= brightMax {
		return
	}
	if b.n%brightChunk == 0 {
		b.kept = append(b.kept, make([]brightPicture, 0, brightChunk))
	}
	p := brightPicture{run: int32(len(b.runs) - 1), serial: int32(w.serial)}
	for i := range p.luma {
		p.luma[i] = uint16(math.Round(256 * float64(autoalign.Luma(w.rgba[4*i], w.rgba[4*i+1], w.rgba[4*i+2]))))
	}
	last := &b.kept[len(b.kept)-1]
	*last = append(*last, p)
	b.n++
}

// snapshot is a copy another goroutine can read while this log grows: kept
// measurements and runs are only ever appended, never changed.
func (b *brightLog) snapshot() brightLog {
	return brightLog{runs: slices.Clone(b.runs), kept: slices.Clone(b.kept), n: b.n}
}

// each visits every kept measurement with the packet index's exact timestamp and
// returns how many have none.
func (b *brightLog) each(src timeline.Source, visit func(p *brightPicture, pts float64)) (unplaced int) {
	for _, chunk := range b.kept {
		for i := range chunk {
			p := &chunk[i]
			run := b.runs[p.run]
			if pts, ok := run.AtSource(src, int(p.serial), run.Drops); ok {
				visit(p, pts)
			} else {
				unplaced++
			}
		}
	}
	return
}

// side hands the measurements over in autoalign's form. src must be the packet
// index: without one no timestamp is exact and there are no samples. Pictures
// skipped inside a run need no entry, autoalign counts them as lost.
func (b *brightLog) side(id string, src timeline.Source, rate float64, hdr bool) autoalign.Side {
	s := autoalign.Side{ID: id, Source: src, Rate: brightRate(rate), HDR: hdr}
	if len(src.Frames) == 0 {
		return s
	}
	s.Samples = make([]autoalign.Sample, 0, b.n)
	s.Unresolved = b.each(src, func(p *brightPicture, pts float64) {
		v := autoalign.Sample{PTS: pts, Gen: uint64(p.run) + 1}
		for k, l := range p.luma {
			v.Luma[k] = float32(l) / 256
		}
		s.Samples = append(s.Samples, v)
	})
	return s
}

// coverage is the time there are measurements for: its length and its spans.
func (b *brightLog) coverage(src timeline.Source) (total float64, spans []autoalign.Span) {
	if len(src.Frames) == 0 {
		return
	}
	seen := make([]bool, len(src.Frames))
	b.each(src, func(_ *brightPicture, pts float64) {
		if n, ok := src.Frames.At(pts); ok {
			seen[n] = true
		}
	})
	for n, ok := range seen {
		if !ok {
			continue
		}
		f := src.Frames[n]
		total += f.End - f.Start
		if n > 0 && seen[n-1] {
			spans[len(spans)-1].End = f.End
		} else {
			spans = append(spans, autoalign.Span{Start: f.Start, End: f.End})
		}
	}
	return
}

// brightRate is the exact form of a measured rate.
func brightRate(fps float64) media.Rational {
	fps = timeline.SnapRate(fps)
	for _, den := range []int64{1, 1001} {
		if n := math.Round(fps * float64(den)); math.Abs(n/float64(den)-fps) < 1e-6 {
			return media.Rational{Num: int64(n), Den: den}
		}
	}
	return media.Rational{Num: int64(math.Round(fps * 1e6)), Den: 1e6}
}

// Limits past which measuring switches itself off for the rest of the session.
const (
	brightWindow     = 480  // Pictures judged together: 10 s of a 24 fps pair.
	brightSlowShare  = .01  // Share over the time limit: the limit is a p99.
	brightSkipShare  = .05  // Share skipped because readback fell behind.
	brightBadWindows = 2    // In a row, so that one hiccup is not a verdict.
	brightDrops      = 3    // Dropped pictures...
	brightDropWindow = 60.0 // ...within this many seconds.
)

// brightLimit is the render-owner time one picture may cost at the 99th percentile,
// in seconds, at every picture size. Dropped pictures are what protects playback;
// this only catches a GPU that is far too slow.
const brightLimit = .003

// brightGuard judges cost and skips. Render owner only.
type brightGuard struct {
	n, slow, skip, bad  int
	reason              string    // Why measuring must stop, or "".
	costs               []float32 // Up to its capacity, for the report's percentiles.
	measured, skipTotal int
}

func (g *brightGuard) picture(cost float64, skipped bool) {
	g.n++
	if skipped {
		g.skip++
		g.skipTotal++
	} else {
		g.measured++
		if len(g.costs) < cap(g.costs) {
			g.costs = append(g.costs, float32(cost))
		}
	}
	if cost > brightLimit {
		g.slow++
	}
	if g.n < brightWindow {
		return
	}
	slow, skip := float64(g.slow) > brightSlowShare*brightWindow, float64(g.skip) > brightSkipShare*brightWindow
	if slow || skip {
		g.bad++
	} else {
		g.bad = 0
	}
	if g.bad >= brightBadWindows && g.reason == "" {
		g.reason = "TOO SLOW ON THIS GPU"
	}
	g.n, g.slow, g.skip = 0, 0, 0
}

// brightDropRate notices playback dropping pictures.
type brightDropRate struct{ at []time.Time }

func (d *brightDropRate) add(n int, now time.Time) bool {
	for range min(n, brightDrops) {
		d.at = append(d.at, now)
	}
	for len(d.at) > 0 && now.Sub(d.at[0]).Seconds() > brightDropWindow {
		d.at = d.at[1:]
	}
	return len(d.at) >= brightDrops
}
