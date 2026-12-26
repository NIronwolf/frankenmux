// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/quicksync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The sound (issue 119): one track of any of the releases is heard with the left
// picture, and the sound panel is there to compare them and to mark the ones to keep.
// This file has the tracks, the marks and the words; soundplay.go has what the player
// does, imgui_sound.go the drawing.

// Keys as GLFW codes. F, G and H are what the panel in use makes of them.
const (
	keyTab     = 258 // The other panel.
	keyEarlier = 70  // F
	keyKeep    = 71  // G; with Shift the second meaning, such as the default track.
	keyLater   = 72  // H
	keyFlip    = 84  // T
	keyMute    = 77  // M
	keyQuieter = 45  // -
	keyLouder  = 61  // =

	// Alt+F and Alt+H, as input_queue.h passes them.
	keyEarlierFine = keyAltDigit + keyEarlier
	keyLaterFine   = keyAltDigit + keyLater

	// What the mouse asks for in the sound panel: these plus the row of a track. They
	// are past those of the release list.
	keyPutTrack     = 6000
	keyMarkTrack    = 7000
	keyDefaultTrack = 8000
)

// isSoundLevelKey reports whether a key only changes how loud the sound is.
func isSoundLevelKey(key int) bool {
	return key == keyMute || key == keyQuieter || key == keyLouder
}

// nudgeStep is what F, H and their Shift and Alt forms move a track by, in milliseconds.
func nudgeStep(key, shift int) (ms int, ok bool) {
	switch key {
	case keyEarlier:
		ms = -10
	case keyLater:
		ms = 10
	case keyEarlierFine:
		return -1, true
	case keyLaterFine:
		return 1, true
	default:
		return 0, false
	}
	if shift != 0 {
		ms *= 10
	}
	return ms, true
}

// trackID names a sound track: the release, and which of its sound tracks, from 0.
type trackID struct{ release, n int }

var noTrack = trackID{-1, 0}

// soundTrack is what is known of a track.
type soundTrack struct {
	id      trackID
	name    string // Language and title.
	facts   string // Format, channels and bit rate.
	flagged bool   // The default track of its file.
	broken  string // Why it cannot be played, "" if it can.
}

// soundBoard is what is selected and marked. It belongs to the playback loop.
type soundBoard struct {
	tracks []soundTrack // By release as they are listed, in the order of the file.
	now    trackID      // The one that is heard.
	last   trackID      // The one before it.
	chosen bool         // By the user; until then it is the left release's default.
	nudge  map[trackID]int
	kept   []trackID // In the order they were kept.
	first  trackID   // Chosen as the default; noTrack leaves it to the first one kept.
	volume int
	muted  bool
}

func newSoundBoard() soundBoard {
	return soundBoard{now: noTrack, last: noTrack, first: noTrack, nudge: map[trackID]int{}, volume: 100}
}

// add takes in the tracks of a release.
func (b *soundBoard) add(tracks []soundTrack) {
	b.tracks = append(b.tracks, tracks...)
	slices.SortStableFunc(b.tracks, func(x, y soundTrack) int { return cmp.Compare(x.id.release, y.id.release) })
}

// arrange has the tracks in the order in which the releases are listed.
func (b *soundBoard) arrange(rows []panelRow) {
	slices.SortStableFunc(b.tracks, func(x, y soundTrack) int {
		return cmp.Compare(rows[x.id.release].number, rows[y.id.release].number)
	})
}

func (b *soundBoard) at(id trackID) int {
	return slices.IndexFunc(b.tracks, func(t soundTrack) bool { return t.id == id })
}

// start selects the default track of the left release, unless the user has chosen one.
func (b *soundBoard) start(left int) {
	if b.chosen {
		return
	}
	b.now = noTrack
	for _, t := range b.tracks {
		if t.id.release == left && (b.now == noTrack || t.flagged && !b.tracks[b.at(b.now)].flagged) {
			b.now = t.id
		}
	}
}

