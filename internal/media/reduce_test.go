// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"strings"
	"testing"
)

// Canned ffprobe output keeps the reduction rules testable without ffmpeg,
// including shapes no local encoder can produce (DTS-HD MA, PGS, N/A fields).
const cannedProbe = `{
 "program_version": {"version": "n7.1"},
 "format": {"format_name": "matroska,webm", "start_time": "0.000000", "duration": "N/A", "size": "1000", "bit_rate": "abc"},
 "chapters": [
  {"start_time": "0.000000", "end_time": "60.5", "tags": {"title": "One"}},
  {"start_time": "N/A", "end_time": "", "tags": {"TITLE": "Two"}},
  {"start_time": "nan", "end_time": "inf"}
 ],
 "streams": [
  {"index": 0, "codec_name": "h264", "codec_type": "video", "profile": "High", "width": 1920, "height": 800,
   "sample_aspect_ratio": "1:1", "display_aspect_ratio": "12:5", "pix_fmt": "yuv420p10le",
   "field_order": "progressive", "r_frame_rate": "24000/1001", "avg_frame_rate": "0/0", "bits_per_raw_sample": "N/A",
   "color_range": "tv", "color_space": "bt709", "color_primaries": "unknown", "color_transfer": "unspecified",
   "start_time": "0.000000", "disposition": {"default": 1, "attached_pic": 0}, "tags": {"BPS": "9992000"}},
  {"index": 1, "codec_name": "dts", "codec_type": "audio", "profile": "DTS-HD MA", "channels": 8, "channel_layout": "7.1",
   "sample_rate": "48000", "bit_rate": "N/A", "disposition": {"default": 1, "comment": 0, "visual_impaired": 0},
   "tags": {"language": "eng", "title": "Original Commentary"}},
  {"index": 2, "codec_name": "ac3", "codec_type": "audio", "channels": "zero", "sample_rate": "0",
   "disposition": {"comment": 1}, "tags": {"language": "und", "title": "Audio Description"}},
  {"index": 3, "codec_name": "eac3", "codec_type": "audio"},
  {"index": 4, "codec_name": "hdmv_pgs_subtitle", "codec_type": "subtitle",
   "disposition": {"default": 0, "forced": 0, "hearing_impaired": 0}, "tags": {"language": "eng", "title": "English SDH forced"}},
  {"index": 5, "codec_name": "subrip", "codec_type": "subtitle", "disposition": {"forced": 1}},
  {"index": 6, "codec_name": "some_future_text", "codec_type": "subtitle"},
  {"index": 7, "codec_name": "mjpeg", "codec_type": "video", "disposition": {"attached_pic": 1}},
  {"index": 8, "codec_name": "ttf", "codec_type": "attachment"},
  {"codec_type": "data"}
 ]}`

