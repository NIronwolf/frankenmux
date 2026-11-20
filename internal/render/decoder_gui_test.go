// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Visible windows: every run uses ResizeStress and FullscreenStress, which need a
// mapped, resizable window (the GPU/driver paths under resize are the point).
// Opt-in real desktop matrix. Logs report observed per-core decoder state;
// auto may fall back, so a passing test alone never proves hardware use.
func TestDecoderPaths(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_DECODER") != "1" {
		t.Skip("requires opt-in desktop")
	}
	dir := t.TempDir()
	source, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 240, AudioTracks: 1, VisualSync: true}, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, codec := range []struct{ name, encoder, pixel string }{
		{"h264", "libx264", "yuv420p"}, {"hevc8", "libx265", "yuv420p"}, {"hevc10", "libx265", "yuv420p10le"},
	} {
		t.Run(codec.name, func(t *testing.T) {
			path := filepath.Join(dir, codec.name+".mkv")
			args := []string{"-v", "error", "-y", "-i", source, "-c:v", codec.encoder, "-preset", "fast", "-crf", "10", "-pix_fmt", codec.pixel, "-c:a", "copy"}
			if codec.encoder == "libx265" {
				args = append(args, "-x265-params", "pools=2:frame-threads=2:log-level=error")
			}
			args = append(args, path)
			if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				t.Fatalf("encoder unavailable or failed: %v %s", err, out)
			}
			for _, mode := range []string{"no", "auto"} {
				t.Run(mode, func(t *testing.T) {
					err := Run(Options{Paths: [2]string{path, path}, HWDec: mode, Measure: true, Visible: true, Profile: true, Duration: 8, Width: 1280, Height: 720, CanvasWidth: 640, CanvasHeight: 360, ResizeStress: true, FullscreenStress: true, RepairStress: true})
					if err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}
