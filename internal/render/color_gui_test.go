// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Hidden window: the C probe opens its own window with GLFW_VISIBLE false and
// reads the backbuffer before swap, so this was never an on-screen test.
// Opt-in GPU code-value regression, not a display accuracy or screenshot test.
// FRANKENMUX_GUI_COLOR=1 go test -tags mpvgl ./internal/render -run TestColorOutput -v
func TestColorOutput(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_COLOR") != "1" {
		t.Skip("requires opt-in desktop OpenGL")
	}
	if runtime.GOOS != "linux" {
		t.Skip("diagnostic compiler command currently Linux only")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "color-probe")
	flags, err := exec.Command("pkg-config", "--cflags", "--libs", "mpv", "glfw3", "opengl").Output()
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"testdata/color_probe.c", "-o", binary}, strings.Fields(string(flags))...)
	args = append(args, "-ldl")
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	for _, tagged := range []bool{false, true} {
		name := "missing-transfer"
		if tagged {
			name = "bt709-transfer"
		}
		t.Run(name, func(t *testing.T) {
			fixture := filepath.Join(dir, name+".mkv")
			// Gray/highlight ramp and chroma patches. Lossless, limited-range 8-bit;
			// every source code value is identical across the compared render paths.
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "nullsrc=s=256x64:r=1,geq=lum=16+219*X/255:cb=if(lt(Y\\,32)\\,128\\,64+X/2):cr=if(lt(Y\\,32)\\,128\\,192-X/2)", "-frames:v", "1", "-c:v", "ffv1", "-pix_fmt", "yuv420p", "-color_range", "tv", "-colorspace", "bt709"}
			if tagged {
				args = append(args, "-color_trc", "bt709", "-color_primaries", "bt709")
			}
			args = append(args, fixture)
			if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				t.Fatalf("fixture: %v\n%s", err, out)
			}
			run := func(name, dirty string, overrides ...string) ([]byte, []byte) {
				t.Helper()
				prefix := filepath.Join(dir, name)
				args := []string{fixture, prefix, dirty}
				for _, p := range profile {
					args = append(args, p[0], p[1])
				}
				args = append(args, overrides...)
				out, err := exec.Command(binary, args...).CombinedOutput()
				if err != nil {
					t.Fatalf("%s: %v\n%s", name, err, out)
				}
				t.Logf("%s: %s", name, out)
				read := func(suffix string) []byte {
					b, err := os.ReadFile(prefix + suffix + ".rgba")
					if err != nil {
						t.Fatal(err)
					}
					if len(b) != 256*64*4 {
						t.Fatalf("unexpected readback size %d", len(b))
					}
					return b
				}
				fbo, composite := read("-fbo"), read("-composite")
				// Production compositor flips the source FBO into window coordinates.
				for y := 0; y < 64; y++ {
					if !bytes.Equal(fbo[y*1024:(y+1)*1024], composite[(63-y)*1024:(64-y)*1024]) {
						t.Fatalf("%s: composite changed encoded values at row %d", name, y)
					}
				}
				return fbo, composite
			}
			actual, _ := run("current", "0")
			reference, _ := run("reference", "0", "target-trc", "auto", "target-peak", "auto")
			if !bytes.Equal(actual, reference) {
				t.Fatal("SDR profile differs from automatic transfer/peak reference")
			}
			dirty, _ := run("dirty", "1")
			if !bytes.Equal(actual, dirty) {
				t.Fatal("inherited framebuffer sRGB state changed output")
			}
			old, _ := run("peak100", "0", "target-peak", "100")
			// Negative control: this must detect the previously brightened mid-gray.
			index := (16*256 + 128) * 4
			if int(old[index])-int(actual[index]) < 20 {
				t.Fatalf("negative control did not brighten mid-gray: %d -> %d", actual[index], old[index])
			}
			t.Logf("mid-gray red: automatic=%d peak100=%d", actual[index], old[index])
		})
	}
}

