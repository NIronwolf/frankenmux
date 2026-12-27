// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"regexp"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// What each tag means: one plain sentence, shown when the mouse is on it, as "TrueHD: lossless,
// exactly ...". {cut} stands for ", stored without the black bars" where that is so.
var tagAbout = map[string]string{
	// Where a file is from, as its name says.
	"Remux":   "the picture and sound of a disc in a new file, not compressed again.",
	"Blu-ray": "made from a Blu-ray and as a rule compressed again, so it is smaller than the disc and a little below it.",
	"WEB-DL":  "the file of a streaming or download service as it was delivered, not compressed again.",
	"WEBRip":  "recorded or converted from a streaming service and compressed again, so usually below a WEB-DL.",
	"WEB":     "from a streaming service; the name does not say whether it was compressed again.",
	"HDTV":    "recorded from a television broadcast in high definition, sometimes with a station logo or cuts.",
	"SDTV":    "recorded from a television broadcast in standard definition.",
	"DVD":     "from a DVD, at most 576 lines.",

	// Editions, as the name says.
	"Director's Cut":      "the version that the director wanted, often longer than the one in the cinemas.",
	"Final Cut":           "the last version that the director made.",
	"Theatrical":          "the version that was shown in the cinemas.",
	"Extended":            "longer than the version that was shown in the cinemas.",
	"Unrated":             "a version that was not submitted for an age rating, often with scenes that were cut before.",
	"Uncut":               "with the scenes that were cut elsewhere, mostly for an age rating.",
	"Special Edition":     "a version with changes or additions; which ones differs from film to film.",
	"Ultimate":            "the fullest version that was sold; what is in it differs from film to film.",
	"Collector's Edition": "from a disc for collectors; the film itself can be the same as elsewhere.",
	"Anniversary":         "from a disc for an anniversary, often made from a newer scan of the film.",
	"Criterion":           "from a disc of the Criterion Collection.",
	"Remastered":          "made from a newer scan or restoration, so picture and sound can look and sound different.",
	"IMAX":                "with the taller picture of the IMAX version, in the whole film or some scenes.",
	"Open Matte":          "with parts of the picture above and below that were covered in the cinemas.",

	// The size of the picture.
	"4K":         "4K, a cinema size, up to 4096 wide.",
	"UHD":        "UHD, four times the pixels of Full HD, the size of an Ultra HD disc{cut}.",
	"2K":         "2K, a cinema size, up to 2048 wide, hardly larger than Full HD.",
	"1080p":      "Full HD, the format of a Blu-ray{cut}.",
	"720p":       "the smaller HD size, less than half the pixels of Full HD{cut}.",
	"576p":       "standard definition, as on DVDs from Europe{cut}.",
	"480p":       "standard definition, as on DVDs from North America and Japan{cut}.",
	"Other size": "the width and height of the picture in pixels.",

	// Brightness and color.
	"SDR":          "the normal range of brightness and color, for every screen.",
	"HDR10":        "brighter lights and more colors, with one setting for the whole film.",
	"HDR10+":       "HDR10 with settings that change from scene to scene.",
	"Dolby Vision": "HDR with settings that change from scene to scene; without a screen for it the colors can be wrong, unless the file also works as HDR10, HLG or SDR.",
	"HLG":          "the HDR of television broadcasts, made so that many normal screens show a good picture too.",
	"HDR (PQ)":     "HDR without the settings that tell a screen how bright the film gets.",

	// How the picture is compressed.
	"HEVC":        "also called H.265, needs about half the bit rate of H.264 for the same picture.",
	"H.264":       "the usual compression of Blu-rays, which plays nearly everywhere.",
	"AV1":         "a newer compression that needs less than HEVC, but older players cannot play it.",
	"VP9":         "the compression of many web videos, a little below HEVC.",
	"VC-1":        "an older compression, found on early Blu-rays, a little below H.264.",
	"MPEG-2":      "the compression of DVDs and much television, which needs far more room than H.264 for the same picture.",
	"MPEG-4":      "the compression of older files such as DivX and Xvid, below H.264.",
	"Other codec": "how the picture is compressed.",

	// How the sound is compressed.
	"TrueHD":       "Dolby's lossless format, exactly the sound that was put on the disc.",
	"DTS-HD MA":    "the lossless format of DTS, exactly the sound that was put on the disc.",
	"DTS-HD HRA":   "not lossless, but at a higher bit rate than plain DTS.",
	"DTS":          "not lossless, at a high bit rate, usual on discs.",
	"DTS-ES":       "not lossless, DTS with one more surround behind you.",
	"DTS 96/24":    "not lossless, DTS at a higher sample rate.",
	"DTS Express":  "not lossless, at a very low bit rate, mostly for commentaries.",
	"E-AC-3":       "not lossless, also called Dolby Digital Plus, usual at streaming services.",
	"AC-3":         "not lossless, also called Dolby Digital, the usual sound of DVDs, which plays nearly everywhere.",
	"FLAC":         "lossless, so it sounds exactly like what it was made from, in less room than PCM.",
	"ALAC":         "Apple's lossless format, so it sounds exactly like what it was made from, in less room than PCM.",
	"PCM":          "lossless and not compressed at all, so it takes the most room.",
	"AAC":          "not lossless, small, usual on the web and on phones.",
	"Opus":         "not lossless, very good at low bit rates, but few receivers know it.",
	"MP3":          "not lossless, old, plays everywhere.",
	"MP2":          "not lossless, an old format of television and some DVDs.",
	"Vorbis":       "not lossless, an older format of the web.",
	"Other format": "how the sound is compressed.",
	"No sound":     "the file has no sound track.",
	"Atmos":        "sounds with a place in the room, also above you, on top of the normal channels.",
	"DTS:X":        "sounds with a place in the room, also above you, on top of the normal channels, like Atmos.",
	"more":         "the file has more sound tracks; the Sound tab lists all of them.",
	"Bit rate":     "how much data this sound track gets each second; compare it only within one format.",

	// Channels.
	"Mono":           "one channel, as most films had until the 1970s.",
	"Stereo":         "two channels, left and right; older films can have surround hidden in them.",
	"2.1":            "left and right, and one for the low effects.",
	"3.0":            "left, center and right.",
	"4.0":            "left, center, right and one surround.",
	"5.0":            "left, center, right and two surrounds, without a channel for the low effects.",
	"5.1":            "left, center, right, two surrounds and one channel for the low effects.",
	"6.1":            "5.1 with one more surround behind you.",
	"7.1":            "5.1 with two more surrounds behind you.",
	"Other channels": "how many channels the sound has; the file does not say more than this.",

	// Subtitles.
	"SRT":             "plain text, so the player chooses the letters.",
	"ASS":             "text with its own letters, colors and places on the picture, usual for anime.",
	"SSA":             "an older ASS: text with its own letters, colors and places on the picture.",
	"WebVTT":          "text, the format of the web, much like SRT.",
	"MP4 text":        "plain text as MP4 files have it.",
	"Plain text":      "text with times and nothing else.",
	"SUB":             "mostly text whose times count pictures instead of seconds.",
	"PGS":             "finished pictures of the text from a Blu-ray, so they always look the same.",
	"VobSub":          "finished pictures of the text from a DVD, coarse on a large screen.",
	"DVB":             "finished pictures of the text from a television broadcast.",
	"Other subtitles": "a format of subtitles that is not known here.",
	"Text":            "the player draws the letters, so their size can be changed.",
	"Picture":         "the letters are part of an image, so their look cannot be changed.",
	"SDH":             "for people who are deaf or hard of hearing, so it also names sounds and speakers.",
	"Forced":          "only the lines that a viewer needs who understands the spoken language, such as signs.",
	"Separate file":   "not in the video but in a file beside it.",

	// The rest.
	"Commentary": "people talk about the film over it.",
	"Default":    "players start with this track, unless you choose another one.",
	"Group":      "the name after the last dash in the file name, those who made this file.",
}

