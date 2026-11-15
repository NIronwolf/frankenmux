// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"testing"
)

type probeStream struct {
	Type      string `json:"codec_type"`
	Codec     string `json:"codec_name"`
	Rate      string `json:"r_frame_rate"`
	Count     string `json:"nb_read_frames"`
	Range     string `json:"color_range"`
	Matrix    string `json:"color_space"`
	Primaries string `json:"color_primaries"`
	Transfer  string `json:"color_transfer"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	SAR       string `json:"sample_aspect_ratio"`
}

func TestVariants(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()
	for name, s := range Variants() {
		t.Run(name, func(t *testing.T) {
			p, err := Generate(ctx, s, dir)
			if errors.Is(err, ErrUnsupported) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			stat, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			cached, err := Generate(ctx, s, dir)
			if err != nil {
				t.Fatal(err)
			}
			stat2, err := os.Stat(cached)
			if err != nil {
				t.Fatal(err)
			}
			if p != cached || !stat.ModTime().Equal(stat2.ModTime()) {
				t.Fatal("cache regenerated")
			}
			out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-count_frames", "-show_streams", "-of", "json", p).Output()
			if err != nil {
				t.Fatal(err)
			}
			var probe struct {
				Streams []probeStream `json:"streams"`
			}
			if err = json.Unmarshal(out, &probe); err != nil {
				t.Fatal(err)
			}
			if len(probe.Streams) != 1+s.AudioTracks+btoi(s.Subtitle) {
				t.Fatalf("streams: %s", out)
			}
			v := probe.Streams[0]
			if v.Codec != "h264" && v.Codec != "ffv1" && !(s.HDR10 && v.Codec == "hevc") {
				t.Errorf("unexpected video codec %s", v.Codec)
			}
			if s.HDR10 && v.Codec != "hevc" {
				t.Error("HDR10 requires HEVC")
			}
			if v.SAR != "1:1" {
				t.Errorf("unexpected SAR %s", v.SAR)
			}
			want := s.Frames - s.StartOffset - (s.CutEnd - s.CutStart)
			if v.Type != "video" || v.Width != s.Width || v.Height != s.Height || v.Count != strconv.Itoa(want) || v.Rate != strconv.Itoa(s.FPSNum)+"/"+strconv.Itoa(s.FPSDen) {
				t.Fatalf("video: %+v, spec %+v", v, s)
			}
			for tagIndex, pair := range [][2]string{{v.Range, s.Range}, {v.Matrix, s.Matrix}, {v.Primaries, s.Primaries}, {v.Transfer, s.Transfer}} {
				expected := pair[1]
				if expected == "" {
					if pair[0] != "" && pair[0] != "unknown" && !(tagIndex == 0 && pair[0] == "tv") {
						t.Errorf("unexpected default tag %q", pair[0])
					}
				} else if pair[0] != expected {
					t.Errorf("tag got %q want %q", pair[0], expected)
				}
			}
			for i := 1; i <= s.AudioTracks; i++ {
				if probe.Streams[i].Type != "audio" || probe.Streams[i].Codec != "pcm_s16le" {
					t.Fatal("audio layout")
				}
			}
			if s.Subtitle && probe.Streams[len(probe.Streams)-1].Type != "subtitle" {
				t.Fatal("subtitle missing")
			}
			if s.HDR10 {
				out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v", "-read_intervals", "%+#1", "-show_frames", "-of", "json", p).Output()
				if err != nil {
					t.Fatal(err)
				}
				var frames struct {
					Frames []struct {
						Data []struct {
							Type string `json:"side_data_type"`
						} `json:"side_data_list"`
					} `json:"frames"`
				}
				if err = json.Unmarshal(out, &frames); err != nil {
					t.Fatal(err)
				}
				found := map[string]bool{}
				for _, f := range frames.Frames {
					for _, d := range f.Data {
						found[d.Type] = true
					}
				}
				static := found["Mastering display metadata"] && found["Content light level metadata"]
				if static == s.NoStaticMetadata {
					t.Fatalf("static HDR metadata present=%v, spec NoStaticMetadata=%v: %s", static, s.NoStaticMetadata, out)
				}
			}
		})
	}
}
func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
func TestInvalidSpec(t *testing.T) {
	if _, err := Generate(t.Context(), Spec{}, t.TempDir()); err == nil {
		t.Fatal("accepted invalid spec")
	}
}

func TestPQWhite(t *testing.T) {
	ctx := mediaContext(t)
	p, err := Generate(ctx, Variants()["hdr10"], t.TempDir())
	if errors.Is(err, ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(ctx, "ffmpeg", "-v", "error", "-i", p, "-frames:v", "1", "-pix_fmt", "yuv420p10le", "-f", "rawvideo", "-").Output()
	if err != nil {
		t.Fatal(err)
	}
	i := 2 * (330*640 + 50)
	if len(out) < i+2 {
		t.Fatal("short frame")
	}
	y := binary.LittleEndian.Uint16(out[i:])
	if y < 500 || y > 650 {
		t.Fatalf("PQ white luma code %d outside expected range", y)
	}
}
