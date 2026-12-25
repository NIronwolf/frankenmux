// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"math"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/autoalign"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// T6 of docs/design/auto-alignment.md, passive part: play, pause, step, seek, change
// the sync mode and reach the end of file like a viewer, then check every measured
// picture against an independent ffmpeg reduction of the same file, and the detected
// cuts and flashes against the fixture's truth.
//
//	FRANKENMUX_GUI_BRIGHTNESS=1080|4k go test -tags mpvgl ./internal/render -run TestPassiveBrightness -v -count=1
func TestPassiveBrightness(t *testing.T) {
	w, h := 1920, 1080
	switch os.Getenv("FRANKENMUX_GUI_BRIGHTNESS") {
	case "1080":
	case "4k":
		w, h = 3840, 2160
	default:
		t.Skip("requires FRANKENMUX_GUI_BRIGHTNESS=1080 or 4k on a desktop GUI")
	}
	var paths [2]string
	var truth [2]testmedia.ShotTruth
	rates := [2]int{24, 25}
	for i, fps := range rates {
		var err error
		if paths[i], truth[i], err = testmedia.GenerateShots(context.Background(), brightnessShots(w, h, fps), testmedia.VariantA, t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
	var sides [2]autoalign.Side
	var cost brightGuard
	controlExercise = func(cs *[2]core, dispatch func(int, int) error, service func() error, present func()) error {
		r := anchorRig{cs, dispatch, service, present}
		do := func(f func() error) {
			t.Helper()
			if e := f(); e != nil {
				t.Fatal(e)
			}
		}
		key := func(k int) { t.Helper(); do(func() error { return r.dispatch(k, 0) }) }
		drive := func(s float64) {
			t.Helper()
			do(func() error { return r.drive(time.Duration(s * float64(time.Second))) })
		}
		do(func() error {
			return r.waitFor(30*time.Second, "packet index", func() bool { return len(cs[0].src.Timeline) > 0 && len(cs[1].src.Timeline) > 0 })
		})
		key(48) // Start of the file.
		key(32)
		drive(14)
		key(32) // Pause, resume.
		drive(1)
		key(32)
		drive(3)
		key(53) // 50 %, while playing.
		drive(4)
		key(keySyncMode)
		drive(4)
		key(keySyncMode)
		drive(4)
		key(32)
		key(46) // Step A twice, then go on.
		key(46)
		drive(1)
		key(57) // 90 %, then into the end of the file.
		key(32)
		drive(8)
		for i := range sides {
			sides[i] = cs[i].brightnessSide(paths[i], float64(rates[i]))
		}
		if !cs[0].bright.on {
			t.Error("measuring stopped by itself")
			cost = currentRenderer.brightReport
			printBrightness(cost, cs)
			return nil
		}
		currentRenderer.call(func() {
			cost = currentRenderer.bright.guard
			cost.costs = slices.Clone(cost.costs)
			currentRenderer.bright.guard.reason = "TOO SLOW ON THIS GPU" // Now make it stop by itself.
		})
		printBrightness(cost, cs)
		key(48)
		before, shown := cs[0].bright.n, cs[0].serial
		key(32)
		drive(2)
		if cs[0].bright.on || cs[0].bright.n != before || cs[0].serial < shown+24 {
			t.Errorf("after the stop: on=%t, %d new measurements, %d pictures played", cs[0].bright.on, cs[0].bright.n-before, cs[0].serial-shown)
		}
		return nil
	}
	defer func() { controlExercise = nil }()
	if err := Run(Options{Paths: paths, Width: 1280, Height: 720, VSync: guiVSync()}); err != nil {
		t.Fatal(err)
	}
	for i, s := range sides {
		checkBrightnessSamples(t, paths[i], s)
		checkBrightnessEvents(t, s, truth[i])
	}
	if cost.skipTotal*100 > cost.measured {
		t.Errorf("%d of %d pictures skipped", cost.skipTotal, cost.measured+cost.skipTotal)
	}
	slices.Sort(cost.costs)
	if p99 := cost.costs[len(cost.costs)*99/100]; float64(p99) > brightLimit {
		t.Errorf("owner time p99 %.3f ms is over the limit", p99*1000)
	}
}

// brightnessShots is a minute of irregular cuts with a flash in every fifth shot.
func brightnessShots(w, h, fps int) testmedia.ShotList {
	l := testmedia.ShotList{Width: w, Height: h, FPSNum: fps, FPSDen: 1, Audio: true}
	for i := range 30 {
		s := testmedia.Shot{Seconds: 1.4 + .3*float64(i*i%5), Look: i % 8}
		if i%5 == 2 {
			s.Flash = 1
		}
		l.Shots = append(l.Shots, s)
	}
	return l
}

func checkBrightnessSamples(t *testing.T, path string, s autoalign.Side) {
	t.Helper()
	raw, err := exec.Command("ffmpeg", "-v", "error", "-i", path, "-map", "0:v:0", "-fps_mode", "passthrough", "-vf", "scale=in_color_matrix=bt709:in_range=tv:out_range=pc:flags=accurate_rnd+full_chroma_int,format=rgb24,scale=160:90:flags=area,scale=16:9:flags=area", "-pix_fmt", "rgb24", "-f", "rawvideo", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	reference := func(n int) (v [autoalign.Blocks]float32) {
		p := raw[n*autoalign.Blocks*3:]
		for k := range v {
			v[k] = autoalign.Luma(p[3*k], p[3*k+1], p[3*k+2])
		}
		return
	}
	far := func(a, b [autoalign.Blocks]float32) (worst, sum float64) {
		for k := range a {
			d := math.Abs(float64(a[k] - b[k]))
			worst, sum = max(worst, d), sum+d
		}
		return
	}
	frames := len(raw) / (autoalign.Blocks * 3)
	if frames != len(s.Source.Frames) || len(s.Samples) < 24*25 || s.Unresolved > 0 {
		t.Fatalf("%d reference pictures, %d in the index, %d samples, %d unresolved", frames, len(s.Source.Frames), len(s.Samples), s.Unresolved)
	}
	worst, wrong := 0.0, 0
	for _, v := range s.Samples {
		n, ok := s.Source.Frames.At(v.PTS)
		if !ok {
			t.Fatalf("no picture at %f", v.PTS)
		}
		w, own := far(v.Luma, reference(n))
		worst = max(worst, w)
		// The burned-in frame code changes on every picture, so the picture's own
		// reference must be nearer than its neighbours'.
		for _, m := range []int{n - 1, n + 1} {
			if m >= 0 && m < frames {
				if _, d := far(v.Luma, reference(m)); d < own {
					wrong++
					break
				}
			}
		}
	}
	t.Logf("%d samples, largest block difference from ffmpeg %.2f codes, %d nearer to a neighbour", len(s.Samples), worst, wrong)
	if worst > 3 || wrong > 0 {
		t.Errorf("largest difference %.2f codes (limit 3), %d samples nearer to a neighbouring picture (limit 0)", worst, wrong)
	}
}

func checkBrightnessEvents(t *testing.T, s autoalign.Side, truth testmedia.ShotTruth) {
	t.Helper()
	sig := autoalign.Detect(s, autoalign.DefaultParams())
	// Truth inside the measured spans, away from their edges.
	inside := func(n int) bool {
		for _, v := range sig.Measured {
			if s.Source.Frames[n].Start > v.Start+.2 && s.Source.Frames[n].Start < v.End-.2 {
				for _, seam := range sig.Seams {
					if math.Abs(seam.Start-s.Source.Frames[n].Start) < .2 {
						return false
					}
				}
				return true
			}
		}
		return false
	}
	var want, got []int
	for _, n := range append(slices.Clone(truth.Cuts), truth.Flashes...) {
		if inside(n) {
			want = append(want, n)
		}
	}
	for _, e := range sig.Events {
		if n, ok := s.Source.Frames.At(e.PTS); ok && e.Hard() && inside(n) {
			got = append(got, n)
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	t.Logf("hard events at pictures %v, truth %v; measured %v", got, want, sig.Measured)
	if len(want) < 10 || !slices.Equal(got, want) {
		t.Errorf("hard events at pictures %v, want %v", got, want)
	}
}
