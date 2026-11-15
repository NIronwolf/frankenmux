// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"fmt"
	"strings"
)

// Color is what a video stream says about its color, and what the player
// would assume for whatever it leaves out. Brief 06 is the reason: two releases
// can differ only in a missing tag, and treating "missing" as a fact hides it.
//
// Every enumerated field is a Fact[string] whose Basis is one of:
//
//   - declared: the file states it (a bitstream or container field);
//   - derived: it follows from the pixel format (RGB is full range);
//   - assumed: the file does not say, so this is what mpv would use, and Rule
//     names the rule (see the rules in colorrules.go);
//   - override: the user set it (WithOverride). Nothing sets it yet.
//
// The values use ffprobe's tag names (bt709, smpte170m, smpte2084, ...), also
// for assumed values, so two sides can be shown in one vocabulary. Whether two
// names mean the same thing to the player is a separate question that
// CompareColor answers with the interpretation tables in colorrules.go.
//
// An unknown field means ffprobe said nothing and no rule applies, for example
// the size is unknown, or the pixel format is one whose rules are not modeled.
//
// How "declared" is decided: ffprobe reports a decoder default as if it were a
// tag. For untagged H.264 and HEVC it prints range "tv", and chroma location
// "left", on stream and frame alike. The two cases are the same bits: with
// video_signal_type_present_flag=0 an explicit `-color_range tv` writes the
// same SPS as no tag at all (checked with ffmpeg's trace_headers on H.264). So
// a value that equals the decoder default is declared only when something else
// shows the signaling is there:
//
//   - range "tv" is declared when matrix, primaries or transfer is also tagged
//     (a colour description implies the VUI signal-type block, which carries
//     video_full_range_flag). "tv" with nothing else tagged is assumed;
//   - range "pc" is declared: no decoder defaults to full range for YUV. The
//     yuvj pixel format ffprobe shows for full-range H.264 is itself chosen by
//     the decoder from the declared flag, so it adds nothing;
//   - chroma location "left" from h264, hevc or mpeg2video is assumed, because
//     those decoders report it without signaling (mpeg1video defaults to
//     "center", vp9 and ffv1 to unspecified). Any other chroma location is
//     declared.
//
// The test is conservative: it can label a genuinely declared "tv" as assumed
// (a container-level range with no other tags), never the reverse, and mpv
// treats both the same, so playback is unaffected.
type Color struct {
	Range          Fact[string] `json:"range"`
	Matrix         Fact[string] `json:"matrix"`
	Primaries      Fact[string] `json:"primaries"`
	Transfer       Fact[string] `json:"transfer"`
	ChromaLocation Fact[string] `json:"chroma_location"`

	// Mastering and ContentLight are the HDR static metadata (SMPTE ST 2086
	// and CTA-861.3 MaxCLL/MaxFALL). They are read from the stream's side data,
	// else from the first frames; Rule says which. They are never assumed:
	// without them, mpv falls back to the transfer's nominal peak (see
	// colorrules.go).
	Mastering    Fact[MasteringDisplay] `json:"mastering_display"`
	ContentLight Fact[ContentLight]     `json:"content_light"`
	// DolbyVision is the stream's Dolby Vision configuration record.
	DolbyVision Fact[DolbyVision] `json:"dolby_vision"`
	// HDR10Plus is whether HDR10+ dynamic metadata was seen in the first
	// HDR10PlusFrames video packets. True is declared. False is only an assumption
	// (the metadata may start later); unknown means the frames were not read.
	HDR10Plus Fact[bool] `json:"hdr10plus"`

	// Class is derived from the fields above and is refreshed by WithOverride.
	Class Classification `json:"classification"`
	// Unmodeled is set when the player's color rules for this pixel format
	// (gray, palette, XYZ, unknown) are not modeled. The tags are then shown as
	// the file states them, but what mpv makes of them is not known, so a
	// comparison treats every field as a limitation.
	Unmodeled bool `json:"unmodeled,omitempty"`
	// Notes says, in plain words, where the file and the player disagree, for
	// example a tag that mpv does not support and replaces by a guess.
	Notes []string `json:"notes"`
}

