// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ffprobe's side data type names, as printed.
const (
	sideMastering = "Mastering display metadata"
	sideContent   = "Content light level metadata"
	sideDOVIConf  = "DOVI configuration record"
	sideHDR10Plus = "HDR Dynamic Metadata SMPTE2094-40 (HDR10+)"
)

// rawSideData is one entry of a side_data_list. Duplicate keys (ffprobe prints
// "maxscl" three times for HDR10+) keep the last value; none of them are read.
type rawSideData map[string]scalar

func (d rawSideData) kind() string {
	v, _ := d["side_data_type"].text()
	return v
}

// ratio reads ffprobe's "num/den" form. A zero numerator is a real value (a
// black level of 0); a zero denominator is "not set".
func (d rawSideData) ratio(key string) (float64, bool) {
	v, ok := d[key].text()
	if !ok {
		return 0, false
	}
	a, b, found := strings.Cut(v, "/")
	if !found {
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	n, e1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
	den, e2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
	if e1 != nil || e2 != nil || den <= 0 || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, false
	}
	return n / den, true
}

func (d rawSideData) intOpt(key string) Opt[int] {
	if n, ok := d[key].int(); ok && n >= 0 && n <= math.MaxInt32 {
		return Some(int(n))
	}
	return Opt[int]{}
}

func (d rawSideData) boolOpt(key string) Opt[bool] {
	if n, ok := d[key].int(); ok {
		return Some(n != 0)
	}
	return Opt[bool]{}
}

func findSide(list []rawSideData, kind string) (rawSideData, bool) {
	for _, d := range list {
		if d.kind() == kind {
			return d, true
		}
	}
	return nil, false
}

func masteringFrom(d rawSideData) (MasteringDisplay, bool) {
	var m MasteringDisplay
	var xy [4]XY
	ok := true
	for i, k := range []string{"red", "green", "blue", "white_point"} {
		x, ok1 := d.ratio(k + "_x")
		y, ok2 := d.ratio(k + "_y")
		xy[i] = XY{x, y}
		ok = ok && ok1 && ok2
	}
	if ok {
		m.Primaries = Some(DisplayPrimaries{Red: xy[0], Green: xy[1], Blue: xy[2], White: xy[3]})
	}
	lo, ok1 := d.ratio("min_luminance")
	hi, ok2 := d.ratio("max_luminance")
	if ok1 && ok2 && hi > 0 {
		m.Luminance = Some(Luminance{Min: lo, Max: hi})
	}
	return m, m.Primaries.Known() || m.Luminance.Known()
}

func contentLightFrom(d rawSideData) (ContentLight, bool) {
	pos := func(k string) Opt[int] {
		if v, ok := d.intOpt(k).Get(); ok && v > 0 {
			return Some(v)
		}
		return Opt[int]{}
	}
	c := ContentLight{MaxCLL: pos("max_content"), MaxFALL: pos("max_average")}
	return c, c.MaxCLL.Known() || c.MaxFALL.Known()
}

// streamMastering prefers the stream's own side data (container level), then
// the first frames that carry it (SEI in the bitstream).
func streamMastering(stream []rawSideData, ff *frameFacts) Fact[MasteringDisplay] {
	if d, ok := findSide(stream, sideMastering); ok {
		if m, ok := masteringFrom(d); ok {
			return Fact[MasteringDisplay]{Value: m, Basis: BasisDeclared, Rule: "stream-side-data"}
		}
	}
	if ff != nil && ff.mastering.Known() {
		return ff.mastering
	}
	return Fact[MasteringDisplay]{}
}

func streamContentLight(stream []rawSideData, ff *frameFacts) Fact[ContentLight] {
	if d, ok := findSide(stream, sideContent); ok {
		if c, ok := contentLightFrom(d); ok {
			return Fact[ContentLight]{Value: c, Basis: BasisDeclared, Rule: "stream-side-data"}
		}
	}
	if ff != nil && ff.contentLight.Known() {
		return ff.contentLight
	}
	return Fact[ContentLight]{}
}

// dolbyBaseLayers maps dv_bl_signal_compatibility_id to what the base layer
// is, from the Dolby Vision profiles and levels specification: 0 none (profile
// 5, no compatible base layer), 1 HDR10, 2 SDR, 4 HLG, 6 HDR10 (UHD Blu-ray,
// profile 7). Only exercised here by canned ffprobe output: no real Dolby
// Vision file was available to check the table against.
var dolbyBaseLayers = map[int]string{0: "none", 1: "hdr10", 2: "sdr", 4: "hlg", 6: "hdr10"}

