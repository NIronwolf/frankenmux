// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"slices"
	"testing"
)

// TestProbeColorFixtures checks origins and classification on real files from
// testmedia: what ffprobe makes of them, not canned shapes.
func TestProbeColorFixtures(t *testing.T) {
	ctx := mediaContext(t)
	type fields struct{ rng, matrix, primaries, transfer Fact[string] }
	d := func(v string) Fact[string] { return declared(v) }
	for _, c := range []struct {
		name string
		want fields
		kind Kind
	}{
		// Untagged, by size: 640x360 gets a 601 matrix but 709 primaries.
		{"tags_none", fields{assumed2("tv", RuleRangeLimitedDefault), assumed2("smpte170m", RuleMatrixFromSize), assumed2("bt709", RulePrimariesFromSize), assumed2("bt709", RuleTransferLimited)}, KindSDR},
		{"untagged_hd", fields{assumed2("tv", RuleRangeLimitedDefault), assumed2("bt709", RuleMatrixFromSize), assumed2("bt709", RulePrimariesFromMatrix), assumed2("bt709", RuleTransferLimited)}, KindSDR},
		{"untagged_ntsc", fields{assumed2("tv", RuleRangeLimitedDefault), assumed2("smpte170m", RuleMatrixFromSize), assumed2("smpte170m", RulePrimariesFromSize), assumed2("bt709", RuleTransferLimited)}, KindSDR},
		{"untagged_pal", fields{assumed2("tv", RuleRangeLimitedDefault), assumed2("smpte170m", RuleMatrixFromSize), assumed2("bt470bg", RulePrimariesFromSize), assumed2("bt709", RuleTransferLimited)}, KindSDR},
		// Full range is declared; the rest follows from it.
		{"range_full", fields{d("pc"), assumed2("smpte170m", RuleMatrixFromSize), assumed2("bt709", RulePrimariesFromSize), assumed2("iec61966-2-1", RuleTransferFull)}, KindSDR},
		{"tags_bt601", fields{d("tv"), d("smpte170m"), d("smpte170m"), d("smpte170m")}, KindSDR},
		{"tags_bt709_full", fields{d("pc"), d("bt709"), d("bt709"), d("bt709")}, KindSDR},
		// HDR signaling.
		{"hdr10", fields{d("tv"), d("bt2020nc"), d("bt2020"), d("smpte2084")}, KindHDR10},
		{"hdr10_mislabelled", fields{d("tv"), d("bt2020nc"), d("bt2020"), d("smpte2084")}, KindHDR10},
		{"pq_no_static", fields{d("tv"), d("bt2020nc"), d("bt2020"), d("smpte2084")}, KindPQ},
		{"hlg", fields{d("tv"), d("bt2020nc"), d("bt2020"), d("arib-std-b67")}, KindHLG},
		{"hdr10plus", fields{d("tv"), d("bt2020nc"), d("bt2020"), d("smpte2084")}, KindHDR10Plus},
	} {
		t.Run(c.name, func(t *testing.T) {
			col := probe(t, ctx, variant(t, ctx, c.name)).Video[0].Color
			if got := (fields{col.Range, col.Matrix, col.Primaries, col.Transfer}); got != c.want {
				t.Errorf("fields\n got  %+v\n want %+v", got, c.want)
			}
			if col.Class.Kind != c.kind {
				t.Errorf("class %+v, want %s", col.Class, c.kind)
			}
		})
	}
}

func assumed2(v, rule string) Fact[string] { return assumed(v, rule) }

func TestProbeHDRMetadataFixtures(t *testing.T) {
	ctx := mediaContext(t)
	hdr10 := probe(t, ctx, variant(t, ctx, "hdr10")).Video[0].Color
	m, ok := hdr10.Mastering.Get()
	if !ok || hdr10.Mastering.Basis != BasisDeclared {
		t.Fatalf("mastering %+v", hdr10.Mastering)
	}
	p, _ := m.Primaries.Get()
	l, _ := m.Luminance.Get()
	if p.Green != (XY{0.265, 0.69}) || p.White != (XY{0.3127, 0.329}) || l != (Luminance{0.0001, 1000}) {
		t.Fatalf("mastering %+v %+v", p, l)
	}
	cl, ok := hdr10.ContentLight.Get()
	if !ok || cl.MaxCLL != Some(1000) || cl.MaxFALL != Some(400) {
		t.Fatalf("content light %+v", hdr10.ContentLight)
	}
	t.Logf("static metadata origin: %s / %s", hdr10.Mastering.Rule, hdr10.ContentLight.Rule)
	// This variant has no dynamic metadata: absent only by assumption.
	if hdr10.HDR10Plus != assumed(false, RuleNoHDR10PlusInFirstFrames) {
		t.Fatalf("hdr10+ %+v", hdr10.HDR10Plus)
	}

	for _, name := range []string{"pq_no_static", "hlg", "untagged_hd"} {
		col := probe(t, ctx, variant(t, ctx, name)).Video[0].Color
		if col.Mastering.Known() || col.ContentLight.Known() || col.DolbyVision.Known() {
			t.Errorf("%s: metadata that was never written: %+v", name, col)
		}
	}

	plus := probe(t, ctx, variant(t, ctx, "hdr10plus")).Video[0].Color
	if plus.HDR10Plus != (Fact[bool]{Value: true, Basis: BasisDeclared, Rule: "frame-side-data"}) {
		t.Fatalf("hdr10+ %+v", plus.HDR10Plus)
	}
	if !plus.Mastering.Known() {
		t.Fatalf("the hdr10plus variant also carries static metadata: %+v", plus.Mastering)
	}
}

// TestFrameReadIsBounded: the frame read stops after HDR10PlusFrames pictures
// of a 72-picture file, and its arguments say so.
func TestFrameReadIsBounded(t *testing.T) {
	ctx := mediaContext(t)
	file := variant(t, ctx, "hdr10plus")
	abs := file
	args := frameArgs(abs)
	if i := slices.Index(args, "-read_intervals"); i < 0 || args[i+1] != "%+#5" {
		t.Fatalf("arguments %q", args)
	}
	for _, bad := range []string{"-count_frames", "-show_packets", "-show_streams"} {
		if slices.Contains(args, bad) {
			t.Errorf("frame read must not use %s", bad)
		}
	}
	out, err := probeFrames(ctx, abs)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := parseFrames(out)
	if err != nil {
		t.Fatal(err)
	}
	if ff := facts[0]; ff == nil || ff.frames != HDR10PlusFrames || !ff.hdr10Plus {
		t.Fatalf("facts %+v", facts[0])
	}
}