func TestParseCanned(t *testing.T) {
	src, err := Parse([]byte(cannedProbe))
	if err != nil {
		t.Fatal(err)
	}
	if src.SchemaVersion != ProbeSchemaVersion {
		t.Fatal("schema version missing")
	}
	if v, _ := src.FFprobeVersion.Get(); v != "n7.1" {
		t.Fatalf("ffprobe version %q", v)
	}

	c := src.Container
	if c.Duration.Known() || c.BitRate.Known() {
		t.Fatalf("N/A and unparsable container values must be unknown: %+v", c)
	}
	if n, _ := c.Size.Get(); n != 1000 {
		t.Fatalf("size %d", n)
	}
	if s, ok := c.Start.Get(); !ok || s != 0 {
		t.Fatal("a stated start of 0 is known")
	}

	if len(src.Chapters) != 3 {
		t.Fatalf("chapters %d", len(src.Chapters))
	}
	if e, _ := src.Chapters[0].End.Get(); e != 60.5 {
		t.Fatalf("chapter end %v", e)
	}
	if ti, _ := src.Chapters[1].Title.Get(); ti != "Two" {
		t.Fatalf("tag names are case-insensitive, got %q", ti)
	}
	if src.Chapters[1].Start.Known() || src.Chapters[2].Start.Known() || src.Chapters[2].End.Known() || src.Chapters[2].Title.Known() {
		t.Fatalf("N/A, nan and inf chapter fields must be unknown: %+v", src.Chapters)
	}

	if len(src.Video) != 1 || len(src.Audio) != 3 || len(src.Subtitles) != 3 || len(src.Other) != 3 {
		t.Fatalf("counts: v%d a%d s%d o%d", len(src.Video), len(src.Audio), len(src.Subtitles), len(src.Other))
	}

	v := src.Video[0]
	if r, _ := v.AvgFrameRate.Get(); v.AvgFrameRate.Known() {
		t.Fatalf("0/0 average rate must be unknown, got %v", r)
	}
	if r, _ := v.RealFrameRate.Get(); r != (Rational{24000, 1001}) {
		t.Fatalf("real rate %v", r)
	}
	if d := v.DisplayAspect; d.Basis != BasisDeclared || d.Value != (Rational{12, 5}) {
		t.Fatalf("display aspect %+v", d)
	}
	if d := v.BitDepth; d.Basis != BasisDerived || d.Value != 10 || d.Rule != "pix_fmt-name" {
		t.Fatalf("bit depth %+v", d)
	}
	if b := v.BitRate; b.Basis != BasisDeclared || b.Value != 9992000 || b.Rule != "tag:BPS" {
		t.Fatalf("bit rate %+v", b)
	}
	// "unknown" and "unspecified" are not tags: matrix is declared, and the
	// other two are assumed by rule, never declared.
	col := v.Color
	if col.Range.Basis != BasisDeclared || col.Range.Value != "tv" || col.Matrix.Basis != BasisDeclared || col.Matrix.Value != "bt709" {
		t.Fatalf("declared tags: %+v", col)
	}
	if col.Primaries != assumed("bt709", RulePrimariesFromMatrix) || col.Transfer != assumed("bt709", RuleTransferLimited) {
		t.Fatalf("untagged primaries and transfer must be assumed: %+v %+v", col.Primaries, col.Transfer)
	}

	// The profile separates lossless DTS-HD MA from a core track. A title that
	// says commentary does not override the disposition bit that says it is not;
	// it only adds a guess, and the guess names its rule.
	a := src.Audio[0]
	if p, _ := a.Profile.Get(); p != "DTS-HD MA" {
		t.Fatalf("profile %q", p)
	}
	if a.Commentary.Basis != BasisHeuristic || !a.Commentary.Value || a.Commentary.Rule != "title-mentions-commentary" {
		t.Fatalf("title commentary must be a named heuristic: %+v", a.Commentary)
	}
	if a.Default.Basis != BasisDeclared || !a.Default.Value {
		t.Fatalf("default: %+v", a.Default)
	}
	if a.VisualImpaired.Basis != BasisDeclared || a.VisualImpaired.Value {
		t.Fatalf("a clear bit with no title match is a declared false: %+v", a.VisualImpaired)
	}
	if a.BitRate.Known() {
		t.Fatalf("N/A bit rate: %+v", a.BitRate)
	}

	a = src.Audio[1]
	if a.Commentary.Basis != BasisDeclared || !a.Commentary.Value {
		t.Fatalf("disposition commentary is declared: %+v", a.Commentary)
	}
	if a.VisualImpaired.Basis != BasisHeuristic || a.VisualImpaired.Rule != "title-mentions-audio-description" {
		t.Fatalf("audio description from title: %+v", a.VisualImpaired)
	}
	if a.Channels.Known() || a.SampleRate.Known() {
		t.Fatalf("zero or unparsable counts are unknown: %+v %+v", a.Channels, a.SampleRate)
	}
	if l, ok := a.Language.Get(); !ok || l != "und" {
		t.Fatalf("und is a stored value: %v %v", l, ok)
	}

	a = src.Audio[2]
	if a.Default.Known() || a.Commentary.Known() || a.Language.Known() || a.Title.Known() || a.Channels.Known() {
		t.Fatalf("a bare stream has no dispositions, tags or counts: %+v", a)
	}

	s := src.Subtitles[0]
	if s.Format.Value != SubtitleBitmap || s.Format.Basis != BasisDerived || s.Format.Rule != "codec-table" {
		t.Fatalf("pgs format %+v", s.Format)
	}
	if s.HearingImpaired.Basis != BasisHeuristic || s.HearingImpaired.Rule != "title-mentions-sdh" {
		t.Fatalf("sdh %+v", s.HearingImpaired)
	}
	if s.Forced.Basis != BasisHeuristic || s.Forced.Rule != "title-mentions-forced" {
		t.Fatalf("forced %+v", s.Forced)
	}
	if s.Default.Basis != BasisDeclared || s.Default.Value {
		t.Fatalf("default %+v", s.Default)
	}
	s = src.Subtitles[1]
	if s.Forced.Basis != BasisDeclared || !s.Forced.Value || s.Format.Value != SubtitleText {
		t.Fatalf("subrip: %+v", s)
	}
	if src.Subtitles[2].Format.Known() {
		t.Fatal("a codec outside the table must leave the format unknown")
	}

	if o := src.Other[0]; o.Index != 7 || o.Type.Or("") != "attached_pic" {
		t.Fatalf("attached picture: %+v", o)
	}
	if o := src.Other[1]; o.Type.Or("") != "attachment" {
		t.Fatalf("attachment: %+v", o)
	}
	if o := src.Other[2]; o.Index != 9 || o.Codec.Known() {
		t.Fatalf("stream with no index falls back to its position: %+v", o)
	}
}

