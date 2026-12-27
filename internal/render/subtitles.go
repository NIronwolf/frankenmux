// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/subfiles"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The subtitles (issue 158): one track of any of the versions is shown over the picked
// picture, to compare them and to mark the ones to keep, as the sound panel does for sound.
// This file has the tracks and the words; subclip.go gets them out of the videos,
// subplay.go has what the player does.

const (
	keyNoSubtitles = 79 // O, the picture without any.

	// The names of the panels, for the mouse: these plus panelPicture and so on.
	keyOpenPanel = 1510
)

// The panels, in the order in which Tab goes through them.
const (
	panelPicture = iota
	panelSound
	panelSubtitles
	panelCount
)

// subtitleKind is one format.
type subtitleKind struct {
	short string
	kind  string // Text or picture.
	about string
	clip  string // What ffmpeg does to put it into Matroska.
}

const (
	subtitleText    = "Text"
	subtitlePicture = "Picture"
)

var subtitleKinds = map[string]subtitleKind{
	"subrip":            {"SRT", subtitleText, "SRT is plain text with times. The player chooses font and place.", "copy"},
	"ass":               {"ASS", subtitleText, "ASS is text with its own fonts, colors and places.", "copy"},
	"ssa":               {"SSA", subtitleText, "SSA is an older ASS: text with its own fonts, colors and places.", "copy"},
	"webvtt":            {"WebVTT", subtitleText, "WebVTT is the text format of streaming services and web pages.", "srt"},
	"mov_text":          {"MP4 text", subtitleText, "This is the text format of MP4 files.", "srt"},
	"text":              {"Plain text", subtitleText, "This is text with times and nothing else.", "srt"},
	"hdmv_pgs_subtitle": {"PGS", subtitlePicture, "PGS is the format of Blu-rays. It is made of pictures, so its look is fixed.", "copy"},
	"dvd_subtitle":      {"VobSub", subtitlePicture, "VobSub is the format of DVDs. It is made of small pictures, so its look is fixed.", "copy"},
	"dvb_subtitle":      {"DVB", subtitlePicture, "DVB subtitles are those of digital TV. They are pictures, so their look is fixed.", "copy"},
}

// separateKinds are those of separate files, by their ending.
var separateKinds = map[string]subtitleKind{
	"srt": subtitleKinds["subrip"], "ass": subtitleKinds["ass"], "ssa": subtitleKinds["ssa"], "vtt": subtitleKinds["webvtt"],
	"sup": subtitleKinds["hdmv_pgs_subtitle"], "idx": subtitleKinds["dvd_subtitle"],
	"sub": {"SUB", subtitleText, "SUB files without an IDX file are mostly text whose times count pictures.", ""},
}

// subtitleIs is what a subtitle track is besides its name.
type subtitleIs struct {
	subtitleKind
	forced, sdh bool
	file        string // The separate file it is in, "" for the video itself.
	index       int    // Which one in that file.
}

const (
	separateTracks = 1000 // The numbers of tracks in separate files: this,
	perFile        = 100  // this much for each file before, and the track in the file.
)

// subtitleTracks reads those of a release from what was probed.
func subtitleTracks(release int, s media.Source) []soundTrack {
	out := make([]soundTrack, len(s.Subtitles))
	for i, u := range s.Subtitles {
		t := soundTrack{id: trackID{release, i}, name: trackName(u.Language.Or(""), u.Title.Or(""))}
		codec := u.Codec.Or("")
		is, ok := subtitleKinds[codec]
		if !ok {
			t.broken = "Cannot be shown: the player does not know this format."
			is.short = strings.ToUpper(codec)
			if u.Format.Known() {
				is.kind = map[media.SubtitleFormat]string{media.SubtitleText: subtitleText, media.SubtitleBitmap: subtitlePicture}[u.Format.Value]
			}
		}
		t.sub = subtitleIs{subtitleKind: is, forced: u.Forced.Value, sdh: u.HearingImpaired.Value, index: i}
		out[i] = t
	}
	return out
}

// separate gives the tracks of separate files their numbers. A file keeps its number.
func (b *soundBoard) separate(release int, files []subfiles.Track) []soundTrack {
	var out []soundTrack
	for _, f := range files {
		if f.Index >= perFile {
			continue
		}
		out = append(out, soundTrack{id: b.separateID(release, f.Path, f.Index), name: trackName(f.Language, f.Title),
			sub: subtitleIs{subtitleKind: separateKinds[f.Format], forced: f.Forced, sdh: f.SDH, file: f.Path, index: f.Index}})
	}
	return out
}

func (b *soundBoard) separateID(release int, path string, index int) trackID {
	at := slices.Index(b.files[release], path)
	if at < 0 {
		at = len(b.files[release])
		b.files[release] = append(b.files[release], path)
	}
	return trackID{release, separateTracks + at*perFile + index}
}