// tagLine is a tag, or one part of it, and what it means.
type tagLine struct{ name, says string }

func (l tagLine) String() string { return l.name + ": " + l.says }

// unknownTag has what is said of a tag that the table does not have by its name.
var unknownTag = map[tagKind]string{
	tagSource: "WEB", tagSize: "Other size", tagCodec: "Other codec", tagSound: "Other format", tagSubtitles: "Other subtitles", tagRate: "Bit rate", tagGroup: "Group",
}

// about is what there is to say about the tag, a line for each of its parts.
func (t cardTag) about() []tagLine {
	if t.says != nil {
		return t.says
	}
	switch t.kind {
	case tagEdition:
		var out []tagLine
		for _, name := range strings.Split(t.text, ", ") {
			out = append(out, tagLine{name, cmp.Or(tagAbout[name], "the edition, as the file name has it.")})
		}
		return out
	case tagSound, tagSubtitles, tagCodec:
		return formatLines(t.kind, cmp.Or(t.of, t.text))
	}
	return []tagLine{{t.text, cmp.Or(tagAbout[t.text], tagAbout[unknownTag[t.kind]])}}
}

// inNames are the formats as the names of files have them, which the form for the final file shows.
var inNames = map[string]string{
	"x264": "H.264", "x265": "HEVC", "VC1": "VC-1", "MPEG2": "MPEG-2", "MPEG4": "MPEG-4",
	"AC3": "AC-3", "EAC3": "E-AC-3", "DTS 96+24": "DTS 96/24", "DTS-X": "DTS:X", "1.0": "Mono", "2.0": "Stereo",
	"VOBSUB": "VobSub", "MOV_TEXT": "MP4 text", "WEBVTT": "WebVTT", "DVB_SUBTITLE": "DVB",
}

