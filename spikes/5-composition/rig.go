// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Rig is a two-source comparison: either two cores (approach B) or one core
// rendering a lavfi-complex stack of both sources (approach A2/C).
type Rig interface {
	Seek(T float64, strategy string) time.Duration
	Step(dir int, strategy string) time.Duration
	Play(d time.Duration)
	Pause(resync bool) time.Duration
	Shown() (int, int)
	Cores() []*Core
	Desc() string
}

const quiet = 150 * time.Millisecond

// ---------- Approach B: two cores ----------

type DualRig struct {
	A, B   Src
	ca, cb *Core
}

func NewDualRig(a, b Src, opts [][2]string) (*DualRig, error) {
	ca, err := NewCore("A", a.Spec.Width, a.Spec.Height, 1, opts)
	if err != nil {
		return nil, err
	}
	cb, err := NewCore("B", b.Spec.Width, b.Spec.Height, 1, opts)
	if err != nil {
		return nil, err
	}
	r := &DualRig{A: a, B: b, ca: ca, cb: cb}
	if err := load(a.Path, ca); err != nil {
		return nil, err
	}
	if err := load(b.Path, cb); err != nil {
		return nil, err
	}
	return r, waitLoaded(ca, cb)
}

func (r *DualRig) Desc() string   { return "B dual-core" }
func (r *DualRig) Cores() []*Core { return []*Core{r.ca, r.cb} }
func (r *DualRig) Shown() (int, int) {
	return r.ca.ids[0], r.cb.ids[0]
}

func seekPTS(s Src, T float64, strategy string) float64 {
	if strategy == "naive" {
		return s.NaivePTS(T)
	}
	if strategy == "halfback" {
		p, _ := s.PTSOf(s.IDAt(T))
		return p - s.Dur()/2
	}
	p, _ := s.PTSOf(s.IDAt(T))
	return p
}

func (r *DualRig) Seek(T float64, strategy string) time.Duration {
	t0 := time.Now()
	must(r.ca.Cmd("seek", ff(seekPTS(r.A, T, strategy)), "absolute+exact"))
	must(r.cb.Cmd("seek", ff(seekPTS(r.B, T, strategy)), "absolute+exact"))
	return settle(t0, quiet, r.ca, r.cb)
}

// followB positions B at the frame that must be visible while A shows its
// current frame, using A's reported time-pos (what a product would have).
func (r *DualRig) followB() {
	tp, _ := strconv.ParseFloat(r.ca.Get("time-pos"), 64)
	T := tp + r.A.Align()
	// time-pos is the frame's PTS; snap to the identity to absorb float error.
	T = r.A.ContentTime(r.A.IDAt(T + r.A.Dur()/2))
	id := r.B.IDAt(T)
	p, ok := r.B.PTSOf(id)
	for !ok && id > 0 { // no matching frame (inside B's cut): hold the last frame before it
		id--
		p, ok = r.B.PTSOf(id)
	}
	must(r.cb.Cmd("seek", ff(p), "absolute+exact"))
}

func (r *DualRig) Step(dir int, strategy string) time.Duration {
	cmd := "frame-step"
	if dir < 0 {
		cmd = "frame-back-step"
	}
	t0 := time.Now()
	must(r.ca.Cmd(cmd))
	if strategy == "lockstep" {
		must(r.cb.Cmd(cmd))
		return settle(t0, quiet, r.ca, r.cb)
	}
	settle(t0, quiet, r.ca, r.cb)
	t1 := time.Now()
	r.followB()
	return t1.Sub(t0) + settle(t1, quiet, r.ca, r.cb)
}

func (r *DualRig) Play(d time.Duration) {
	must(r.ca.SetProp("pause", "no"))
	must(r.cb.SetProp("pause", "no"))
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		pumpAll(r.ca, r.cb)
		time.Sleep(300 * time.Microsecond)
	}
}

func (r *DualRig) Pause(resync bool) time.Duration {
	t0 := time.Now()
	must(r.ca.SetProp("pause", "yes"))
	must(r.cb.SetProp("pause", "yes"))
	d := settle(t0, quiet, r.ca, r.cb)
	if resync {
		t1 := time.Now()
		r.followB()
		d = t1.Sub(t0) + settle(t1, quiet, r.ca, r.cb)
	}
	return d
}

