// SPDX-License-Identifier: GPL-3.0-or-later

package media

import "strings"

// The assumption rules reproduce what mpv does with a stream that leaves color
// fields unspecified, so a comparison that assumes the same thing the player
// assumes stays consistent with normal playback. They were read from the mpv
// source at tags v0.41.0 (system mpv on Linux) and v0.42.0 (bundled on
// Windows). Paths are relative to the mpv source tree; line numbers are for
// v0.41.0 / v0.42.0.
//
// Where mpv applies them. A decoded picture carries libavcodec's tags
// (mp_image_from_av_frame, video/mp_image.c:1082 / 1102, through libplacebo's
// pl_*_from_av, which turn "unspecified" and unsupported values into UNKNOWN).
// Then filters/f_decoder_wrapper.c fix_image_params (555 / 625) merges the
// user's own overrides and calls mp_image_params_guess_csp
// (video/mp_image.c:969 / 989) "to guarantee all fields are at least set to
// legal values". The renderers call it again, which changes nothing:
// video/out/gpu/video.c (vo=gpu, the renderer behind vo=libmpv in 0.41) and
// video/out/vo_gpu_next.c.
//
// Differences between v0.41.0 and v0.42.0: the rules for matrix, range,
// primaries, transfer and chroma location are the same text in both. Three
// differences exist in code we do not model: YCgCo-RE/RO are accepted
// unconditionally in 0.42 (guarded by PL_API_VER >= 358 in 0.41, which any
// libplacebo that mpv 0.41 can build against may or may not satisfy); the XYZ
// branch assigns primaries and transfer differently; and 0.42 calls
// pl_color_space_infer where 0.41 calls pl_color_space_nominal_luma_ex to
// settle the signal peak of HDR.
// libplacebo's tag mappings used here are identical in v7.360.1 and v7.387.0
// (src/include/libplacebo/utils/libav_internal.h), the versions that bracket
// mpv 0.41 (needs >= 6.338.2) and 0.42 (needs >= 7.387.0).
//
// Not modeled: gray, palette and XYZ pixel formats (resolveColor assumes
// nothing for them), mpv's V-Log special case (full range, no libav tag for
// it), and the peak luminance mpv assumes when HDR static metadata is absent
// (libplacebo pl_color_transfer_nominal_peak: 10000 cd/m² for PQ, 1000 for HLG).

