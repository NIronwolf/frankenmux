// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"fmt"
	"strings"
)

// Verdict is the outcome of comparing one color field of two streams.
type Verdict string

const (
	// VerdictIdentical: both sides mean the same thing to the player.
	VerdictIdentical Verdict = "identical"
	// VerdictDiffersOK: the values differ, but each side is interpreted
	// correctly on its own, so the comparison is still fair.
	VerdictDiffersOK Verdict = "differs-ok"
	// VerdictLimitation: the comparison has a caveat the UI must show.
	VerdictLimitation Verdict = "limitation"
)

func (v Verdict) rank() int {
	switch v {
	case VerdictLimitation:
		return 2
	case VerdictDiffersOK:
		return 1
	}
	return 0
}

// FieldComparison is one row of a ColorComparison. A and B show each side's
// value with its origin; Why is plain words.
type FieldComparison struct {
	Field   string  `json:"field"`
	A       string  `json:"a"`
	B       string  `json:"b"`
	Verdict Verdict `json:"verdict"`
	Why     string  `json:"why"`
}

// ColorComparison is the result of CompareColor. Overall is the worst verdict
// of any field.
type ColorComparison struct {
	Fields  []FieldComparison `json:"fields"`
	Overall Verdict           `json:"overall"`
}

// Limitations returns the rows the UI must show.
func (c ColorComparison) Limitations() []FieldComparison {
	var out []FieldComparison
	for _, f := range c.Fields {
		if f.Verdict == VerdictLimitation {
			out = append(out, f)
		}
	}
	return out
}

// CompareColor compares the color of two video streams, field by field.
//
// Differences are judged by what mpv does with each tag, not by the tag text:
// matrix smpte170m and bt470bg are the same BT.601 matrix. Each side is
// interpreted on its own (ADR 0002 decision 1), so a difference in a declared
// field is fine for comparison. These cases are limitations:
//
//   - any range, matrix, primaries or transfer that is assumed on either side,
//     even when the assumed value happens to equal the other side's (brief 06:
//     the match is only as good as the assumption), or unknown on either side;
//   - any HDR on either side. The renderer is SDR-only (ADR 0002 decision 5),
//     so HDR against SDR is not a brightness comparison, and neither is HDR
//     against HDR;
//   - Dolby Vision without a compatible base layer (profile 5), and missing
//     static metadata on a PQ stream;
//   - an assumed chroma location (it shifts chroma by a fraction of a pixel,
//     which shows on colored edges and fine detail), unless both sides assume
//     the same codec default by the same rule, so a wrong default shifts both
//     alike;
//   - a tag the model cannot map to mpv's interpretation, or a pixel format
//     whose rules are not modeled (Color.Unmodeled) on either side: its
//     meaning to the player is unknown, so equal text proves nothing.
func CompareColor(a, b Color) ColorComparison {
	var rows []FieldComparison
	rows = append(rows, compareDynamicRange(a, b))
	for _, f := range []struct {
		field ColorField
		a, b  Fact[string]
	}{
		{FieldRange, a.Range, b.Range},
		{FieldMatrix, a.Matrix, b.Matrix},
		{FieldPrimaries, a.Primaries, b.Primaries},
		{FieldTransfer, a.Transfer, b.Transfer},
		{FieldChromaLocation, a.ChromaLocation, b.ChromaLocation},
	} {
		rows = append(rows, compareTag(f.field, f.a, f.b, a.Unmodeled, b.Unmodeled))
	}
	if r, ok := compareDolbyVision(a, b); ok {
		rows = append(rows, r)
	}
	if r, ok := compareStaticMetadata(a, b); ok {
		rows = append(rows, r)
	}
	res := ColorComparison{Fields: rows, Overall: VerdictIdentical}
	for _, r := range rows {
		if r.Verdict.rank() > res.Overall.rank() {
			res.Overall = r.Verdict
		}
	}
	return res
}

