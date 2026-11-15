// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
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

func tracks(t *testing.T, ctx context.Context, name string) string {
	t.Helper()
	p, err := testmedia.GenerateTracks(ctx, name, testmedia.TracksVariants()[name], t.TempDir())
	if errors.Is(err, testmedia.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func variant(t *testing.T, ctx context.Context, name string) string {
	t.Helper()
	p, err := testmedia.Generate(ctx, testmedia.Variants()[name], t.TempDir())
	if errors.Is(err, testmedia.ErrUnsupported) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func probe(t *testing.T, ctx context.Context, path string) Source {
	t.Helper()
	src, err := Probe(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestProbeRichTracks(t *testing.T) {
	ctx := mediaContext(t)
	src := probe(t, ctx, tracks(t, ctx, "rich"))

	if v, _ := src.FFprobeVersion.Get(); v == "" {
		t.Fatal("ffprobe version missing")
	}
	if f, _ := src.Container.Format.Get(); !strings.Contains(f, "matroska") {
		t.Fatalf("format %q", f)
	}
	if d, _ := src.Container.Duration.Get(); d < 2.9 || d > 3.1 {
		t.Fatalf("duration %v", d)
	}
	// The start is known but not exactly 0 on every ffmpeg: 6.1 shifts it by
	// the audio encoder's priming delay (-0.005 s in CI).
	if s, ok := src.Container.Start.Get(); !ok || math.Abs(s) > 0.05 {
		t.Fatalf("start %v %v", s, ok)
	}
	if n, _ := src.Container.Size.Get(); n <= 0 {
		t.Fatalf("size %d", n)
	}
	if n, _ := src.Container.BitRate.Get(); n <= 0 {
		t.Fatalf("bit rate %d", n)
	}

	if len(src.Chapters) != 3 {
		t.Fatalf("chapters %+v", src.Chapters)
	}
	wantTitle := []string{"Opening", "Middle – 映画", ""}
	for i, c := range src.Chapters {
		s, _ := c.Start.Get()
		e, _ := c.End.Get()
		if s != float64(i) || e != float64(i+1) {
			t.Errorf("chapter %d: %v-%v", i, s, e)
		}
		got, ok := c.Title.Get()
		if got != wantTitle[i] || ok != (wantTitle[i] != "") {
			t.Errorf("chapter %d title %q (known %v)", i, got, ok)
		}
	}

	if len(src.Video) != 1 || len(src.Audio) != 6 || len(src.Subtitles) != 6 || len(src.Other) != 0 {
		t.Fatalf("v%d a%d s%d o%d", len(src.Video), len(src.Audio), len(src.Subtitles), len(src.Other))
	}
	v := src.Video[0]
	if v.Index != 0 || v.Codec.Or("") != "h264" || v.Width.Or(0) != 320 || v.Height.Or(0) != 180 {
		t.Fatalf("video %+v", v)
	}
	if r := v.RealFrameRate.Or(Rational{}); r != (Rational{24, 1}) {
		t.Fatalf("real rate %v", r)
	}
	if v.FieldOrder.Or("") != "progressive" || v.PixelFormat.Or("") != "yuv420p" {
		t.Fatalf("video %+v", v)
	}
	if d := v.BitDepth; d.Value != 8 || !d.Known() {
		t.Fatalf("bit depth %+v", d)
	}

	type want struct {
		index, channels                            int
		codec, layout, lang, title                 string
		def, comment, visual                       bool
		commentBasis, visualBasis, commentRuleWant string
	}
	for i, w := range []want{
		{index: 1, codec: "ac3", channels: 6, layout: "5.1(side)", lang: "eng", title: "Main 5.1", def: true},
		{index: 2, codec: "pcm_s16le", channels: 2, layout: "", lang: "deu", title: "Deutsch – Stéréo 映画"},
		{index: 3, codec: "flac", channels: 2, layout: "stereo", lang: "eng", title: "Director Commentary", comment: true, commentBasis: "declared"},
		{index: 4, codec: "pcm_s16le", channels: 1, layout: "", lang: "eng", title: "Commentary with the cast", comment: true, commentBasis: "heuristic", commentRuleWant: "title-mentions-commentary"},
		{index: 5, codec: "pcm_s16le", channels: 2, layout: "", lang: "fra", title: "Audio Description", visual: true, visualBasis: "declared"},
		{index: 6, codec: "pcm_s16le", channels: 1, layout: ""},
	} {
		a := src.Audio[i]
		if a.Index != w.index || a.Codec.Or("") != w.codec || a.Channels.Or(0) != w.channels || a.ChannelLayout.Or("") != w.layout {
			t.Errorf("audio %d: %+v", i, a)
		}
		if a.SampleRate.Or(0) != 48000 {
			t.Errorf("audio %d sample rate %+v", i, a.SampleRate)
		}
		if a.Language.Or("") != w.lang || a.Language.Known() != (w.lang != "") || a.Title.Or("") != w.title || a.Title.Known() != (w.title != "") {
			t.Errorf("audio %d tags: %+v %+v", i, a.Language, a.Title)
		}
		if a.Default.Value != w.def || a.Default.Basis != BasisDeclared {
			t.Errorf("audio %d default %+v", i, a.Default)
		}
		if a.Commentary.Value != w.comment {
			t.Errorf("audio %d commentary %+v", i, a.Commentary)
		}
		if w.comment && (string(a.Commentary.Basis) != w.commentBasis || a.Commentary.Rule != w.commentRuleWant) {
			t.Errorf("audio %d commentary basis %+v", i, a.Commentary)
		}
		if !w.comment && a.Commentary.Basis != BasisDeclared {
			t.Errorf("audio %d: no commentary evidence is a declared false, got %+v", i, a.Commentary)
		}
		if a.VisualImpaired.Value != w.visual || (w.visual && string(a.VisualImpaired.Basis) != w.visualBasis) {
			t.Errorf("audio %d visual %+v", i, a.VisualImpaired)
		}
		if a.Forced.Value || a.HearingImpaired.Value {
			t.Errorf("audio %d: %+v %+v", i, a.Forced, a.HearingImpaired)
		}
	}

	type sub struct {
		index                int
		codec, lang, title   string
		format               SubtitleFormat
		def, forced, hi      bool
		forcedBasis, hiBasis Basis
	}
	for i, w := range []sub{
		{index: 7, codec: "subrip", lang: "eng", title: "English", format: SubtitleText, def: true, forcedBasis: BasisDeclared, hiBasis: BasisDeclared},
		{index: 8, codec: "subrip", lang: "eng", title: "English SDH", format: SubtitleText, hi: true, forcedBasis: BasisDeclared, hiBasis: BasisHeuristic},
		{index: 9, codec: "subrip", lang: "eng", title: "Signs", format: SubtitleText, forced: true, forcedBasis: BasisDeclared, hiBasis: BasisDeclared},
		{index: 10, codec: "ass", lang: "jpn", title: "Styled", format: SubtitleText, forcedBasis: BasisDeclared, hiBasis: BasisDeclared},
		{index: 11, codec: "dvd_subtitle", lang: "spa", title: "Español", format: SubtitleBitmap, hi: true, forcedBasis: BasisDeclared, hiBasis: BasisDeclared},
		{index: 12, codec: "subrip", format: SubtitleText, forcedBasis: BasisDeclared, hiBasis: BasisDeclared},
	} {
		s := src.Subtitles[i]
		if s.Index != w.index || s.Codec.Or("") != w.codec || s.Language.Or("") != w.lang || s.Title.Or("") != w.title {
			t.Errorf("subtitle %d: %+v", i, s)
		}
		if s.Format.Value != w.format || s.Format.Basis != BasisDerived {
			t.Errorf("subtitle %d format %+v", i, s.Format)
		}
		if s.Default.Value != w.def || s.Forced.Value != w.forced || s.HearingImpaired.Value != w.hi {
			t.Errorf("subtitle %d flags: %+v %+v %+v", i, s.Default, s.Forced, s.HearingImpaired)
		}
		if s.Forced.Basis != w.forcedBasis || s.HearingImpaired.Basis != w.hiBasis {
			t.Errorf("subtitle %d bases: %+v %+v", i, s.Forced, s.HearingImpaired)
		}
	}
}

func TestProbeMissingTags(t *testing.T) {
	ctx := mediaContext(t)
	src := probe(t, ctx, tracks(t, ctx, "bare"))
	if len(src.Chapters) != 0 {
		t.Fatalf("chapters %+v", src.Chapters)
	}
	a := src.Audio[0]
	if a.Language.Known() || a.Title.Known() {
		t.Fatalf("missing tags must be unknown, not empty strings: %+v %+v", a.Language, a.Title)
	}
	if a.ChannelLayout.Known() {
		t.Fatalf("this container stores no PCM channel layout: %+v", a.ChannelLayout)
	}
	if a.Channels.Or(0) != 2 {
		t.Fatalf("channels %+v", a.Channels)
	}
	s := src.Subtitles[0]
	if s.Language.Known() || s.Title.Known() {
		t.Fatalf("%+v %+v", s.Language, s.Title)
	}
	// No color tags and no HDR: nothing is declared, and nothing is read as HDR.
	c := src.Video[0].Color
	for name, f := range map[string]Fact[string]{"matrix": c.Matrix, "primaries": c.Primaries, "transfer": c.Transfer} {
		if f.Basis == BasisDeclared {
			t.Errorf("%s declared in an untagged file: %+v", name, f)
		}
	}
	if c.Mastering.Known() || c.ContentLight.Known() || c.DolbyVision.Known() || c.Class.Kind != KindSDR {
		t.Fatalf("color %+v", c)
	}
}

func TestProbeColorTags(t *testing.T) {
	ctx := mediaContext(t)
	type tags struct{ rng, matrix, primaries, transfer Fact[string] }
	d := func(v string) Fact[string] { return declared(v) }
	for name, want := range map[string]tags{
		"tags_bt709_full":  {d("pc"), d("bt709"), d("bt709"), d("bt709")},
		"tags_bt601":       {d("tv"), d("smpte170m"), d("smpte170m"), d("smpte170m")},
		"tags_matrix_only": {d("tv"), d("bt709"), assumed("bt709", RulePrimariesFromMatrix), assumed("bt709", RuleTransferLimited)},
	} {
		t.Run(name, func(t *testing.T) {
			c := probe(t, ctx, variant(t, ctx, name)).Video[0].Color
			got := tags{c.Range, c.Matrix, c.Primaries, c.Transfer}
			if got != want {
				t.Fatalf("color %+v, want %+v", got, want)
			}
		})
	}
}

func TestProbeFrameRatesAndDepth(t *testing.T) {
	ctx := mediaContext(t)
	v := probe(t, ctx, variant(t, ctx, "fps23976")).Video[0]
	if r := v.AvgFrameRate.Or(Rational{}); r != (Rational{24000, 1001}) {
		t.Fatalf("avg %v", r)
	}
	if r := v.RealFrameRate.Or(Rational{}); r != (Rational{24000, 1001}) {
		t.Fatalf("real %v", r)
	}
	v = probe(t, ctx, variant(t, ctx, "hdr10")).Video[0]
	if d := v.BitDepth; d.Value != 10 || !d.Known() {
		t.Fatalf("bit depth %+v", d)
	}
	if v.PixelFormat.Or("") != "yuv420p10le" || v.Color.Transfer.Value != "smpte2084" {
		t.Fatalf("hdr10: %+v", v)
	}
}

func TestProbeAspectVariants(t *testing.T) {
	ctx := mediaContext(t)
	for _, c := range []struct {
		name       string
		w, h       int
		sar, dar   Rational
		darBasis   Basis
		fromTracks bool
	}{
		{"aspect_239", 860, 360, Rational{1, 1}, Rational{43, 18}, BasisDeclared, false},
		{"aspect_178", 640, 360, Rational{1, 1}, Rational{16, 9}, BasisDeclared, false},
		{"anamorphic", 640, 360, Rational{4, 3}, Rational{64, 27}, BasisDeclared, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var p string
			if c.fromTracks {
				p = tracks(t, ctx, c.name)
			} else {
				p = variant(t, ctx, c.name)
			}
			v := probe(t, ctx, p).Video[0]
			if v.Width.Or(0) != c.w || v.Height.Or(0) != c.h {
				t.Fatalf("size %+v %+v", v.Width, v.Height)
			}
			if got := v.SampleAspect.Or(Rational{}); got != c.sar {
				t.Fatalf("sar %v", got)
			}
			if d := v.DisplayAspect; d.Value != c.dar || !d.Known() {
				t.Fatalf("dar %+v, want %v", d, c.dar)
			}
		})
	}
}

func TestProbeDTSCoreProfile(t *testing.T) {
	ctx := mediaContext(t)
	a := probe(t, ctx, tracks(t, ctx, "dts")).Audio[0]
	if a.Codec.Or("") != "dts" || a.Profile.Or("") != "DTS" || a.Channels.Or(0) != 6 {
		t.Fatalf("dts core: %+v", a)
	}
	if !a.BitRate.Known() {
		t.Fatalf("dts bit rate %+v", a.BitRate)
	}
}

func fileDigest(t *testing.T, path string) ([sha256.Size]byte, time.Time) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b), st.ModTime()
}

func TestProbeHostileNames(t *testing.T) {
	ctx := mediaContext(t)
	orig := tracks(t, ctx, "rich")
	data, err := os.ReadFile(orig)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{
		"-leading-dash.mkv",
		"--version.mkv",
		"-i.mkv",
		"spaces  and   more.mkv",
		"Ünïcödé 映画 ✓ – 🎬.mkv",
		"quote'single`tick.mkv",
		"$(touch pwned).mkv",
		"semi;colon&and.mkv",
		"[bracket].mkv",
		"100%.mkv",
		"%d.mkv",
		"..mkv",
		".hidden.mkv",
		"trailing space .mkv",
		"noextension",
	}
	if runtime.GOOS != "windows" {
		// Names Windows cannot hold: " * ? | < > : \ and control characters.
		names = append(names, "quote\"double.mkv", "*.mkv", "[bracket]?.mkv", "pipe|redir>in<.mkv", "concat-lookalike-a|b.mkv",
			"http:colon.mkv", "pipe:0", "file:odd.mkv", "subfile,,start,0,end,0,,:x.mkv",
			"line\nbreak.mkv", "tab\there.mkv", "esc\x1b[31m.mkv", "back\\slash.mkv", "-")
	}
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), data, 0600); err != nil {
			t.Fatalf("create %q: %v", n, err)
		}
	}
	// Probe both by absolute path and by relative path from inside the directory,
	// where a name like "-i.mkv" is exactly what a user would type.
	t.Chdir(dir)
	for _, n := range names {
		for _, p := range []string{filepath.Join(dir, n), n} {
			src, err := Probe(ctx, p)
			if err != nil {
				t.Errorf("%q: %v", p, err)
				continue
			}
			if src.Path != p || len(src.Audio) != 6 || len(src.Subtitles) != 6 {
				t.Errorf("%q: path %q, a%d s%d", p, src.Path, len(src.Audio), len(src.Subtitles))
			}
		}
	}
	// The shell metacharacters were never interpreted.
	if _, err := os.Lstat(filepath.Join(dir, "pwned")); err == nil {
		t.Fatal("a file name was run as a command")
	}
	got, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(names) {
		t.Fatalf("probing changed the directory: %d entries, want %d", len(got), len(names))
	}
}