func (b *soundBoard) choose(id trackID) {
	if b.at(id) < 0 {
		return
	}
	if id != b.now {
		b.last, b.now = b.now, id
	}
	b.chosen = true
}

// step selects the next or previous track of the list, going round at the ends.
func (b *soundBoard) step(by int) {
	if n := len(b.tracks); n > 0 {
		b.choose(b.tracks[(max(b.at(b.now), 0)+by+n)%n].id)
	}
}

// keep keeps a track, or lets it go.
func (b *soundBoard) keep(id trackID) {
	if i := slices.Index(b.kept, id); i >= 0 {
		b.kept = slices.Delete(b.kept, i, i+1)
		if b.first == id {
			b.first = noTrack
		}
	} else if b.at(id) >= 0 {
		b.kept = append(b.kept, id)
	}
}

// makeFirst makes a track the default, which keeps it too.
func (b *soundBoard) makeFirst(id trackID) {
	if b.at(id) < 0 {
		return
	}
	if !slices.Contains(b.kept, id) {
		b.kept = append(b.kept, id)
	}
	b.first = id
}

// keepOf is what is kept of release i for the final file, to be saved.
func keepOf(i, picked int, b *soundBoard) titles.Keep {
	k := titles.Keep{Picture: i == picked}
	for _, id := range b.kept {
		if id.release == i {
			k.Sounds = append(k.Sounds, titles.Sound{Index: id.n, Nudge: b.nudge[id], Default: id == b.defaultTrack()})
		}
	}
	return k
}

// restore keeps the tracks of release i that were kept the last time. They may not have
// been read yet. What was chosen since stays.
func (b *soundBoard) restore(i int, k titles.Keep) {
	for _, s := range k.Sounds {
		id := trackID{i, s.Index}
		if slices.Contains(b.kept, id) {
			continue
		}
		if s.Default && b.first == noTrack {
			b.first = id
		}
		b.kept = append(b.kept, id)
		if _, ok := b.nudge[id]; !ok && s.Nudge != 0 {
			b.nudge[id] = s.Nudge
		}
	}
}

// defaultTrack is the kept track that is the default.
func (b *soundBoard) defaultTrack() trackID {
	switch {
	case b.first != noTrack:
		return b.first
	case len(b.kept) > 0:
		return b.kept[0]
	}
	return noTrack
}

// lineup is how a release lies to the picture that is shown.
type lineup struct {
	known  bool
	m      timeline.TimeMap // The release's time for each moment of the picture's file.
	failed string           // Why the search found nothing.
}

// otherSpeed reports whether the release runs at another speed than the picture. The
// search and the hand sync give exactly 1 for the same one.
func (l lineup) otherSpeed() bool { return l.known && math.Abs(l.m.Scale-1) > 1e-6 }

// placing is the audio-delay, in seconds, that puts a track on the picture at time at of
// the picture's file. The track's time is at+shift there, and a positive audio-delay
// plays a track later: so it is the shift the other way round, plus the nudge. heard is
// false inside material the track's release does not have.
func (l lineup) placing(at float64, nudge int) (delay float64, heard bool) {
	if !l.known || l.otherSpeed() {
		return 0, false
	}
	_, heard = l.m.At(at)
	return float64(nudge)/1000 - l.m.Segments[l.m.Index(at)].Shift, heard
}

var sameFile = lineup{known: true, m: timeline.TimeMap{Scale: 1, Segments: []timeline.Segment{{}}}}

const otherSpeedText = "Runs at another speed than this picture: using it means re-encoding it. It cannot be heard here yet."

const undoneText = "Not lined up: the sync of these two was undone. Shift+Y in the picture panel finds it again."

// searchFailedText says why a version could not be lined up.
func searchFailedText(err error) string {
	if errors.Is(err, quicksync.ErrNoMatch) {
		return "Cannot be lined up: the pictures do not look like the same video."
	}
	return "Cannot be lined up: a file could not be read."
}

