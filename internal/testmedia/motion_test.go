// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"os/exec"
	"testing"
)

// barSpan returns the first and last bright column of one gray row.
func barSpan(row []byte) (first, last int) {
	first, last = -1, -1
	for x, v := range row {
		if v > 128 {
			if first < 0 {
				first = x
			}
			last = x
		}
	}
	return first, last
}

func TestMotionBarMoves(t *testing.T) {
	ctx := mediaContext(t)
	const w, h, n = 640, 360, 6
	p, err := Generate(ctx, Spec{Width: w, Height: h, FPSNum: 60, FPSDen: 1, Frames: MotionFrames, Motion: true}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-frames:v", "6", "-pix_fmt", "gray", "-f", "rawvideo", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != w*h*n {
		t.Fatalf("decoded %d bytes, want %d", len(out), w*h*n)
	}
	// Sample a row below the frame code band and the "frame N pts" caption.
	row := h * 9 / 10
	prev := -1
	for i := 0; i < n; i++ {
		first, last := barSpan(out[i*w*h+row*w : i*w*h+(row+1)*w])
		if first < 0 {
			t.Fatalf("picture %d has no bar", i)
		}
		if width := last - first + 1; width < w/40 || width > w/20 {
			t.Errorf("picture %d: bar %d px wide, want about %d", i, width, w/32)
		}
		// The bar moves a constant w/MotionFrames pixels per picture, rightward and wrapping.
		if i > 0 {
			step := (first - prev + w) % w
			if step < w/MotionFrames-1 || step > w/MotionFrames+1 {
				t.Errorf("picture %d: bar moved %d px, want about %d", i, step, w/MotionFrames)
			}
		}
		prev = first
	}
}