func TestProbeNeverModifiesInput(t *testing.T) {
	ctx := mediaContext(t)
	p := tracks(t, ctx, "rich")
	sumBefore, timeBefore := fileDigest(t, p)
	// Read-only input: a probe that tried to open it for writing would fail.
	if err := os.Chmod(p, 0400); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	probe(t, ctx, p)
	sumAfter, timeAfter := fileDigest(t, p)
	if sumBefore != sumAfter || !timeBefore.Equal(timeAfter) {
		t.Fatal("probe changed the input's content or modification time")
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 {
		t.Fatalf("probe wrote beside the input: %v", entries)
	}
}

func TestProbeErrors(t *testing.T) {
	ctx := mediaContext(t)
	dir := t.TempDir()

	if _, err := Probe(ctx, filepath.Join(dir, "missing.mkv")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
	if _, err := Probe(ctx, dir); !errors.Is(err, ErrNotRegular) {
		t.Errorf("directory: %v", err)
	}
	if fifo, ok := makeFIFO(t, dir); ok {
		// Must return at once rather than block opening the pipe.
		if _, err := Probe(ctx, fifo); !errors.Is(err, ErrNotRegular) {
			t.Errorf("fifo: %v", err)
		}
	}

	text := filepath.Join(dir, "not-media.mkv")
	if err := os.WriteFile(text, []byte("this is plain text, not media\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Probe(ctx, text)
	if err == nil || !strings.Contains(err.Error(), "ffprobe") {
		t.Errorf("not media: %v", err)
	}
	empty := filepath.Join(dir, "empty.mkv")
	if err := os.WriteFile(empty, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Probe(ctx, empty); err == nil {
		t.Error("empty file must fail")
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Probe(cancelled, text); err == nil {
		t.Error("cancelled context must fail")
	}
}

func TestProbeWithoutFFprobe(t *testing.T) {
	old := ffprobeCommand
	ffprobeCommand = "frankenmux-no-such-ffprobe"
	t.Cleanup(func() { ffprobeCommand = old })
	p := filepath.Join(t.TempDir(), "x.mkv")
	if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Probe(context.Background(), p)
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestProbeErrorTextHasNoControlCharacters(t *testing.T) {
	ctx := mediaContext(t)
	p := filepath.Join(t.TempDir(), "x.mkv")
	if err := os.WriteFile(p, bytes.Repeat([]byte("\x1b[31mred\n"), 50), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := Probe(ctx, p)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.ContainsAny(err.Error(), "\x1b\n\r\t") {
		t.Fatalf("control characters in %q", err)
	}
}
