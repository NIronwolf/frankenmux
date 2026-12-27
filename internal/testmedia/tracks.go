// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// AudioTrack describes one synthetic audio stream. Codec is an ffmpeg encoder
// name (pcm_s16le, ac3, flac, dca). Layout is an ffmpeg channel layout name
// such as stereo or 5.1. Empty Language or Title writes no tag. Disposition
// holds ffmpeg disposition names such as default, comment, forced,
// hearing_impaired and visual_impaired.
type AudioTrack struct {
	Codec, Layout, Language, Title string
	Disposition                    []string
}

// SubtitleTrack describes one synthetic subtitle stream. Kind is "srt", "ass"
// or "vobsub" (a bitmap stream built from a hand-written one-picture VobSub).
type SubtitleTrack struct {
	Kind, Language, Title string
	Disposition           []string
}

// Chapter is a chapter in milliseconds.
type Chapter struct {
	StartMS, EndMS int
	Title          string
}

// TracksSpec describes a short Matroska file with several selectable streams.
// SAR is a rational such as "4/3"; empty means square pixels. Unlike Spec it
// has no frame code: it exists to test stream metadata, not playback.
type TracksSpec struct {
	Width, Height int
	Seconds       int
	SAR           string
	Audio         []AudioTrack
	Subtitles     []SubtitleTrack
	Chapters      []Chapter
}

// TracksVariants returns named stream-layout fixtures. "rich" covers several
// audio tracks with languages, titles and dispositions, text and bitmap
// subtitles, and chapters. "bare" carries no language, title or chapter tags.
// "anamorphic" is 4:3 pixels in a 640x360 picture. "dts" holds a DTS core track
// and may be unsupported by the local ffmpeg.
func TracksVariants() map[string]TracksSpec {
	base := TracksSpec{Width: 320, Height: 180, Seconds: 3}
	rich := base
	rich.Audio = []AudioTrack{
		{Codec: "ac3", Layout: "5.1", Language: "eng", Title: "Main 5.1", Disposition: []string{"default"}},
		{Codec: "pcm_s16le", Layout: "stereo", Language: "deu", Title: "Deutsch – Stéréo 映画"},
		{Codec: "flac", Layout: "stereo", Language: "eng", Title: "Director Commentary", Disposition: []string{"comment"}},
		{Codec: "pcm_s16le", Layout: "mono", Language: "eng", Title: "Commentary with the cast"},
		{Codec: "pcm_s16le", Layout: "stereo", Language: "fra", Title: "Audio Description", Disposition: []string{"visual_impaired"}},
		{Codec: "pcm_s16le", Layout: "mono"},
	}
	rich.Subtitles = []SubtitleTrack{
		{Kind: "srt", Language: "eng", Title: "English", Disposition: []string{"default"}},
		{Kind: "srt", Language: "eng", Title: "English SDH", Disposition: nil},
		{Kind: "srt", Language: "eng", Title: "Signs", Disposition: []string{"forced"}},
		{Kind: "ass", Language: "jpn", Title: "Styled"},
		{Kind: "vobsub", Language: "spa", Title: "Español", Disposition: []string{"hearing_impaired"}},
		{Kind: "srt"},
	}
	rich.Chapters = []Chapter{{0, 1000, "Opening"}, {1000, 2000, "Middle – 映画"}, {2000, 3000, ""}}
	bare := base
	bare.Audio = []AudioTrack{{Codec: "pcm_s16le", Layout: "stereo"}}
	bare.Subtitles = []SubtitleTrack{{Kind: "srt"}}
	anamorphic := base
	anamorphic.Width, anamorphic.Height, anamorphic.SAR = 640, 360, "4/3"
	dts := base
	dts.Audio = []AudioTrack{{Codec: "dca", Layout: "5.1", Language: "eng"}}
	return map[string]TracksSpec{"rich": rich, "bare": bare, "anamorphic": anamorphic, "dts": dts}
}

