// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"strings"
	"testing"
)

func row(t *testing.T, c ColorComparison, field string) FieldComparison {
	t.Helper()
	for _, f := range c.Fields {
		if f.Field == field {
			return f
		}
	}
	t.Fatalf("no %s row in %+v", field, c.Fields)
	return FieldComparison{}
}

func expect(t *testing.T, c ColorComparison, field string, want Verdict, why ...string) {
	t.Helper()
	r := row(t, c, field)
	if r.Verdict != want {
		t.Errorf("%s: %s (%s), want %s", field, r.Verdict, r.Why, want)
	}
	for _, w := range why {
		if !strings.Contains(r.Why, w) {
			t.Errorf("%s: %q lacks %q", field, r.Why, w)
		}
	}
	if r.Why == "" {
		t.Errorf("%s: no reason given", field)
	}
}

func sdr(w, h int, rng, matrix, prim, tr string) stream {
	return stream{codec: "h264", pixfmt: "yuv420p", w: w, h: h, rng: rng, matrix: matrix, prim: prim, tr: tr, chroma: "left"}
}

// The reference case of brief 11: one release declares BT.709 primaries and
// transfer, the other leaves them unspecified. Treating that as BT.709 is an
// assumption, not a fact, and the comparison must say so.
func TestCompareDeclaredAgainstAssumedPair(t *testing.T) {
	a := colorOf(t, sdr(1920, 800, "tv", "bt709", "bt709", "bt709"), "")
	b := colorOf(t, sdr(1920, 800, "tv", "bt709", "", ""), "")
	c := CompareColor(a, b)
	expect(t, c, "matrix", VerdictIdentical)
	expect(t, c, "range", VerdictIdentical)
	expect(t, c, "primaries", VerdictLimitation, "B's primaries is assumed (rule primaries-from-matrix)", "same meaning")
	expect(t, c, "transfer", VerdictLimitation, "B's transfer is assumed (rule transfer-bt1886-limited-range)")
	expect(t, c, "dynamic_range", VerdictIdentical)
	if c.Overall != VerdictLimitation || len(c.Limitations()) != 2 {
		t.Fatalf("overall %s, limitations %d", c.Overall, len(c.Limitations()))
	}
	if r := row(t, c, "primaries"); r.A != "bt709 (declared)" || r.B != "bt709 (assumed: primaries-from-matrix)" {
		t.Errorf("sides %q %q", r.A, r.B)
	}
}

func TestCompareBothDeclared(t *testing.T) {
	same := CompareColor(colorOf(t, sdr(1920, 1080, "tv", "bt709", "bt709", "bt709"), ""), colorOf(t, sdr(1920, 1080, "tv", "bt709", "bt709", "bt709"), ""))
	if same.Overall != VerdictIdentical || len(same.Limitations()) != 0 {
		t.Fatalf("%+v", same)
	}

	// SD BT.601 against HD BT.709, all declared: each is read correctly on its
	// own, so the differences are fine for comparison.
	diff := CompareColor(colorOf(t, sdr(720, 576, "tv", "bt470bg", "bt470bg", "bt709"), ""), colorOf(t, sdr(1920, 1080, "tv", "bt709", "bt709", "bt709"), ""))
	expect(t, diff, "matrix", VerdictDiffersOK, "each side is interpreted correctly")
	expect(t, diff, "primaries", VerdictDiffersOK)
	expect(t, diff, "transfer", VerdictIdentical)
	if diff.Overall != VerdictDiffersOK {
		t.Fatalf("overall %s", diff.Overall)
	}

	// Full against limited range, declared both: differs, still fair.
	full := CompareColor(colorOf(t, sdr(1920, 1080, "pc", "bt709", "bt709", "iec61966-2-1"), ""), colorOf(t, sdr(1920, 1080, "tv", "bt709", "bt709", "bt709"), ""))
	expect(t, full, "range", VerdictDiffersOK)
	expect(t, full, "transfer", VerdictDiffersOK)
}

func TestCompareTagsThatMeanTheSame(t *testing.T) {
	// smpte170m and bt470bg are the same BT.601 matrix to mpv; bt709 and
	// smpte170m transfers are both BT.1886.
	a := colorOf(t, sdr(720, 480, "tv", "smpte170m", "smpte170m", "smpte170m"), "")
	b := colorOf(t, sdr(720, 576, "tv", "bt470bg", "smpte170m", "bt709"), "")
	c := CompareColor(a, b)
	expect(t, c, "matrix", VerdictIdentical, "tags differ", "mpv reads them the same way")
	expect(t, c, "transfer", VerdictIdentical, "tags differ")
	expect(t, c, "primaries", VerdictIdentical)
}

func TestCompareAssumedBothSides(t *testing.T) {
	a := colorOf(t, sdr(1920, 1080, "tv", "", "", ""), "")
	c := CompareColor(a, a)
	for _, f := range []string{"range", "matrix", "primaries", "transfer"} {
		expect(t, c, f, VerdictLimitation, "A's "+f+" is assumed", "B's")
	}
	// Both sides assume the same codec default by the same rule: fair.
	expect(t, c, "chroma_location", VerdictIdentical, "assumed on both sides")
}