func streamDolbyVision(stream []rawSideData) Fact[DolbyVision] {
	d, ok := findSide(stream, sideDOVIConf)
	if !ok {
		return Fact[DolbyVision]{}
	}
	dv := DolbyVision{
		VersionMajor:      d.intOpt("dv_version_major"),
		VersionMinor:      d.intOpt("dv_version_minor"),
		Profile:           d.intOpt("dv_profile"),
		Level:             d.intOpt("dv_level"),
		RPUPresent:        d.boolOpt("rpu_present_flag"),
		ELPresent:         d.boolOpt("el_present_flag"),
		BLPresent:         d.boolOpt("bl_present_flag"),
		BLCompatibilityID: d.intOpt("dv_bl_signal_compatibility_id"),
	}
	if id, ok := dv.BLCompatibilityID.Get(); ok {
		if layer, ok := dolbyBaseLayers[id]; ok {
			dv.BaseLayer = Some(layer)
		} else {
			dv.BaseLayer = Some("unknown")
		}
	}
	return Fact[DolbyVision]{Value: dv, Basis: BasisDeclared, Rule: "stream-side-data"}
}

// frameFacts is what the bounded frame read found for one stream.
type frameFacts struct {
	frames       int
	hdr10Plus    bool
	mastering    Fact[MasteringDisplay]
	contentLight Fact[ContentLight]
}

// hdr10Plus is declared when seen. After a read that saw frames but no HDR10+,
// absence is an assumption (the metadata can start later). With no frame read
// it is unknown.
func hdr10Plus(ff *frameFacts) Fact[bool] {
	switch {
	case ff == nil || ff.frames == 0:
		return Fact[bool]{}
	case ff.hdr10Plus:
		return Fact[bool]{Value: true, Basis: BasisDeclared, Rule: "frame-side-data"}
	}
	return assumed(false, RuleNoHDR10PlusInFirstFrames)
}

// parseFrames reads ffprobe's -show_frames JSON (see frameArgs) into per-stream
// facts, keyed by ffprobe stream index.
func parseFrames(data []byte) (map[int]*frameFacts, error) {
	var raw struct {
		Frames []struct {
			StreamIndex scalar        `json:"stream_index"`
			SideData    []rawSideData `json:"side_data_list"`
		} `json:"frames"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse ffprobe frame output: %w", err)
	}
	out := map[int]*frameFacts{}
	for _, f := range raw.Frames {
		idx, ok := f.StreamIndex.int()
		if !ok || idx < 0 || idx > math.MaxInt32 {
			continue
		}
		ff := out[int(idx)]
		if ff == nil {
			ff = &frameFacts{}
			out[int(idx)] = ff
		}
		ff.frames++
		if _, ok := findSide(f.SideData, sideHDR10Plus); ok {
			ff.hdr10Plus = true
		}
		if d, ok := findSide(f.SideData, sideMastering); ok && !ff.mastering.Known() {
			if m, ok := masteringFrom(d); ok {
				ff.mastering = Fact[MasteringDisplay]{Value: m, Basis: BasisDeclared, Rule: "frame-side-data"}
			}
		}
		if d, ok := findSide(f.SideData, sideContent); ok && !ff.contentLight.Known() {
			if c, ok := contentLightFrom(d); ok {
				ff.contentLight = Fact[ContentLight]{Value: c, Basis: BasisDeclared, Rule: "frame-side-data"}
			}
		}
	}
	return out, nil
}

// ParseWithFrames is Parse plus the output of the bounded frame read that
// Probe makes (arguments in frameArgs). frames may be empty, which means the
// read did not happen; unreadable frame output is reported in Warnings.
func ParseWithFrames(data, frames []byte) (Source, error) {
	var facts map[int]*frameFacts
	var warn string
	if len(frames) > 0 {
		var err error
		if facts, err = parseFrames(frames); err != nil {
			warn = err.Error()
		}
	}
	src, err := parse(data, facts)
	if err != nil {
		return Source{}, err
	}
	if warn != "" {
		src.Warnings = append(src.Warnings, sanitize(warn))
	}
	return src, nil
}