// MasteringDisplay is the mastering display colour volume (ST 2086). Either
// part can be missing. Luminance is in cd/m².
type MasteringDisplay struct {
	Primaries Opt[DisplayPrimaries] `json:"primaries"`
	Luminance Opt[Luminance]        `json:"luminance"`
}

// DisplayPrimaries are CIE 1931 xy chromaticities.
type DisplayPrimaries struct {
	Red   XY `json:"red"`
	Green XY `json:"green"`
	Blue  XY `json:"blue"`
	White XY `json:"white"`
}

// XY is a CIE 1931 chromaticity.
type XY struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Luminance is the mastering display's black and peak luminance in cd/m².
type Luminance struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// ContentLight is MaxCLL and MaxFALL in cd/m². A value of 0 in the file means
// "unknown" and is reported as unknown.
type ContentLight struct {
	MaxCLL  Opt[int] `json:"max_cll"`
	MaxFALL Opt[int] `json:"max_fall"`
}

// DolbyVision is the configuration record (ffprobe "DOVI configuration
// record"). Fields the record lacks are unknown.
type DolbyVision struct {
	VersionMajor Opt[int]  `json:"version_major"`
	VersionMinor Opt[int]  `json:"version_minor"`
	Profile      Opt[int]  `json:"profile"`
	Level        Opt[int]  `json:"level"`
	RPUPresent   Opt[bool] `json:"rpu_present"`
	ELPresent    Opt[bool] `json:"el_present"`
	BLPresent    Opt[bool] `json:"bl_present"`
	// BLCompatibilityID is dv_bl_signal_compatibility_id. BaseLayer names what
	// it says the base layer is: none, hdr10, sdr, hlg, or unknown for an id
	// this table does not know.
	BLCompatibilityID Opt[int]    `json:"bl_compatibility_id"`
	BaseLayer         Opt[string] `json:"base_layer"`
}

// Kind is the dynamic-range classification of a stream.
type Kind string

const (
	KindUnknown     Kind = "unknown"
	KindSDR         Kind = "sdr"
	KindHDR10       Kind = "hdr10"        // PQ with static metadata
	KindHLG         Kind = "hlg"          // HLG
	KindPQ          Kind = "pq"           // PQ without static metadata
	KindHDR10Plus   Kind = "hdr10plus"    // PQ with HDR10+ dynamic metadata
	KindDolbyVision Kind = "dolby-vision" // Dolby Vision configuration present
)

// Classification says what kind of picture the stream is, by its effective
// color fields. It describes the signaling, not the pixels: an 8-bit stream
// tagged PQ is classified as PQ.
type Classification struct {
	Kind Kind `json:"kind"`
	// Detail is a short plain-words reason, for example "profile 8.1, base
	// layer hdr10".
	Detail string `json:"detail,omitempty"`
	// DolbyVisionProfile and BaseLayerCompatible are set for Dolby Vision only.
	// A profile 5 stream has no compatible base layer: without Dolby Vision
	// processing its base layer is not an ordinary picture.
	DolbyVisionProfile  Opt[int]  `json:"dolby_vision_profile"`
	BaseLayerCompatible Opt[bool] `json:"base_layer_compatible"`
}

// HDR reports whether the classification is any kind of HDR.
func (c Classification) HDR() bool {
	switch c.Kind {
	case KindHDR10, KindHLG, KindPQ, KindHDR10Plus, KindDolbyVision:
		return true
	}
	return false
}

// HDR10PlusFrames is how many video packets (across all video streams) Probe
// reads to look for HDR10+ dynamic metadata; with reordering or several video
// streams, one stream may yield fewer frames. The read is bounded on purpose: it never decodes the whole file.
const HDR10PlusFrames = 5

