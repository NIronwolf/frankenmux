// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

/*
#include "gl.h"
*/
import "C"

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

type sample struct {
	t      float64
	a, b   int
	gap    float64 // s, 0 if the two frames' intervals overlap
	lead   float64 // s, center(B) - center(A) in content time
	tpLead float64 // s, from mpv time-pos (NaN if not sampled)
}

// playAndSample runs both rigs' cores for d, compositing at 60 Hz (or at
// vsync when visible) and recording what each panel shows at each tick.
func playAndSample(r Rig, p pair, d time.Duration, ctrl bool) []sample {
	cs := r.Cores()
	var out C.fm_target
	C.fm_target_new(&out, C.int(p.a.Spec.Width), C.int(p.a.Spec.Height), 0)
	defer C.fm_target_free(&out)
	for _, c := range cs {
		must(c.SetProp("pause", "no"))
	}
	start := time.Now()
	next := start
	var samples []sample
	lastTP := time.Time{}
	corrections := 0
	for time.Since(start) < d {
		pumpAll(cs...)
		if time.Now().Before(next) {
			time.Sleep(200 * time.Microsecond)
			continue
		}
		next = next.Add(time.Second / 60)
		wipe := float32(0.5 + 0.4*math.Sin(time.Since(start).Seconds()))
		if dr, ok := r.(*DualRig); ok {
			C.fm_composite(&dr.ca.t, &dr.cb.t, &out, C.float(wipe), 0)
		} else {
			// The stack target is 2W wide; composite in stacked mode.
			var o2 C.fm_target = out
			C.fm_composite(&cs[0].t, nil, &o2, C.float(wipe), 1)
		}
		if *visible {
			C.fm_present(&out)
			C.fm_poll()
		}
		a, b := r.Shown()
		if a < 0 || b < 0 {
			continue
		}
		s := sample{t: time.Since(start).Seconds(), a: a, b: b, gap: gap(p.a, a, p.b, b),
			lead: (p.b.ContentTime(b) + p.b.Dur()/2) - (p.a.ContentTime(a) + p.a.Dur()/2), tpLead: math.NaN()}
		if dr, ok := r.(*DualRig); ok && time.Since(lastTP) > 250*time.Millisecond {
			lastTP = time.Now()
			ta, _ := strconv.ParseFloat(dr.ca.Get("time-pos"), 64)
			tb, _ := strconv.ParseFloat(dr.cb.Get("time-pos"), 64)
			s.tpLead = (tb + p.b.Align()) - (ta + p.a.Align())
			if ctrl {
				// Proportional speed trim on B from mpv's own clocks; seek if far off.
				e := s.tpLead
				if math.Abs(e) > 0.25 {
					dr.followB()
					must(dr.cb.SetProp("pause", "no"))
					corrections++
				} else {
					must(dr.cb.SetProp("speed", ff(1-math.Max(-0.02, math.Min(0.02, e*0.5)))))
				}
			}
		}
		samples = append(samples, s)
	}
	for _, c := range cs {
		must(c.SetProp("pause", "yes"))
	}
	if ctrl {
		fmt.Printf("  controller seeks: %d\n", corrections)
	}
	return samples
}

func report(name string, p pair, ss []sample) {
	if len(ss) == 0 {
		fmt.Printf("%s: no samples\n", name)
		return
	}
	longest := math.Max(p.a.Dur(), p.b.Dur())
	var zero, le1, le2 int
	var maxGap float64
	gaps := make([]float64, 0, len(ss))
	for _, s := range ss {
		g := math.Abs(s.gap)
		gaps = append(gaps, g)
		if g < 1e-9 {
			zero++
		}
		if g <= longest+1e-9 {
			le1++
		}
		if g <= 2*longest+1e-9 {
			le2++
		}
		maxGap = math.Max(maxGap, g)
	}
	sort.Float64s(gaps)
	p99 := gaps[int(float64(len(gaps)-1)*0.99)]
	// Linear regression of lead over time.
	var sx, sy, sxx, sxy float64
	for _, s := range ss {
		sx += s.t
		sy += s.lead
		sxx += s.t * s.t
		sxy += s.t * s.lead
	}
	n := float64(len(ss))
	slope := (n*sxy - sx*sy) / (n*sxx - sx*sx)
	mean := func(from, to float64) float64 {
		var sum float64
		var k int
		for _, s := range ss {
			if s.t >= from && s.t < to {
				sum += s.lead
				k++
			}
		}
		return sum / float64(max(k, 1))
	}
	var tpMax float64
	for _, s := range ss {
		if !math.IsNaN(s.tpLead) {
			tpMax = math.Max(tpMax, math.Abs(s.tpLead))
		}
	}
	last := ss[len(ss)-1]
	fmt.Printf("%s | %s\n  ticks=%d dur=%.1fs gap=0: %.1f%%  gap<=1frame(%.1fms): %.2f%%  <=2frames: %.2f%%  p99=%.1fms max=%.1fms\n  lead mean first5s=%+.1fms last5s=%+.1fms slope=%+.3f ms/min  |time-pos lead| max=%.1fms  last ids a=%d b=%d\n",
		name, p.name, len(ss), last.t, 100*float64(zero)/n, longest*1000, 100*float64(le1)/n, 100*float64(le2)/n, p99*1000, maxGap*1000,
		mean(0, 5)*1000, mean(last.t-5, last.t+1)*1000, slope*1000*60, tpMax*1000, last.a, last.b)
}

func runDrift(ctx context.Context) {
	ps := syncPairs(ctx)[:2]
	dur := 55 * time.Second
	if *only == "follow" {
		// Start both clocks at the leader's frame start, then play without control.
		p := ps[1]
		r, err := NewDualRig(p.a, p.b, nil)
		must(err)
		r.Seek(2.0, "framepts")
		t0 := time.Now()
		r.followB()
		settle(t0, quiet, r.ca, r.cb)
		ss := playAndSample(r, p, dur, false)
		report(fmt.Sprintf("B dual-core follow-start controller=false visible=%v", *visible), p, ss)
		return
	}
	for _, p := range ps {
		for _, ctrl := range []bool{false, true} {
			if ctrl && *only == "nocontrol" {
				continue
			}
			r, err := NewDualRig(p.a, p.b, nil)
			must(err)
			r.Seek(2.0, "framepts")
			ss := playAndSample(r, p, dur, ctrl)
			report(fmt.Sprintf("B dual-core controller=%v visible=%v", ctrl, *visible), p, ss)
			for _, c := range r.Cores() {
				c.Close()
			}
		}
		g := StackGraph(p.a, p.b, "", "", "overlay-guard")
		st, err := NewStackRig(p.a, p.b, "A2 overlay-guard", g, [][2]string{{"hr-seek-demuxer-offset", "3"}})
		must(err)
		st.Seek(2.0, "framepts")
		report("A2 overlay-guard single core visible="+strconv.FormatBool(*visible), p, playAndSample(st, p, dur, false))
		st.c.Close()
	}
}