var soundParts = regexp.MustCompile(`^(.*?)( Atmos)?( Mono| Stereo| \d\.\d| \d+ channels)?( \+\d+ more)?$`)

// formatLines is about for a format, with what can stand behind it: TrueHD Atmos 7.1 +1 more.
func formatLines(kind tagKind, s string) (out []tagLine) {
	parts, unknown := []string{s}, []string{unknownTag[kind]}
	if m := soundParts.FindStringSubmatch(s); kind == tagSound && m != nil {
		parts, unknown = m[1:], append(unknown, "", "Other channels", "more")
	}
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if says := tagAbout[cmp.Or(inNames[p], p)]; says != "" {
			out = append(out, tagLine{p, says})
		} else {
			out = append(out, tagLine{p, tagAbout[unknown[i]]})
		}
	}
	return out
}

// sizeLine is what there is to say about the size of a picture. Films are often stored without
// their black bars, so either the width or the height is that of the full format.
func sizeLine(v media.VideoStream) tagLine {
	w, h := v.Width.Or(0), v.Height.Or(0)
	line := func(name string, fullW, fullH int) tagLine {
		cut := ""
		if w*h*100 < fullW*fullH*97 {
			cut = ", stored without the black bars"
		}
		return tagLine{pictureSize(v), strings.ReplaceAll(tagAbout[name], "{cut}", cut)}
	}
	near := func(v, full int) bool { return v > full*19/20 && v <= full }
	switch {
	case near(w, 3840) && h <= 2160 || near(h, 2160) && w <= 3840:
		return line("UHD", 3840, 2160)
	case w > 3840 && w <= 4096 && h <= 2160: // Cinema has 3996x2160 and 4096x1716.
		return line("4K", w, h)
	case w > 1920 && w <= 2048 && h <= 1080: // And 1998x1080 and 2048x858.
		return line("2K", w, h)
	case near(w, 1920) && h <= 1088 || near(h, 1088) && w <= 1920:
		return line("1080p", 1920, 1080)
	case near(w, 1280) && h <= 720 || h == 720 && w <= 1280:
		return line("720p", 1280, 720)
	case h == 576 && w <= 1024:
		return line("576p", w, h)
	case h == 480 && w <= 854:
		return line("480p", w, h)
	}
	return line("Other size", w, h)
}