func TestParseDerivedAspect(t *testing.T) {
	src, err := Parse([]byte(`{"format": {"format_name": "x"}, "streams": [
	 {"index": 0, "codec_type": "video", "width": 640, "height": 360, "sample_aspect_ratio": "4:3"},
	 {"index": 1, "codec_type": "video", "width": 640, "height": 360},
	 {"index": 2, "codec_type": "video", "width": 640, "height": 360, "sample_aspect_ratio": "0:1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	d := src.Video[0].DisplayAspect
	if d.Basis != BasisDerived || d.Value != (Rational{64, 27}) || d.Rule != "width*sar/height" {
		t.Fatalf("derived aspect %+v", d)
	}
	for _, v := range src.Video[1:] {
		if v.SampleAspect.Known() || v.DisplayAspect.Known() {
			t.Fatalf("with no usable SAR nothing is assumed: %+v", v)
		}
	}
}

func TestBitDepthFromPixFmt(t *testing.T) {
	for name, want := range map[string]int{
		"yuv420p": 8, "yuvj420p": 8, "nv12": 8, "gray": 8, "rgb24": 8, "gbrp": 8,
		"yuv420p10le": 10, "yuv422p12be": 12, "yuv444p16le": 16, "yuv420p9le": 9,
		"gray10le": 10, "gbrp10le": 10, "p010le": 10, "p016le": 16, "p210le": 10,
		"yuva420p10le": 10,
	} {
		if got, ok := bitDepthFromPixFmt(name); !ok || got != want {
			t.Errorf("%s = %d, %v; want %d", name, got, ok, want)
		}
	}
	for _, name := range []string{"", "weird", "rgb48le", "x2rgb10le", "yuv420p99", "yuv420p4le"} {
		if got, ok := bitDepthFromPixFmt(name); ok {
			t.Errorf("%q must be unknown, got %d", name, got)
		}
	}
}

func TestParseRejectsBadInput(t *testing.T) {
	for name, in := range map[string]string{
		"not json": "ffprobe: oops",
		"empty":    "",
		"no data":  "{}",
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	// Unexpected types in known fields are unknown values, not failures.
	src, err := Parse([]byte(`{"format": {"format_name": "x", "size": {"a": 1}}, "streams": [{"index": [], "codec_type": "audio", "channels": true}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if src.Container.Size.Known() || src.Audio[0].Channels.Known() {
		t.Fatalf("%+v", src)
	}
}

func TestHeuristicPatterns(t *testing.T) {
	for _, c := range []struct {
		h     *heuristic
		title string
		want  bool
	}{
		{commentaryTitle, "Director's Commentary", true},
		{commentaryTitle, "commentary with cast", true},
		{commentaryTitle, "Commentators", false},
		{commentaryTitle, "Main audio", false},
		{audioDescriptionTitle, "English Audio Description", true},
		{audioDescriptionTitle, "Descriptive Audio", true},
		{audioDescriptionTitle, "Main audio", false},
		{hearingImpairedTitle, "English SDH", true},
		{hearingImpairedTitle, "Hearing Impaired", true},
		{hearingImpairedTitle, "CC Criterion", false},
		{forcedTitle, "Forced", true},
		{forcedTitle, "Foreign Parts Only", true},
		{forcedTitle, "Reinforced", false},
	} {
		if got := c.h.re.MatchString(c.title); got != c.want {
			t.Errorf("%s on %q = %v", c.h.rule, c.title, got)
		}
	}
}

func TestSanitize(t *testing.T) {
	got := sanitize("a\x1b[31m red \n\tline\x00 end")
	if strings.ContainsAny(got, "\x1b\n\t\x00") || got != "a [31m red line end" {
		t.Fatalf("%q", got)
	}
}

func TestBitRate(t *testing.T) {
	for tags, want := range map[string]int64{`"BPS": "7000"`: 7000, `"BPS-eng": "7000"`: 7000, `"title": "x"`: 9000} {
		s, err := Parse([]byte(`{"streams":[{"codec_type":"video","tags":{` + tags + `}}],"format":{"format_name":"matroska,webm","bit_rate":"9000"}}`))
		if err != nil {
			t.Fatal(err)
		}
		if got, whole := s.BitRate(); got != want || whole != (want == 9000) {
			t.Errorf("%s: %d, the whole file's: %t", tags, got, whole)
		}
	}
}