// GenerateTracks writes a Matroska file named name+".mkv" inside dir and
// returns its path. dir should be disposable: the file is not cached. A missing
// optional encoder yields ErrUnsupported.
func GenerateTracks(ctx context.Context, name string, s TracksSpec, dir string) (string, error) {
	if s.Width < 16 || s.Height < 16 || s.Width%2 != 0 || s.Height%2 != 0 || s.Seconds < 1 || len(s.Audio) > 8 || len(s.Subtitles) > 8 {
		return "", fmt.Errorf("invalid tracks spec")
	}
	enc, err := tool.Command(ctx, "ffmpeg", "-hide_banner", "-encoders").Output()
	if err != nil {
		return "", err
	}
	codec := "ffv1"
	if strings.Contains(string(enc), "libx264") {
		codec = "libx264"
	}
	for _, a := range s.Audio {
		if !strings.Contains(string(enc), " "+a.Codec+" ") {
			return "", fmt.Errorf("%w: encoder %s required", ErrUnsupported, a.Codec)
		}
	}
	if err = os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".tracks-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)

	secs := strconv.Itoa(s.Seconds)
	args := []string{"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=24:duration=%s", s.Width, s.Height, secs)}
	next := 1
	for _, a := range s.Audio {
		args = append(args, "-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=%d:sample_rate=48000:duration=%s,aformat=channel_layouts=%s", 440+next*110, secs, a.Layout))
		next++
	}
	subInput := map[int]int{}
	for i, t := range s.Subtitles {
		switch t.Kind {
		case "srt", "ass":
			p := filepath.Join(tmp, fmt.Sprintf("caption%d.srt", i))
			if err = os.WriteFile(p, []byte("1\n00:00:00,000 --> 00:00:02,000\nSynthetic fixture\n"), 0600); err != nil {
				return "", err
			}
			args = append(args, "-i", p)
		case "vobsub":
			p := filepath.Join(tmp, fmt.Sprintf("bitmap%d", i))
			if err = writeVobSub(p); err != nil {
				return "", err
			}
			args = append(args, "-i", p+".idx")
		default:
			return "", fmt.Errorf("unknown subtitle kind %q", t.Kind)
		}
		subInput[i] = next
		next++
	}
	chapterInput := -1
	if len(s.Chapters) > 0 {
		var meta strings.Builder
		meta.WriteString(";FFMETADATA1\n")
		for _, c := range s.Chapters {
			fmt.Fprintf(&meta, "[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\n", c.StartMS, c.EndMS)
			if c.Title != "" {
				fmt.Fprintf(&meta, "title=%s\n", c.Title)
			}
		}
		p := filepath.Join(tmp, "chapters.ffmetadata")
		if err = os.WriteFile(p, []byte(meta.String()), 0600); err != nil {
			return "", err
		}
		args = append(args, "-f", "ffmetadata", "-i", p)
		chapterInput = next
	}
	vf := "null"
	if s.SAR != "" {
		vf = "setsar=" + s.SAR
	}
	args = append(args, "-map", "0:v", "-vf", vf, "-c:v", codec, "-threads", "1", "-pix_fmt", "yuv420p")
	if codec == "libx264" {
		args = append(args, "-preset", "ultrafast", "-crf", "30")
	}
	for i, a := range s.Audio {
		args = append(args, "-map", strconv.Itoa(i+1)+":a", "-c:a:"+strconv.Itoa(i), a.Codec)
		switch a.Codec {
		case "dca":
			args = append(args, "-strict", "-2")
		case "ac3":
			args = append(args, "-b:a:"+strconv.Itoa(i), "384k")
		}
		args = append(args, tagArgs("a", i, a.Language, a.Title, a.Disposition)...)
	}
	for i, t := range s.Subtitles {
		codec := "copy"
		if t.Kind == "srt" || t.Kind == "ass" {
			codec = map[string]string{"srt": "srt", "ass": "ass"}[t.Kind]
		}
		args = append(args, "-map", strconv.Itoa(subInput[i])+":s", "-c:s:"+strconv.Itoa(i), codec)
		args = append(args, tagArgs("s", i, t.Language, t.Title, t.Disposition)...)
	}
	if chapterInput >= 0 {
		args = append(args, "-map_chapters", strconv.Itoa(chapterInput))
	} else {
		args = append(args, "-map_chapters", "-1")
	}
	// Only global metadata is cleared: -map_metadata -1 would also drop the
	// chapter titles.
	args = append(args, "-map_metadata:g", "-1", "-t", secs)
	output := filepath.Join(tmp, "output.mkv")
	args = append(args, output)
	if out, e := tool.Command(ctx, "ffmpeg", args...).CombinedOutput(); e != nil {
		return "", fmt.Errorf("ffmpeg: %w: %s", e, out)
	}
	path := filepath.Join(dir, name+".mkv")
	if err = os.Rename(output, path); err != nil {
		return "", err
	}
	return path, nil
}