// DescribeTag renders a color field with its origin, for display: "bt709
// (declared)", "bt709 (assumed: primaries-from-matrix)", "unknown".
func DescribeTag(f Fact[string]) string {
	if !f.Known() {
		return "unknown"
	}
	switch f.Basis {
	case BasisDeclared:
		return f.Value + " (declared)"
	case BasisOverride:
		return f.Value + " (override)"
	}
	if f.Rule != "" {
		return fmt.Sprintf("%s (%s: %s)", f.Value, f.Basis, f.Rule)
	}
	return fmt.Sprintf("%s (%s)", f.Value, f.Basis)
}

func compareTag(field ColorField, a, b Fact[string], unmodeledA, unmodeledB bool) FieldComparison {
	row := FieldComparison{Field: string(field), A: DescribeTag(a), B: DescribeTag(b)}
	label := strings.ReplaceAll(string(field), "_", " ")
	if !a.Known() || !b.Known() {
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("the %s is unknown for %s, so it cannot be compared", label, unknownSides(a.Known(), b.Known()))
		return row
	}
	ia, oka := interpretation(field, a.Value)
	ib, okb := interpretation(field, b.Value)
	if !oka || !okb || unmodeledA || unmodeledB {
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("what the player makes of the %s is not modeled for %s, so even equal tags prove nothing",
			label, unknownSides(oka && !unmodeledA, okb && !unmodeledB))
		return row
	}
	same := ia == ib
	var assumedSides []string
	for _, s := range []struct {
		name string
		f    Fact[string]
	}{{"A", a}, {"B", b}} {
		if s.f.Basis == BasisAssumed {
			assumedSides = append(assumedSides, fmt.Sprintf("%s's %s is assumed (rule %s): the file does not state it, or states it in a way that cannot be told apart from the codec's default", s.name, label, s.f.Rule))
		}
	}
	switch {
	case field == FieldChromaLocation && same && a.Basis == BasisAssumed && b.Basis == BasisAssumed && a.Rule == b.Rule:
		// Both sides take the codec standard's default siting by the same rule.
		// A wrong default would shift both alike, so the comparison stays fair;
		// the A and B columns still show the assumption.
		row.Verdict = VerdictIdentical
		row.Why = fmt.Sprintf("both chroma location %s, assumed on both sides by the same rule (%s), so a wrong default would affect both alike", a.Value, a.Rule)
	case len(assumedSides) > 0:
		row.Verdict = VerdictLimitation
		row.Why = strings.Join(assumedSides, ", and ") + ". "
		if same {
			row.Why += "Both sides end up with the same meaning, but that depends on the assumption being right."
		} else {
			row.Why += "The two sides also differ, so the result depends on the assumption being right."
		}
	case same && a.Value == b.Value:
		row.Verdict = VerdictIdentical
		row.Why = fmt.Sprintf("both %s %s", label, a.Value)
	case same:
		row.Verdict = VerdictIdentical
		row.Why = fmt.Sprintf("the tags differ (%s, %s) but mpv reads them the same way", a.Value, b.Value)
	default:
		row.Verdict = VerdictDiffersOK
		row.Why = fmt.Sprintf("the %s differs (%s, %s); each side is interpreted correctly on its own, so the comparison is fair", label, a.Value, b.Value)
	}
	return row
}

func unknownSides(a, b bool) string {
	switch {
	case !a && !b:
		return "both sides"
	case !a:
		return "A"
	}
	return "B"
}

func describeKind(c Classification) string {
	if c.Detail == "" {
		return string(c.Kind)
	}
	return fmt.Sprintf("%s (%s)", c.Kind, c.Detail)
}

func compareDynamicRange(a, b Color) FieldComparison {
	ca, cb := a.Class, b.Class
	row := FieldComparison{Field: "dynamic_range", A: describeKind(ca), B: describeKind(cb)}
	switch {
	case ca.Kind == KindUnknown || cb.Kind == KindUnknown:
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("the dynamic range is unknown for %s, so brightness cannot be compared", unknownSides(ca.Kind != KindUnknown, cb.Kind != KindUnknown))
	case !ca.HDR() && !cb.HDR():
		row.Verdict = VerdictIdentical
		row.Why = "both are SDR"
	case ca.HDR() != cb.HDR():
		row.Verdict = VerdictLimitation
		row.Why = "one side is HDR and the other SDR: their brightness is not comparable, and the SDR-only renderer can only show an approximation of the HDR side"
	case ca.Kind == cb.Kind:
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("both are %s, but the renderer is SDR-only and tone-maps each side, so absolute brightness is not trustworthy", ca.Kind)
	default:
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("the HDR formats differ (%s, %s), and the renderer is SDR-only, so brightness is not trustworthy", ca.Kind, cb.Kind)
	}
	return row
}