// colorInput is everything resolveColor needs, as the probe reported it.
type colorInput struct {
	Codec, PixFmt                                 Opt[string]
	Width, Height                                 Opt[int]
	Range, Matrix, Primaries, Transfer, ChromaLoc Opt[string]

	Mastering    Fact[MasteringDisplay]
	ContentLight Fact[ContentLight]
	DolbyVision  Fact[DolbyVision]
	HDR10Plus    Fact[bool]
}

func assumed[T any](v T, rule string) Fact[T] {
	return Fact[T]{Value: v, Basis: BasisAssumed, Rule: rule}
}
func derivedFrom[T any](v T, rule string) Fact[T] {
	return Fact[T]{Value: v, Basis: BasisDerived, Rule: rule}
}

// resolveColor applies the rules in colorrules.go. The order mirrors mpv's
// mp_image_params_guess_csp: matrix, range, primaries (which reads the matrix),
// transfer (which reads the range), chroma location (which reads the range).
func resolveColor(in colorInput) Color {
	c := Color{
		Mastering:    in.Mastering,
		ContentLight: in.ContentLight,
		DolbyVision:  in.DolbyVision,
		HDR10Plus:    in.HDR10Plus,
		Notes:        []string{},
	}
	switch fam := pixFmtFamily(in.PixFmt); fam {
	case familyYUV:
		resolveYUV(&c, in)
	case familyRGB:
		resolveRGB(&c, in)
	default:
		// No rules for this format (gray, palette, XYZ, or an unknown pixel
		// format): report what the file says and assume nothing.
		c.Unmodeled = true
		c.Range, c.Matrix = declaredTag(in.Range), declaredTag(in.Matrix)
		c.Primaries, c.Transfer = declaredTag(in.Primaries), declaredTag(in.Transfer)
		c.ChromaLocation = declaredTag(in.ChromaLoc)
		if pf, ok := in.PixFmt.Get(); ok {
			c.Notes = append(c.Notes, fmt.Sprintf("pixel format %s: the player's color rules for it are not modeled, so nothing is assumed", pf))
		}
	}
	c.addStaticMetadataNote()
	c.Class = classify(c)
	return c
}

func declaredTag(o Opt[string]) Fact[string] {
	if v, ok := o.Get(); ok {
		return declared(v)
	}
	return Fact[string]{}
}

