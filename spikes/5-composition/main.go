// SPDX-License-Identifier: GPL-3.0-or-later

// Command spike5 is throwaway measurement code for issue #5 (wipe composition
// and sync). It writes only to the scratch directory given by -dir.
package main

/*
#include "gl.h"
*/
import "C"

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func init() { runtime.LockOSThread() }

var (
	dir     = flag.String("dir", "", "scratch directory for fixtures and outputs")
	visible = flag.Bool("visible", false, "show a window (runtime check) instead of hidden context")
	hwdec   = flag.String("hwdec", "no", "mpv hwdec for perf runs")
	xopt    = flag.String("xopt", "", "extra mpv options k=v,k=v for color references and CLI")
	only    = flag.String("only", "", "restrict sync run to B or A")
)

func main() {
	flag.Parse()
	if *dir == "" || flag.NArg() < 1 {
		fmt.Fprintln(os.Stderr, "usage: spike5 -dir DIR sync|drift|perf|color|wipe|demo")
		os.Exit(2)
	}
	if C.fm_init(1280, 720, boolC(*visible)) != 0 {
		panic("gl init")
	}
	defer C.fm_shutdown()
	ctx := context.Background()
	switch flag.Arg(0) {
	case "sync":
		runSync(ctx)
	case "drift":
		runDrift(ctx)
	case "perf":
		runPerf(ctx)
	case "color":
		runColor(ctx)
	case "wipe":
		runWipe(ctx)
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}

func boolC(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

type pair struct {
	name string
	a, b Src
}

func syncPairs(ctx context.Context) []pair {

	g := func(n string, s testmedia.Spec) Src { x, err := gen(ctx, *dir, n, s); must(err); return x }
	a := g("a23976", sd(24000, 1001, 1440, 0))
	a13 := g("a23976_off13", sd(24000, 1001, 1453, 13))
	b25 := g("b25_off37", sd(25, 1, 1537, 37))
	cutSpec := sd(24000, 1001, 1488, 0)
	cutSpec.CutStart, cutSpec.CutEnd = 600, 648
	acut := g("a23976_cut600_648", cutSpec)
	return []pair{
		{"equal-fps+offset (23.976 vs 23.976 off13)", a, a13},
		{"diff-fps+offset (23.976 vs 25 off37)", a, b25},
		{"cut (23.976 vs 23.976 cut 600-647)", a, acut},
	}
}

func runSync(ctx context.Context) {
	seeks := []float64{3.0, 7.31, 20.02, 33.333, 45.678, 52.1}
	for _, p := range syncPairs(ctx) {
		fmt.Printf("\n### %s\n", p.name)
		if *only == "" || *only == "B" {
			// two-core approach
			dual, err := NewDualRig(p.a, p.b, nil)
			must(err)
			runOps(dual, p, seeks, []string{"naive", "framepts", "halfback"}, []string{"lockstep", "follow"})
			for _, c := range dual.Cores() {
				c.Close()
			}
		}
		if *only == "B" {
			continue
		}
		variants := [][2]string{{"hstack", "0"}, {"hstack", "3"}, {"overlay", "3"}, {"overlay-guard", "3"}}
		if *only == "Aguard" {
			variants = variants[3:]
		}
		for _, v := range variants {
			g := StackGraph(p.a, p.b, "", "", v[0])
			st, err := NewStackRig(p.a, p.b, "A2 "+v[0]+" hsdo="+v[1], g, [][2]string{{"hr-seek-demuxer-offset", v[1]}})
			if err != nil {
				fmt.Println("stack rig:", err)
				continue
			}
			runOps(st, p, seeks, []string{"naive", "framepts", "halfback"}, []string{"-"})
			st.c.Close()
		}
	}
}

func runOps(r Rig, p pair, seeks []float64, seekStrats, stepStrats []string) {
	type stat struct{ n, badA, badB, maxA, maxB int }
	stats := map[string]*stat{}
	rec := func(op, strat string, expA, expB int, settleD time.Duration) {
		ga, gb := r.Shown()
		if _, ok := p.b.PTSOf(expB); !ok && expB >= p.b.Spec.StartOffset {
			fmt.Printf("%-24s %-9s %-7s A at content %d: B has no matching frame (cut); B shows %d (hold) - excluded\n", r.Desc(), strat, op, ga, gb)
			return
		}
		ea, eb := ga-expA, gb-expB
		if expA < 0 {
			ea = 0
		}
		k := op + "/" + strat
		s := stats[k]
		if s == nil {
			s = &stat{}
			stats[k] = s
		}
		s.n++
		if ea != 0 {
			s.badA++
		}
		if eb != 0 {
			s.badB++
		}
		s.maxA = max(s.maxA, abs(ea))
		s.maxB = max(s.maxB, abs(eb))
		tp := r.Cores()[0].Get("time-pos")
		fmt.Printf("%-24s %-9s %-7s expA=%5d gotA=%5d errA=%+d  expB=%5d gotB=%5d errB=%+d  gap=%+7.1fms settle=%4dms time-posA=%s\n",
			r.Desc(), strat, op, expA, ga, ea, expB, gb, eb, gap(p.a, ga, p.b, gb)*1000, settleD.Milliseconds(), tp)
	}
	for _, strat := range seekStrats {
		for _, T := range seeks {
			d := r.Seek(T, strat)
			rec("seek", strat, p.a.IDAt(T), p.b.IDAt(T), d)
		}
	}
	for _, strat := range stepStrats {
		r.Seek(10.0, "framepts")
		for i := 0; i < 10; i++ {
			prev, _ := r.Shown()
			d := r.Step(+1, strat)
			ga, _ := r.Shown()
			rec("step+", strat, prev+1, p.b.IDAt(p.a.ContentTime(ga)), d)
		}
		for i := 0; i < 5; i++ {
			prev, _ := r.Shown()
			d := r.Step(-1, strat)
			ga, _ := r.Shown()
			rec("step-", strat, prev-1, p.b.IDAt(p.a.ContentTime(ga)), d)
		}
	}
	for i := 0; i < 3; i++ {
		r.Seek(15.0+float64(i)*5, "framepts")
		r.Play(1500 * time.Millisecond)
		d := r.Pause(false)
		ga, _ := r.Shown()
		rec("pause", "raw", -1, p.b.IDAt(p.a.ContentTime(ga)), d)
		if _, ok := r.(*DualRig); ok {
			d := r.Pause(true)
			ga, _ := r.Shown()
			rec("pause", "resync", -1, p.b.IDAt(p.a.ContentTime(ga)), d)
		}
	}
	fmt.Printf("SUMMARY %s | %s\n", p.name, r.Desc())
	for k, s := range stats {
		fmt.Printf("  %-18s n=%2d A-mismatch=%d (max %d) B-mismatch=%d (max %d)\n", k, s.n, s.badA, s.maxA, s.badB, s.maxB)
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
