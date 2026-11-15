// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// stream builds canned ffprobe JSON for one video stream. Empty color strings
// leave the field out, as ffprobe does for unspecified tags.
type stream struct {
	codec, pixfmt         string
	w, h                  int
	rng, matrix, prim, tr string
	chroma                string
	side                  string // raw JSON for side_data_list entries
}

func (s stream) json() string {
	f := func(k, v string) string {
		if v == "" {
			return ""
		}
		return fmt.Sprintf(`,%q:%q`, k, v)
	}
	side := ""
	if s.side != "" {
		side = `,"side_data_list":[` + s.side + `]`
	}
	return fmt.Sprintf(`{"format":{"format_name":"matroska,webm"},"streams":[{"index":0,"codec_type":"video","codec_name":%q,"pix_fmt":%q,"width":%d,"height":%d%s%s%s%s%s%s}]}`,
		s.codec, s.pixfmt, s.w, s.h,
		f("color_range", s.rng), f("color_space", s.matrix), f("color_primaries", s.prim), f("color_transfer", s.tr), f("chroma_location", s.chroma), side)
}

func colorOf(t *testing.T, s stream, frames string) Color {
	t.Helper()
	var src Source
	var err error
	if frames == "" {
		src, err = Parse([]byte(s.json()))
	} else {
		src, err = ParseWithFrames([]byte(s.json()), []byte(frames))
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(src.Video) != 1 {
		t.Fatalf("%d video streams", len(src.Video))
	}
	return src.Video[0].Color
}

func tag(v, basis, rule string) Fact[string] {
	return Fact[string]{Value: v, Basis: Basis(basis), Rule: rule}
}

// TestAssumptionRules tests each rule in colorrules.go once, in both directions
// where a rule has a condition: the value, and that the origin is assumed.
func TestAssumptionRules(t *testing.T) {
	h264 := func(w, h int) stream {
		return stream{codec: "h264", pixfmt: "yuv420p", w: w, h: h, rng: "tv", chroma: "left"}
	}
	for _, c := range []struct {
		name string
		s    stream
		get  func(Color) Fact[string]
		want Fact[string]
	}{
		// matrix-from-size: HD at width 1280 or height > 576, else BT.601.
		{"matrix 1280x536 is HD by width", h264(1280, 536), func(c Color) Fact[string] { return c.Matrix }, tag("bt709", "assumed", RuleMatrixFromSize)},
		{"matrix 720x577 is HD by height", h264(720, 577), func(c Color) Fact[string] { return c.Matrix }, tag("bt709", "assumed", RuleMatrixFromSize)},
		{"matrix 1279x576 is SD", h264(1279, 576), func(c Color) Fact[string] { return c.Matrix }, tag("smpte170m", "assumed", RuleMatrixFromSize)},
		{"matrix 640x360 is SD", h264(640, 360), func(c Color) Fact[string] { return c.Matrix }, tag("smpte170m", "assumed", RuleMatrixFromSize)},
		// A tag mpv does not support is replaced by the guess.
		{"unsupported matrix is guessed", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, matrix: "fcc", rng: "tv"}, func(c Color) Fact[string] { return c.Matrix }, tag("bt709", "assumed", RuleMatrixFromSize)},
		{"gbr matrix on YUV is guessed", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, matrix: "gbr", rng: "tv"}, func(c Color) Fact[string] { return c.Matrix }, tag("bt709", "assumed", RuleMatrixFromSize)},
		{"declared matrix stays", stream{codec: "h264", pixfmt: "yuv420p", w: 640, h: 360, matrix: "bt709", rng: "tv"}, func(c Color) Fact[string] { return c.Matrix }, tag("bt709", "declared", "")},

		// range-limited-default.
		{"bare tv is assumed", h264(1920, 1080), func(c Color) Fact[string] { return c.Range }, tag("tv", "assumed", RuleRangeLimitedDefault)},
		{"unspecified range is assumed limited", stream{codec: "vp9", pixfmt: "yuv420p", w: 1920, h: 1080}, func(c Color) Fact[string] { return c.Range }, tag("tv", "assumed", RuleRangeLimitedDefault)},
		{"tv with a matrix tag is declared", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv", matrix: "bt709"}, func(c Color) Fact[string] { return c.Range }, tag("tv", "declared", "")},
		{"tv with a transfer tag is declared", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv", tr: "bt709"}, func(c Color) Fact[string] { return c.Range }, tag("tv", "declared", "")},
		{"tv with only an unsupported tag is declared", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv", matrix: "fcc"}, func(c Color) Fact[string] { return c.Range }, tag("tv", "declared", "")},
		{"pc is declared", stream{codec: "h264", pixfmt: "yuvj420p", w: 1920, h: 1080, rng: "pc"}, func(c Color) Fact[string] { return c.Range }, tag("pc", "declared", "")},
		{"yuvj without a range tag is full", stream{codec: "mjpeg", pixfmt: "yuvj420p", w: 640, h: 480}, func(c Color) Fact[string] { return c.Range }, tag("pc", "assumed", RuleRangeFullYUVJ)},

		// primaries-from-matrix, then primaries-from-size.
		{"bt709 matrix gives bt709 primaries", stream{codec: "h264", pixfmt: "yuv420p", w: 720, h: 576, matrix: "bt709", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt709", "assumed", RulePrimariesFromMatrix)},
		{"bt2020nc matrix gives bt2020 primaries", stream{codec: "hevc", pixfmt: "yuv420p10le", w: 3840, h: 2160, matrix: "bt2020nc", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt2020", "assumed", RulePrimariesFromMatrix)},
		{"bt2020c matrix gives bt2020 primaries", stream{codec: "hevc", pixfmt: "yuv420p10le", w: 640, h: 360, matrix: "bt2020c", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt2020", "assumed", RulePrimariesFromMatrix)},
		{"601 PAL size gives bt470bg", stream{codec: "mpeg2video", pixfmt: "yuv420p", w: 720, h: 576, matrix: "smpte170m", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt470bg", "assumed", RulePrimariesFromSize)},
		{"601 NTSC size gives smpte170m", stream{codec: "mpeg2video", pixfmt: "yuv420p", w: 720, h: 480, matrix: "smpte170m", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("smpte170m", "assumed", RulePrimariesFromSize)},
		{"601 NTSC pro 486 lines gives smpte170m", stream{codec: "mpeg2video", pixfmt: "yuv420p", w: 720, h: 486, matrix: "smpte170m", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("smpte170m", "assumed", RulePrimariesFromSize)},
		{"601 other heights give bt709", stream{codec: "h264", pixfmt: "yuv420p", w: 640, h: 360, matrix: "smpte170m", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt709", "assumed", RulePrimariesFromSize)},
		{"HD size gives bt709 even with a 601 matrix", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, matrix: "smpte170m", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt709", "assumed", RulePrimariesFromSize)},
		{"unsupported primaries are guessed", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, matrix: "smpte170m", prim: "smpte2085", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("bt709", "assumed", RulePrimariesFromSize)},
		{"declared primaries stay", stream{codec: "hevc", pixfmt: "yuv420p10le", w: 1920, h: 1080, prim: "smpte432", rng: "tv"}, func(c Color) Fact[string] { return c.Primaries }, tag("smpte432", "declared", "")},

		// transfer by range.
		{"limited range gets bt1886", h264(1920, 1080), func(c Color) Fact[string] { return c.Transfer }, tag("bt709", "assumed", RuleTransferLimited)},
		{"full range gets srgb", stream{codec: "h264", pixfmt: "yuvj420p", w: 1920, h: 1080, rng: "pc"}, func(c Color) Fact[string] { return c.Transfer }, tag("iec61966-2-1", "assumed", RuleTransferFull)},
		{"unsupported transfer is replaced", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, tr: "log100", rng: "tv"}, func(c Color) Fact[string] { return c.Transfer }, tag("bt709", "assumed", RuleTransferLimited)},
		{"declared transfer stays", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, tr: "smpte2084", rng: "tv"}, func(c Color) Fact[string] { return c.Transfer }, tag("smpte2084", "declared", "")},

		// chroma location.
		{"left for limited range without a tag", stream{codec: "vp9", pixfmt: "yuv420p", w: 640, h: 360, rng: "tv"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("left", "assumed", RuleChromaLeftLimitedRange)},
		{"center for full range without a tag", stream{codec: "vp9", pixfmt: "yuv420p", w: 640, h: 360, rng: "pc"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("center", "assumed", RuleChromaCenterFullRange)},
		{"center when not subsampled, whatever the tag", stream{codec: "h264", pixfmt: "yuv444p", w: 640, h: 360, rng: "tv", chroma: "left"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("center", "assumed", RuleChromaCenterNotSubsampled)},
		{"left from h264 is a codec default", h264(640, 360), func(c Color) Fact[string] { return c.ChromaLocation }, tag("left", "assumed", RuleChromaCodecDefaultLeft)},
		{"left from vp9 is declared", stream{codec: "vp9", pixfmt: "yuv420p", w: 640, h: 360, rng: "tv", chroma: "left"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("left", "declared", "")},
		{"topleft from h264 is declared", stream{codec: "h264", pixfmt: "yuv420p", w: 640, h: 360, rng: "tv", chroma: "topleft"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("topleft", "declared", "")},
		{"center from mpeg1video is declared", stream{codec: "mpeg1video", pixfmt: "yuv420p", w: 352, h: 288, rng: "tv", chroma: "center"}, func(c Color) Fact[string] { return c.ChromaLocation }, tag("center", "declared", "")},

		// RGB.
		{"RGB matrix is forced", stream{codec: "ffv1", pixfmt: "gbrp", w: 640, h: 360, rng: "tv", matrix: "bt709"}, func(c Color) Fact[string] { return c.Matrix }, tag("gbr", "derived", RulePixFmtRGB)},
		{"RGB range is forced", stream{codec: "ffv1", pixfmt: "gbrp", w: 640, h: 360, rng: "tv"}, func(c Color) Fact[string] { return c.Range }, tag("pc", "derived", RulePixFmtRGB)},
		{"RGB primaries are assumed sRGB", stream{codec: "ffv1", pixfmt: "rgb24", w: 640, h: 360}, func(c Color) Fact[string] { return c.Primaries }, tag("bt709", "assumed", RuleRGBPrimaries)},
		{"RGB transfer is assumed sRGB", stream{codec: "ffv1", pixfmt: "rgb24", w: 640, h: 360}, func(c Color) Fact[string] { return c.Transfer }, tag("iec61966-2-1", "assumed", RuleRGBTransfer)},
		{"RGB declared transfer stays", stream{codec: "ffv1", pixfmt: "gbrp10le", w: 640, h: 360, tr: "smpte2084"}, func(c Color) Fact[string] { return c.Transfer }, tag("smpte2084", "declared", "")},

		// Formats without rules assume nothing.
		{"gray assumes nothing", stream{codec: "ffv1", pixfmt: "gray", w: 640, h: 360}, func(c Color) Fact[string] { return c.Matrix }, Fact[string]{}},
		{"gray reports what the file says", stream{codec: "ffv1", pixfmt: "gray", w: 640, h: 360, rng: "pc"}, func(c Color) Fact[string] { return c.Range }, tag("pc", "declared", "")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.get(colorOf(t, c.s, "")); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestUnknownSizeAssumesNothingFromSize(t *testing.T) {
	c := colorOf(t, stream{codec: "h264", pixfmt: "yuv420p", rng: "tv"}, "")
	if c.Matrix.Known() || c.Primaries.Known() {
		t.Fatalf("matrix %+v primaries %+v: a size rule cannot run without a size", c.Matrix, c.Primaries)
	}
	if c.Range.Basis != BasisAssumed || c.Transfer.Basis != BasisAssumed {
		t.Fatalf("range and transfer do not need the size: %+v %+v", c.Range, c.Transfer)
	}
}

func TestUnsupportedTagsLeaveANote(t *testing.T) {
	c := colorOf(t, stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv", matrix: "fcc", prim: "smpte2085", tr: "log100"}, "")
	if len(c.Notes) != 3 {
		t.Fatalf("notes %q", c.Notes)
	}
	for i, want := range []string{`"fcc"`, `"smpte2085"`, `"log100"`} {
		if !strings.Contains(c.Notes[i], want) {
			t.Errorf("note %d %q lacks %s", i, c.Notes[i], want)
		}
	}
}

func TestChromaLeftIsDecoderDefault(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()
	for codec, args := range map[string][]string{
		"h264":       {"-c:v", "libx264"},
		"hevc":       {"-c:v", "libx265"},
		"mpeg2video": {"-c:v", "mpeg2video"},
	} {
		t.Run(codec, func(t *testing.T) {
			if !chromaLeftIsDefault(codec) {
				t.Fatalf("%s is not in the table", codec)
			}
			// No chroma location is signaled, and ffprobe still says "left".
			file := ffmpegFile(t, ctx, dir, codec+".mkv", "640x360", args...)
			out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
				"-show_entries", "stream=chroma_location", "-of", "default=nw=1:nk=1", "file:"+file).Output()
			if err != nil || strings.TrimSpace(string(out)) != "left" {
				t.Fatalf("ffprobe %q, %v", out, err)
			}
		})
	}
	for _, codec := range []string{"mpeg1video", "vp9", "ffv1", "mjpeg", "av1"} {
		if chromaLeftIsDefault(codec) {
			t.Errorf("%s must not be listed: it is not known to default to left", codec)
		}
	}
}

// Canned side data: shapes no local encoder makes (Dolby Vision) or that need
// a particular libx265 build (HDR10+), next to the real fixtures below.
const (
	hdrMastering = `{"side_data_type":"Mastering display metadata",
	 "red_x":"34000/50000","red_y":"16000/50000","green_x":"13250/50000","green_y":"34500/50000",
	 "blue_x":"7500/50000","blue_y":"3000/50000","white_point_x":"15635/50000","white_point_y":"16450/50000",
	 "min_luminance":"1/10000","max_luminance":"10000000/10000"}`
	hdrContent = `{"side_data_type":"Content light level metadata","max_content":1000,"max_average":400}`
)

func dovi(profile, level, compat int, rpu, el, bl int) string {
	return fmt.Sprintf(`{"side_data_type":"DOVI configuration record","dv_version_major":1,"dv_version_minor":0,
	 "dv_profile":%d,"dv_level":%d,"rpu_present_flag":%d,"el_present_flag":%d,"bl_present_flag":%d,"dv_bl_signal_compatibility_id":%d}`,
		profile, level, rpu, el, bl, compat)
}

func hevcPQ(side string) stream {
	return stream{codec: "hevc", pixfmt: "yuv420p10le", w: 3840, h: 2160, rng: "tv", matrix: "bt2020nc", prim: "bt2020", tr: "smpte2084", chroma: "left", side: side}
}

func TestStaticMetadataFromStreamSideData(t *testing.T) {
	c := colorOf(t, hevcPQ(hdrMastering+","+hdrContent), "")
	m, ok := c.Mastering.Get()
	if !ok || c.Mastering.Basis != BasisDeclared || c.Mastering.Rule != "stream-side-data" {
		t.Fatalf("mastering %+v", c.Mastering)
	}
	p, _ := m.Primaries.Get()
	l, _ := m.Luminance.Get()
	if p.Red != (XY{0.68, 0.32}) || p.Green != (XY{0.265, 0.69}) || p.Blue != (XY{0.15, 0.06}) || p.White != (XY{0.3127, 0.329}) {
		t.Fatalf("primaries %+v", p)
	}
	if l.Min != 0.0001 || l.Max != 1000 {
		t.Fatalf("luminance %+v", l)
	}
	cl, _ := c.ContentLight.Get()
	if cl.MaxCLL != Some(1000) || cl.MaxFALL != Some(400) {
		t.Fatalf("content light %+v", cl)
	}
	if c.Class.Kind != KindHDR10 {
		t.Fatalf("class %+v", c.Class)
	}
}

func TestStaticMetadataPartsAndZeros(t *testing.T) {
	// Primaries without luminance, a zero black level that is real, and a
	// content light record whose values mean "unknown".
	c := colorOf(t, hevcPQ(`{"side_data_type":"Mastering display metadata","red_x":"34000/50000","red_y":"16000/50000","green_x":"13250/50000","green_y":"34500/50000","blue_x":"7500/50000","blue_y":"3000/50000","white_point_x":"15635/50000","white_point_y":"16450/50000"},`+
		`{"side_data_type":"Content light level metadata","max_content":0,"max_average":0}`), "")
	m, _ := c.Mastering.Get()
	if !m.Primaries.Known() || m.Luminance.Known() {
		t.Fatalf("mastering %+v", m)
	}
	if c.ContentLight.Known() {
		t.Fatalf("zero MaxCLL and MaxFALL mean unknown: %+v", c.ContentLight)
	}
	c = colorOf(t, hevcPQ(`{"side_data_type":"Mastering display metadata","min_luminance":"0/10000","max_luminance":"10000000/10000"}`), "")
	if m, _ := c.Mastering.Get(); m.Luminance != Some(Luminance{0, 1000}) || m.Primaries.Known() {
		t.Fatalf("mastering %+v", m)
	}
	c = colorOf(t, hevcPQ(`{"side_data_type":"Mastering display metadata","min_luminance":"0/0","max_luminance":"0/0"}`), "")
	if c.Mastering.Known() {
		t.Fatalf("a record with nothing usable is not metadata: %+v", c.Mastering)
	}
}

func TestStaticMetadataIgnoredForSDRTransfer(t *testing.T) {
	s := hevcPQ(hdrMastering)
	s.tr, s.matrix, s.prim = "bt709", "bt709", "bt709"
	c := colorOf(t, s, "")
	if c.Class.Kind != KindSDR || !c.Mastering.Known() {
		t.Fatalf("class %+v mastering %+v", c.Class, c.Mastering)
	}
	if len(c.Notes) != 1 || !strings.Contains(c.Notes[0], "discards") {
		t.Fatalf("notes %q", c.Notes)
	}
}

func TestFrameLevelStaticMetadataAndHDR10Plus(t *testing.T) {
	frames := `{"frames":[
	 {"stream_index":0,"side_data_list":[{"side_data_type":"H.26[45] User Data Unregistered SEI message"}]},
	 {"stream_index":0,"side_data_list":[` + hdrMastering + `,` + hdrContent + `,
	   {"side_data_type":"HDR Dynamic Metadata SMPTE2094-40 (HDR10+)","application version":1,"maxscl":"1/1","maxscl":"2/1"}]},
	 {"stream_index":0}]}`
	c := colorOf(t, hevcPQ(""), frames)
	if c.Mastering.Rule != "frame-side-data" || c.ContentLight.Rule != "frame-side-data" {
		t.Fatalf("static metadata read from frames must say so: %+v %+v", c.Mastering, c.ContentLight)
	}
	if c.HDR10Plus != (Fact[bool]{Value: true, Basis: BasisDeclared, Rule: "frame-side-data"}) {
		t.Fatalf("hdr10+ %+v", c.HDR10Plus)
	}
	if c.Class.Kind != KindHDR10Plus {
		t.Fatalf("class %+v", c.Class)
	}

	// The stream's own side data wins over the frames'.
	c = colorOf(t, hevcPQ(`{"side_data_type":"Content light level metadata","max_content":4000,"max_average":1000}`), frames)
	if cl, _ := c.ContentLight.Get(); cl.MaxCLL != Some(4000) || c.ContentLight.Rule != "stream-side-data" {
		t.Fatalf("content light %+v", c.ContentLight)
	}
}

func TestHDR10PlusUnknownAbsentAndForeignFrames(t *testing.T) {
	// No frame read: unknown, never a claim of absence.
	if c := colorOf(t, hevcPQ(""), ""); c.HDR10Plus.Known() {
		t.Fatalf("hdr10+ %+v without a frame read", c.HDR10Plus)
	}
	// Frames read, none with HDR10+: absent by assumption only.
	c := colorOf(t, hevcPQ(""), `{"frames":[{"stream_index":0},{"stream_index":0}]}`)
	if c.HDR10Plus != assumed(false, RuleNoHDR10PlusInFirstFrames) {
		t.Fatalf("hdr10+ %+v", c.HDR10Plus)
	}
	// Frames of another stream, or an empty frame list, say nothing about this one.
	for _, frames := range []string{`{"frames":[{"stream_index":3,"side_data_list":[{"side_data_type":"HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}]}]}`, `{"frames":[]}`, `{}`} {
		if c := colorOf(t, hevcPQ(""), frames); c.HDR10Plus.Known() {
			t.Errorf("frames %s: hdr10+ %+v", frames, c.HDR10Plus)
		}
	}
	// Unreadable frame output is a warning, not a failure.
	src, err := ParseWithFrames([]byte(hevcPQ("").json()), []byte(`{"frames": nope`))
	if err != nil || len(src.Warnings) != 1 || src.Video[0].Color.HDR10Plus.Known() {
		t.Fatalf("%v %q", err, src.Warnings)
	}
}

func TestDolbyVisionConfiguration(t *testing.T) {
	for _, c := range []struct {
		name                   string
		profile, level, compat int
		rpu, el, bl            int
		wantLayer              string
		wantCompatible         bool
		wantDetail             string
	}{
		{"profile 8.1 has an HDR10 base layer", 8, 6, 1, 1, 0, 1, "hdr10", true, "profile 8.1, compatible base layer (hdr10)"},
		{"profile 8.2 has an SDR base layer", 8, 6, 2, 1, 0, 1, "sdr", true, "profile 8.2, compatible base layer (sdr)"},
		{"profile 8.4 has an HLG base layer", 8, 6, 4, 1, 0, 1, "hlg", true, "profile 8.4, compatible base layer (hlg)"},
		{"profile 7 has an enhancement layer", 7, 6, 6, 1, 1, 1, "hdr10", true, "profile 7.6, compatible base layer (hdr10)"},
		{"profile 5 has no compatible base layer", 5, 9, 0, 1, 0, 1, "none", false, "profile 5.0, no compatible base layer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			col := colorOf(t, hevcPQ(dovi(c.profile, c.level, c.compat, c.rpu, c.el, c.bl)), "")
			dv, ok := col.DolbyVision.Get()
			if !ok || col.DolbyVision.Basis != BasisDeclared {
				t.Fatalf("dolby vision %+v", col.DolbyVision)
			}
			if dv.Profile != Some(c.profile) || dv.Level != Some(c.level) || dv.BLCompatibilityID != Some(c.compat) ||
				dv.RPUPresent != Some(c.rpu == 1) || dv.ELPresent != Some(c.el == 1) || dv.BLPresent != Some(c.bl == 1) ||
				dv.VersionMajor != Some(1) || dv.VersionMinor != Some(0) {
				t.Fatalf("record %+v", dv)
			}
			if dv.BaseLayer != Some(c.wantLayer) {
				t.Fatalf("base layer %+v", dv.BaseLayer)
			}
			cl := col.Class
			if cl.Kind != KindDolbyVision || cl.DolbyVisionProfile != Some(c.profile) || cl.BaseLayerCompatible != Some(c.wantCompatible) || cl.Detail != c.wantDetail {
				t.Fatalf("class %+v", cl)
			}
		})
	}
	// An id this table does not know, and a record with no id.
	col := colorOf(t, hevcPQ(dovi(8, 6, 9, 1, 0, 1)), "")
	if dv, _ := col.DolbyVision.Get(); dv.BaseLayer != Some("unknown") || col.Class.BaseLayerCompatible.Known() {
		t.Fatalf("%+v %+v", dv, col.Class)
	}
	col = colorOf(t, hevcPQ(`{"side_data_type":"DOVI configuration record","dv_profile":5}`), "")
	if col.Class.Kind != KindDolbyVision || col.Class.BaseLayerCompatible.Known() || !strings.Contains(col.Class.Detail, "unknown") {
		t.Fatalf("class %+v", col.Class)
	}
	// Dolby Vision outranks the HDR10+ and PQ classifications and says so.
	col = colorOf(t, hevcPQ(dovi(8, 6, 1, 1, 0, 1)+","+hdrMastering), `{"frames":[{"stream_index":0,"side_data_list":[{"side_data_type":"HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"}]}]}`)
	if col.Class.Kind != KindDolbyVision || !strings.Contains(col.Class.Detail, "HDR10+") {
		t.Fatalf("class %+v", col.Class)
	}
}

func TestClassification(t *testing.T) {
	sdr := stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv", matrix: "bt709", prim: "bt709", tr: "bt709"}
	pq := hevcPQ("")
	hlg := hevcPQ("")
	hlg.tr = "arib-std-b67"
	for _, c := range []struct {
		name string
		s    stream
		want Kind
	}{
		{"sdr", sdr, KindSDR},
		{"untagged is sdr by assumption", stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv"}, KindSDR},
		{"pq without static metadata", pq, KindPQ},
		{"pq with mastering display", hevcPQ(hdrMastering), KindHDR10},
		{"pq with only content light", hevcPQ(hdrContent), KindHDR10},
		{"hlg", hlg, KindHLG},
		{"unknown transfer", stream{codec: "h264", pixfmt: "gray", w: 640, h: 360}, KindUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := colorOf(t, c.s, "").Class.Kind; got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
	if (Classification{Kind: KindSDR}).HDR() || !(Classification{Kind: KindHLG}).HDR() || (Classification{Kind: KindUnknown}).HDR() {
		t.Fatal("HDR()")
	}
}

func TestWithOverride(t *testing.T) {
	c := colorOf(t, stream{codec: "h264", pixfmt: "yuv420p", w: 1920, h: 1080, rng: "tv"}, "")
	o, err := c.WithOverride(FieldTransfer, "smpte2084")
	if err != nil {
		t.Fatal(err)
	}
	if o.Transfer != (Fact[string]{Value: "smpte2084", Basis: BasisOverride, Rule: "user"}) || o.Class.Kind != KindPQ {
		t.Fatalf("override %+v class %+v", o.Transfer, o.Class)
	}
	if c.Transfer.Basis != BasisAssumed || c.Class.Kind != KindSDR {
		t.Fatalf("the original must not change: %+v %+v", c.Transfer, c.Class)
	}
	for field, v := range map[ColorField]string{FieldRange: "pc", FieldMatrix: "bt2020nc", FieldPrimaries: "bt2020", FieldChromaLocation: "center"} {
		if o, err := c.WithOverride(field, v); err != nil {
			t.Errorf("%s=%s: %v", field, v, err)
		} else if f := map[ColorField]Fact[string]{FieldRange: o.Range, FieldMatrix: o.Matrix, FieldPrimaries: o.Primaries, FieldChromaLocation: o.ChromaLocation}[field]; f.Basis != BasisOverride || f.Value != v {
			t.Errorf("%s: %+v", field, f)
		}
	}
	for _, bad := range []struct {
		field ColorField
		value string
	}{{FieldRange, "full"}, {FieldMatrix, "nope"}, {FieldPrimaries, ""}, {FieldTransfer, "log100"}, {FieldChromaLocation, "middle"}, {"gamma", "2.2"}} {
		if _, err := c.WithOverride(bad.field, bad.value); err == nil {
			t.Errorf("%s=%q accepted", bad.field, bad.value)
		}
	}
	// An override is what CompareColor treats as a user decision, not an assumption.
	cmp := CompareColor(o, o)
	for _, f := range cmp.Fields {
		if f.Field == "transfer" && f.Verdict != VerdictIdentical {
			t.Errorf("override compared as %+v", f)
		}
	}
}

func TestColorJSONRoundTrip(t *testing.T) {
	c := colorOf(t, hevcPQ(hdrMastering+","+hdrContent+","+dovi(8, 6, 1, 1, 0, 1)), `{"frames":[{"stream_index":0}]}`)
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var back Color
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(back)
	if string(again) != string(data) {
		t.Fatalf("round trip changed the record:\n%s\n%s", data, again)
	}
	for _, want := range []string{`"basis":"declared"`, `"basis":"assumed"`, `"rule":"no-hdr10plus-in-first-frames"`, `"dolby_vision"`, `"classification"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("JSON lacks %s: %s", want, data)
		}
	}
}