// Rule names. They appear in JSON, in the CLI and in comparison text, so
// treat them as stable identifiers.
const (
	// RuleMatrixFromSize: the matrix is BT.709 for width >= 1280 or height >
	// 576, else BT.601. mpv: video/csputils.c mp_csp_guess_colorspace (157 /
	// 190), called from mp_image_params_guess_csp when repr.sys is UNKNOWN or
	// not one of the supported YUV matrices (yuvMatrices).
	RuleMatrixFromSize = "matrix-from-size"

	// RuleRangeLimitedDefault: limited range. mpv: video/mp_image.c
	// infer_levels (938 / 958) returns LIMITED for every YUV format except
	// yuvj*, gray and ya (see RuleRangeFullYUVJ). mpv's own log shows it is
	// this rule that applies: for an untagged H.264 stream the decoder side
	// reads "auto" for range, and the filter chain then reads "limited". (ffprobe
	// reports "tv" for the same stream, which is why a bare "tv" is not taken
	// as a declaration; see Color.)
	RuleRangeLimitedDefault = "range-limited-default"
	// RuleRangeFullYUVJ: full range for a yuvj* pixel format with no range
	// tag. mpv: infer_levels, the YUVJ420P/411P/422P/444P/440P cases. ffprobe
	// always tags yuvj streams "pc" in practice, so only canned output reaches it.
	RuleRangeFullYUVJ = "range-full-yuvj"

	// RulePrimariesFromMatrix: BT.2020 primaries for a BT.2020 matrix (NC or C),
	// BT.709 primaries for a BT.709 matrix. mpv: mp_image_params_guess_csp,
	// "Guess based on the colormatrix as a first priority". It reads the matrix
	// after the matrix has been settled, so a guessed matrix counts.
	RulePrimariesFromMatrix = "primaries-from-matrix"
	// RulePrimariesFromSize: any other matrix is ambiguous, so by size: BT.709
	// for width >= 1280 or height > 576; 576 lines BT.601-625 (bt470bg);
	// 480 or 486 lines BT.601-525 (smpte170m); any other height BT.709. mpv:
	// video/csputils.c mp_csp_guess_primaries (162 / 195). Note a 640x360
	// picture gets the BT.601 matrix but BT.709 primaries.
	RulePrimariesFromSize = "primaries-from-size"

	// RuleTransferLimited: BT.1886 for limited range. mpv:
	// mp_image_params_guess_csp, "params->repr.levels == PL_COLOR_LEVELS_LIMITED
	// ? PL_COLOR_TRC_BT_1886 : PL_COLOR_TRC_SRGB". The value is stored as
	// "bt709", the tag name libplacebo maps to BT.1886 (pl_transfer_from_av).
	RuleTransferLimited = "transfer-bt1886-limited-range"
	// RuleTransferFull: sRGB for full range (same place). Stored as
	// "iec61966-2-1".
	RuleTransferFull = "transfer-srgb-full-range"

	// RuleChromaLeftLimitedRange and RuleChromaCenterFullRange: for a
	// subsampled format with no chroma location, limited range is "left" and
	// full range is "center". mpv: mp_image_params_guess_csp, the
	// mp_imgfmt_is_subsampled branch.
	RuleChromaLeftLimitedRange = "chroma-left-limited-range"
	RuleChromaCenterFullRange  = "chroma-center-full-range"
	// RuleChromaCenterNotSubsampled: a format without chroma subsampling is
	// always "center", whatever the file says (same function, else branch).
	RuleChromaCenterNotSubsampled = "chroma-center-not-subsampled"
	// RuleChromaCodecDefaultLeft: ffprobe reports "left" for these codecs
	// whether or not the stream signals a location; see Color.
	RuleChromaCodecDefaultLeft = "chroma-codec-default-left"

	// RulePixFmtRGB: an RGB pixel format forces the RGB matrix ("gbr") and full
	// range. mpv: mp_image_params_guess_csp, forced_csp == PL_COLOR_SYSTEM_RGB
	// (mp_imgfmt_get_forced_csp in video/img_format.c).
	RulePixFmtRGB = "pix_fmt-rgb"
	// RuleRGBPrimaries and RuleRGBTransfer: RGB content without tags is assumed
	// sRGB: BT.709 primaries and the sRGB transfer (same branch).
	RuleRGBPrimaries = "rgb-assume-srgb-primaries"
	RuleRGBTransfer  = "rgb-assume-srgb-transfer"

	// RuleNoHDR10PlusInFirstFrames: no HDR10+ dynamic metadata in the first
	// HDR10PlusFrames pictures. HDR10+ metadata is normally on every picture,
	// but a stream may start it later, so absence is an assumption.
	RuleNoHDR10PlusInFirstFrames = "no-hdr10plus-in-first-frames"
)

// yuvMatrices lists the matrix tags (ffprobe names) that mpv keeps for a YUV
// format, with the interpretation mpv gives them. Source: libplacebo's
// pl_system_from_av for the mapping, mp_image_params_guess_csp for the list of
// systems it accepts. Every other tag becomes UNKNOWN and is guessed: "gbr",
// "fcc", "smpte2085", "chroma-derived-nc", "chroma-derived-c", "ipt-c2".
var yuvMatrices = map[string]string{
	"bt709":     "bt709",
	"bt470bg":   "bt601",
	"smpte170m": "bt601",
	"smpte240m": "smpte240m",
	"bt2020nc":  "bt2020nc",
	"bt2020c":   "bt2020c",
	"ictcp":     "bt2100-pq", // libplacebo defaults ICTCP to PQ
	"ycgco":     "ycgco",
	"ycocg":     "ycgco",
	"ycgco-re":  "ycgco-re",
	"ycgco-ro":  "ycgco-ro",
}

// primariesInterp maps primaries tags to mpv's interpretation
// (libplacebo pl_primaries_from_av). Tags not listed are UNKNOWN to mpv.
// libplacebo also maps V-Gamut; it is not modeled here.
var primariesInterp = map[string]string{
	"bt709":     "bt709",
	"bt470m":    "bt470m",
	"bt470bg":   "bt601-625",
	"smpte170m": "bt601-525",
	"smpte240m": "bt601-525", // libplacebo maps 240M to the 525-line set
	"film":      "film-c",
	"bt2020":    "bt2020",
	"smpte428":  "cie1931",
	"smpte431":  "dci-p3",
	"smpte432":  "display-p3",
	"ebu3213":   "ebu3213",
	"jedec-p22": "ebu3213",
}