// An assumed chroma location against a declared one is a limitation: the
// assumed side may really be sited differently (review finding on PR #41).
func TestCompareChromaAssumedAgainstDeclared(t *testing.T) {
	a := colorOf(t, sdr(1920, 1080, "tv", "bt709", "bt709", "bt709"), "")
	b, err := a.WithOverride(FieldChromaLocation, "left")
	if err != nil {
		t.Fatal(err)
	}
	c := CompareColor(a, b)
	expect(t, c, "chroma_location", VerdictLimitation, "A's chroma location is assumed")
}

// A pixel format whose player rules are not modeled must never compare as
// identical, even when the tags are equal text (review finding on PR #41).
func TestCompareUnmodeledFormat(t *testing.T) {
	g := colorOf(t, stream{codec: "ffv1", pixfmt: "gray", w: 640, h: 360, rng: "pc", matrix: "fcc", prim: "bt709", tr: "log100"}, "")
	if !g.Unmodeled {
		t.Fatal("gray should be unmodeled")
	}
	c := CompareColor(g, g)
	if c.Overall != VerdictLimitation {
		t.Fatalf("overall %s, want limitation", c.Overall)
	}
	for _, f := range []string{"range", "matrix", "primaries", "transfer"} {
		expect(t, c, f, VerdictLimitation, "not modeled")
	}
}

func TestCompareUnknownFields(t *testing.T) {
	a := colorOf(t, stream{codec: "ffv1", pixfmt: "gray", w: 640, h: 360}, "")
	b := colorOf(t, sdr(640, 360, "tv", "bt709", "bt709", "bt709"), "")
	c := CompareColor(a, b)
	expect(t, c, "matrix", VerdictLimitation, "unknown for A")
	expect(t, c, "dynamic_range", VerdictLimitation, "unknown for A")
}

func TestCompareHDR(t *testing.T) {
	sdrC := colorOf(t, sdr(3840, 2160, "tv", "bt709", "bt709", "bt709"), "")
	hdr10 := colorOf(t, hevcPQ(hdrMastering+","+hdrContent), "")
	pqNone := colorOf(t, hevcPQ(""), "")
	hlg := hevcPQ("")
	hlg.tr = "arib-std-b67"
	hlgC := colorOf(t, hlg, "")

	c := CompareColor(sdrC, hdr10)
	expect(t, c, "dynamic_range", VerdictLimitation, "one side is HDR and the other SDR", "not comparable")
	if _, ok := rowOK(c, "dolby_vision"); ok {
		t.Error("no Dolby Vision row without Dolby Vision")
	}

	c = CompareColor(hdr10, hdr10)
	expect(t, c, "dynamic_range", VerdictLimitation, "both are hdr10", "not trustworthy")
	expect(t, c, "static_metadata", VerdictIdentical)

	c = CompareColor(hdr10, hlgC)
	expect(t, c, "dynamic_range", VerdictLimitation, "formats differ")

	c = CompareColor(hdr10, pqNone)
	expect(t, c, "static_metadata", VerdictLimitation, "B is PQ without static metadata")
	if r := row(t, c, "static_metadata"); r.A == r.B {
		t.Errorf("sides must differ: %q", r.A)
	}

	other := colorOf(t, hevcPQ(strings.Replace(hdrMastering, "10000000/10000", "40000000/10000", 1)+","+hdrContent), "")
	expect(t, CompareColor(hdr10, other), "static_metadata", VerdictDiffersOK, "different displays")

	// HLG has no static metadata row of its own.
	if _, ok := rowOK(CompareColor(hlgC, hlgC), "static_metadata"); ok {
		t.Error("static metadata row for HLG only")
	}
}

func rowOK(c ColorComparison, field string) (FieldComparison, bool) {
	for _, f := range c.Fields {
		if f.Field == field {
			return f, true
		}
	}
	return FieldComparison{}, false
}

func TestCompareDolbyVision(t *testing.T) {
	p5 := colorOf(t, hevcPQ(dovi(5, 9, 0, 1, 0, 1)), "")
	p81 := colorOf(t, hevcPQ(dovi(8, 6, 1, 1, 0, 1)+","+hdrMastering), "")
	hdr10 := colorOf(t, hevcPQ(hdrMastering), "")

	c := CompareColor(p5, hdr10)
	expect(t, c, "dolby_vision", VerdictLimitation, "A is Dolby Vision without a compatible base layer", "not verified")
	expect(t, c, "dynamic_range", VerdictLimitation)
	if r := row(t, c, "dolby_vision"); r.A != "profile 5.0, no compatible base layer" || r.B != "none" {
		t.Errorf("sides %q %q", r.A, r.B)
	}

	c = CompareColor(p81, p81)
	expect(t, c, "dolby_vision", VerdictLimitation, "A is Dolby Vision with a compatible base layer (profile 8.1, compatible base layer (hdr10))")
}