// ---------- Approach A2 / C: one core, lavfi-complex stack ----------

type StackRig struct {
	A, B Src
	c    *Core
	desc string
}

// NewStackRig loads A as the main file and B via external-file, then builds
// graph(convA, convB) where both inputs are shifted onto the content-time
// timeline relative to A (B gets +alignB-alignA).
func NewStackRig(a, b Src, desc, graph string, opts [][2]string) (*StackRig, error) {
	o := append([][2]string{{"external-files", b.Path}, {"lavfi-complex", graph}}, opts...)
	c, err := NewCore("S", a.Spec.Width*2, a.Spec.Height, 2, o)
	if err != nil {
		return nil, err
	}
	r := &StackRig{A: a, B: b, c: c, desc: desc}
	if err := load(a.Path, c); err != nil {
		return nil, err
	}
	return r, waitLoaded(c)
}

// StackGraph builds the lavfi-complex string. conv[i] is a per-input filter
// chain (may be empty). B is shifted onto A's PTS timeline, piecewise if B has
// a cut. mode "hstack" emits on the union of timestamps; mode "overlay" pads A
// to double width and overlays B, so output frames follow A's clock only.
func StackGraph(a, b Src, convA, convB, mode string) string {
	shift := b.Align() - a.Align()
	if mode == "overlay-guard" {
		// Container PTS are rounded (1 ms in Matroska); keep B's shifted frames
		// strictly before A's so framesync's "latest <= main PTS" picks the
		// intended frame.
		shift -= 0.002
		mode = "overlay"
	}
	st := fmt.Sprintf("setpts=PTS+%s/TB", ff(shift))
	if b.Spec.CutEnd > b.Spec.CutStart {
		cutPTS, _ := b.PTSOf(b.Spec.CutEnd)
		cutDur := float64(b.Spec.CutEnd-b.Spec.CutStart) * b.Dur()
		st = fmt.Sprintf("setpts=PTS+(%s+if(gte(PTS*TB\\,%s)\\,%s\\,0))/TB", ff(shift), ff(cutPTS-b.Dur()/2), ff(cutDur))
	}
	pa := "[vid1]" + join(convA, "null") + "[a]"
	pb := "[vid2]" + join(convB, st) + "[b]"
	if mode == "overlay" {
		return pa + ";" + pb + ";[a]pad=w=2*iw[ap];[ap][b]overlay=x=W/2:eof_action=repeat[vo]"
	}
	return pa + ";" + pb + ";[a][b]hstack=inputs=2[vo]"
}

func join(parts ...string) string {
	out := []string{}
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

func (r *StackRig) Desc() string      { return r.desc }
func (r *StackRig) Cores() []*Core    { return []*Core{r.c} }
func (r *StackRig) Shown() (int, int) { return r.c.ids[0], r.c.ids[1] }

func (r *StackRig) Seek(T float64, strategy string) time.Duration {
	t0 := time.Now()
	// The output timeline is A's PTS timeline.
	must(r.c.Cmd("seek", ff(seekPTS(r.A, T, strategy)), "absolute+exact"))
	return settle(t0, quiet, r.c)
}

func (r *StackRig) Step(dir int, _ string) time.Duration {
	cmd := "frame-step"
	if dir < 0 {
		cmd = "frame-back-step"
	}
	t0 := time.Now()
	must(r.c.Cmd(cmd))
	return settle(t0, quiet, r.c)
}

func (r *StackRig) Play(d time.Duration) {
	must(r.c.SetProp("pause", "no"))
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		pumpAll(r.c)
		time.Sleep(300 * time.Microsecond)
	}
}

func (r *StackRig) Pause(bool) time.Duration {
	t0 := time.Now()
	must(r.c.SetProp("pause", "yes"))
	return settle(t0, quiet, r.c)
}

func ff(f float64) string { return strconv.FormatFloat(f, 'f', 6, 64) }

func must(err error) {
	if err != nil {
		panic(err)
	}
}
