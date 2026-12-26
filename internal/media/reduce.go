// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// scalar is a JSON value read leniently as text. ffprobe writes most numbers as
// strings ("48000") and some as numbers (2), and writes "N/A" for gaps.
type scalar string

func (s *scalar) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) == 0 || string(b) == "null" || b[0] == '{' || b[0] == '[':
		*s = ""
	case b[0] == '"':
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = scalar(v)
	default:
		*s = scalar(b)
	}
	return nil
}

// text returns the value unless it is empty or ffprobe's "N/A".
func (s scalar) text() (string, bool) {
	v := strings.TrimSpace(string(s))
	return v, v != "" && v != "N/A"
}

func (s scalar) int() (int64, bool) {
	v, ok := s.text()
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil
}

func (s scalar) float() (float64, bool) {
	v, ok := s.text()
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

func optString(s scalar) Opt[string] {
	if v, ok := s.text(); ok {
		return Some(v)
	}
	return Opt[string]{}
}

// optColor is optString for color tags, where "unknown" and "unspecified" mean
// the file does not say.
func optColor(s scalar) Opt[string] {
	if v, ok := s.text(); ok && v != "unknown" && v != "unspecified" {
		return Some(v)
	}
	return Opt[string]{}
}

func optPositive(s scalar) Opt[int64] {
	if n, ok := s.int(); ok && n > 0 {
		return Some(n)
	}
	return Opt[int64]{}
}

func optInt(s scalar) Opt[int] {
	if n, ok := optPositive(s).Get(); ok && n <= math.MaxInt32 {
		return Some(int(n))
	}
	return Opt[int]{}
}

func optSeconds(s scalar) Opt[float64] {
	if f, ok := s.float(); ok {
		return Some(f)
	}
	return Opt[float64]{}
}

func optRational(s scalar, sep string) Opt[Rational] {
	if v, ok := s.text(); ok {
		if r, ok := parseRational(v, sep); ok {
			return Some(r)
		}
	}
	return Opt[Rational]{}
}

type rawStream struct {
	Index          scalar            `json:"index"`
	CodecName      scalar            `json:"codec_name"`
	CodecType      scalar            `json:"codec_type"`
	Profile        scalar            `json:"profile"`
	Width          scalar            `json:"width"`
	Height         scalar            `json:"height"`
	SAR            scalar            `json:"sample_aspect_ratio"`
	DAR            scalar            `json:"display_aspect_ratio"`
	PixFmt         scalar            `json:"pix_fmt"`
	FieldOrder     scalar            `json:"field_order"`
	BitsPerRaw     scalar            `json:"bits_per_raw_sample"`
	RFrameRate     scalar            `json:"r_frame_rate"`
	AvgFrameRate   scalar            `json:"avg_frame_rate"`
	StartTime      scalar            `json:"start_time"`
	BitRate        scalar            `json:"bit_rate"`
	Channels       scalar            `json:"channels"`
	ChannelLayout  scalar            `json:"channel_layout"`
	SampleRate     scalar            `json:"sample_rate"`
	ColorRange     scalar            `json:"color_range"`
	ColorSpace     scalar            `json:"color_space"`
	ColorPrimaries scalar            `json:"color_primaries"`
	ColorTransfer  scalar            `json:"color_transfer"`
	ChromaLocation scalar            `json:"chroma_location"`
	SideData       []rawSideData     `json:"side_data_list"`
	Disposition    map[string]scalar `json:"disposition"`
	Tags           map[string]scalar `json:"tags"`
}

// tag finds a tag by name, ignoring case: Matroska writes "language" and
// "BPS", other containers differ.
func (s rawStream) tag(name string) scalar {
	for k, v := range s.Tags {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

type rawProbe struct {
	ProgramVersion struct {
		Version scalar `json:"version"`
	} `json:"program_version"`
	Format struct {
		FormatName scalar `json:"format_name"`
		StartTime  scalar `json:"start_time"`
		Duration   scalar `json:"duration"`
		Size       scalar `json:"size"`
		BitRate    scalar `json:"bit_rate"`
	} `json:"format"`
	Streams  []rawStream `json:"streams"`
	Chapters []struct {
		StartTime scalar            `json:"start_time"`
		EndTime   scalar            `json:"end_time"`
		Tags      map[string]scalar `json:"tags"`
	} `json:"chapters"`
}

// Parse reduces ffprobe's JSON (as produced by the arguments Probe uses) to a
// Source. Path and Warnings are not part of ffprobe's JSON and are left for the
// caller. Parse never panics on odd input: anything it cannot read is unknown.
// Without frame data (see ParseWithFrames) HDR10+ and frame-level HDR static
// metadata stay unknown.
func Parse(data []byte) (Source, error) { return parse(data, nil) }

func parse(data []byte, frames map[int]*frameFacts) (Source, error) {
	var raw rawProbe
	if err := json.Unmarshal(data, &raw); err != nil {
		return Source{}, fmt.Errorf("parse ffprobe output: %w", err)
	}
	if _, ok := raw.Format.FormatName.text(); !ok && len(raw.Streams) == 0 {
		return Source{}, errors.New("ffprobe reported no container and no streams")
	}
	src := Source{
		SchemaVersion:  ProbeSchemaVersion,
		FFprobeVersion: optString(raw.ProgramVersion.Version),
		Container: Container{
			Format:   optString(raw.Format.FormatName),
			Duration: optSeconds(raw.Format.Duration),
			Start:    optSeconds(raw.Format.StartTime),
			Size:     optPositive(raw.Format.Size),
			BitRate:  optPositive(raw.Format.BitRate),
		},
		Chapters:  []Chapter{},
		Video:     []VideoStream{},
		Audio:     []AudioStream{},
		Subtitles: []SubtitleStream{},
		Other:     []OtherStream{},
		Warnings:  []string{},
	}
	for _, c := range raw.Chapters {
		title := scalar("")
		for k, v := range c.Tags {
			if strings.EqualFold(k, "title") {
				title = v
			}
		}
		src.Chapters = append(src.Chapters, Chapter{Start: optSeconds(c.StartTime), End: optSeconds(c.EndTime), Title: optString(title)})
	}
	for pos, s := range raw.Streams {
		base := StreamBase{
			Index:    pos,
			Codec:    optString(s.CodecName),
			Profile:  optString(s.Profile),
			Language: optString(s.tag("language")),
			Title:    optString(s.tag("title")),
			Start:    optSeconds(s.StartTime),
		}
		if n, ok := s.Index.int(); ok && n >= 0 && n <= math.MaxInt32 {
			base.Index = int(n)
		}
		kind, _ := s.CodecType.text()
		switch {
		case kind == "video" && isAttachedPicture(s):
			src.Other = append(src.Other, OtherStream{Index: base.Index, Type: Some("attached_pic"), Codec: base.Codec})
		case kind == "video":
			src.Video = append(src.Video, videoStream(base, s, frames))
		case kind == "audio":
			src.Audio = append(src.Audio, audioStream(base, s))
		case kind == "subtitle":
			src.Subtitles = append(src.Subtitles, subtitleStream(base, s))
		default:
			src.Other = append(src.Other, OtherStream{Index: base.Index, Type: optString(s.CodecType), Codec: base.Codec})
		}
	}
	return src, nil
}

func isAttachedPicture(s rawStream) bool {
	n, ok := s.Disposition["attached_pic"].int()
	return ok && n != 0
}

// streamBitRate reads bit_rate, then the BPS statistics tag that mkvmerge
// writes. The tag is declared by the muxer but can be stale after a remux, so
// the model names it.
func streamBitRate(s rawStream) Fact[int64] {
	if n, ok := optPositive(s.BitRate).Get(); ok {
		return declared(n)
	}
	for _, tag := range []string{"BPS", "BPS-eng"} { // The second is what older mkvmerge files give.
		if n, ok := optPositive(s.tag(tag)).Get(); ok {
			return Fact[int64]{Value: n, Basis: BasisDeclared, Rule: "tag:BPS"}
		}
	}
	return Fact[int64]{}
}

func videoStream(base StreamBase, s rawStream, frames map[int]*frameFacts) VideoStream {
	v := VideoStream{
		StreamBase:    base,
		Width:         optInt(s.Width),
		Height:        optInt(s.Height),
		SampleAspect:  optRational(s.SAR, ":"),
		AvgFrameRate:  optRational(s.AvgFrameRate, "/"),
		RealFrameRate: optRational(s.RFrameRate, "/"),
		FieldOrder:    optString(s.FieldOrder),
		PixelFormat:   optString(s.PixFmt),
		BitRate:       streamBitRate(s),
	}
	if d, ok := optRational(s.DAR, ":").Get(); ok {
		v.DisplayAspect = declared(d)
	} else if d, ok := deriveDisplayAspect(v.Width, v.Height, v.SampleAspect); ok {
		v.DisplayAspect = Fact[Rational]{Value: d, Basis: BasisDerived, Rule: "width*sar/height"}
	}
	v.Color = resolveColor(colorInput{
		Codec: base.Codec, PixFmt: v.PixelFormat, Width: v.Width, Height: v.Height,
		Range: optColor(s.ColorRange), Matrix: optColor(s.ColorSpace),
		Primaries: optColor(s.ColorPrimaries), Transfer: optColor(s.ColorTransfer),
		ChromaLoc: optColor(s.ChromaLocation),
		Mastering: streamMastering(s.SideData, frames[base.Index]), ContentLight: streamContentLight(s.SideData, frames[base.Index]),
		DolbyVision: streamDolbyVision(s.SideData), HDR10Plus: hdr10Plus(frames[base.Index]),
	})
	if n, ok := optInt(s.BitsPerRaw).Get(); ok {
		v.BitDepth = declared(n)
	} else if pf, ok := v.PixelFormat.Get(); ok {
		if n, ok := bitDepthFromPixFmt(pf); ok {
			v.BitDepth = Fact[int]{Value: n, Basis: BasisDerived, Rule: "pix_fmt-name"}
		}
	}
	return v
}

func deriveDisplayAspect(w, h Opt[int], sar Opt[Rational]) (Rational, bool) {
	wv, ok1 := w.Get()
	hv, ok2 := h.Get()
	sv, ok3 := sar.Get()
	if !ok1 || !ok2 || !ok3 {
		return Rational{}, false
	}
	n, d := int64(wv)*sv.Num, int64(hv)*sv.Den
	g := gcd(n, d)
	return Rational{n / g, d / g}, true
}

func gcd(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func audioStream(base StreamBase, s rawStream) AudioStream {
	return AudioStream{
		StreamBase:      base,
		Channels:        optInt(s.Channels),
		ChannelLayout:   optString(s.ChannelLayout),
		SampleRate:      optInt(s.SampleRate),
		BitRate:         streamBitRate(s),
		Default:         flag(s.Disposition, "default", base.Title, nil),
		Forced:          flag(s.Disposition, "forced", base.Title, nil),
		Commentary:      flag(s.Disposition, "comment", base.Title, commentaryTitle),
		HearingImpaired: flag(s.Disposition, "hearing_impaired", base.Title, nil),
		VisualImpaired:  flag(s.Disposition, "visual_impaired", base.Title, audioDescriptionTitle),
	}
}

func subtitleStream(base StreamBase, s rawStream) SubtitleStream {
	return SubtitleStream{
		StreamBase:      base,
		Format:          subtitleFormat(base.Codec),
		Default:         flag(s.Disposition, "default", base.Title, nil),
		Forced:          flag(s.Disposition, "forced", base.Title, forcedTitle),
		HearingImpaired: flag(s.Disposition, "hearing_impaired", base.Title, hearingImpairedTitle),
	}
}

// sanitize makes untrusted text (ffprobe stderr) safe to print: control
// characters become spaces and runs of space collapse.
func sanitize(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
}
