// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Opt in on a desktop: FRANKENMUX_GUI_SYNC=identical|bframes|mixed|missing|uhd|cadence|cadence-trim
// cadence-unanchored and retimed-unanchored are intentional negative diagnostics
// (must fail).
// go test -tags mpvgl ./internal/render -run TestComposedSync -v -count=1
// Run checks control landings and the actual composed backbuffer identities;
// this is not a display/color or input-to-photon test.
func TestComposedSync(t *testing.T) {
	mode := os.Getenv("FRANKENMUX_GUI_SYNC")
	if mode == "" {
		t.Skip("requires opt-in desktop GUI")
	}
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24000, FPSDen: 1001, Frames: 720, AudioTracks: 1, VisualSync: true}
	if mode == "uhd" {
		spec.Width = 3840
		spec.Height = 2160
		spec.Frames = 360
	}
	dir := t.TempDir()
	a, err := testmedia.Generate(context.Background(), spec, dir)
	if err != nil {
		t.Fatal(err)
	}
	b := a
	o := Options{Measure: true, Visible: true, Profile: true, Duration: 8, IndexDelay: 5, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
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
		b = filepath.Join(dir, "bframes.mkv")
		out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", a, "-vf", "setpts=PTS+0.017/TB", "-af", "adelay=37", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-crf", "10", "-c:a", "aac", b).CombinedOutput()
		if err != nil {
			t.Fatalf("transcode: %v %s", err, out)
		}
		a = b
	case "cadence", "cadence-unanchored", "cadence-trim":
		anchorA := 0.0
		if mode == "cadence-trim" {
			spec.StartOffset = 12
			b, err = testmedia.Generate(context.Background(), spec, dir)
			if err != nil {
				t.Fatal(err)
			}
			o.IdentityOrigins[1] = 12
			anchorA = 12 * 1001.0 / 24000
		}
		shifted := filepath.Join(dir, "shifted.mkv")
		out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", b, "-vf", "settb=1/1000,setpts=PTS+1", "-fps_mode", "passthrough", "-enc_time_base", "1:1000", "-c:v", "libx264", "-preset", "veryfast", "-bf", "3", "-crf", "10", "-c:a", "copy", shifted).CombinedOutput()
		if err != nil {
			t.Fatalf("transcode: %v %s", err, out)
		}
		b = shifted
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
	case "retimed-unanchored", "retimed", "retimed-reverse", "retimed-immediate", "retimed-repair":
		b, err = testmedia.CadenceVariant(context.Background(), a, dir, true)
		if err != nil {
			t.Fatal(err)
		}
		o.IdentityCorrespondence = true
		if mode != "retimed-unanchored" {
			o.FrameAlignment = &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
			if mode == "retimed-reverse" {
				a, b = b, a
				o.FrameAlignment.Cadences = [2]float64{25, 24000.0 / 1001}
			}
			if mode == "retimed-repair" {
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
		b, err = testmedia.Generate(context.Background(), spec, dir)
		if err != nil {
			t.Fatal(err)
		}
		o.IndexDelay = 0 // Quantized CFR is approximate; strict mixed-rate truth uses packet intervals.
	case "missing":
		o.ContentOffsets[1] = 1
		o.IndexDelay = 0
	default:
		t.Fatalf("unknown GUI case %q", mode)
	}
	o.Paths = [2]string{a, b}
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
}

// Reuse one generated fixture so repetitions exercise initialization ordering,
// rather than spending most of the run regenerating video.
func TestInitialLanding(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_SYNC") == "" {
		t.Skip("requires opt-in desktop GUI")
	}
	spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: 24000, FPSDen: 1001, Frames: 48, AudioTracks: 1, VisualSync: true}
	a, err := testmedia.Generate(context.Background(), spec, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for n := 0; n < 40; n++ {
		o := Options{Paths: [2]string{a, a}, Measure: true, Visible: true, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
		if err := run(o, true); err != nil {
			t.Fatalf("startup %d: %v", n, err)
		}
	}
}

// A mixed-rate pair that runs into EOF and is then paused must show the
// follower picture that maps to A's presented picture (#29). Duration 3 runs
// the 3 s pair to EOF; 0.5 stops it early; the same-rate pair is a control.
// Run's final-pause measurement fails on any identity mismatch.
func TestPauseAtEOF(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_SYNC") == "" {
		t.Skip("requires opt-in desktop GUI")
	}
	dir := t.TempDir()
	gen := func(name string) string {
		p, err := testmedia.Generate(context.Background(), testmedia.Variants()[name], dir)
		if err != nil {
			t.Fatal(err)
		}
		return p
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
			o := Options{Paths: c.paths, Measure: true, Visible: true, Duration: c.duration, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
			if err := Run(o); err != nil {
				t.Fatal(err)
			}
		})
	}
}
