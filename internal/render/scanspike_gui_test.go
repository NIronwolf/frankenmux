// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && scanspike

package render

// S1 spike (#66) measurement driver. Opt-in, opens a (hidden by default) window and
// plays synthetic fixtures at scan speed. Not part of any tier; see
// docs/spikes/scan-readback.md for how it is run and what it measured.
//
//	FRANKENMUX_SCANSPIKE=cells,verify,probe,cycles,drops   phases to run
//	FRANKENMUX_SCANSPIKE_SIZE=1080|4k                      fixture size
//	FRANKENMUX_SCANSPIKE_DIR=<dir>                         fixture cache (kept between runs)
//	FRANKENMUX_SCANSPIKE_SECONDS=600                       fixture length
//	FRANKENMUX_SCANSPIKE_SPEEDS=4,8,16,32                  cell speeds
//	FRANKENMUX_SCANSPIKE_CYCLES=100                        cycles per kind

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

func spikeEnvInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

func spikeFixture(t *testing.T, w, h, seconds int) string {
	t.Helper()
	dir := os.Getenv("FRANKENMUX_SCANSPIKE_DIR")
	if dir == "" {
		dir = guiMediaDir(t)
	}
	list := testmedia.LongShotList(w, h, 24, 1, float64(seconds), false)
	path, truth, err := testmedia.GenerateShots(context.Background(), list, testmedia.VariantA, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture %dx%d %d pictures: %s", w, h, truth.Pictures, path)
	return path
}

func spikeMS(n int) time.Duration { return time.Duration(n) * time.Millisecond }

func ms(v float64) string { return fmt.Sprintf("%.3f", v) }
func pctMS(v []float64, q float64) string {
	if len(v) == 0 {
		return "n/a"
	}
	return ms(pct(v, q) * 1000)
}
func pctRaw(v []float64, q float64) string {
	if len(v) == 0 {
		return "n/a"
	}
	return ms(pct(v, q))
}

// report prints one cell: counters summed over its windows, distributions pooled.
func spikeReport(label string, rs []winResult) {
	var perPic, perTick, iter, drain, gpu, call []float64
	worst := 0.0
	var side [2]sideResult
	starved, errs, over10 := 0, 0, 0
	var ach [2][]float64
	var restoreFail, retries, afterAck, afterAckMax int
	var resid [2][]int
	var settle []float64
	for _, r := range rs {
		perPic = append(perPic, r.perPic...)
		perTick = append(perTick, r.perTick...)
		iter = append(iter, r.iter...)
		drain = append(drain, r.issueToDrain...)
		gpu = append(gpu, r.gpuMS...)
		call = append(call, r.callLat...)
		worst = math.Max(worst, pct(r.perPic, .99))
		starved += r.starved
		if r.err != nil {
			errs++
			if r.err.Error() != "injected scan error" || errs == 1 {
				fmt.Printf("scanspike %s window error: %v\n", label, r.err)
			}
		}
		if !r.restore.ok && len(r.restore.reasons) > 0 {
			restoreFail++
			fmt.Printf("scanspike %s restore: %v\n", label, r.restore.reasons)
		}
		retries += r.restore.landingRetries
		afterAck += r.restore.afterAck
		afterAckMax = max(afterAckMax, r.restore.afterAck)
		if r.restore.audioSettleMS > 0 {
			settle = append(settle, r.restore.audioSettleMS)
		}
		for _, v := range r.iter {
			if v > .010 {
				over10++
			}
		}
		for i := range side {
			s, d := &side[i], r.side[i]
			s.rendered += d.rendered
			s.issued += d.issued
			s.handed += d.handed
			s.lostRing += d.lostRing
			s.lostQueue += d.lostQueue
			s.lostGen += d.lostGen
			s.issueErr += d.issueErr
			s.pollErr += d.pollErr
			s.resolved += d.resolved
			s.unresolved += d.unresolved
			s.unflagged += d.unflagged
			s.pictures += d.pictures
			s.idMismatch += d.idMismatch
			s.idFail += d.idFail
			s.idGaps += d.idGaps
			s.idGapPictures += d.idGapPictures
			s.idDup += d.idDup
			s.dropsDelta += d.dropsDelta
			resid[i] = append(resid[i], d.residual)
			if d.idFirstOff != 0 {
				s.idFirstOff = d.idFirstOff
			}
			s.changedByLate += d.changedByLate
			s.wrongAtResolve += d.wrongAtResolve
			s.wrongFinal += d.wrongFinal
			s.resolvedBeforeDrop += d.resolvedBeforeDrop
			s.refCompared += d.refCompared
			s.refOver2 += d.refOver2
			s.refMaxDiff = max(s.refMaxDiff, d.refMaxDiff)
			if d.achieved > 0 {
				ach[i] = append(ach[i], d.achieved)
			}
		}
	}
	for i := range side {
		s := side[i]
		lost := s.lostRing + s.lostQueue + s.lostGen + s.unresolved
		rate := 0.0
		if s.rendered > 0 {
			rate = 100 * float64(lost) / float64(s.rendered)
		}
		fmt.Printf("scanspike %s side=%c windows=%d rendered=%d issued=%d handed=%d resolved=%d lost_ring=%d lost_queue=%d lost_gen=%d unresolved=%d lost_pct=%.3f unflagged=%d issue_err=%d poll_err=%d achieved_x=%s min_achieved_x=%s pictures=%d\n",
			label, "AB"[i], len(rs), s.rendered, s.issued, s.handed, s.resolved, s.lostRing, s.lostQueue, s.lostGen, s.unresolved, rate, s.unflagged, s.issueErr, s.pollErr, pctRaw(ach[i], .5), minRaw(ach[i]), s.pictures)
		nz, worst := 0, 0
		for _, v := range resid[i] {
			if v != 0 {
				nz++
			}
			if v < 0 {
				v = -v
			}
			worst = max(worst, v)
		}
		fmt.Printf("scanspike %s side=%c source_coverage_residual windows_nonzero=%d/%d worst_abs=%d (expected pictures minus rendered minus drops, per window)\n", label, "AB"[i], nz, len(resid[i]), worst)
		if s.refCompared > 0 || s.idGaps > 0 || s.idDup > 0 || s.wrongAtResolve > 0 || s.dropsDelta > 0 || s.changedByLate > 0 || s.idFail > 0 || s.idFirstOff != 0 {
			fmt.Printf("scanspike %s side=%c verify id_gaps=%d id_gap_pictures=%d id_dup=%d id_fail=%d id_first_off=%d wrong_at_resolve=%d wrong_final=%d wrong_while_drops_at_baseline=%d changed_by_late_notice=%d drops_delta=%d ref_compared=%d ref_max_diff=%d ref_over_2=%d\n",
				label, "AB"[i], s.idGaps, s.idGapPictures, s.idDup, s.idFail, s.idFirstOff, s.wrongAtResolve, s.wrongFinal, s.resolvedBeforeDrop, s.changedByLate, s.dropsDelta, s.refCompared, s.refMaxDiff, s.refOver2)
		}
	}
	fmt.Printf("scanspike %s added_ms_per_picture n=%d p50=%s p99=%s max=%s worst_window_p99=%s | per_tick_ms p50=%s p99=%s max=%s\n",
		label, len(perPic), pctMS(perPic, .5), pctMS(perPic, .99), pctMS(perPic, 1), ms(worst*1000), pctMS(perTick, .5), pctMS(perTick, .99), pctMS(perTick, 1))
	fmt.Printf("scanspike %s owner_iteration_ms n=%d p50=%s p99=%s max=%s over_10ms=%d | issue_to_drain_ms p50=%s p99=%s max=%s | gpu_ms p50=%s p99=%s max=%s\n",
		label, len(iter), pctMS(iter, .5), pctMS(iter, .99), pctMS(iter, 1), over10, pctRaw(drain, .5), pctRaw(drain, .99), pctRaw(drain, 1), pctRaw(gpu, .5), pctRaw(gpu, .99), pctRaw(gpu, 1))
	if len(call) > 0 {
		fmt.Printf("scanspike %s control_latency_ms n=%d p50=%s p99=%s max=%s starved=%d\n", label, len(call), pctRaw(call, .5), pctRaw(call, .99), pctRaw(call, 1), starved)
	}
	fmt.Printf("scanspike %s window_errors=%d restore_failures=%d landing_retries=%d pictures_after_pause_ack=%d (max per window %d) audio_settle_ms p50=%s p99=%s max=%s\n", label, errs, restoreFail, retries, afterAck, afterAckMax, pctRaw(settle, .5), pctRaw(settle, .99), pctRaw(settle, 1))
}

func slicesContains(v []float64, x float64) bool {
	for _, y := range v {
		if y == x {
			return true
		}
	}
	return false
}

func minRaw(v []float64) string {
	if len(v) == 0 {
		return "n/a"
	}
	m := v[0]
	for _, x := range v {
		m = math.Min(m, x)
	}
	return ms(m)
}

func TestScanSpike(t *testing.T) {
	phases := os.Getenv("FRANKENMUX_SCANSPIKE")
	if phases == "" {
		t.Skip("set FRANKENMUX_SCANSPIKE to run the S1 spike")
	}
	w, h := 1920, 1080
	if strings.EqualFold(os.Getenv("FRANKENMUX_SCANSPIKE_SIZE"), "4k") {
		w, h = 3840, 2160
	}
	seconds := spikeEnvInt("FRANKENMUX_SCANSPIKE_SECONDS", 600)
	path := spikeFixture(t, w, h, seconds)
	if strings.Contains(phases, "fixtures") && !strings.Contains(phases, "cells") {
		return
	}
	sp, err := newSpike(spikeSetup{path: path, w: w, h: h, visible: guiVisible(false), k: 4, timerQueries: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sp.close()
	fmt.Printf("scanspike setup size=%dx%d duration=%.3f pictures=%d fps=%.3f\n", w, h, sp.dur, len(sp.cs[0].src.Timeline), sp.cs[0].fps)
	block := w / 16
	sparse := max(1, block/4)
	starts := []float64{20, 200, 380}
	window := func(speed float64, extra func(*winCfg)) []winResult {
		var rs []winResult
		for _, s := range starts {
			c := winCfg{start: [2]float64{s, s + 7}, length: 90, speed: speed, reduce: true, stride: 1, probe: true, skipVerify: true}
			if extra != nil {
				extra(&c)
			}
			rs = append(rs, sp.scanWindow(c))
		}
		return rs
	}
	speeds := []float64{4, 8, 16, 32}
	if v := os.Getenv("FRANKENMUX_SCANSPIKE_SPEEDS"); v != "" {
		speeds = nil
		for _, f := range strings.Split(v, ",") {
			x, _ := strconv.ParseFloat(f, 64)
			speeds = append(speeds, x)
		}
	}
	size := fmt.Sprintf("%dp", h)
	if strings.Contains(phases, "cells") {
		// Warm up: the first window pays one-off costs (shader link, decoder start).
		sp.scanWindow(winCfg{start: [2]float64{5, 5}, length: 5, speed: 8, reduce: true, stride: 1, skipVerify: true})
		type variant struct {
			name   string
			reduce bool
			stride int
			two    bool
			only   []float64
		}
		for _, v := range []variant{
			{"none", false, 1, false, []float64{8, 16}},
			{"full-single-pass", true, 1, false, nil},
			{"full-two-pass", true, 1, true, nil},
			{fmt.Sprintf("sparse-4x4-taps(stride=%d)", sparse), true, sparse, false, []float64{8, 16}},
		} {
			for _, sx := range speeds {
				if v.only != nil && !slicesContains(v.only, sx) {
					continue
				}
				v := v
				spikeReport(fmt.Sprintf("%s speed=%gx reduction=%s", size, sx, v.name), window(sx, func(c *winCfg) { c.reduce, c.stride, c.twopass = v.reduce, v.stride, v.two }))
			}
		}
		for _, sx := range []float64{8, 16} {
			spikeReport(fmt.Sprintf("%s speed=%gx reduction=full-two-pass video-sync=desync", size, sx), window(sx, func(c *winCfg) { c.twopass, c.videoSync = true, "desync" }))
		}
	}
	if strings.Contains(phases, "paced") {
		// What the scan contract's unpaced=1/defer_paced=0 avoids: the same scan with
		// the paced settings (render blocks for each target time; on Windows the hold).
		for _, sx := range []float64{8, 16} {
			spikeReport(fmt.Sprintf("%s speed=%gx reduction=full-two-pass paced(unpaced=0,defer_paced=1)", size, sx), window(sx, func(c *winCfg) { c.twopass, c.paced = true, true }))
		}
	}
	if strings.Contains(phases, "verify") {
		verify := func(label string, sx float64, mod func(*winCfg)) {
			var rs []winResult
			for _, s := range []float64{30, 300} {
				c := winCfg{start: [2]float64{s, s + 11}, length: 45, speed: sx, reduce: true, stride: 1, verify: true, skipVerify: true}
				mod(&c)
				rs = append(rs, sp.scanWindow(c))
			}
			spikeReport(fmt.Sprintf("%s verify speed=%gx reduction=%s", size, sx, label), rs)
		}
		verify("full-single-pass", 8, func(*winCfg) {})
		for _, sx := range []float64{8, 16, 32} {
			verify("full-two-pass", sx, func(c *winCfg) { c.twopass = true })
		}
		verify(fmt.Sprintf("sparse-4x4-taps(stride=%d)", sparse), 8, func(c *winCfg) { c.stride = sparse })
	}
	if strings.Contains(phases, "probe") {
		var rs []winResult
		for n := 0; n < 10; n++ {
			s := float64(10 + n*50)
			rs = append(rs, sp.scanWindow(winCfg{start: [2]float64{s, s + 3}, length: 60, speed: 8, reduce: true, stride: 1, twopass: true, probe: true, skipVerify: true}))
		}
		spikeReport(fmt.Sprintf("%s control-responsiveness speed=8x reduction=full-two-pass (10 windows of 60 s media)", size), rs)
	}
	if strings.Contains(phases, "drops") {
		for _, sx := range []float64{16, 32} {
			for _, pol := range []struct {
				name   string
				policy bool
				delay  time.Duration
			}{{"naive", false, 0}, {"policyS", true, 0}, {"policyS+delay5ms", true, 5 * time.Millisecond}, {"policyS+delay20ms", true, 20 * time.Millisecond}, {"policyS+delay100ms", true, 100 * time.Millisecond}} {
				var rs []winResult
				for _, s := range []float64{30, 300} {
					rs = append(rs, sp.scanWindow(winCfg{start: [2]float64{s, s + 11}, length: 45, speed: sx, reduce: true, stride: 1, twopass: true, verify: true, framedrop: "vo", policyS: pol.policy, delay: pol.delay, skipVerify: true}))
				}
				spikeReport(fmt.Sprintf("%s forced-drops framedrop=vo speed=%gx resolution=%s", size, sx, pol.name), rs)
			}
		}
	}
	if strings.Contains(phases, "cycles") {
		n := spikeEnvInt("FRANKENMUX_SCANSPIKE_CYCLES", 100)
		rng := rand.New(rand.NewSource(66))
		kinds := []string{"cancel", "eof", "error"}
		if v := os.Getenv("FRANKENMUX_SCANSPIKE_KINDS"); v != "" {
			kinds = strings.Split(v, ",")
		}
		for _, kind := range kinds {
			var rs []winResult
			var latency []float64
			failures := 0
			for c := 0; c < n; c++ {
				saveAt := 5 + rng.Float64()*(sp.dur-40)
				// the saved landing: land both cores at their own pictures first
				if e := sp.land([2]float64{saveAt, saveAt + rng.Float64()*5}); e != nil {
					t.Fatalf("%s cycle %d: initial landing: %v", kind, c, e)
				}
				cfg := winCfg{speed: 8, reduce: true, stride: 1, twopass: true, probe: true}
				start := 5 + rng.Float64()*(sp.dur-40)
				cfg.start = [2]float64{start, start + rng.Float64()*3}
				cfg.length = 30
				switch kind {
				case "cancel":
					cfg.cancelAt = spikeMS(150 + rng.Intn(650))
				case "error":
					cfg.errorAt = spikeMS(150 + rng.Intn(450))
				case "eof":
					cfg.toEOF = true
					cfg.start = [2]float64{sp.dur - 2 - rng.Float64(), sp.dur - 2 - rng.Float64()}
				}
				r := sp.scanWindow(cfg)
				rs = append(rs, r)
				if kind == "cancel" {
					latency = append(latency, r.restore.cancelToPaused.Seconds()*1000)
				}
				bad := !r.restore.ok
				switch kind {
				case "cancel":
					bad = bad || !r.cancelled || r.err != nil
				case "error":
					bad = bad || !r.injected
				case "eof":
					bad = bad || r.err != nil
				}
				if bad {
					failures++
					fmt.Printf("scanspike %s cycle=%d kind=%s FAILED err=%v cancelled=%t injected=%t restore=%v\n", size, c, kind, r.err, r.cancelled, r.injected, r.restore.reasons)
				}
			}
			spikeReport(fmt.Sprintf("%s cycles kind=%s n=%d", size, kind, n), rs)
			fmt.Printf("scanspike %s cycles kind=%s exact_restorations=%d/%d\n", size, kind, n-failures, n)
			if len(latency) > 0 {
				fmt.Printf("scanspike %s cancel_to_paused_ms n=%d p50=%s p99=%s max=%s\n", size, len(latency), pctRaw(latency, .5), pctRaw(latency, .99), pctRaw(latency, 1))
			}
		}
	}
}