// transferInterp maps transfer tags to mpv's interpretation
// (libplacebo pl_transfer_from_av). The "log100" and "log316" tags have no
// libplacebo mapping, so mpv treats them as unspecified.
var transferInterp = map[string]string{
	"bt709":        "bt1886",
	"smpte170m":    "bt1886",
	"smpte240m":    "bt1886",
	"iec61966-2-4": "bt1886",
	"bt1361e":      "bt1886",
	"bt2020-10":    "bt1886",
	"bt2020-12":    "bt1886",
	"gamma22":      "gamma22",
	"gamma28":      "gamma28",
	"linear":       "linear",
	"iec61966-2-1": "srgb",
	"smpte2084":    "pq",
	"smpte428":     "st428",
	"arib-std-b67": "hlg",
}

var chromaNames = map[string]bool{
	"left": true, "center": true, "topleft": true, "top": true, "bottomleft": true, "bottom": true,
}

// guessMatrix is mp_csp_guess_colorspace.
func guessMatrix(w, h int) string {
	if w >= 1280 || h > 576 {
		return "bt709"
	}
	return "smpte170m" // BT.601; mpv does not tell the 525 and 625 flavors apart
}

// guessPrimaries is mp_csp_guess_primaries, with ffprobe's names.
func guessPrimaries(w, h int) string {
	if w >= 1280 || h > 576 {
		return "bt709"
	}
	switch h {
	case 576:
		return "bt470bg"
	case 480, 486:
		return "smpte170m"
	}
	return "bt709"
}

type pixFmtKind int

const (
	familyOther pixFmtKind = iota
	familyYUV
	familyRGB
)

// pixFmtFamily sorts a pixel format name into the families whose rules are
// modeled. Anything it does not recognize is familyOther, where nothing is
// assumed.
func pixFmtFamily(pf Opt[string]) pixFmtKind {
	name, ok := pf.Get()
	if !ok {
		return familyOther
	}
	for _, p := range []string{"yuv", "nv", "p010", "p012", "p016", "p210", "p212", "p216", "p410", "p412", "p416", "uyvy", "yuyv", "yvyu", "ayuv", "y210", "y212", "y216"} {
		if strings.HasPrefix(name, p) {
			return familyYUV
		}
	}
	for _, p := range []string{"rgb", "bgr", "gbr", "argb", "abgr", "0rgb", "0bgr", "x2rgb", "x2bgr"} {
		if strings.HasPrefix(name, p) {
			return familyRGB
		}
	}
	return familyOther
}

// chromaSubsampled reports whether the pixel format subsamples chroma
// (mp_imgfmt_is_subsampled: chroma_xs || chroma_ys). known is false for a name
// this table does not know.
func chromaSubsampled(pf string) (subsampled, known bool) {
	switch {
	case strings.Contains(pf, "444"), strings.HasPrefix(pf, "nv24"), strings.HasPrefix(pf, "nv42"),
		strings.HasPrefix(pf, "p41"), strings.HasPrefix(pf, "ayuv"):
		return false, true
	case strings.Contains(pf, "420"), strings.Contains(pf, "422"), strings.Contains(pf, "440"),
		strings.Contains(pf, "411"), strings.Contains(pf, "410"),
		strings.HasPrefix(pf, "nv12"), strings.HasPrefix(pf, "nv21"), strings.HasPrefix(pf, "nv16"),
		strings.HasPrefix(pf, "p01"), strings.HasPrefix(pf, "p21"),
		strings.HasPrefix(pf, "uyvy"), strings.HasPrefix(pf, "yuyv"), strings.HasPrefix(pf, "yvyu"),
		strings.HasPrefix(pf, "y21"):
		return true, true
	}
	return false, false
}

// chromaLeftIsDefault lists the codecs for which ffprobe reports chroma
// location "left" for a stream that does not signal one. Tested for h264, hevc
// and mpeg2video against synthetic untagged streams
// (TestChromaLeftIsDecoderDefault). mpeg1video reports "center" and vp9
// reports nothing, so neither is listed.
func chromaLeftIsDefault(codec string) bool {
	switch codec {
	case "h264", "hevc", "mpeg2video":
		return true
	}
	return false
}

// interpretation returns what mpv makes of a tag, and false when mpv does not
// know it. The field is one of the enumerated Color fields.
func interpretation(field ColorField, tag string) (string, bool) {
	var v string
	var ok bool
	switch field {
	case FieldRange:
		v, ok = tag, tag == "tv" || tag == "pc"
	case FieldMatrix:
		if tag == "gbr" {
			return "rgb", true
		}
		v, ok = yuvMatrices[tag]
	case FieldPrimaries:
		v, ok = primariesInterp[tag]
	case FieldTransfer:
		v, ok = transferInterp[tag]
	case FieldChromaLocation:
		v, ok = tag, chromaNames[tag]
	}
	return v, ok
}