// Hardware decode equality compares the same compressed SDR pixels under the
// software and opt-in auto paths. This is submitted-buffer code-value evidence.
func TestDecoderColor(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_COLOR") != "1" {
		t.Skip("requires opt-in desktop")
	}
	if runtime.GOOS != "linux" {
		t.Skip("diagnostic compiler currently Linux only")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "color-probe")
	flags, err := exec.Command("pkg-config", "--cflags", "--libs", "mpv", "glfw3", "opengl").Output()
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"testdata/color_probe.c", "-o", binary}, strings.Fields(string(flags))...)
	args = append(args, "-ldl")
	if out, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, codec := range []struct{ name, encoder, pixel string }{{"h264", "libx264", "yuv420p"}, {"hevc8", "libx265", "yuv420p"}, {"hevc10", "libx265", "yuv420p10le"}} {
		t.Run(codec.name, func(t *testing.T) {
			fixture := filepath.Join(dir, codec.name+".mkv")
			args := []string{"-v", "error", "-y", "-f", "lavfi", "-i", "nullsrc=s=256x64:r=1,geq=lum=16+219*X/255:cb=if(lt(Y\\,32)\\,128\\,64+X/2):cr=if(lt(Y\\,32)\\,128\\,192-X/2)", "-frames:v", "1", "-c:v", codec.encoder, "-pix_fmt", codec.pixel, "-color_range", "tv", "-colorspace", "bt709", "-color_trc", "bt709", "-color_primaries", "bt709"}
			if codec.encoder == "libx265" {
				args = append(args, "-x265-params", "pools=2:frame-threads=2:log-level=error")
			}
			args = append(args, fixture)
			if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			var baseline []byte
			modes := []string{"no", "format", "auto"}
			var converted []byte
			if unavailable := os.Getenv("FRANKENMUX_GUI_UNAVAILABLE"); unavailable != "" {
				modes = append(modes, unavailable)
			}
			for _, mode := range modes {
				prefix := filepath.Join(dir, codec.name+mode)
				args := []string{fixture, prefix, "0"}
				for _, p := range profile {
					args = append(args, p[0], p[1])
				}
				if mode == "format" {
					format := "nv12"
					if codec.name == "hevc10" {
						format = "p010le"
					}
					args = append(args, "hwdec", "no", "vf", "lavfi=[format=pix_fmts="+format+"]")
				} else {
					args = append(args, "hwdec", mode)
				}
				if mode != "no" && mode != "auto" && mode != "format" {
					args = append(args, "gpu-hwdec-interop", "no")
					if strings.HasPrefix(mode, "vaapi") {
						// A nonexistent device makes hardware unavailable, independently of
						// whether the host has a functioning VAAPI driver.
						args = append(args, "vaapi-device", filepath.Join(dir, "unavailable-render-device"))
					}
				}
				if out, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
					t.Fatalf("%v %s", err, out)
				} else {
					t.Logf("%s: %s", mode, out)
					if mode != "no" && mode != "auto" && mode != "format" && !strings.Contains(string(out), "actual hwdec-current=no") {
						t.Fatal("unavailable-backend test did not observe software fallback")
					}
				}
				pixels, err := os.ReadFile(prefix + "-composite.rgba")
				if err != nil {
					t.Fatal(err)
				}
				if mode == "format" {
					converted = pixels
					t.Logf("software format conversion equals planar baseline=%t", bytes.Equal(baseline, pixels))
					continue
				}
				if mode == "auto" {
					t.Logf("hardware equals software semi-planar conversion=%t", bytes.Equal(converted, pixels))
				}
				if mode == "no" {
					baseline = pixels
				} else if !bytes.Equal(baseline, pixels) {
					changed, maxDelta := 0, 0
					for i, v := range pixels {
						d := int(v) - int(baseline[i])
						if d < 0 {
							d = -d
						}
						if d > 0 {
							changed++
						}
						if d > maxDelta {
							maxDelta = d
						}
					}
					t.Errorf("software/%s SDR code values differ: bytes=%d/%d max_delta=%d", mode, changed, len(pixels), maxDelta)
				}
			}
		})
	}
}