// saved is a track as it is saved.
func (b *soundBoard) saved(id trackID) titles.Subtitle {
	if n := id.n - separateTracks; n >= 0 {
		return titles.Subtitle{Index: n % perFile, File: b.files[id.release][n/perFile]}
	}
	return titles.Subtitle{Index: id.n}
}

// restoreSubtitles is restore for the subtitles. Those in separate files that are not next
// to the video any more, because it was moved, are taken in from where they are. What is
// kept of a file that is gone is not kept any more; gone is the name of one.
func (b *soundBoard) restoreSubtitles(i int, k titles.Keep, files []subfiles.Track) (gone string) {
	b.add(b.separate(i, files))
	for _, s := range k.Subtitles {
		id := trackID{i, s.Index}
		if s.File != "" {
			if id = b.separateID(i, s.File, s.Index); b.at(id) < 0 {
				gone = filepath.Base(s.File)
				continue
			}
		}
		b.keepAgain(id, s.Nudge, s.Default, k.Unsettled.Subtitle)
	}
	return gone
}

// followFiles finds kept separate files that got another name together with their video, as
// Radarr does it: what follows the video's name, such as ".en.srt", is still the same.
func followFiles(video string, k titles.Keep) titles.Keep {
	var beside []subfiles.Track
	name := cleanup.Original(filepath.Base(video))
	name = strings.TrimSuffix(name, filepath.Ext(name))
	for i, s := range k.Subtitles {
		if s.File == "" {
			continue
		}
		if _, err := os.Stat(s.File); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if beside == nil {
			beside = subfiles.Beside(video)
		}
		longest := 0
		for _, f := range beside {
			// One with nothing but ".srt" there could be any of them.
			ending := filepath.Base(f.Path)[len(name):]
			if n := len(ending); n > longest && ending != filepath.Ext(ending) && strings.HasSuffix(s.File, ending) {
				k.Subtitles[i].File, longest = f.Path, n
			}
		}
	}
	return k
}

// keptFiles are the tracks of the separate files that something is kept of.
func keptFiles(video string, k titles.Keep) (out []subfiles.Track) {
	var read []string
	for _, s := range k.Subtitles {
		if s.File != "" && !slices.Contains(read, s.File) {
			read = append(read, s.File)
			out = append(out, subfiles.Read(s.File, video)...)
		}
	}
	return out
}

// tags are those of a track in the panel.
func (s subtitleIs) tags() (out []cardTag) {
	if s.short != "" {
		out = append(out, cardTag{kind: tagSound, text: s.short, tip: s.about})
	}
	if s.kind != "" {
		out = append(out, cardTag{kind: tagPicture, text: s.kind, tip: map[string]string{
			subtitleText:    "Text: the player draws the letters, sharp at any size.",
			subtitlePicture: "Picture: the letters are images with a fixed look.",
		}[s.kind]})
	}
	if s.forced {
		out = append(out, cardTag{kind: tagForced, text: "Forced", tip: "Only what is needed by someone who understands the sound, such as signs and foreign lines."})
	}
	if s.sdh {
		out = append(out, cardTag{kind: tagSDH, text: "SDH", tip: "For the hearing impaired: with sounds and who is speaking."})
	}
	if s.file != "" {
		out = append(out, cardTag{kind: tagSeparate, text: "Separate file", tip: filepath.Base(s.file)})
	}
	return out
}

// facts are the words of it for a line of text.
func (s subtitleIs) facts() string {
	var out []string
	for _, t := range s.tags() {
		if t.kind != tagPicture {
			out = append(out, t.text)
		}
	}
	return strings.Join(out, ", ")
}

const otherSpeedSubtitles = "Runs at another speed than this picture: using it means changing all of its times. It cannot be shown here yet."

// subtitleNote is trackNote for a subtitle track. reading is that it is being read for this
// moment of the film.
func subtitleNote(t soundTrack, l lineup, percent int, inGap, reading bool) string {
	note := trackNote(t, l, percent, inGap)
	if note == otherSpeedText {
		return otherSpeedSubtitles
	}
	if reading {
		return cmp.Or(note, "Reading this part of the file...")
	}
	return note
}

// subtitleInfo names the selected track for what I shows.
func subtitleInfo(b soundBoard, rows []panelRow) string {
	i := b.at(b.now)
	if i < 0 {
		return "Subtitles: off"
	}
	t := b.tracks[i]
	s := "Subtitles: " + t.name
	if facts := t.sub.facts(); facts != "" {
		s += ", " + facts
	}
	return s + ", from version " + strconv.Itoa(rows[t.id.release].number)
}
