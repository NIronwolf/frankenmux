// SPDX-License-Identifier: GPL-3.0-or-later

// Package testmedia generates small synthetic, disposable media fixtures.
package testmedia

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Frame code layout: one band at the top of the picture holding CodeCells
// equal cells: on/off guards, CodeBits identity bits (least significant first),
// the same bits again, then on/off guards. Each half of the band therefore
// carries a complete identity, so a 50% wipe can read both sides.
const (
	CodeBits  = 18
	CodeCells = 2*CodeBits + 4
	// MaxFrames is the largest number of source identities the frame code holds.
	MaxFrames = 1 << CodeBits
)

// CodeHeight is the frame code band height for a picture height: about 1/64 of
// it, snapped down to whole 16 px coding blocks, never below one block.
func CodeHeight(height int) int {
	return max(16, height/64/16*16)
}

// Mid-grey cell levels keep the band low-contrast. Decoding compares each cell
// with the guards in the same picture, not with fixed levels.
const codeOn, codeOff = "0x999999", "0x666666"

// generatorVersion changes whenever the encoded picture changes, so that stale
// cached fixtures are never reused.
const generatorVersion = "5"

// MotionFrames is how many pictures a Motion bar takes to cross the width. At
// 60 fps it crosses a 1920 px picture in 1.33 s (24 px per picture).
const MotionFrames = 80

// ErrUnsupported identifies an optional capability absent from the local ffmpeg.
var ErrUnsupported = errors.New("unsupported ffmpeg capability")

// Spec describes source frames. Offset and CutStart/CutEnd refer to source frame
// identities; cuts use a half-open interval. Output timestamps start at zero.
// SAR is a rational string such as "1/1"; empty means square pixels.
type Spec struct {
	Width, Height, FPSNum, FPSDen, Frames int
	StartOffset, CutStart, CutEnd         int
	Range, Matrix, Primaries, Transfer    string
	HDR10, RealPQ, VisualSync             bool
	// Motion replaces the picture with a black field and one full-height white
	// bar that crosses the width in MotionFrames pictures, wrapping around. It
	// is for judging tearing by eye: a swap that lands mid-scanout shows the
	// bar split into two offset pieces.
	Motion bool
	// NoStaticMetadata omits the mastering display and content light level
	// from an HDR10 variant, which leaves bare PQ or HLG signaling. HDR10Plus
	// embeds per-frame HDR10+ dynamic metadata (needs libx265 with HDR10+).
	NoStaticMetadata, HDR10Plus bool
	AudioTracks                 int
	Subtitle                    bool
	SAR                         string
}

// Variants covers rates, source alignment, missing scenes, independent color
// metadata, HDR10 signaling, display aspect ratios, and selectable streams.
func Variants() map[string]Spec {
	base := Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 72}
	m := map[string]Spec{}
	for _, n := range []string{"fps23976", "fps24", "fps25", "offset12", "cut", "tags_bt709_full", "tags_matrix_only", "tags_bt601", "range_full", "tags_none", "untagged_hd", "untagged_ntsc", "untagged_pal", "hdr10", "hdr10_mislabelled", "pq_no_static", "hlg", "hdr10plus", "visual_sync", "visual_sync_hdr10", "aspect_239", "aspect_178", "av_multi"} {
		m[n] = base
	}
	edit := func(n string, f func(*Spec)) { s := m[n]; f(&s); m[n] = s }
	edit("fps23976", func(s *Spec) { s.FPSNum = 24000; s.FPSDen = 1001 })
	edit("fps25", func(s *Spec) { s.FPSNum = 25; s.Frames = 75 })
	edit("offset12", func(s *Spec) { s.StartOffset = 12 })
	edit("cut", func(s *Spec) { s.Frames = 96; s.CutStart = 48; s.CutEnd = 72 })
	edit("tags_bt709_full", func(s *Spec) { s.Range = "pc"; s.Matrix = "bt709"; s.Primaries = "bt709"; s.Transfer = "bt709" })
	edit("tags_matrix_only", func(s *Spec) { s.Matrix = "bt709" })
	edit("tags_bt601", func(s *Spec) {
		s.Range = "tv"
		s.Matrix = "smpte170m"
		s.Primaries = "smpte170m"
		s.Transfer = "smpte170m"
	})
	edit("range_full", func(s *Spec) { s.Range = "pc" })
	// Untagged pictures at the sizes where mpv's guess changes: 1280 wide or
	// more than 576 high is HD; 576 and 480 lines are PAL and NTSC SD.
	edit("untagged_hd", func(s *Spec) { s.Width, s.Height = 1280, 720 })
	edit("untagged_ntsc", func(s *Spec) { s.Width, s.Height = 720, 480 })
	edit("untagged_pal", func(s *Spec) { s.Width, s.Height = 720, 576 })
	edit("hdr10", func(s *Spec) {
		s.HDR10 = true
		s.Matrix = "bt2020nc"
		s.Primaries = "bt2020"
		s.Transfer = "smpte2084"
		s.Range = "tv"
	})
	edit("hdr10_mislabelled", func(s *Spec) { *s = m["hdr10"] })
	edit("hdr10", func(s *Spec) { s.RealPQ = true })
	edit("pq_no_static", func(s *Spec) { *s = m["hdr10_mislabelled"]; s.NoStaticMetadata = true })
	edit("hlg", func(s *Spec) { *s = m["pq_no_static"]; s.Transfer = "arib-std-b67" })
	edit("hdr10plus", func(s *Spec) { *s = m["hdr10_mislabelled"]; s.HDR10Plus = true })
	edit("visual_sync", func(s *Spec) { s.VisualSync = true })
	edit("visual_sync_hdr10", func(s *Spec) { *s = m["hdr10"]; s.VisualSync = true })
	edit("aspect_239", func(s *Spec) { s.Width = 860 })
	edit("av_multi", func(s *Spec) { s.AudioTracks = 2; s.Subtitle = true })
	return m
}