func resolveYUV(c *Color, in colorInput) {
	w, h := in.Width.Or(0), in.Height.Or(0)
	sizeKnown := in.Width.Known() && in.Height.Known()
	pixfmt := in.PixFmt.Or("")
	yuvj := strings.HasPrefix(pixfmt, "yuvj")

	// Matrix. mp_image_params_guess_csp keeps the matrices in yuvMatrices and
	// replaces any other (including "gbr", fcc, smpte2085) by a size guess.
	if t, ok := in.Matrix.Get(); ok {
		if _, ok := yuvMatrices[t]; ok {
			c.Matrix = declared(t)
		} else {
			c.Notes = append(c.Notes, fmt.Sprintf("matrix %q is not supported by mpv, which guesses from the picture size instead", t))
		}
	}
	if !c.Matrix.Known() && sizeKnown {
		c.Matrix = assumed(guessMatrix(w, h), RuleMatrixFromSize)
	}

	// Range.
	t, tagged := in.Range.Get()
	anyColorTag := in.Matrix.Known() || in.Primaries.Known() || in.Transfer.Known()
	switch {
	case tagged && t == "tv" && !anyColorTag && !yuvj:
		c.Range = assumed("tv", RuleRangeLimitedDefault)
	case tagged && (t == "tv" || t == "pc"):
		c.Range = declared(t)
	case yuvj:
		c.Range = assumed("pc", RuleRangeFullYUVJ)
	default:
		c.Range = assumed("tv", RuleRangeLimitedDefault)
	}

	// Primaries.
	if t, ok := in.Primaries.Get(); ok {
		if _, ok := primariesInterp[t]; ok {
			c.Primaries = declared(t)
		} else {
			c.Notes = append(c.Notes, fmt.Sprintf("primaries %q are not supported by mpv, which guesses from the matrix and size instead", t))
		}
	}
	if !c.Primaries.Known() {
		switch yuvMatrices[c.Matrix.Value] {
		case "bt2020nc", "bt2020c":
			if c.Matrix.Known() {
				c.Primaries = assumed("bt2020", RulePrimariesFromMatrix)
			}
		case "bt709":
			if c.Matrix.Known() {
				c.Primaries = assumed("bt709", RulePrimariesFromMatrix)
			}
		}
		if !c.Primaries.Known() && sizeKnown {
			c.Primaries = assumed(guessPrimaries(w, h), RulePrimariesFromSize)
		}
	}

	// Transfer.
	if t, ok := in.Transfer.Get(); ok {
		if _, ok := transferInterp[t]; ok {
			c.Transfer = declared(t)
		} else {
			c.Notes = append(c.Notes, fmt.Sprintf("transfer %q is not supported by mpv, which assumes one from the range instead", t))
		}
	}
	if !c.Transfer.Known() {
		switch c.Range.Value {
		case "tv":
			c.Transfer = assumed("bt709", RuleTransferLimited)
		case "pc":
			c.Transfer = assumed("iec61966-2-1", RuleTransferFull)
		}
	}

	// Chroma location.
	sub, subKnown := chromaSubsampled(pixfmt)
	loc, locTagged := in.ChromaLoc.Get()
	switch {
	case !subKnown:
		c.ChromaLocation = declaredTag(in.ChromaLoc)
	case !sub:
		c.ChromaLocation = assumed("center", RuleChromaCenterNotSubsampled)
	case locTagged && loc == "left" && chromaLeftIsDefault(in.Codec.Or("")):
		c.ChromaLocation = assumed("left", RuleChromaCodecDefaultLeft)
	case locTagged:
		c.ChromaLocation = declared(loc)
	case c.Range.Value == "pc":
		c.ChromaLocation = assumed("center", RuleChromaCenterFullRange)
	default:
		c.ChromaLocation = assumed("left", RuleChromaLeftLimitedRange)
	}
}

func resolveRGB(c *Color, in colorInput) {
	// mpv forces the matrix and range for an RGB pixel format
	// (mp_image_params_guess_csp, forced_csp == PL_COLOR_SYSTEM_RGB), whatever
	// the file's tags say.
	c.Matrix = derivedFrom("gbr", RulePixFmtRGB)
	c.Range = derivedFrom("pc", RulePixFmtRGB)
	c.Primaries, c.Transfer = declaredTag(in.Primaries), declaredTag(in.Transfer)
	if _, ok := primariesInterp[c.Primaries.Value]; !ok {
		c.Primaries = Fact[string]{}
	}
	if _, ok := transferInterp[c.Transfer.Value]; !ok {
		c.Transfer = Fact[string]{}
	}
	if !c.Primaries.Known() {
		c.Primaries = assumed("bt709", RuleRGBPrimaries)
	}
	if !c.Transfer.Known() {
		c.Transfer = assumed("iec61966-2-1", RuleRGBTransfer)
	}
	c.ChromaLocation = assumed("center", RuleChromaCenterNotSubsampled)
}

// addStaticMetadataNote records that static HDR metadata is present but will
// not be used: mp_image_params_guess_csp clears it when the transfer is not HDR.
func (c *Color) addStaticMetadataNote() {
	if !c.Mastering.Known() && !c.ContentLight.Known() {
		return
	}
	switch transferInterp[c.Transfer.Value] {
	case "pq", "hlg":
		return
	}
	if c.Transfer.Known() {
		c.Notes = append(c.Notes, "the stream carries HDR static metadata but its transfer is not HDR, so mpv discards the metadata")
	}
}