// tagArgs builds per-stream language, title and disposition arguments. A track
// with no dispositions is explicitly cleared so that muxer defaults (the first
// stream of a type is marked default) do not leak into the fixture.
func tagArgs(kind string, i int, language, title string, disposition []string) []string {
	n := strconv.Itoa(i)
	var a []string
	if language != "" {
		a = append(a, "-metadata:s:"+kind+":"+n, "language="+language)
	}
	if title != "" {
		a = append(a, "-metadata:s:"+kind+":"+n, "title="+title)
	}
	d := "0"
	if len(disposition) > 0 {
		d = strings.Join(disposition, "+")
	}
	return append(a, "-disposition:"+kind+":"+n, d)
}

// writeVobSub writes base.idx and base.sub holding one 8x2 bitmap picture shown
// at time zero: the smallest valid DVD subpicture, enough for ffmpeg to treat
// the stream as the bitmap codec dvd_subtitle.
func writeVobSub(base string) error {
	spu := []byte{
		0x00, 0x24, 0x00, 0x06, // packet size, offset of the control sequence
		0x21, 0x21, // one run of 8 pixels per field line (colour 1)
		0x00, 0x00, 0x00, 0x1e, // sequence 1: date, next sequence offset
		0x01,             // start display
		0x03, 0x32, 0x10, // palette
		0x04, 0x00, 0xf0, // alpha: only colour 1 visible
		0x05, 0x00, 0x00, 0x07, 0x00, 0x00, 0x01, // area x 0-7, y 0-1
		0x06, 0x00, 0x04, 0x00, 0x05, // field data offsets
		0xff,
		0x01, 0x00, 0x00, 0x1e, // sequence 2: date, next (itself)
		0x02, 0xff, // stop display
	}
	pes := []byte{0x00, 0x00, 0x01, 0xbd, 0, 0, 0x81, 0x80, 0x05, 0x21, 0x00, 0x01, 0x00, 0x01, 0x20}
	pes = append(pes, spu...)
	pes[4], pes[5] = byte((len(pes)-6)>>8), byte(len(pes)-6)
	sub := append([]byte{0x00, 0x00, 0x01, 0xba, 0x44, 0x00, 0x04, 0x00, 0x04, 0x01, 0x01, 0x89, 0xc3, 0xf8}, pes...)
	idx := "# VobSub index file, v7 (do not modify this line!)\nsize: 8x2\n" +
		"palette: 000000, ffffff, 808080, 404040, 000000, 000000, 000000, 000000, 000000, 000000, 000000, 000000, 000000, 000000, 000000, 000000\n" +
		"id: en, index: 0\ntimestamp: 00:00:00:000, filepos: 000000000\n"
	if err := os.WriteFile(base+".sub", sub, 0600); err != nil {
		return err
	}
	return os.WriteFile(base+".idx", []byte(idx), 0600)
}