// trackNote is what the panel says about a track besides its facts. percent is how far
// the search for this release is, or -1; inGap that its release has nothing at this
// moment of the film.
func trackNote(t soundTrack, l lineup, percent int, inGap bool) string {
	switch {
	case t.broken != "":
		return t.broken
	case l.otherSpeed():
		return otherSpeedText
	case l.known && inGap:
		return "This version has nothing at this moment of the video."
	case l.known:
		return ""
	case percent >= 0:
		return fmt.Sprintf("Not lined up yet: %d%%", percent)
	case l.failed != "":
		return l.failed
	}
	return "Not lined up yet"
}

func nudgeText(ms int) string {
	switch {
	case ms > 0:
		return fmt.Sprintf("%d ms later", ms)
	case ms < 0:
		return fmt.Sprintf("%d ms earlier", -ms)
	}
	return ""
}

// trackRow is one track in the panel.
type trackRow struct {
	release            string // The release's number and name, on the first of its tracks.
	name, facts, note  string
	nudge              string
	now, kept, isFirst bool
}

// soundRows is the list the panel shows. note gives trackNote for a track.
func (b *soundBoard) soundRows(releases []panelRow, note func(soundTrack) string) []trackRow {
	rows := make([]trackRow, len(b.tracks))
	for i, t := range b.tracks {
		rows[i] = trackRow{name: t.name, facts: t.facts, note: note(t), nudge: nudgeText(b.nudge[t.id]),
			now: t.id == b.now, kept: slices.Contains(b.kept, t.id), isFirst: t.id == b.defaultTrack()}
		if t.id.n == 0 {
			rows[i].release = fmt.Sprintf("%d  %s", releases[t.id.release].number, releases[t.id.release].name)
		}
	}
	return rows
}

var soundCodecs = map[string]string{
	"ac3": "AC-3", "eac3": "E-AC-3", "truehd": "TrueHD", "dts": "DTS", "vorbis": "Vorbis", "opus": "Opus",
}

// soundTracks reads the tracks of a release from what was probed.
func soundTracks(release int, s media.Source) []soundTrack {
	out := make([]soundTrack, len(s.Audio))
	for i, a := range s.Audio {
		t := soundTrack{id: trackID{release, i}, name: "Language not given", flagged: a.Default.Value}
		if tag := a.Language.Or("und"); tag != "und" {
			t.name = tag
			if n, ok := settings.LanguageName(tag); ok {
				t.name = n
			}
		}
		if title := strings.TrimSpace(a.Title.Or("")); title != "" {
			t.name += " - " + title
		}
		facts := soundFormat(a)
		if !knownCodec(a) {
			t.broken = "Cannot be played: its format is not known."
		}
		if bits := a.BitRate.Value; bits > 0 {
			facts = append(facts, fmt.Sprintf("%.0f kb/s", float64(bits)/1000))
		}
		t.facts = strings.Join(facts, ", ")
		out[i] = t
	}
	return out
}

func knownCodec(a media.AudioStream) bool {
	codec := a.Codec.Or("none")
	return codec != "unknown" && codec != "none"
}

// soundFormat is the format and the channels of a track, as far as they are known.
func soundFormat(a media.AudioStream) (facts []string) {
	if knownCodec(a) {
		codec := a.Codec.Or("")
		name := soundCodecs[codec]
		switch profile := a.Profile.Or(""); {
		case codec == "dts" && profile != "":
			name = profile
		case strings.HasPrefix(codec, "pcm_"):
			name = "PCM"
		case name == "":
			name = strings.ToUpper(codec)
		}
		facts = append(facts, name)
	}
	if layout, _, _ := strings.Cut(a.ChannelLayout.Or(""), "("); layout == "mono" || layout == "stereo" {
		facts = append(facts, strings.ToUpper(layout[:1])+layout[1:])
	} else if layout != "" && !strings.Contains(layout, " ") {
		facts = append(facts, layout)
	} else if n := a.Channels.Or(0); n > 0 {
		facts = append(facts, fmt.Sprintf("%d channels", n))
	}
	return facts
}
