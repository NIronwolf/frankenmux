// SPDX-License-Identifier: GPL-3.0-or-later

// Package media is the domain model for one media source: what ffprobe reports
// about its container, streams and chapters, reduced to typed values.
//
// Three rules shape the model:
//
//   - A value that is missing or unparsable is unknown (Opt, Fact), never a
//     silent 0 or "".
//   - A fact that was inferred rather than read carries its Basis and, for
//     inferred values, the named Rule. A disposition flag in the container is
//     declared; a guess from a track title is a heuristic.
//   - Nothing is inferred from file names.
//
// The package has no UI, rendering or integration imports. Probing reads the
// input through ffprobe and never opens it for writing.
package media

// ProbeSchemaVersion identifies the shape and meaning of Source. Bump it when a
// field is added, removed or reinterpreted, so cached probes can be told stale.
const ProbeSchemaVersion = 1

// Source is everything probed from one file. Times are in seconds.
type Source struct {
	SchemaVersion int `json:"schema_version"`
	// Path is the path as it was given to Probe.
	Path string `json:"path"`
	// FFprobeVersion is the version string of the ffprobe that produced the data.
	FFprobeVersion Opt[string]      `json:"ffprobe_version"`
	Container      Container        `json:"container"`
	Chapters       []Chapter        `json:"chapters"`
	Video          []VideoStream    `json:"video"`
	Audio          []AudioStream    `json:"audio"`
	Subtitles      []SubtitleStream `json:"subtitles"`
	// Other lists streams that are none of the above: attached pictures
	// (cover art), data and attachment streams.
	Other []OtherStream `json:"other"`
	// Warnings holds messages ffprobe printed although it succeeded, such as
	// a damaged or truncated file, with control characters removed.
	Warnings []string `json:"warnings"`
}

// Container is the file-level metadata.
type Container struct {
	// Format is ffprobe's format_name, for example "matroska,webm".
	Format Opt[string] `json:"format"`
	// Duration, Start and Size are as stated by the container; an unseekable or
	// damaged file may state none of them.
	Duration Opt[float64] `json:"duration_seconds"`
	Start    Opt[float64] `json:"start_seconds"`
	Size     Opt[int64]   `json:"size_bytes"`
	// BitRate is the overall bit rate in bits per second.
	BitRate Opt[int64] `json:"bit_rate"`
}

// Chapter is one chapter. Start and End are in seconds.
type Chapter struct {
	Start Opt[float64] `json:"start_seconds"`
	End   Opt[float64] `json:"end_seconds"`
	Title Opt[string]  `json:"title"`
}

// StreamBase holds what every kind of stream has.
type StreamBase struct {
	// Index is ffprobe's stream index, which `ffmpeg -map 0:N` uses.
	Index int         `json:"index"`
	Codec Opt[string] `json:"codec"`
	// Profile is the codec profile as ffprobe names it, for example "High", or
	// for DTS "DTS" (core) versus "DTS-HD MA".
	Profile Opt[string] `json:"profile"`
	// Language is the language tag exactly as stored (ISO 639-2 or -1). "und"
	// is a real stored value meaning undetermined; Unknown means no tag.
	Language Opt[string] `json:"language"`
	Title    Opt[string] `json:"title"`
	// Start is the stream's first timestamp in seconds.
	Start Opt[float64] `json:"start_seconds"`
}

// Color holds the raw color tags of a video stream as ffprobe reports them.
// "unknown" and "unspecified" are not stored: they mean the file does not say,
// so the field is Unknown. Deciding what to assume for a missing tag, and
// reading HDR side data, is a separate step (issue #36) built on this record.
//
// Caveat for that step: ffprobe can report a decoder default (for example
// range "tv" for an H.264 stream with no color signaling) as if it were a tag,
// so a known value here is what ffprobe says, not proof that the file declares it.
type Color struct {
	Range     Opt[string] `json:"range"`
	Space     Opt[string] `json:"space"`
	Primaries Opt[string] `json:"primaries"`
	Transfer  Opt[string] `json:"transfer"`
}

// VideoStream is a picture stream. Attached pictures are in Source.Other.
type VideoStream struct {
	StreamBase
	Width  Opt[int] `json:"width"`
	Height Opt[int] `json:"height"`
	// SampleAspect is the pixel aspect ratio. DisplayAspect is declared when
	// the stream states it, otherwise derived from size and SampleAspect.
	SampleAspect  Opt[Rational]  `json:"sample_aspect"`
	DisplayAspect Fact[Rational] `json:"display_aspect"`
	// AvgFrameRate and RealFrameRate are exact rationals in frames per second.
	// The real rate is the lowest rate that represents every timestamp.
	AvgFrameRate  Opt[Rational] `json:"avg_frame_rate"`
	RealFrameRate Opt[Rational] `json:"real_frame_rate"`
	// FieldOrder is ffprobe's name: progressive, tt, bb, tb or bt.
	FieldOrder  Opt[string] `json:"field_order"`
	PixelFormat Opt[string] `json:"pixel_format"`
	// BitDepth is declared when the bitstream states it, derived from the pixel
	// format name otherwise.
	BitDepth Fact[int]   `json:"bit_depth"`
	BitRate  Fact[int64] `json:"bit_rate"`
	Color    Color       `json:"color"`
}

// AudioStream is a sound stream. Flags are declared by the container's
// disposition bits; Commentary and VisualImpaired fall back to a named
// heuristic on the title when the bit is not set.
type AudioStream struct {
	StreamBase
	Channels      Opt[int]    `json:"channels"`
	ChannelLayout Opt[string] `json:"channel_layout"`
	SampleRate    Opt[int]    `json:"sample_rate_hz"`
	BitRate       Fact[int64] `json:"bit_rate"`

	Default         Fact[bool] `json:"default"`
	Forced          Fact[bool] `json:"forced"`
	Commentary      Fact[bool] `json:"commentary"`
	HearingImpaired Fact[bool] `json:"hearing_impaired"`
	VisualImpaired  Fact[bool] `json:"visual_impaired"`
}

// SubtitleFormat tells text subtitles from picture subtitles.
type SubtitleFormat string

const (
	SubtitleText   SubtitleFormat = "text"
	SubtitleBitmap SubtitleFormat = "bitmap"
)

// SubtitleStream is a subtitle stream. Forced and HearingImpaired are declared
// by disposition bits, with named title heuristics as a fallback.
type SubtitleStream struct {
	StreamBase
	// Format is derived from the codec name through a table; a codec that is
	// not in the table leaves it unknown.
	Format Fact[SubtitleFormat] `json:"format"`

	Default         Fact[bool] `json:"default"`
	Forced          Fact[bool] `json:"forced"`
	HearingImpaired Fact[bool] `json:"hearing_impaired"`
}

// OtherStream is a stream that is not video, audio or subtitles.
type OtherStream struct {
	Index int `json:"index"`
	// Type is ffprobe's codec_type, or "attached_pic" for cover art that the
	// container stores as a video stream.
	Type  Opt[string] `json:"type"`
	Codec Opt[string] `json:"codec"`
}
