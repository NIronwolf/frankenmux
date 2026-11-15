// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"regexp"
	"strings"
)

// A heuristic guesses a fact from a track title. Its name appears in the model
// as Fact.Rule, so every guess says which pattern made it.
type heuristic struct {
	rule string
	re   *regexp.Regexp
}

var (
	commentaryTitle = &heuristic{"title-mentions-commentary",
		regexp.MustCompile(`(?i)\b(commentary|commentaries|comments?)\b`)}
	audioDescriptionTitle = &heuristic{"title-mentions-audio-description",
		regexp.MustCompile(`(?i)\b(audio[ -]?descri(ption|bed|ptive)|descriptive (audio|video|service)|video[ -]described)\b`)}
	hearingImpairedTitle = &heuristic{"title-mentions-sdh",
		regexp.MustCompile(`(?i)\b(sdh|hearing[ -]impaired|deaf|closed[ -]captions?)\b`)}
	forcedTitle = &heuristic{"title-mentions-forced",
		regexp.MustCompile(`(?i)\b(forced|foreign (parts?|language|dialogue|only))\b`)}
)

// flag reads one disposition bit and, if h is not nil and the bit is not set,
// falls back to the title heuristic.
//
//	bit set                 -> declared true
//	bit clear, title match  -> heuristic true
//	bit clear               -> declared false
//	bit absent, title match -> heuristic true
//	bit absent              -> unknown
func flag(disp map[string]scalar, key string, title Opt[string], h *heuristic) Fact[bool] {
	bit := Fact[bool]{}
	if v, ok := disp[key].int(); ok {
		bit = declared(v != 0)
	}
	if bit.Known() && bit.Value {
		return bit
	}
	if t, ok := title.Get(); ok && h != nil && h.re.MatchString(t) {
		return Fact[bool]{Value: true, Basis: BasisHeuristic, Rule: h.rule}
	}
	return bit
}

var subtitleFormats = map[string]SubtitleFormat{
	"subrip": SubtitleText, "srt": SubtitleText, "ass": SubtitleText, "ssa": SubtitleText,
	"mov_text": SubtitleText, "webvtt": SubtitleText, "text": SubtitleText,
	"subviewer": SubtitleText, "subviewer1": SubtitleText, "microdvd": SubtitleText,
	"mpl2": SubtitleText, "jacosub": SubtitleText, "realtext": SubtitleText,
	"sami": SubtitleText, "stl": SubtitleText, "vplayer": SubtitleText, "pjs": SubtitleText,
	"hdmv_pgs_subtitle": SubtitleBitmap, "dvd_subtitle": SubtitleBitmap,
	"dvb_subtitle": SubtitleBitmap, "xsub": SubtitleBitmap,
}

func subtitleFormat(codec Opt[string]) Fact[SubtitleFormat] {
	c, ok := codec.Get()
	if !ok {
		return Fact[SubtitleFormat]{}
	}
	if f, ok := subtitleFormats[strings.ToLower(c)]; ok {
		return Fact[SubtitleFormat]{Value: f, Basis: BasisDerived, Rule: "codec-table"}
	}
	return Fact[SubtitleFormat]{}
}

var (
	// 8-bit families: ffprobe gives no bits_per_raw_sample for many of these.
	eightBit = regexp.MustCompile(`^(yuva?j?\d{3}p|nv12|nv21|nv16|nv24|nv42|gray|ya8|gbra?p|rgb24|bgr24|rgba|bgra|argb|abgr|0rgb|rgb0|bgr0|0bgr|pal8)$`)
	// Deeper planar and semi-planar families end in the depth, e.g. yuv420p10le, p010le.
	deeperPlanar = regexp.MustCompile(`^(?:yuva?\d{3}p|gbra?p|gray|ya)(\d{1,2})(?:le|be)?$`)
	semiPlanar   = regexp.MustCompile(`^p[0-4](\d{2})(?:le|be)?$`)
)

// bitDepthFromPixFmt derives bits per component from a pixel format name. It
// answers only for names it recognizes; for anything else the depth stays unknown.
func bitDepthFromPixFmt(name string) (int, bool) {
	if eightBit.MatchString(name) {
		return 8, true
	}
	for _, re := range []*regexp.Regexp{deeperPlanar, semiPlanar} {
		if m := re.FindStringSubmatch(name); m != nil {
			n := 0
			for _, c := range m[1] {
				n = n*10 + int(c-'0')
			}
			if n >= 9 && n <= 16 {
				return n, true
			}
		}
	}
	return 0, false
}