// Generate writes only inside dir. The cache key includes the complete spec and
// ffmpeg version. Completed files are published by rename; failed runs never
// leave a cache hit. HDR10 requires libx265 and includes mastering/CLL metadata.
func Generate(ctx context.Context, s Spec, dir string) (string, error) {
	if s.Width < 80 || s.Height < 40 || s.Width%2 != 0 || s.Height%2 != 0 || s.FPSNum <= 0 || s.FPSDen <= 0 || s.Frames <= 0 || s.StartOffset < 0 || s.StartOffset >= s.Frames || s.Frames > MaxFrames || s.CutStart < 0 || s.CutEnd < s.CutStart || s.CutEnd > s.Frames || s.AudioTracks < 0 || s.AudioTracks > 8 {
		return "", fmt.Errorf("invalid spec")
	}
	count := 0
	for n := s.StartOffset; n < s.Frames; n++ {
		if n < s.CutStart || n >= s.CutEnd {
			count++
		}
	}
	if count == 0 {
		return "", fmt.Errorf("empty selection")
	}
	version, err := tool.Command(ctx, "ffmpeg", "-version").Output()
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(s)
	data = append(data, generatorVersion...)
	key := fmt.Sprintf("%x", sha256.Sum256(append(data, strings.SplitN(string(version), "\n", 2)[0]...)))
	if err = os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, fixtureName(s, key))
	if st, e := os.Stat(path); e == nil && st.Size() > 0 {
		return path, nil
	}
	enc, _ := tool.Command(ctx, "ffmpeg", "-hide_banner", "-encoders").Output()
	filters, _ := tool.Command(ctx, "ffmpeg", "-hide_banner", "-filters").Output()
	codec := "ffv1"
	if strings.Contains(string(enc), "libx264") {
		codec = "libx264"
	}
	if s.HDR10 {
		if !strings.Contains(string(enc), "libx265") {
			return "", fmt.Errorf("%w: libx265 required for HDR10", ErrUnsupported)
		}
		codec = "libx265"
	}
	if s.RealPQ && !strings.Contains(string(filters), " zscale ") {
		return "", fmt.Errorf("%w: zscale required for PQ conversion", ErrUnsupported)
	}
	tmp, err := os.MkdirTemp(dir, ".generate-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if tmp, err = filepath.Abs(tmp); err != nil {
		return "", err
	}
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d/%d:duration=%.9f", s.Width, s.Height, s.FPSNum, s.FPSDen, float64(s.Frames*s.FPSDen)/float64(s.FPSNum))}
	for i := 0; i < s.AudioTracks; i++ {
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000", 440+i*220))
	}
	if s.Subtitle {
		p := filepath.Join(tmp, "caption.srt")
		if err = os.WriteFile(p, []byte("1\n00:00:00,000 --> 00:00:03,000\nSynthetic fixture\n"), 0600); err != nil {
			return "", err
		}
		args = append(args, "-i", p)
	}
	// drawbox enable is evaluated once per source frame, avoiding per-pixel
	// expression evaluation across the entire image.
	vf := "null"
	if s.VisualSync {
		vf += ",drawbox=x=0:y=0:w=iw:h=ih:color=blue:t=fill:enable='eq(mod(n,2),0)',drawbox=x=0:y=0:w=iw:h=ih:color=yellow:t=fill:enable='eq(mod(n,2),1)',drawbox=x=0:y=ih/2:w=iw:h=ih/2:color=red:t=fill:enable='eq(mod(floor(t),2),1)'"
	}
	if s.Motion {
		vf += fmt.Sprintf(",drawbox=x=0:y=0:w=iw:h=ih:color=black:t=fill,drawbox=x=0:y=0:w=iw/32:h=ih:color=white:t=fill,scroll=horizontal=%.6f", -1.0/MotionFrames)
	}
	if s.RealPQ {
		vf += ",drawbox=x=0:y=ih*3/4:w=iw/4:h=ih/4:color=white:t=fill,zscale=matrixin=709:transferin=709:primariesin=709:rangein=limited:matrix=2020_ncl:transfer=smpte2084:primaries=2020:range=limited:npl=203,format=yuv420p10le,drawbox=x=iw*3/4:y=ih*3/4:w=iw/8:h=ih/8:color=0xbfbfbf:t=fill"
	}
	vf += "," + codeFilter(s.Width, s.Height, 0)

	if strings.Contains(string(filters), " drawtext ") {
		vf += ",drawtext=text='frame %{n} pts %{pts}':x=10:y=h/2:fontsize=24:fontcolor=white"
	}
	vf += fmt.Sprintf(",select='gte(n,%d)*not(between(n,%d,%d))',setpts=N/(%d/%d*TB)", s.StartOffset, s.CutStart, s.CutEnd-1, s.FPSNum, s.FPSDen)
	if s.CutStart == s.CutEnd {
		vf = strings.Replace(vf, fmt.Sprintf("*not(between(n,%d,%d))", s.CutStart, s.CutEnd-1), "", 1)
	}
	if s.SAR != "" {
		vf += ",setsar=" + s.SAR
	}
	for _, tag := range [][2]string{{"range", s.Range}, {"colorspace", s.Matrix}, {"color_primaries", s.Primaries}, {"color_trc", s.Transfer}} {
		if tag[1] != "" {
			vf += ",setparams=" + tag[0] + "=" + tag[1]
		}
	}
	args = append(args, "-vf", vf, "-map", "0:v", "-c:v", codec, "-threads", "1")
	if codec == "libx264" {
		args = append(args, "-preset", "ultrafast", "-crf", "18")
	}
	pix := "yuv420p"
	if s.HDR10 {
		pix = "yuv420p10le"
		params := "pools=none:frame-threads=1"
		if !s.NoStaticMetadata {
			params += ":master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1):max-cll=1000,400"
		}
		if s.HDR10Plus {
			// A relative name: ':' separates x265 parameters, so an absolute
			// Windows path (C:\...) cannot be given here. ffmpeg runs in tmp.
			if err = os.WriteFile(filepath.Join(tmp, hdr10PlusFile), hdr10PlusJSON(count), 0600); err != nil {
				return "", err
			}
			params += ":dhdr10-info=" + hdr10PlusFile + ":hdr10-opt=0"
		}
		args = append(args, "-preset", "ultrafast", "-crf", "10", "-x265-params", params)
	}
	args = append(args, "-pix_fmt", pix)
	for _, v := range [][2]string{{"-color_range", s.Range}, {"-colorspace", s.Matrix}, {"-color_primaries", s.Primaries}, {"-color_trc", s.Transfer}} {
		if v[1] != "" {
			args = append(args, v[0], v[1])
		}
	}
	for i := 0; i < s.AudioTracks; i++ {
		args = append(args, "-map", fmt.Sprintf("%d:a", i+1))
	}
	if s.AudioTracks > 0 {
		args = append(args, "-c:a", "pcm_s16le")
	}
	if s.Subtitle {
		args = append(args, "-map", fmt.Sprintf("%d:s", s.AudioTracks+1), "-c:s", "srt")
	}
	output := filepath.Join(tmp, "output.mkv")
	args = append(args, "-t", fmt.Sprintf("%.9f", float64(count*s.FPSDen)/float64(s.FPSNum)), output)
	cmd := tool.Command(ctx, "ffmpeg", args...)
	cmd.Dir = tmp
	if out, e := cmd.CombinedOutput(); e != nil {
		if s.HDR10Plus {
			return "", fmt.Errorf("%w: libx265 with HDR10+ support required: %s", ErrUnsupported, out)
		}
		return "", fmt.Errorf("ffmpeg: %w: %s", e, out)
	}
	if s.HDR10Plus {
		// An x265 built without HDR10+ ignores dhdr10-info and still succeeds.
		probe, e := tool.Command(ctx, "ffprobe", "-v", "error", "-select_streams", "v", "-read_intervals", "%+#3", "-show_frames", "-show_entries", "frame=stream_index:frame_side_data_list", "-of", "json", "file:"+output).Output()
		if e != nil || !strings.Contains(string(probe), "HDR10+") {
			return "", fmt.Errorf("%w: libx265 did not embed HDR10+ metadata", ErrUnsupported)
		}
	}
	if err = os.Rename(output, path); err != nil {
		return "", err
	}
	return path, nil
}

