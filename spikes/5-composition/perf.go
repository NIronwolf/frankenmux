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
	"syscall"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func pct(xs []int64, p float64) float64 {
	if len(xs) == 0 {
		return math.NaN()
	}
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return float64(s[int(float64(len(s)-1)*p)]) / 1e6
}

func meanMs(xs []int64) float64 {
	var t int64
	for _, x := range xs {
		t += x
	}
	return float64(t) / float64(max(len(xs), 1)) / 1e6
}

func cpuTime() time.Duration {
	var ru syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

func runPerf(ctx context.Context) {
	type res struct{ w, h, frames int }
	sizes := []res{{1920, 1080, 600}, {3840, 2160, 400}}
	for _, sz := range sizes {
		spec := testmedia.Spec{Width: sz.w, Height: sz.h, FPSNum: 24000, FPSDen: 1001, Frames: sz.frames}
		specB := spec
		specB.Frames += 10
		specB.StartOffset = 10
		a, err := gen(ctx, *dir, fmt.Sprintf("perf%dA", sz.h), spec)
		must(err)
		b, err := gen(ctx, *dir, fmt.Sprintf("perf%dB", sz.h), specB)
		must(err)
		p := pair{fmt.Sprintf("%dx%d 23.976", sz.w, sz.h), a, b}
		dur := 14 * time.Second
		// B: two cores.
		r, err := NewDualRig(a, b, [][2]string{{"hwdec", *hwdec}})
		must(err)
		r.Seek(1.0, "framepts")
		for _, c := range r.Cores() {
			c.decode, c.timeGPU, c.renderNs, c.gpuNs = false, true, nil, nil
		}
		perfLoop(fmt.Sprintf("B dual-core hwdec=%s", *hwdec), p, r, dur)
		for _, c := range r.Cores() {
			c.Close()
		}
		// A2: one core, overlay stack on a 2W canvas. Filters need system-memory frames.
		hw := *hwdec
		if hw != "no" {
			hw = "nvdec-copy"
		}
		g := StackGraph(a, b, "", "", "overlay-guard")
		st, err := NewStackRig(a, b, "A2", g, [][2]string{{"hr-seek-demuxer-offset", "3"}, {"hwdec", hw}})
		if err != nil {
			fmt.Println("A2:", err)
			continue
		}
		st.Seek(1.0, "framepts")
		st.c.decode, st.c.timeGPU, st.c.renderNs, st.c.gpuNs = false, true, nil, nil
		perfLoop(fmt.Sprintf("A2 lavfi overlay-stack hwdec=%s", hw), p, st, dur)
		st.c.Close()
	}
}

func perfLoop(name string, p pair, r Rig, d time.Duration) {
	cs := r.Cores()
	var out C.fm_target
	C.fm_target_new(&out, C.int(p.a.Spec.Width), C.int(p.a.Spec.Height), 0)
	defer C.fm_target_free(&out)
	tp0 := make([]float64, len(cs))
	for i, c := range cs {
		tp0[i], _ = strconv.ParseFloat(c.Get("time-pos"), 64)
		must(c.SetProp("pause", "no"))
	}
	cpu0, start := cpuTime(), time.Now()
	next := start
	var comp []int64
	ticks := 0
	for time.Since(start) < d {
		pumpAll(cs...)
		if time.Now().Before(next) {
			time.Sleep(200 * time.Microsecond)
			continue
		}
		next = next.Add(time.Second / 60)
		ticks++
		C.fm_gpu_begin()
		if dr, ok := r.(*DualRig); ok {
			C.fm_composite(&dr.ca.t, &dr.cb.t, &out, 0.5, 0)
		} else {
			C.fm_composite(&cs[0].t, nil, &out, 0.5, 1)
		}
		comp = append(comp, int64(C.fm_gpu_end()))
		if *visible {
			C.fm_present(&out)
			C.fm_poll()
		}
	}
	wall := time.Since(start)
	cpu := cpuTime() - cpu0
	fmt.Printf("%s | %s | %.1fs wall, process CPU %.2f cores\n", name, p.name, wall.Seconds(), cpu.Seconds()/wall.Seconds())
	for i, c := range cs {
		tp, _ := strconv.ParseFloat(c.Get("time-pos"), 64)
		must(c.SetProp("pause", "yes"))
		fmt.Printf("  core %s: renders=%d (%.1f/s) render-call CPU mean=%.2fms p95=%.2fms max=%.2fms | GPU mean=%.2fms p95=%.2fms | advanced %.2fs | drops frame=%s decoder=%s mistimed=%s delayed=%s hwdec-current=%s\n",
			c.name, c.renders, float64(len(c.renderNs))/wall.Seconds(), meanMs(c.renderNs), pct(c.renderNs, .95), pct(c.renderNs, 1), meanMs(c.gpuNs), pct(c.gpuNs, .95),
			tp-tp0[i], c.Get("frame-drop-count"), c.Get("decoder-frame-drop-count"), c.Get("mistimed-frame-count"), c.Get("vo-delayed-frame-count"), c.Get("hwdec-current"))
	}
	ids := []string{}
	for _, c := range cs {
		c.decode = true
		c.RenderNow()
		ids = append(ids, fmt.Sprint(c.ids))
	}
	fmt.Printf("  sanity: decoded identities after pause %v (A should equal B-10 offset-aligned)\n", ids)
	fmt.Printf("  composite GPU mean=%.3fms p95=%.3fms over %d ticks\n", meanMs(comp), pct(comp, .95), ticks)
}