// classify derives the classification from the effective fields.
func classify(c Color) Classification {
	if dv, ok := c.DolbyVision.Get(); ok {
		cl := Classification{Kind: KindDolbyVision, DolbyVisionProfile: dv.Profile}
		compat, compatKnown := dv.BLCompatibilityID.Get()
		if compatKnown {
			if layer, ok := dv.BaseLayer.Get(); ok && layer != "unknown" {
				cl.BaseLayerCompatible = Some(layer != "none")
			}
		}
		prof := "profile unknown"
		if p, ok := dv.Profile.Get(); ok {
			prof = fmt.Sprintf("profile %d", p)
			if compatKnown {
				prof = fmt.Sprintf("profile %d.%d", p, compat)
			}
		}
		switch ok, known := cl.BaseLayerCompatible.Get(); {
		case !known:
			cl.Detail = prof + ", base layer compatibility unknown"
		case ok:
			cl.Detail = fmt.Sprintf("%s, compatible base layer (%s)", prof, dv.BaseLayer.Or("?"))
		default:
			cl.Detail = prof + ", no compatible base layer"
		}
		if c.HDR10Plus.Known() && c.HDR10Plus.Value {
			cl.Detail += ", also HDR10+ dynamic metadata"
		}
		return cl
	}
	if c.HDR10Plus.Known() && c.HDR10Plus.Value {
		return Classification{Kind: KindHDR10Plus, Detail: "PQ with HDR10+ dynamic metadata"}
	}
	switch transferInterp[c.Transfer.Value] {
	case "pq":
		if c.Mastering.Known() || c.ContentLight.Known() {
			return Classification{Kind: KindHDR10, Detail: "PQ with static metadata"}
		}
		return Classification{Kind: KindPQ, Detail: "PQ without static metadata"}
	case "hlg":
		return Classification{Kind: KindHLG, Detail: "hybrid log-gamma"}
	case "":
		if !c.Transfer.Known() {
			return Classification{Kind: KindUnknown, Detail: "the transfer is unknown"}
		}
	}
	return Classification{Kind: KindSDR}
}

// ColorField names an enumerated Color field.
type ColorField string

const (
	FieldRange          ColorField = "range"
	FieldMatrix         ColorField = "matrix"
	FieldPrimaries      ColorField = "primaries"
	FieldTransfer       ColorField = "transfer"
	FieldChromaLocation ColorField = "chroma_location"
)

// WithOverride returns a copy of c with one field set by the user. The value
// must be a tag name this package knows (ffprobe's names, for example "bt709",
// "smpte2084", "pc"). The classification is recomputed. Overrides are not
// persisted anywhere yet, and nothing applies them to playback: a later change
// must apply the same value to mpv's own options for each core.
func (c Color) WithOverride(field ColorField, value string) (Color, error) {
	valid := func(ok bool) error {
		if !ok {
			return fmt.Errorf("unknown %s value %q", field, value)
		}
		return nil
	}
	var target *Fact[string]
	var err error
	switch field {
	case FieldRange:
		target, err = &c.Range, valid(value == "tv" || value == "pc")
	case FieldMatrix:
		_, ok := yuvMatrices[value]
		target, err = &c.Matrix, valid(ok || value == "gbr")
	case FieldPrimaries:
		_, ok := primariesInterp[value]
		target, err = &c.Primaries, valid(ok)
	case FieldTransfer:
		_, ok := transferInterp[value]
		target, err = &c.Transfer, valid(ok)
	case FieldChromaLocation:
		_, ok := chromaNames[value]
		target, err = &c.ChromaLocation, valid(ok)
	default:
		return c, fmt.Errorf("unknown color field %q", field)
	}
	if err != nil {
		return c, err
	}
	*target = Fact[string]{Value: value, Basis: BasisOverride, Rule: "user"}
	c.Notes = append([]string(nil), c.Notes...)
	c.Class = classify(c)
	return c, nil
}