// codeFilter draws the frame code band for identity n+offset, where n is the
// filter's input picture number.
func codeFilter(width, height, offset int) string {
	cell, h := width/CodeCells, CodeHeight(height)
	n := "n"
	if offset != 0 {
		n = fmt.Sprintf("(n+%d)", offset)
	}
	f := fmt.Sprintf("drawbox=x=0:y=0:w=iw:h=%d:color=%s:t=fill", h, codeOff)
	for _, i := range []int{0, CodeCells - 2} {
		f += fmt.Sprintf(",drawbox=x=%d:y=0:w=%d:h=%d:color=%s:t=fill", i*cell, cell, h, codeOn)
	}
	for i := 0; i < 2*CodeBits; i++ {
		f += fmt.Sprintf(",drawbox=x=%d:y=0:w=%d:h=%d:color=%s:t=fill:enable='mod(floor(%s/%d),2)'", (i+2)*cell, cell, h, codeOn, n, 1<<uint(i%CodeBits))
	}
	return f
}

// fixtureName is readable but keeps a short content hash, so cache hits stay
// exact: for example fps24-1920x1080-1680f-hdr10-1a2b3c4d.mkv.
func fixtureName(s Spec, key string) string {
	fps := strconv.FormatFloat(math.Round(float64(s.FPSNum)/float64(s.FPSDen)*1000)/1000, 'f', -1, 64)
	name := fmt.Sprintf("fps%s-%dx%d-%df", strings.ReplaceAll(fps, ".", ""), s.Width, s.Height, s.Frames)
	if s.StartOffset > 0 {
		name += fmt.Sprintf("-from%d", s.StartOffset)
	}
	if s.CutEnd > s.CutStart {
		name += fmt.Sprintf("-cut%d-%d", s.CutStart, s.CutEnd)
	}
	for _, f := range []struct {
		on  bool
		tag string
	}{
		{s.HDR10 && s.RealPQ, "pq"},
		{s.HDR10 && !s.RealPQ && s.Transfer != "arib-std-b67", "hdr10tag"},
		{s.HDR10 && s.Transfer == "arib-std-b67", "hlg"},
		{s.NoStaticMetadata, "nostatic"},
		{s.HDR10Plus, "hdr10plus"},
		{s.VisualSync, "vsync"},
		{s.Motion, "pan"},
	} {
		if f.on {
			name += "-" + f.tag
		}
	}
	return name + "-" + key[:8] + ".mkv"
}

