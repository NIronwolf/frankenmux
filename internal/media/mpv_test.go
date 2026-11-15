// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The assumption rules must give what mpv gives. These tests run the real mpv
// on synthetic files (never owner media) and compare the effective color
// parameters it logs with the Color record.
//
// mpv comes from FRANKENMUX_MPV, else PATH. Which mpv ran is printed, so the
// log says whether 0.41 (Linux system build) or 0.42 (bundled on Windows) was
// checked. The test skips without mpv.

func mpvPath(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("FRANKENMUX_MPV"); p != "" {
		return p
	}
	p, err := exec.LookPath("mpv")
	if err != nil {
		t.Skip("mpv unavailable (set FRANKENMUX_MPV)")
	}
	return p
}

// mpvColor is what mpv logs for the first picture: the format entering the
// filter chain, after mp_image_params_guess_csp has filled every field.
type mpvColor struct{ matrix, primaries, transfer, levels, chroma string }

var mpvInLine = regexp.MustCompile(`\[vf\] \[in\] \d+x\d+ \S+ (\S+)/(\S+)/(\S+)/(\S+)/\S+ CL=(\S+)`)

func mpvEffective(t *testing.T, ctx context.Context, mpv, file string) mpvColor {
	t.Helper()
	// Arguments as an array; "--" so that no file name is an option.
	out, err := exec.CommandContext(ctx, mpv, "--no-config", "--msg-level=all=no,vf=v",
		"--vo=null", "--ao=null", "--no-audio", "--frames=1", "--", file).CombinedOutput()
	if err != nil {
		t.Fatalf("mpv: %v\n%s", err, out)
	}
	m := mpvInLine.FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("no [vf] [in] line in mpv output:\n%s", out)
	}
	return mpvColor{matrix: m[1], primaries: m[2], transfer: m[3], levels: m[4], chroma: m[5]}
}

// Our interpretation names, in mpv's spelling.
var (
	mpvMatrix    = map[string]string{"bt601": "bt.601", "bt709": "bt.709", "bt2020nc": "bt.2020-ncl", "bt2020c": "bt.2020-cl", "smpte240m": "smpte-240m", "rgb": "rgb"}
	mpvPrimaries = map[string]string{"bt601-525": "bt.601-525", "bt601-625": "bt.601-625", "bt709": "bt.709", "bt2020": "bt.2020"}
	mpvTransfer  = map[string]string{"bt1886": "bt.1886", "srgb": "srgb", "pq": "pq", "hlg": "hlg"}
	mpvLevels    = map[string]string{"tv": "limited", "pc": "full"}
	mpvChroma    = map[string]string{"left": "mpeg2/4/h264", "center": "mpeg1/jpeg"}
)

func ours(t *testing.T, c Color) mpvColor {
	t.Helper()
	get := func(field ColorField, f Fact[string], names map[string]string) string {
		if !f.Known() {
			return "<unknown>"
		}
		i, ok := interpretation(field, f.Value)
		if !ok || names[i] == "" {
			t.Fatalf("no mpv spelling for %s %q (interpretation %q)", field, f.Value, i)
		}
		return names[i]
	}
	return mpvColor{
		matrix:    get(FieldMatrix, c.Matrix, mpvMatrix),
		primaries: get(FieldPrimaries, c.Primaries, mpvPrimaries),
		transfer:  get(FieldTransfer, c.Transfer, mpvTransfer),
		levels:    get(FieldRange, c.Range, mpvLevels),
		chroma:    get(FieldChromaLocation, c.ChromaLocation, mpvChroma),
	}
}

// ffmpegFile encodes a tiny file with the given encoder arguments in dir.
func ffmpegFile(t *testing.T, ctx context.Context, dir, name string, size string, args ...string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	full := append([]string{"-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size=" + size + ":rate=24:duration=0.3"}, args...)
	full = append(full, path)
	if out, err := exec.CommandContext(ctx, "ffmpeg", full...).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make %s: %v\n%s", name, err, out)
	}
	return path
}

func TestAssumptionsMatchMpv(t *testing.T) {
	ctx := mediaContext(t)
	mpv := mpvPath(t)
	if out, err := exec.CommandContext(ctx, mpv, "--version").Output(); err == nil {
		t.Logf("checked against %s", strings.SplitN(string(out), "\n", 2)[0])
	}
	// Each fixture is generated inside its own subtest, so one missing encoder
	// skips only the cases that need it.
	files := map[string]func(t *testing.T) string{}
	for _, name := range []string{
		// Testmedia variants: tagged, partly tagged, untagged at each size
		// class, full range, SD, and every HDR signaling.
		"tags_none", "tags_matrix_only", "tags_bt601", "tags_bt709_full", "range_full",
		"untagged_hd", "untagged_ntsc", "untagged_pal",
		"hdr10", "hdr10_mislabelled", "pq_no_static", "hlg", "hdr10plus",
	} {
		files[name] = func(t *testing.T) string { return variant(t, ctx, name) }
	}
	dir := t.TempDir()
	// Pixel formats and codecs the variants do not cover.
	gen := func(name, size string, args ...string) func(t *testing.T) string {
		return func(t *testing.T) string { return ffmpegFile(t, ctx, dir, name, size, args...) }
	}
	files["yuv444_untagged"] = gen("444.mkv", "640x360", "-c:v", "libx264", "-pix_fmt", "yuv444p")
	files["mpeg2_untagged"] = gen("m2.mkv", "720x576", "-c:v", "mpeg2video")
	files["mpeg1_untagged"] = gen("m1.mkv", "352x288", "-c:v", "mpeg1video")
	files["mjpeg_yuvj"] = gen("mj.mkv", "640x480", "-c:v", "mjpeg")
	files["vp9_untagged"] = gen("vp9.mkv", "640x360", "-c:v", "libvpx-vp9")
	files["rgb_untagged"] = gen("rgb.mkv", "640x360", "-c:v", "ffv1", "-pix_fmt", "gbrp")
	files["rgb_tagged"] = gen("rgbt.mkv", "640x360", "-c:v", "ffv1", "-pix_fmt", "gbrp", "-color_primaries", "bt2020", "-color_trc", "smpte2084")
	files["h264_unsupported_matrix"] = gen("fcc.mkv", "640x360", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-colorspace", "fcc")
	files["h264_log_transfer"] = gen("log.mkv", "640x360", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-color_trc", "log100", "-colorspace", "bt709")

	for name, mk := range files {
		t.Run(name, func(t *testing.T) {
			file := mk(t)
			src := probe(t, ctx, file)
			if len(src.Video) != 1 {
				t.Fatalf("%d video streams", len(src.Video))
			}
			got, want := ours(t, src.Video[0].Color), mpvEffective(t, ctx, mpv, file)
			if got != want {
				t.Errorf("model %+v\nmpv   %+v\ncolor %s", got, want, describeAll(src.Video[0].Color))
			}
		})
	}
}

func describeAll(c Color) string {
	return fmt.Sprintf("range %s, matrix %s, primaries %s, transfer %s, chroma %s",
		DescribeTag(c.Range), DescribeTag(c.Matrix), DescribeTag(c.Primaries), DescribeTag(c.Transfer), DescribeTag(c.ChromaLocation))
}
