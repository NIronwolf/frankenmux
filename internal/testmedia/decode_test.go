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
	"path/filepath"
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

// TestDecodeHighBits crosses the bit-17 boundary in real encoded pictures:
// 131071 has bits 0-16 set and 131072 only bit 17. It draws the band with an
// identity offset, so only the 8 pictures under test are rendered.
func TestDecodeHighBits(t *testing.T) {
	ctx := mediaContext(t)
	p := filepath.Join(t.TempDir(), "high.mkv")
	vf := codeFilter(160, 80, 1<<17-4)
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=0x404040:s=160x80:r=25", "-frames:v", "8", "-vf", vf, "-c:v", "ffv1", "-pix_fmt", "yuv420p", "-threads", "1", p).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for frame, want := range map[int]int{0: 131068, 3: 131071, 4: 131072, 7: 131075} {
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
}

// drawCode paints a frame code band directly, with the given cell levels.
func drawCode(img *image.Gray, id int, on, off uint8) {
	b := img.Bounds()
	cell, h := b.Dx()/CodeCells, CodeHeight(b.Dy())
	for i := 0; i < CodeCells; i++ {
		v := off
		switch {
		case i == 0 || i == CodeCells-2:
			v = on
		case i >= 2 && i < CodeCells-2 && id>>((i-2)%CodeBits)&1 == 1:
			v = on
		}
		for y := 0; y < h; y++ {
			for x := i * cell; x < (i+1)*cell; x++ {
				img.SetGray(x, y, color.Gray{Y: v})
			}
		}
	}
}

// TestDecodeLevels decodes the full identity range at the generator's greys,
// full contrast, and the compressed levels a PQ picture shows when untonemapped.
func TestDecodeLevels(t *testing.T) {
	for _, lv := range [][2]uint8{{153, 102}, {235, 16}, {120, 95}} {
		for _, id := range []int{0, 1, 65535, 65536, 131071, 131072, MaxFrames - 1} {
			img := image.NewGray(image.Rect(0, 0, 1920, 1080))
			drawCode(img, id, lv[0], lv[1])
			if got, err := DecodeFrameIndex(img); err != nil || got != id {
				t.Fatalf("levels %v id %d: got %d, %v", lv, id, got, err)
			}
		}
	}
}

func TestCodeHeight(t *testing.T) {
	for h, want := range map[int]int{80: 16, 360: 16, 1080: 16, 1088: 16, 2048: 32, 2160: 32, 4320: 64} {
		if got := CodeHeight(h); got != want {
			t.Fatalf("CodeHeight(%d) = %d, want %d", h, got, want)
		}
	}
}

func TestDecodeInvalid(t *testing.T) {
	if _, err := DecodeFrameIndex(image.NewGray(image.Rect(0, 0, 1, 1))); err == nil {
		t.Fatal("accepted tiny image")
	}
	img := image.NewGray(image.Rect(0, 0, 640, 360))
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted flat picture")
	}
	drawCode(img, 5, 153, 102)
	img.SetGray(16*(3+CodeBits)+8, 8, color.Gray{Y: 153}) // second copy of bit 1, which 5 leaves off
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted corrupt repetition")
	}
	drawCode(img, 5, 110, 102)
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted low-contrast guards")
	}
	drawCode(img, 5, 102, 153)
	if _, err := DecodeFrameIndex(img); err == nil {
		t.Fatal("accepted inverted guards")
	}
}

func fmtSelect(n int) string { return fmt.Sprintf("select=eq(n\\,%d)", n) }
