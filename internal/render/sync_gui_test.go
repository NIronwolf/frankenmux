// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// syncVisible lists the TestComposedSync modes whose window must be visible, with
// the reason. Every other mode runs in a hidden (GLFW_VISIBLE=false) window. See
// docs/validation.md ("GUI test windows"). All modes use the same render, sync
// and composed-readback path hidden or visible; only the window mapping differs.
//
//	identical  ResizeStress + FullscreenStress: needs a mapped, resizable window.
//	uhd        same stress at 3840x2160.
//	mixed      mixed-rate budget scoring (budget_scoring=true) judges when
//	           pictures reach the swap chain against content time, so it keeps
//	           the presentation path real. Measured on Linux/Wayland/NVIDIA: a
//	           hidden window's swaps are free (swap p99 0.001 ms, max 0.004 ms)
//	           where the visible window's stall (p99 0.156 ms, max 164 ms; the
//	           stalls produced budget_verdict=fail in that run). Hiding this mode
//	           would hide exactly the regression it exists to catch.
//
// Hidden: bframes, missing, cadence, cadence-trim, retimed, retimed-reverse,
// retimed-immediate (and the two unanchored modes). These
// check control landings and composed-backbuffer identities, which do not
// depend on the surface being mapped. RepairStress is an mpv seek, not a window
// operation.
var syncVisible = map[string]bool{"identical": true, "uhd": true, "mixed": true}

// Reuse one generated fixture so repetitions exercise initialization ordering,
// rather than spending most of the run regenerating video. All tier only.
// Hidden: this checks the startup sequence and first landing, which are
// independent of whether the surface is mapped.
func TestInitialLanding(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24000, FPSDen: 1001, Frames: 48, AudioTracks: 1, VisualSync: true}
	a := syncGenerate(t, "landing-"+specKey(spec), spec)
	for n := 0; n < 40; n++ {
		o := Options{Paths: [2]string{a, a}, Measure: true, Visible: guiVisible(false), Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
		if err := run(o, true); err != nil {
			t.Fatalf("startup %d: %v", n, err)
		}
	}
}

