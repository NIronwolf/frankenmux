// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Interactive (non-measurement) runs of the sampled check: anchored sync is
// available seconds after start, before the full packet scan has installed, and
// the full scan then either agrees or sends the relation back to timestamp mode.
// The window is the interactive one (visible), so these run only in the GUI tiers
// (FRANKENMUX_GUI_SYNC=smoke|all) and once each.

func sampledGUIOptions(a, b string) Options {
	return Options{Paths: [2]string{a, b}, Width: 640, Height: 360, CanvasWidth: 320, CanvasHeight: 180}
}

func runSampledExercise(t *testing.T, o Options, exercise func(anchorRig) error) {
	t.Helper()
	controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
		return exercise(anchorRig{cs, dispatch, service, present})
	}
	defer func() { controlExercise = nil }()
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
}

// waitFor drives the rig until cond holds or d passes.
func (r anchorRig) waitFor(d time.Duration, what string, cond func() bool) error {
	for end := time.Now().Add(d); time.Now().Before(end); {
		if err := r.drive(50 * time.Millisecond); err != nil {
			return err
		}
		if cond() {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for %s", what)
}

func sampledFFmpeg(t *testing.T, key string, vf string, extra ...string) string {
	t.Helper()
	return guiFixture(t, key, func(dir string) (string, error) {
		out := filepath.Join(dir, key+".mkv")
		args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24", "-t", "70", "-vf", vf, "-fps_mode", "passthrough"}
		args = append(args, extra...)
		args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-g", "48", "-bf", "0", out)
		if b, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
}

func guiSampledEnabled(t *testing.T) {
	t.Helper()
	if s := guiSyncSetting(); s != "smoke" && s != "all" {
		t.Skip("requires FRANKENMUX_GUI_SYNC=smoke or all on a desktop GUI")
	}
}

// Anchored sync is chosen from the sampled rates while the full index is held
// back (IndexDelay), maps by the measured grid without a packet list, and
// survives the full scan arriving.
func TestSampledAnchoredBeforeFullScan(t *testing.T) {
	guiSampledEnabled(t)
	gen := func(num, den, frames int) string {
		return syncGenerate(t, fmt.Sprintf("sampled-%d-%d", num, den), testmedia.Spec{Width: 320, Height: 180, FPSNum: num, FPSDen: den, Frames: frames})
	}
	a, b := gen(24000, 1001, 1680), gen(25, 1, 1750)
	o := sampledGUIOptions(a, b)
	o.IndexDelay = 4
	runSampledExercise(t, o, func(r anchorRig) error {
		var err error
		if e := r.waitFor(10*time.Second, "anchored sync from the sampled rates", func() bool {
			err = r.dispatch(keySyncMode, 1)
			return err == nil
		}); e != nil {
			return fmt.Errorf("%w (last refusal: %v)", e, err)
		}
		if len(r.cs[0].src.Timeline) != 0 || len(r.cs[1].src.Timeline) != 0 {
			return fmt.Errorf("the full index had already installed: the test did not see the sampled-only state")
		}
		if math.Abs(r.cs[0].alignedFPS-24000./1001) > 1e-9 || r.cs[1].alignedFPS != 25 {
			return fmt.Errorf("declared rates A %v B %v, want the measured 23.976 and 25", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
		}
		if want := (24000. / 1001) / 25; math.Abs(r.playerSpeed(1)-want) > 1e-6 {
			return fmt.Errorf("B speed %v, want %v", r.playerSpeed(1), want)
		}
		if err := r.assertPaused("after the mode change"); err != nil {
			return err
		}
		// The full scan arrives after its delay and the anchored relation stays.
		if e := r.waitFor(12*time.Second, "the full index", func() bool { return len(r.cs[0].src.Timeline) == 1680 && len(r.cs[1].src.Timeline) == 1750 }); e != nil {
			return e
		}
		if r.cs[1].alignedFPS != 25 || r.cs[0].alignedFPS == 0 {
			return fmt.Errorf("the full scan agreed, so the anchored relation must stay: A %v B %v", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
		}
		return nil
	})
}

// Two files of one rate, measured 1e-7 apart: a jump while paused puts B on the same
// picture before the full scan, and playing on from there shows the same ones.
func TestAlmostEqualRatesBeforeFullScan(t *testing.T) {
	guiSampledEnabled(t)
	clean := sampledFFmpeg(t, "sampled-clean", "setpts=PTS")
	o := sampledGUIOptions(clean, clean)
	o.IndexDelay = 15
	var log statusLog
	statusHook = log.add
	defer func() { statusHook = nil }()
	shownIndex := regexp.MustCompile(`INDEX (\d+)`)
	runSampledExercise(t, o, func(r anchorRig) error {
		if e := r.waitFor(5*time.Second, "the sampled rates", func() bool { return r.cs[0].hasGrid && r.cs[1].hasGrid }); e != nil {
			return e
		}
		r.cs[1].grid.Rate = r.cs[0].grid.Rate * (1 - 1e-7)
		together := func(when string) error {
			a, b := r.cs[0].framePTS(), r.cs[1].framePTS()
			if len(r.cs[1].src.Timeline) != 0 || a < 30 || math.Abs(a-b) > .002 {
				return fmt.Errorf("%s: A %v B %v, %d pictures indexed", when, a, b, len(r.cs[1].src.Timeline))
			}
			return nil
		}
		if e := r.dispatch(48+5, 0); e != nil {
			return e
		}
		if e := together("after the jump"); e != nil {
			return e
		}
		// The players are not lined up again by a pause, so from here on it is the picture
		// numbers on the status strip, which are of what is on screen.
		if e := r.dispatch(32, 0); e != nil {
			return e
		}
		first, last := "", ""
		same := func() error {
			n := shownIndex.FindAllStringSubmatch(log.last(), -1)
			if len(n) != 2 || n[0][1] != n[1][1] {
				return fmt.Errorf("while playing, the strip says %q", log.last())
			}
			if last = n[0][1]; first == "" {
				first = last
			}
			return nil
		}
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); {
			if e := errFirst(r.drive(5*time.Millisecond), same()); e != nil {
				return e
			}
		}
		if e := errFirst(r.dispatch(32, 0), r.drive(200*time.Millisecond), same()); e != nil {
			return e
		}
		if first == last || len(r.cs[1].src.Timeline) != 0 {
			return fmt.Errorf("pictures %s to %s, %d indexed: it did not play before the index", first, last, len(r.cs[1].src.Timeline))
		}
		return r.assertPaused("at the end")
	})
}

// One clip in MP4 with exact times and in MKV with whole milliseconds, both fully
// indexed: many pictures start up to half a millisecond later in one of them.
// Both sides show the same picture (its burned-in ID) after a jump, a seek and a step,
// and while playing, whichever is on the left and with an offset of 1.5 ms too, and
// --measure accepts them. Not while an automatic sync is in force, which has its own rule.
func TestExactAndRoundedTimestamps(t *testing.T) {
	guiSampledEnabled(t)
	mkv := syncGenerate(t, "base-"+specKey(syncBaseSpec()), syncBaseSpec())
	mp4 := guiFixture(t, "exact-times", func(dir string) (string, error) {
		raw, out := filepath.Join(dir, "exact-times.h264"), filepath.Join(dir, "exact-times.mp4")
		for _, args := range [][]string{
			{"-i", mkv, "-map", "0:v", "-c", "copy", raw}, // Without times.
			{"-framerate", "24000/1001", "-i", raw, "-c", "copy", "-video_track_timescale", "24000", out},
		} {
			if b, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput(); err != nil {
				return "", fmt.Errorf("%w: %s", err, b)
			}
		}
		return out, nil
	})
	for name, c := range map[string]struct {
		paths  [2]string
		offset float64
	}{"mp4-left": {[2]string{mp4, mkv}, 0}, "mkv-left": {[2]string{mkv, mp4}, 0}, "offset": {[2]string{mp4, mkv}, .0015}} {
		t.Run(name, func(t *testing.T) {
			offsets := [2]float64{0, c.offset}
			if err := Run(Options{Paths: c.paths, ContentOffsets: offsets, Measure: true, Visible: guiVisible(false), Duration: 4, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}); err != nil {
				t.Errorf("--measure: %v", err)
			}
			var log statusLog
			statusHook = log.add
			defer func() { statusHook = nil }()
			// With AutoSync the step keys move both sides, also when no sync is found.
			runAnchorExercise(t, Options{Paths: c.paths, ContentOffsets: offsets, AutoSync: true}, func(r anchorRig) error {
				apart := map[string]int{}
				look := func(what string) {
					if got := r.ids(); got[0] != got[1] || got[0] < 0 {
						apart[what]++
					}
				}
				for d := range 10 {
					if _, e := r.jump(d); e != nil {
						return e
					}
					look("jump")
				}
				for n := 100; n < 112; n++ {
					barSeek.Store(&barPlace{at: float64(n)*1001/24000 + .01})
					if e := errFirst(r.dispatch(keySeekTo, 0), r.drive(50*time.Millisecond)); e != nil {
						return e
					}
					look("seek")
				}
				for range 12 {
					if e := errFirst(r.dispatch(46, 0), r.drive(50*time.Millisecond)); e != nil {
						return e
					}
					look("step")
				}
				if e := r.dispatch(32, 0); e != nil {
					return e
				}
				samples := 0
				for end := time.Now().Add(4 * time.Second); time.Now().Before(end); samples++ {
					if e := r.drive(5 * time.Millisecond); e != nil {
						return e
					}
					look("play")
				}
				t.Logf("pictures apart: %v of 10 jumps, 12 seeks, 12 steps, %d samples of playing", apart, samples)
				if strings.Contains(log.last(), "\nSYNCED ") {
					return fmt.Errorf("an automatic sync is in force, so the test shows nothing")
				}
				if len(r.cs[0].src.Timeline) == 0 || r.cs[0].src.Timeline[1].Start == r.cs[1].src.Timeline[1].Start {
					return fmt.Errorf("the two files are to have different packet times")
				}
				if apart["jump"]+apart["seek"]+apart["step"] > 0 || apart["play"] > samples/50 {
					return fmt.Errorf("the two sides showed different pictures: %v", apart)
				}
				return nil
			})
		})
	}
}

// Two files whose measured rates are too far apart to count as one: by the rates alone
// a jump while paused puts B one picture early. The packets show it, and B is then put right. Without that
// the pair never matches again, and the picture from before the jump stays.
func TestFullScanPutsPausedPairRight(t *testing.T) {
	guiSampledEnabled(t)
	clean := sampledFFmpeg(t, "sampled-clean", "setpts=PTS")
	o := sampledGUIOptions(clean, clean)
	o.IndexDelay = 6
	runSampledExercise(t, o, func(r anchorRig) error {
		if e := r.waitFor(5*time.Second, "the sampled rates", func() bool { return r.cs[0].hasGrid && r.cs[1].hasGrid }); e != nil {
			return e
		}
		r.cs[1].grid.Rate = r.cs[0].grid.Rate * (1 - 1e-4) // .17 of a picture at the end.
		if e := r.dispatch(48+5, 0); e != nil {
			return e
		}
		apart := func() float64 { return r.cs[0].pts() - r.cs[1].pts() }
		if len(r.cs[1].src.Timeline) != 0 || r.cs[0].pts() < 30 || math.Abs(apart()-1./24) > .002 {
			return fmt.Errorf("the jump did not leave B a picture early before the index: A %v B %v", r.cs[0].pts(), r.cs[1].pts())
		}
		if e := r.waitFor(15*time.Second, "the full index", func() bool { return len(r.cs[1].src.Timeline) > 0 }); e != nil {
			return e
		}
		if math.Abs(apart()) > .002 || math.Abs(r.cs[0].framePTS()-r.cs[1].framePTS()) > .002 {
			return fmt.Errorf("the pair is still apart after the index: A %v B %v", r.cs[0].framePTS(), r.cs[1].framePTS())
		}
		return r.assertPaused("after the index")
	})
}

// The label says 24 and the timestamps jitter: the sampled check passes nothing
// to anchor on, but a declared alignment (command line) is in force from the
// start. The full scan finds the grid off by more than a quarter picture and the
// relation returns to timestamp mode.
func TestFullScanSendsBadAnchoredRelationBack(t *testing.T) {
	guiSampledEnabled(t)
	jitter := sampledFFmpeg(t, "sampled-jitter", "settb=1/1000,setpts='N*1000/24+15*sin(N*1.7)'", "-enc_time_base", "1/1000")
	o := sampledGUIOptions(jitter, jitter)
	o.FrameAlignment = &timeline.FrameAlignment{FPS: 24, Anchors: [2]float64{0, 0}}
	o.IndexDelay = 2
	runSampledExercise(t, o, func(r anchorRig) error {
		if r.cs[0].alignedFPS != 24 {
			return fmt.Errorf("the declared alignment is in force at the start")
		}
		if e := r.waitFor(15*time.Second, "the fall back to timestamp mode", func() bool { return r.cs[0].alignedFPS == 0 && r.cs[1].alignedFPS == 0 }); e != nil {
			return e
		}
		if !r.cs[0].mapping().Variable || !r.cs[1].mapping().Variable {
			return fmt.Errorf("the scan found the rate variable, and the mapping does not say so")
		}
		return nil
	})
}

// A dropped picture leaves the pictures on their grid, so the relation stays,
// mapped by the grid instead of by packet index (which a gap would shift).
func TestFullScanKeepsGridMappingAcrossGap(t *testing.T) {
	guiSampledEnabled(t)
	gap := sampledFFmpeg(t, "sampled-gap", "setpts='if(gte(N,1000),PTS+1/24/TB,PTS)'")
	clean := sampledFFmpeg(t, "sampled-clean", "setpts=PTS")
	o := sampledGUIOptions(clean, gap)
	o.FrameAlignment = &timeline.FrameAlignment{FPS: 24, Anchors: [2]float64{0, 0}}
	o.IndexDelay = 1
	runSampledExercise(t, o, func(r anchorRig) error {
		if e := r.waitFor(15*time.Second, "the full index", func() bool { return len(r.cs[1].src.Timeline) > 0 }); e != nil {
			return e
		}
		if len(r.cs[1].src.Timeline) != 1679 || !r.cs[1].gridOnly || r.cs[0].gridOnly {
			return fmt.Errorf("gap file: %d pictures, gridOnly=%v/%v", len(r.cs[1].src.Timeline), r.cs[0].gridOnly, r.cs[1].gridOnly)
		}
		if r.cs[0].alignedFPS != 24 || r.cs[1].alignedFPS != 24 {
			return fmt.Errorf("the relation must stay anchored: A %v B %v", r.cs[0].alignedFPS, r.cs[1].alignedFPS)
		}
		if got := r.cs[1].mapping(); len(got.Frames) != 0 || got.FPS != 24 {
			return fmt.Errorf("B must map by the grid: %d frames, %v fps", len(got.Frames), got.FPS)
		}
		if got := r.cs[0].mapping(); len(got.Frames) == 0 {
			return fmt.Errorf("the clean file keeps its packet list")
		}
		return nil
	})
}

// After the full scan installs, a file with a whole-picture gap or a long first
// interval must still be usable: M enters and re-enters anchored modes and R
// clears a manual rate, starting from timestamp mode (no declared alignment).
// Their packet lists are not one picture per grid step, so the rates come from
// the gap-aware grid and the mapping from the grid, not from DetectRate and the
// packet index.
func TestAnchoredModesAfterFullScanForGapAndLateStart(t *testing.T) {
	guiSampledEnabled(t)
	clean := sampledFFmpeg(t, "sampled-clean", "setpts=PTS")
	files := map[string]string{
		"gap":        sampledFFmpeg(t, "sampled-gap", "setpts='if(gte(N,1000),PTS+1/24/TB,PTS)'"),
		"late-start": sampledFFmpeg(t, "sampled-late", "setpts='if(eq(N,0),PTS,PTS+2/24/TB)'"),
	}
	for name, file := range files {
		t.Run(name, func(t *testing.T) {
			full, err := probe(context.Background(), file)
			if err != nil {
				t.Fatal(err)
			}
			if _, constant := timeline.DetectRate(full.Timeline); constant {
				t.Fatal("premise: DetectRate must call this file variable")
			}
			if g := timeline.Summarize(full.Timeline); !g.Constant || (g.Dropped == 0 && g.LateStart == 0) {
				t.Fatalf("premise: the grid must classify it as regular with a gap or late start: %+v", g)
			}
			o := sampledGUIOptions(clean, file)
			runSampledExercise(t, o, func(r anchorRig) error {
				if e := r.waitFor(15*time.Second, "the full index", func() bool { return len(r.cs[1].src.Timeline) > 0 && len(r.cs[0].src.Timeline) > 0 }); e != nil {
					return e
				}
				if !r.cs[1].gridOnly {
					return fmt.Errorf("the %s file must be grid-mapped", name)
				}
				anchored := func(when string, want bool) error {
					for i := range r.cs {
						if (r.cs[i].alignedFPS > 0) != want {
							return fmt.Errorf("%s: core %d alignedFPS %v, anchored want %v", when, i, r.cs[i].alignedFPS, want)
						}
						if want && math.Abs(r.cs[i].alignedFPS-24) > 1e-9 {
							return fmt.Errorf("%s: core %d rate %v, want the measured 24", when, i, r.cs[i].alignedFPS)
						}
					}
					return nil
				}
				if err := anchored("start", false); err != nil {
					return err
				}
				// M: same cadence, unequal cadence, timestamp, same cadence again.
				for i, want := range []bool{true, true, false, true} {
					if err := r.dispatch(keySyncMode, 1); err != nil {
						return fmt.Errorf("M press %d after installation: %w", i+1, err)
					}
					if err := anchored(fmt.Sprintf("after M press %d", i+1), want); err != nil {
						return err
					}
				}
				// R: sets a manual rate (24, the first that fits) then clears it.
				for i := 1; i <= 2; i++ {
					if err := r.dispatch(keyRateChoice, 0); err != nil {
						return fmt.Errorf("R press %d after installation: %w", i, err)
					}
					if err := anchored(fmt.Sprintf("after R press %d", i), true); err != nil {
						return err
					}
				}
				return r.assertPaused("at the end")
			})
		})
	}
}