const hdr10PlusFile = "dhdr.json"

// hdr10PlusJSON is x265's dhdr10-info input: one fixed ST 2094-40 scene entry
// per picture. The values are arbitrary but valid; fixtures only need the
// metadata to be present, never to describe the picture.
func hdr10PlusJSON(frames int) []byte {
	type obj = map[string]any
	scenes := make([]obj, frames)
	for i := range scenes {
		scenes[i] = obj{
			"BezierCurveData": obj{"Anchors": []int{102, 205, 307, 410, 512, 614, 717, 819, 922}, "KneePointX": 0, "KneePointY": 0},
			"LuminanceParameters": obj{
				"AverageRGB": 1000,
				"LuminanceDistributions": obj{
					"DistributionIndex":  []int{1, 5, 10, 25, 50, 75, 90, 95, 99},
					"DistributionValues": []int{4000, 8000, 12000, 16000, 20000, 24000, 28000, 32000, 36000},
				},
				"MaxScl": []int{10000, 20000, 30000},
			},
			"NumberOfWindows":                       1,
			"TargetedSystemDisplayMaximumLuminance": 400,
			"SceneFrameNumber":                      i,
			"SequenceFrameNumber":                   i,
		}
	}
	data, _ := json.Marshal(obj{"SceneInfo": scenes, "SceneFirstFrameIndex": []int{0}, "SceneFrameNumbers": []int{frames}})
	return data
}