// A mixed-rate pair that runs into EOF and is then paused must show the
// follower picture that maps to A's presented picture (#29). Duration 3 runs
// the 3 s pair to EOF; 0.5 stops it early; the same-rate pair is a control.
// Run's final-pause measurement fails on any identity mismatch. All tier only.
// Hidden: the final-pause check compares composed identities after EOF and does
// not score presentation timing.
func TestPauseAtEOF(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	gen := func(name string) string {
		return guiFixture(t, "variant-"+name, func(dir string) (string, error) {
			return testmedia.Generate(context.Background(), testmedia.Variants()[name], dir)
		})
	}
	a24, b25 := gen("fps24"), gen("fps25")
	for _, c := range []struct {
		name     string
		paths    [2]string
		duration float64
	}{
		{"mixed-eof", [2]string{a24, b25}, 3},
		{"mixed-early", [2]string{a24, b25}, 0.5},
		{"same-rate-eof", [2]string{a24, a24}, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := Options{Paths: c.paths, Measure: true, Visible: guiVisible(false), Duration: c.duration, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
			if err := Run(o); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestComposedSync is last in this file on purpose: Go runs tests in source
// order, and its visible fullscreen-stress modes are the likeliest to crash the
// process (see syncSmokeModes).
// Opt in on a desktop with FRANKENMUX_GUI_SYNC=smoke|all|<mode>; tiers are
// described in gui_tiers_test.go. A single mode is one of
// identical|bframes|mixed|missing|uhd|cadence|cadence-trim|retimed|
// retimed-reverse|retimed-immediate (retimed includes the follower-repair
// injection; there is no separate retimed-repair mode).
// cadence-unanchored has times that are 1 ms apart and nothing that says so.
// retimed-unanchored is an intentional negative diagnostic (must fail): alone it
// fails the test, in the all tier its subtest passes only when Run reports the
// measurement failure.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags mpvgl ./internal/render -run TestComposedSync -v -count=1
//
// Run checks control landings and the actual composed backbuffer identities;
// this is not a display/color or input-to-photon test.
func TestComposedSync(t *testing.T) {
	tier, mode := guiSyncTier()
	switch tier {
	case "":
		t.Skip("requires opt-in desktop GUI")
	case "smoke":
		for _, m := range syncSmokeModes {
			t.Run(m, func(t *testing.T) { runSyncMode(t, m, syncNegativeModes[m]) })
		}
	case "all":
		for _, m := range syncAllModes {
			t.Run(m, func(t *testing.T) { runSyncMode(t, m, syncNegativeModes[m]) })
		}
	default:
		runSyncMode(t, mode, false)
	}
}

// The shared 23.976 fps base clip and its variants are generated once per
// process (guiFixture) and reused by every mode.
func syncBaseSpec() testmedia.Spec {
	return testmedia.Spec{Width: 640, Height: 360, FPSNum: 24000, FPSDen: 1001, Frames: 720, AudioTracks: 1, VisualSync: true}
}

func syncGenerate(t *testing.T, key string, spec testmedia.Spec) string {
	t.Helper()
	return guiFixture(t, key, func(dir string) (string, error) { return testmedia.Generate(context.Background(), spec, dir) })
}

// syncTranscode derives a fixture from src with ffmpeg, once per key.
func syncTranscode(t *testing.T, key string, args ...string) string {
	t.Helper()
	return guiFixture(t, key, func(dir string) (string, error) {
		out := filepath.Join(dir, key+".mkv")
		full := append([]string{"-v", "error", "-y"}, args...)
		full = append(full, out)
		if b, err := exec.Command("ffmpeg", full...).CombinedOutput(); err != nil {
			return "", fmt.Errorf("transcode: %w: %s", err, b)
		}
		return out, nil
	})
}

// runSyncMode runs one TestComposedSync mode. With expectFailure the run must
// fail with a measurement failure (the negative diagnostics).
func runSyncMode(t *testing.T, mode string, expectFailure bool) {
	t.Helper()
	spec := syncBaseSpec()
	if mode == "uhd" {
		spec.Width = 3840
		spec.Height = 2160
		spec.Frames = 360
	}
	a := syncGenerate(t, "base-"+specKey(spec), spec)
	b := a
	o := Options{Measure: true, Visible: guiVisible(syncVisible[mode]), Profile: true, Duration: 8, IndexDelay: 5, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
	switch mode {
	case "uhd":
		o.CanvasWidth, o.CanvasHeight = spec.Width, spec.Height
		o.Width, o.Height = 3840, 2160
		o.ResizeStress, o.FullscreenStress = true, true
	case "identical":
		o.RepairStress = true
		o.ResizeStress = true
		o.FullscreenStress = true
	case "bframes":
		a = syncTranscode(t, "bframes", "-i", a, "-vf", "setpts=PTS+0.017/TB", "-af", "adelay=37", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-crf", "10", "-c:a", "aac")
		b = a
	case "cadence", "cadence-unanchored", "cadence-trim":
		anchorA := 0.0
		if mode == "cadence-trim" {
			spec.StartOffset = 12
			b = syncGenerate(t, "trim12-"+specKey(spec), spec)
			o.IdentityOrigins[1] = 12
			anchorA = 12 * 1001.0 / 24000
		}
		b = syncTranscode(t, "shifted-"+strings.TrimSuffix(filepath.Base(b), filepath.Ext(b)), "-i", b, "-vf", "settb=1/1000,setpts=PTS+1", "-fps_mode", "passthrough", "-enc_time_base", "1:1000", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-crf", "10", "-c:a", "copy")
		var packetTruth [2]source
		for i, p := range []string{a, b} {
			src, e := probe(context.Background(), p)
			if e != nil {
				t.Fatal(e)
			}
			packetTruth[i] = src
		}
		for n := 0; n < 100; n++ {
			// Provenance is the unchanged burned-in ID; shifted PTS are a separate
			// assertion about the generated fixture, never the content oracle.
			delta := packetTruth[1].Timeline[n].Start - packetTruth[0].Timeline[n].Start
			if math.Abs(delta-.001) > 1e-7 {
				t.Fatalf("fixture timestamp delta=%g at %d", delta, n)
			}
		}
		o.IdentityCorrespondence = true
		if mode != "cadence-unanchored" {
			o.FrameAlignment = &timeline.FrameAlignment{Anchors: [2]float64{anchorA, .001}, FPS: 24000.0 / 1001}
		}
	case "retimed-unanchored", "retimed", "retimed-reverse", "retimed-immediate":
		b = guiFixture(t, "retimed25-"+filepath.Base(a), func(dir string) (string, error) {
			return testmedia.CadenceVariant(context.Background(), a, dir, true)
		})
		o.IdentityCorrespondence = true
		if mode != "retimed-unanchored" {
			o.FrameAlignment = &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
			if mode == "retimed-reverse" {
				a, b = b, a
				o.FrameAlignment.Cadences = [2]float64{25, 24000.0 / 1001}
			}
			// retimed carries the repair injection (it was the separate
			// retimed-repair mode): the two differed only in RepairStress, so the
			// plain run covered nothing the repair run did not.
			if mode == "retimed" {
				o.RepairStress = true
			}
			if mode == "retimed-immediate" {
				o.FrameAlignment.Anchors = [2]float64{120 * 1001.0 / 24000, 120.0 / 25}
				o.IndexDelay = 0
			}
		}
	// Same picture IDs at unequal PTS must fail the current unit-slope policy.
	// Keep index delay and all controls: packet truth cannot repair this relation.
	case "mixed":
		spec.FPSNum, spec.FPSDen = 25, 1
		b = syncGenerate(t, "pal-"+specKey(spec), spec)
		o.IndexDelay = 0 // Quantized CFR is approximate; strict mixed-rate truth uses packet intervals.
	case "missing":
		o.ContentOffsets[1] = 1
		o.IndexDelay = 0
	default:
		t.Fatalf("unknown GUI case %q", mode)
	}
	o.Paths = [2]string{a, b}
	err := Run(o)
	if !expectFailure {
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err == nil {
		t.Fatal("negative diagnostic passed: the unanchored relation must be reported as a measurement failure")
	}
	if !strings.Contains(err.Error(), "measurement failed") {
		t.Fatalf("negative diagnostic failed for the wrong reason: %v", err)
	}
	t.Logf("expected failure: %v", err)
}

func specKey(s testmedia.Spec) string {
	return fmt.Sprintf("%dx%d-%d-%d-%df-off%d", s.Width, s.Height, s.FPSNum, s.FPSDen, s.Frames, s.StartOffset)
}
