// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"testing"
	"time"
)

func mediaContext(t *testing.T) context.Context {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	t.Cleanup(cancel)
	return ctx
}
func TestDecode(t *testing.T) {
	ctx := mediaContext(t)
	for _, name := range []string{"tags_none", "range_full", "offset12", "cut"} {
		t.Run(name, func(t *testing.T) {
			s := Variants()[name]
			p, err := Generate(ctx, s, t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			for _, frame := range []int{0, 17, 47, 48} {
				if name == "cut" && frame == 47 {
					frame = 46
				}
				out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-vf", fmtSelect(frame), "-frames:v", "1", "-threads", "1", "-f", "image2pipe", "-c:v", "png", "-").Output()
				if err != nil {
					t.Fatal(err)
				}
				img, err := png.Decode(bytes.NewReader(out))
				if err != nil {
					t.Fatal(err)
				}
				got, err := DecodeFrameIndex(img)
				want := frame + s.StartOffset
				if name == "cut" && frame >= 48 {
					want += 24
				}
				if err != nil || got != want {
					t.Fatalf("frame %d: got %d, %v; want %d", frame, got, err, want)
				}
			}
		})
	}
}
func TestDecodeInvalid(t *testing.T) {
	if _, err := DecodeFrameIndex(image.NewGray(image.Rect(0, 0, 1, 1))); err == nil {
		t.Fatal("accepted tiny image")
	}
	img := image.NewGray(image.Rect(0, 0, 640, 360))
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted missing guards")
	}
	for _, i := range []int{0, 18, 2} {
		img.SetGray(i*32+16, 22, color.Gray{Y: 255})
	}
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted corrupt repetition")
	}
}

func fmtSelect(n int) string { return fmt.Sprintf("select=eq(n\\,%d)", n) }