func compareDolbyVision(a, b Color) (FieldComparison, bool) {
	if a.Class.Kind != KindDolbyVision && b.Class.Kind != KindDolbyVision {
		return FieldComparison{}, false
	}
	row := FieldComparison{Field: "dolby_vision", A: dvSummary(a), B: dvSummary(b)}
	var why []string
	for _, s := range []struct {
		name string
		c    Color
	}{{"A", a}, {"B", b}} {
		if s.c.Class.Kind != KindDolbyVision {
			continue
		}
		switch ok, known := s.c.Class.BaseLayerCompatible.Get(); {
		case known && !ok:
			why = append(why, fmt.Sprintf("%s is Dolby Vision without a compatible base layer (%s): its base layer is not an ordinary picture, so the comparison only holds if the player applies Dolby Vision processing, which is not verified here", s.name, s.c.Class.Detail))
		case !known:
			why = append(why, fmt.Sprintf("%s is Dolby Vision and its base layer compatibility is unknown", s.name))
		default:
			why = append(why, fmt.Sprintf("%s is Dolby Vision with a compatible base layer (%s); which layer the player shows is not verified here", s.name, s.c.Class.Detail))
		}
	}
	row.Verdict = VerdictLimitation
	row.Why = strings.Join(why, "; ")
	return row, true
}

func dvSummary(c Color) string {
	if c.Class.Kind != KindDolbyVision {
		return "none"
	}
	return c.Class.Detail
}

func isPQ(c Color) bool { return transferInterp[c.Transfer.Value] == "pq" }

func compareStaticMetadata(a, b Color) (FieldComparison, bool) {
	if !isPQ(a) && !isPQ(b) {
		return FieldComparison{}, false
	}
	row := FieldComparison{Field: "static_metadata", A: staticSummary(a), B: staticSummary(b)}
	var missing []string
	for _, s := range []struct {
		name string
		c    Color
	}{{"A", a}, {"B", b}} {
		if isPQ(s.c) && !s.c.Mastering.Known() && !s.c.ContentLight.Known() {
			missing = append(missing, s.name)
		}
	}
	switch {
	case len(missing) > 0:
		row.Verdict = VerdictLimitation
		row.Why = fmt.Sprintf("%s is PQ without static metadata, so the player assumes the peak brightness from the transfer instead of the mastering display's", strings.Join(missing, " and "))
	case row.A == row.B:
		row.Verdict = VerdictIdentical
		row.Why = "the same static metadata on both sides"
	default:
		row.Verdict = VerdictDiffersOK
		row.Why = "the static metadata differs: the two were mastered for different displays"
	}
	return row, true
}

func staticSummary(c Color) string {
	var parts []string
	if m, ok := c.Mastering.Get(); ok {
		if l, ok := m.Luminance.Get(); ok {
			parts = append(parts, fmt.Sprintf("mastering %g-%g cd/m2", l.Min, l.Max))
		} else {
			parts = append(parts, "mastering primaries only")
		}
		if p, ok := m.Primaries.Get(); ok {
			parts = append(parts, fmt.Sprintf("R(%g,%g) G(%g,%g) B(%g,%g) W(%g,%g)", p.Red.X, p.Red.Y, p.Green.X, p.Green.Y, p.Blue.X, p.Blue.Y, p.White.X, p.White.Y))
		}
	}
	if cl, ok := c.ContentLight.Get(); ok {
		parts = append(parts, fmt.Sprintf("MaxCLL %s MaxFALL %s", optInt0(cl.MaxCLL), optInt0(cl.MaxFALL)))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func optInt0(o Opt[int]) string {
	if v, ok := o.Get(); ok {
		return fmt.Sprint(v)
	}
	return "?"
}
