// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// What the panels call the formats of sound tracks, for people who know them from a disc's
// cover.

// soundKind is one format.
type soundKind struct {
	short, long string
	lossless    bool
	about       string // One sentence.
}

var soundKinds = map[string]soundKind{
	"ac3":         {"AC-3", "Dolby Digital (AC-3)", false, "Dolby Digital is the lossy sound of DVDs and TV, with up to 5.1 channels."},
	"eac3":        {"E-AC-3", "Dolby Digital Plus (E-AC-3)", false, "Dolby Digital Plus is the lossy sound of most streaming services."},
	"truehd":      {"TrueHD", "Dolby TrueHD", true, "Dolby TrueHD is lossless: it plays exactly what was put on the disc."},
	"dts":         {"DTS", "DTS", false, "DTS is a lossy format of DVDs and Blu-rays, mostly at a higher bit rate than Dolby Digital."},
	"DTS-ES":      {"DTS-ES", "DTS-ES", false, "DTS-ES is lossy DTS with one more channel at the back."},
	"DTS 96/24":   {"DTS 96/24", "DTS 96/24", false, "DTS 96/24 is lossy DTS at a higher sample rate."},
	"DTS-HD HRA":  {"DTS-HD HRA", "DTS-HD High Resolution", false, "DTS-HD High Resolution is lossy, at a higher bit rate than plain DTS."},
	"DTS-HD MA":   {"DTS-HD MA", "DTS-HD MA", true, "DTS-HD Master Audio is lossless: it plays exactly what was put on the disc."},
	"DTS Express": {"DTS Express", "DTS Express", false, "DTS Express is lossy, at a very low bit rate, mostly for commentaries."},
	"aac":         {"AAC", "AAC", false, "AAC is lossy, and common in files made for the web and phones."},
	"mp3":         {"MP3", "MP3", false, "MP3 is an old lossy format, mostly in stereo."},
	"mp2":         {"MP2", "MP2", false, "MP2 is an old lossy format of TV and some DVDs."},
	"opus":        {"Opus", "Opus", false, "Opus is a modern lossy format that sounds good at low bit rates."},
	"vorbis":      {"Vorbis", "Vorbis", false, "Vorbis is an older lossy format that is free to use."},
	"flac":        {"FLAC", "FLAC", true, "FLAC is lossless: smaller than PCM, and it plays exactly the same."},
	"alac":        {"ALAC", "ALAC", true, "ALAC is Apple's lossless format: smaller than PCM, and it plays exactly the same."},
	"pcm":         {"PCM", "PCM", true, "PCM is sound that was not compressed at all, so nothing is lost."},
}

// soundFormat is the format of a track, how many channels it has and its bit rate, as far as they are known.
type soundFormat struct {
	soundKind
	objects  string // Dolby Atmos or DTS:X, which place sounds in the room above the channels,
	said     string // or the one that only the title of the track names.
	channels string
	rate     string
}

func soundFormatOf(a media.AudioStream) (f soundFormat) {
	if knownCodec(a) {
		codec, profile := a.Codec.Or(""), a.Profile.Or("")
		// ffprobe names what is on top in the profile: "DTS-HD MA + DTS:X".
		profile, more, _ := strings.Cut(profile, " + ")
		switch {
		case strings.Contains(more, "Atmos"):
			f.objects = dolbyAtmos
		case strings.Contains(more, "DTS:X"):
			f.objects = dtsX
		}
		if strings.HasPrefix(codec, "pcm_") {
			codec = "pcm"
		}
		f.soundKind = soundKinds[codec]
		if codec == "dts" && profile != "" {
			if f.soundKind = soundKinds[profile]; f.short == "" && profile == "DTS" {
				f.soundKind = soundKinds["dts"]
			} else if f.short == "" {
				f.soundKind = soundKind{short: profile, long: profile}
			}
		}
		if f.short == "" {
			f.short, f.long = strings.ToUpper(codec), strings.ToUpper(codec)
		}
	}
	if layout, _, _ := strings.Cut(a.ChannelLayout.Or(""), "("); layout == "mono" || layout == "stereo" {
		f.channels = strings.ToUpper(layout[:1]) + layout[1:]
	} else if layout != "" && !strings.Contains(layout, " ") {
		f.channels = layout
	} else if n := a.Channels.Or(0); n > 2 {
		f.channels = fmt.Sprintf("%d channels", n)
	} else if n > 0 {
		f.channels = [2]string{"Mono", "Stereo"}[n-1]
	}
	if f.objects == "" {
		f.said = saidObjects(titles.SaysObjects(a.Title.Or("")))
	}
	switch bits := float64(a.BitRate.Value); {
	case bits >= 1e6:
		f.rate = fmt.Sprintf("%.1f Mb/s", bits/1e6)
	case bits > 0:
		f.rate = fmt.Sprintf("%.0f kb/s", bits/1000)
	}
	return f
}

// facts are the words of it for a line of text.
func (f soundFormat) facts() string {
	var out []string
	for _, s := range []string{f.short, f.objects, f.channels, f.rate} {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

// card is it in as few words as there are, for the card of a version. What is in objects has a
// tag of its own there.
func (f soundFormat) card() string { return strings.TrimSpace(f.short + " " + f.channels) }

const (
	dolbyAtmos = "Dolby Atmos"
	dtsX       = "DTS:X"
)

var objectsAbout = map[string]string{
	dolbyAtmos: "Dolby Atmos adds sounds with a place in the room, above the listener too.",
	dtsX:       "DTS:X adds sounds with a place in the room, above the listener too.",
}

func saidObjects(atmos, x bool) string {
	switch {
	case atmos:
		return dolbyAtmos
	case x:
		return dtsX
	}
	return ""
}

// objectsTag is the one for what was found in the sound, and objectsSaidTag is for what is only said of it.
func objectsTag(objects string) cardTag {
	return cardTag{kind: tagObjects, text: strings.TrimPrefix(objects, "Dolby "), tip: objectsAbout[objects]}
}

func objectsSaidTag(objects, by string) cardTag {
	name := strings.TrimPrefix(objects, "Dolby ")
	return cardTag{kind: tagObjectsSaid, text: name, tip: fmt.Sprintf("%s says %s, but none was found in the file", by, name)}
}

// tags are those of a track in the sound panel.
func (f soundFormat) tags() (out []cardTag) {
	kind, loss := tagLossy, ""
	if f.lossless {
		kind, loss = tagLossless, " lossless"
	}
	add := func(t cardTag) {
		if t.text != "" {
			out = append(out, t)
		}
	}
	if f.long != "" {
		plain, _, _ := strings.Cut(f.long, " (")
		add(cardTag{kind: kind, text: f.long + loss, less: plain + loss, tip: f.about})
	}
	if f.objects != "" {
		add(objectsTag(f.objects))
	} else if f.said != "" {
		add(objectsSaidTag(f.said, "The title of the track"))
	}
	add(cardTag{kind: tagChannels, text: f.channels})
	add(cardTag{kind: tagRate, text: f.rate})
	return out
}
