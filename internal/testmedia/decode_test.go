// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"bytes"
	"context"
	"errors"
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
	for _, name := range []string{"tags_none", "range_full", "offset12", "cut", "hdr10", "visual_sync", "visual_sync_hdr10"} {
		t.Run(name, func(t *testing.T) {
			s := Variants()[name]
			p, err := Generate(ctx, s, t.TempDir())
			if errors.Is(err, ErrUnsupported) {
				t.Skip(err)
			}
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

// TestDecodeWide checks identities beyond eight bits, including an offset
// that starts above 255 and frames on both sides of the byte boundaries.
func TestDecodeWide(t *testing.T) {
	ctx := mediaContext(t)
	s := Spec{Width: 320, Height: 180, FPSNum: 25, FPSDen: 1, Frames: 800, StartOffset: 250, CutStart: 300, CutEnd: 310}
	p, err := Generate(ctx, s, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for frame, want := range map[int]int{0: 250, 5: 255, 6: 256, 49: 299, 50: 310, 459: 719, 539: 799} {
		out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-vf", fmtSelect(frame), "-frames:v", "1", "-threads", "1", "-f", "image2pipe", "-c:v", "png", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := DecodeFrameIndex(img); err != nil || got != want {
			t.Fatalf("frame %d: got %d, %v; want %d", frame, got, err, want)
		}
	}
	if _, err := Generate(ctx, Spec{Width: 320, Height: 180, FPSNum: 25, FPSDen: 1, Frames: MaxFrames + 1}, t.TempDir()); err == nil {
		t.Fatal("accepted more frames than the code holds")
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
	img.SetGray(2*32+16, 22, color.Gray{})
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted missing high row")
	}
}

func fmtSelect(n int) string { return fmt.Sprintf("select=eq(n\\,%d)", n) }
