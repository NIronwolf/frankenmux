// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// brightPlayer feeds a brightLog as playback does. The blocks of a picture carry
// its number, so a wrong label shows.
type brightPlayer struct {
	b      brightLog
	src    timeline.Source
	now    time.Time
	serial int
	drops  int
	at     int // Picture on screen.
}

func newBrightPlayer() *brightPlayer {
	p := &brightPlayer{b: brightLog{on: true}, now: time.Unix(0, 0)}
	for i := range 2400 {
		p.src.Frames = append(p.src.Frames, timeline.Frame{Start: float64(i) / 24, End: float64(i+1) / 24})
	}
	return p
}

func (p *brightPlayer) show(n int) {
	p.serial++
	p.at = n
	r := brightRaw{serial: p.serial}
	for i := range r.rgba {
		r.rgba[i] = byte(n)
	}
	p.b.add([]brightRaw{r}, p.now)
	p.b.settle(p.drops, p.now)
	p.now = p.now.Add(time.Second / 24)
}

func (p *brightPlayer) play(n int) {
	for range n {
		p.show(p.at + 1)
	}
}

func (p *brightPlayer) land() {
	p.b.land(timeline.Landing(float64(p.at)/24, p.serial, p.drops))
}

func (p *brightPlayer) seek(n int) {
	p.b.end()
	p.show(n)
	p.land()
}

func (p *brightPlayer) wait() { p.now = p.now.Add(time.Second); p.b.settle(p.drops, p.now) }

func (p *brightPlayer) check(t *testing.T, want ...autoalign.Span) {
	t.Helper()
	s := p.b.side("x", p.src, 24, false)
	for _, v := range s.Samples {
		n, _ := p.src.Frames.At(v.PTS)
		if d := v.Luma[0] - float32(byte(n)); d > .01 || d < -.01 {
			t.Fatalf("picture %d carries the measurement of picture %v", n, v.Luma[0])
		}
	}
	_, got := p.b.coverage(p.src)
	if len(got) != len(want) {
		t.Fatalf("coverage %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != (autoalign.Span{Start: want[i].Start / 24, End: want[i].End / 24}) {
			t.Fatalf("coverage %v, want pictures %v", got, want)
		}
	}
}

func TestBrightnessRuns(t *testing.T) {
	p := newBrightPlayer()
	p.show(0)
	p.land()
	p.play(100)
	p.land() // Pause and resume: same run.
	p.play(100)
	p.wait()
	p.seek(1000)
	p.play(50)
	p.wait()
	p.check(t, autoalign.Span{Start: 0, End: 201}, autoalign.Span{Start: 1000, End: 1051})
	if g := p.b.side("x", p.src, 24, false).Samples; g[0].Gen != g[200].Gen || g[200].Gen == g[201].Gen {
		t.Fatal("a pause must continue the generation and a seek must start one")
	}
}

// Pictures drawn after a seek was issued but before it landed belong to no run,
// and what had not settled before the seek is dropped.
func TestBrightnessSeekWhilePlaying(t *testing.T) {
	p := newBrightPlayer()
	p.show(0)
	p.land()
	p.play(48)
	p.b.end()
	p.play(3)
	p.show(500)
	p.land()
	p.play(24)
	p.wait()
	p.check(t, autoalign.Span{Start: 0, End: 36}, autoalign.Span{Start: 500, End: 525})
}

// A drop is reported after pictures that follow it were measured. None of those may
// be kept, and measuring resumes only at the next landing.
func TestBrightnessLateDropNotice(t *testing.T) {
	p := newBrightPlayer()
	p.show(0)
	p.land()
	p.play(47)
	p.at++ // Dropped, not yet reported.
	p.play(5)
	p.drops++
	if n := p.b.settle(p.drops, p.now); n != 1 {
		t.Fatalf("reported %d drops, want 1", n)
	}
	// Later drops still count, so that measuring can switch itself off.
	p.drops += 2
	if n := p.b.settle(p.drops, p.now); n != 2 {
		t.Fatalf("reported %d further drops, want 2", n)
	}
	p.play(100)
	p.wait()
	p.check(t, autoalign.Span{Start: 0, End: 40})
	p.land()
	p.play(24)
	p.wait()
	if _, spans := p.b.coverage(p.src); len(spans) != 2 {
		t.Fatalf("measuring did not resume at the next landing: %v", spans)
	}
}

// A picture the readback ring refused is a gap inside the run, which autoalign
// counts as lost.
func TestBrightnessSkippedPictureIsLost(t *testing.T) {
	p := newBrightPlayer()
	p.show(0)
	p.land()
	p.play(20)
	p.serial++
	p.at++
	p.play(20)
	p.wait()
	p.check(t, autoalign.Span{Start: 0, End: 21}, autoalign.Span{Start: 22, End: 42})
	if sig := autoalign.Detect(p.b.side("x", p.src, 24, false), autoalign.DefaultParams()); len(sig.Lost) != 1 {
		t.Fatalf("lost %v, want one picture", sig.Lost)
	}
}

func TestBrightnessWithoutIndexOrSwitchedOff(t *testing.T) {
	p := newBrightPlayer()
	p.show(0)
	p.land()
	p.play(40)
	p.wait()
	if s := p.b.side("x", timeline.Source{FPS: 24}, 24, false); len(s.Samples) != 0 {
		t.Fatal("samples were given estimated timestamps")
	}
	off := newBrightPlayer()
	off.b.on = false
	off.show(0)
	off.land()
	off.play(40)
	off.wait()
	if off.b.n != 0 || len(off.b.waiting) != 0 {
		t.Fatal("a switched-off log collected measurements")
	}
}

func TestBrightnessGuard(t *testing.T) {
	run := func(n int, cost float64, every int, skip bool) string {
		g := brightGuard{}
		for i := range n {
			if i%every == 0 {
				g.picture(cost, skip)
			} else {
				g.picture(.0001, false)
			}
		}
		return g.reason
	}
	if r := run(5000, .004, 200, false); r != "" { // 0.5 % slow: p99 is inside.
		t.Errorf("stopped on rare slow pictures: %s", r)
	}
	if run(brightWindow, .004, 10, false) != "" {
		t.Error("stopped on one bad window")
	}
	if run(2*brightWindow, .004, 10, false) == "" {
		t.Error("did not stop when over the time limit")
	}
	if run(2*brightWindow, .0001, 10, true) == "" {
		t.Error("did not stop when readback fell behind")
	}
}

func TestBrightnessDropRate(t *testing.T) {
	var d brightDropRate
	now := time.Unix(0, 0)
	for i := range 10 {
		if d.add(1, now.Add(time.Duration(i)*40*time.Second)) {
			t.Fatal("stopped on rare drops")
		}
	}
	d = brightDropRate{}
	if d.add(0, now) || d.add(2, now) || !d.add(1, now.Add(time.Second)) {
		t.Fatal("three drops in a minute must stop measuring")
	}
}

func TestBrightnessRate(t *testing.T) {
	for fps, want := range map[float64]media.Rational{
		23.976024: {Num: 24000, Den: 1001}, 25: {Num: 25, Den: 1}, 24.0001: {Num: 24, Den: 1}, 23.81: {Num: 23810000, Den: 1000000},
	} {
		if got := brightRate(fps); got != want {
			t.Errorf("%v: %v, want %v", fps, got, want)
		}
	}
}
