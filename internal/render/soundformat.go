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
}

var soundKinds = map[string]soundKind{
	"ac3":         {"AC-3", "Dolby Digital (AC-3)", false},
	"eac3":        {"E-AC-3", "Dolby Digital Plus (E-AC-3)", false},
	"truehd":      {"TrueHD", "Dolby TrueHD", true},
	"dts":         {"DTS", "DTS", false},
	"DTS-ES":      {"DTS-ES", "DTS-ES", false},
	"DTS 96/24":   {"DTS 96/24", "DTS 96/24", false},
	"DTS-HD HRA":  {"DTS-HD HRA", "DTS-HD High Resolution", false},
	"DTS-HD MA":   {"DTS-HD MA", "DTS-HD MA", true},
	"DTS Express": {"DTS Express", "DTS Express", false},
	"aac":         {"AAC", "AAC", false},
	"mp3":         {"MP3", "MP3", false},
	"mp2":         {"MP2", "MP2", false},
	"opus":        {"Opus", "Opus", false},
	"vorbis":      {"Vorbis", "Vorbis", false},
	"flac":        {"FLAC", "FLAC", true},
	"alac":        {"ALAC", "ALAC", true},
	"pcm":         {"PCM", "PCM", true},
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
	return cardTag{kind: tagObjects, text: strings.TrimPrefix(objects, "Dolby ")}
}

func objectsSaidTag(objects, by string) cardTag {
	name := strings.TrimPrefix(objects, "Dolby ")
	return cardTag{kind: tagObjectsSaid, text: name, says: []tagLine{{name, fmt.Sprintf("%s says so, but none was found in the file.", by)}}}
}

// tags are those of a track in the sound panel.
func (f soundFormat) tags() (out []cardTag) {
	loss := ""
	if f.lossless {
		loss = " lossless"
	}
	add := func(t cardTag) {
		if t.text != "" {
			out = append(out, t)
		}
	}
	if f.long != "" {
		plain, _, _ := strings.Cut(f.long, " (")
		add(cardTag{kind: tagSound, text: f.long + loss, less: plain + loss, of: f.short})
	}
	if f.objects != "" {
		add(objectsTag(f.objects))
	} else if f.said != "" {
		add(objectsSaidTag(f.said, "The title of the track"))
	}
	if f.channels != "" {
		add(cardTag{kind: tagSound, text: f.channels, of: " " + f.channels})
	}
	add(cardTag{kind: tagRate, text: f.rate})
	return out
}
