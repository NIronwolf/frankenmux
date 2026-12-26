// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The name of the new file is that of the picture's version, with each part of it made true for
// the new one. The words are those that Radarr uses.

// mergedGroup is what the new file has in the place of a group. The groups that its parts are
// from are in the last brackets before it.
const mergedGroup = "MERGED"

// part is what a piece of a name in brackets is about. The order is the usual one in a name.
type part int

const (
	partOther part = iota // Anything else, such as 3D. It stays.
	partSource
	partHDR
	partSound
	partChannels
	partLanguages
	partBits
	partCodec
	partGroups
)

func whole(p string) *regexp.Regexp { return regexp.MustCompile(`(?i)^(?:` + p + `)$`) }

var partWords = []struct {
	part part
	is   *regexp.Regexp
}{
	{partSource, regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:blu-?ray|remux|web-?dl|web-?rip|web|hdtv|sdtv|dvd(?:-?rip)?|bdrip|brrip|(?:480|576|720|1080|2160|4320)[pi])(?:$|[^a-z0-9])`)},
	{partHDR, whole(`(?:(?:hdr(?:10)?(?:\+|plus)?|dv|dovi|dolby ?vision|hlg|pq|sdr)[ ._+-]*)+`)},
	{partSound, whole(`(?:x?(?:he-)?aac|wma|e?-?ac-?3|ddp?\+?|dolby|dts(?:-?(?:hd|es|x|express))?|truehd|flac|opus|mp[23]|l?pcm|vorbis|alac|mlp|atmos)(?:[ .:-]*(?:ma|hra|hd|es|x|express|96[-+/ ]?24|atmos|truehd|digital|plus|\d+\.\d))*`)},
	{partChannels, whole(`\d\.\d`)},
	{partBits, whole(`(?:8|10|12)-?bits?`)},
	{partCodec, whole(`[xh]\.?26[456]|avc|hevc|av1|vp9|vc-?1|mpeg-?[24]|xvid|divx`)},
}

func partOf(words string) part {
	for _, w := range partWords {
		if w.is.MatchString(words) {
			return w.part
		}
	}
	if whole(`multi|dual(?: audio)?`).MatchString(words) {
		return partLanguages
	}
	for _, l := range strings.Split(words, "+") {
		if _, ok := settings.LanguageName(l); !ok || len(l) > 3 || l != strings.ToUpper(l) {
			return partOther
		}
	}
	return partLanguages
}

// token is a piece of a name: something in brackets or braces, with the spaces before it.
type token struct {
	before, text string
	part         part
}

var inBrackets = regexp.MustCompile(`\[[^\[\]]*\]|\{[^{}]*\}`)

// tokens reads what is behind the title and year. ok is false if the name does not have its
// parts in brackets.
func tokens(rest string) (out []token, ok bool) {
	at := 0
	for _, m := range inBrackets.FindAllStringIndex(rest, -1) {
		t := token{before: rest[at:m[0]], text: rest[m[0]:m[1]]}
		if t.text[0] == '[' {
			t.part = partOf(strings.Trim(t.text, "[] "))
			ok = ok || t.part == partSource
		}
		if partOf(strings.Trim(t.before, " ._-")) != partOther && strings.Trim(t.before, " ._-") != "" {
			return nil, false
		}
		out = append(out, t)
		at = m[1]
	}
	if left := strings.TrimSpace(rest[at:]); left != "" {
		out = append(out, token{text: " " + left})
	}
	return out, ok
}

// set gives a part of the name its words, in its place if it was there before, else behind the
// parts that come before it. Without words it is taken out.
func set(ts []token, p part, words string) []token {
	i := slices.IndexFunc(ts, func(t token) bool { return t.part == p })
	if words == "" {
		return slices.DeleteFunc(ts, func(t token) bool { return t.part == p })
	}
	text := "[" + words + "]"
	if i >= 0 {
		ts[i].text = text
		return ts
	}
	at := slices.IndexFunc(ts, func(t token) bool { return t.part > p })
	before := ""
	for k, t := range ts {
		if t.part != partOther && t.part < p {
			at = k + 1
		}
		if k > 0 && t.part != partOther && ts[k-1].part != partOther {
			before = t.before // As between the others.
		}
	}
	switch {
	case at < 0:
		at = len(ts)
	case at < len(ts) && ts[at].part > p && (at == 0 || ts[at-1].part == partOther):
		before, ts[at].before = ts[at].before, before
	}
	return slices.Insert(ts, at, token{before, text, p})
}

// name proposes one for the new file.
func (p *Plan) name() string {
	path := p.Tracks[0].File
	head, rest := titles.SplitName(path)
	said := titles.ReadName(path)
	if said.Group != "" {
		rest = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(rest, " "), "-"+said.Group), " ")
	}
	ts, ok := tokens(rest)
	if !ok {
		head, ts = plainName(path, said)
	}
	if said.Group == mergedGroup && len(ts) > 0 && isGroups(ts[len(ts)-1]) {
		ts = ts[:len(ts)-1]
	}

	v := p.files[0].media.Video[0]
	source := slices.IndexFunc(ts, func(t token) bool { return t.part == partSource })
	if size := sizeWord(v); size == "" {
	} else if source < 0 {
		ts = set(ts, partSource, size)
	} else {
		ts[source].text = withSize(ts[source].text, size)
	}
	if hdr := hdrWords(v.Color); hdr != "" || !slices.ContainsFunc(ts, func(t token) bool { return strings.EqualFold(t.text, "[SDR]") }) {
		ts = set(ts, partHDR, hdr)
	}
	bits := ""
	for _, t := range ts {
		words := strings.Trim(t.text, "[] ")
		if n, known := v.BitDepth.Get(); t.part == partBits && known {
			bits = regexp.MustCompile(`\d+`).ReplaceAllString(words, fmt.Sprint(n))
		}
	}
	ts = set(set(ts, partBits, bits), partCodec, codecWord(v.Codec.Or("")))

	sound, channels := "", ""
	if i := slices.IndexFunc(p.Tracks, func(t Planned) bool { return t.Kind == Sound }); i >= 0 {
		sound, channels = soundParts(p.Tracks[i].file.media.Audio[p.Tracks[i].Index])
	}
	if !slices.ContainsFunc(ts, func(t token) bool { return t.part == partChannels }) {
		sound, channels = strings.TrimSpace(sound+" "+channels), ""
	}
	ts = set(set(ts, partSound, sound), partChannels, channels)
	ts = set(ts, partLanguages, p.languages(ts))
	ts = set(ts, partGroups, strings.Join(p.groups(), "+"))

	name := head
	for _, t := range ts {
		name += t.before + t.text
	}
	return allowed(name+"-"+mergedGroup) + ".mkv"
}

// plainName is for names without brackets, such as Title.2001.1080p.BluRay.x264-GRP.
func plainName(path string, said titles.Release) (head string, ts []token) {
	title, year, id := titles.NameOf(path)
	head = title
	if year > 0 {
		head += fmt.Sprintf(" (%d)", year)
	}
	if id != "" {
		ts = append(ts, token{" ", "{imdb-" + id + "}", partOther})
	}
	if said.Edition != "" {
		ts = append(ts, token{" ", "{edition-" + said.Edition + "}", partOther})
	}
	source := map[string]string{"Blu-ray": "Bluray", "WEB-DL": "WEBDL"}[said.Source]
	ts = append(ts, token{" ", "[" + cmp.Or(source, said.Source) + "]", partSource})
	return head, ts
}

var sizeInName = regexp.MustCompile(`(?i)\b(480|576|720|1080|2160|4320)([pi])\b`)

// withSize puts the size into brackets such as [Bluray-1080p].
func withSize(text, size string) string {
	if m := sizeInName.FindStringSubmatch(text); m != nil {
		if m[1]+"p" == size {
			return text // It can say 1080i too.
		}
		return sizeInName.ReplaceAllString(text, size)
	}
	words := strings.Trim(text, "[] ")
	if words == "" {
		return "[" + size + "]"
	}
	return "[" + words + "-" + size + "]"
}

// sizeWord is the usual word for the size of a picture, whose black bars may have been cut off.
func sizeWord(v media.VideoStream) string {
	w, h := v.Width.Or(0), v.Height.Or(0)
	switch {
	case w == 0 || h == 0:
		return ""
	case w > 4096 || h > 2304:
		return "4320p"
	case w > 1920 || h > 1088:
		return "2160p"
	case w > 1280 || h > 720:
		return "1080p"
	case w > 854 || h > 576:
		return "720p"
	case h > 480:
		return "576p"
	}
	return "480p"
}

func hdrWords(c media.Color) string {
	words := map[media.Kind]string{media.KindHDR10: "HDR10", media.KindHDR10Plus: "HDR10Plus", media.KindHLG: "HLG", media.KindPQ: "PQ"}
	if c.Class.Kind != media.KindDolbyVision {
		return words[c.Class.Kind]
	}
	base := map[string]string{"hdr10": "HDR10", "hlg": "HLG", "sdr": "SDR"}[c.DolbyVision.Value.BaseLayer.Or("")]
	if base == "HDR10" && c.HDR10Plus.Value {
		base = "HDR10Plus"
	}
	return strings.TrimSpace("DV " + base)
}

// codecWords has x264 and x265 also for what another encoder made: the owner's library manager
// takes h265 for something to avoid.
var codecWords = map[string]string{"h264": "x264", "hevc": "x265", "av1": "AV1", "vp9": "VP9", "vc1": "VC1", "mpeg2video": "MPEG2", "mpeg4": "MPEG4"}

func codecWord(codec string) string { return cmp.Or(codecWords[codec], strings.ToUpper(codec)) }

// soundParts are the words for a sound track. Dolby Atmos and DTS:X are only named if they are in the sound.
func soundParts(a media.AudioStream) (format, channels string) {
	codec := a.Codec.Or("")
	profile, more, _ := strings.Cut(a.Profile.Or(""), " + ")
	format = cmp.Or(map[string]string{"truehd": "TrueHD", "opus": "Opus", "vorbis": "Vorbis"}[codec], strings.ToUpper(codec))
	if strings.HasPrefix(codec, "pcm_") {
		format = "PCM"
	}
	if codec == "dts" && profile != "" {
		format = strings.ReplaceAll(profile, "/", "+") // As the library manager writes DTS 96/24.
	}
	switch {
	case strings.Contains(more, "Atmos"):
		format += " Atmos"
	case strings.Contains(more, "DTS:X"):
		format = "DTS-X"
	}
	layout, _, _ := strings.Cut(a.ChannelLayout.Or(""), "(")
	if whole(`\d\.\d`).MatchString(layout) {
		return format, layout
	}
	if n := a.Channels.Or(0); n > 0 && n < 9 {
		channels = [...]string{"1.0", "2.0", "3.0", "4.0", "5.0", "5.1", "6.1", "7.1"}[n-1]
	}
	return format, channels
}

func soundWords(a media.AudioStream) string {
	format, channels := soundParts(a)
	return strings.TrimSpace(format + " " + channels)
}

// languages are those of the sound, in its order. English alone is left out, unless the name
// of the picture's version says it.
func (p *Plan) languages(ts []token) string {
	var out []string
	for _, t := range p.Tracks {
		if l, ok := settings.LanguageShort(t.stream.Tags["language"]); ok && t.Kind == Sound && !slices.Contains(out, strings.ToUpper(l)) {
			out = append(out, strings.ToUpper(l))
		}
	}
	all := strings.Join(out, "+")
	if all == "EN" && !slices.ContainsFunc(ts, func(t token) bool { return t.text == "[EN]" }) {
		return ""
	}
	return all
}

// groups are all that something is from, the picture's first. The tracks are in that order.
func (p *Plan) groups() (out []string) {
	for _, t := range p.Tracks {
		for _, g := range t.groups() {
			if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, g) }) {
				out = append(out, g)
			}
		}
	}
	return out
}

// groups are those that made the track. The tags of a merged file say it for each track, and
// they stay when a library manager gives the file another name. Else it is what the name says.
func (t Planned) groups() []string {
	if t.stream.Tags[fileTag] == "" {
		return t.version.groups
	}
	return strings.FieldsFunc(t.stream.Tags[groupTag], func(r rune) bool { return r == '+' })
}

// groupsOf are the groups in the name of a file: one, or all of a merged one.
func groupsOf(path string) []string {
	path = cleanup.Original(path)
	switch g := titles.ReadName(path).Group; {
	case g == "":
		return nil
	case !strings.EqualFold(g, mergedGroup):
		return []string{g}
	}
	_, rest := titles.SplitName(path)
	if ts, _ := tokens(rest[:strings.LastIndex(rest, "-")]); len(ts) > 0 && isGroups(ts[len(ts)-1]) {
		return strings.Split(strings.Trim(ts[len(ts)-1].text, "[] "), "+")
	}
	return nil
}

// isGroups reports whether the last brackets of a merged file's name are its groups. They are
// left out if none was known.
func isGroups(t token) bool {
	return strings.HasPrefix(t.text, "[") && (t.part == partOther || t.part == partLanguages)
}

// notInNames is what Windows does not have in the name of a file.
var notInNames = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

// allowed is a name without what Windows does not take.
func allowed(name string) string {
	name = strings.ReplaceAll(name, ": ", " - ")
	return strings.TrimLeft(notInNames.ReplaceAllString(name, ""), " .")
}

var reserved = whole(`(?:con|prn|aux|nul|com[0-9]|lpt[0-9])(?:\..*)?`)

// longest leaves room for the mark for deletion, which goes behind the name.
const longest = 255 - len(cleanup.Suffix)

// CheckName says why a name cannot be used on this or the other systems, or returns nil.
func CheckName(name string) error {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	switch {
	case strings.TrimSpace(base) == "" || strings.HasPrefix(name, "."):
		return errors.New("The file needs a name")
	case !strings.EqualFold(filepath.Ext(name), ".mkv"):
		return errors.New("The name must end with .mkv")
	case notInNames.MatchString(name):
		return fmt.Errorf("The name cannot have %s in it", notInNames.FindString(name))
	case strings.HasSuffix(base, " ") || strings.HasSuffix(base, "."):
		return errors.New("The name cannot end with a space or a dot")
	case reserved.MatchString(name):
		return errors.New("Windows keeps this name for itself")
	case !utf8.ValidString(name):
		return errors.New("The name has signs in it that cannot be read")
	case len(name) > longest:
		return fmt.Errorf("The name is too long. Take out about %d signs", len(name)-longest)
	}
	return nil
}
