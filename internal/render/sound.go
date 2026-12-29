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
// The board of the subtitles is of the same kind (subtitles.go).
// This file has the tracks, the marks and the words; soundplay.go has what the player
// does, imgui_sound.go the drawing.

// Keys as GLFW codes. F, G and H are what the panel in use makes of them.
const (
	keyTab     = 258 // The next panel; with Shift the one before.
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

	// What the mouse asks for in the panel of the sound or the subtitles: these plus the row
	// of a track. They are past those of the release list.
	keyPutTrack        = 6000
	keyMarkTrack       = 7000
	keyDefaultTrack    = 8000
	keyCommentaryTrack = 10000 // It is a commentary, or not.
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

// trackID names a track: the release, and which of its sound or subtitle tracks, from 0. The
// subtitles in separate files have numbers from separateTracks on.
type trackID struct{ release, n int }

var noTrack = trackID{-1, 0}

// soundTrack is what is known of a sound or subtitle track.
type soundTrack struct {
	id       trackID
	name     string // Language and title.
	language string // trackLanguage.
	format   soundFormat
	code     string // Its language in two letters.
	flagged  bool   // The default track of its file.
	bits     float64
	channels int
	broken   string // Why it cannot be played, "" if it can.

	commentary bool       // By the file; the person may say otherwise.
	sub        subtitleIs // In the panel of the subtitles.
}

// soundBoard is what is selected and marked. It belongs to the playback loop.
type soundBoard struct {
	// For the subtitles: none is shown until the person selects one, noTrack can be selected
	// too, and none is the default until the person says so.
	subtitles bool

	tracks []soundTrack // By release as they are listed, in the order of the file; its commentaries after its others.
	now    trackID      // The one that is heard.
	last   trackID      // The one before it.
	chosen bool         // By the user; until then it is the left release's default.
	nudge  map[trackID]int
	kept   []trackID // In the order they were kept.
	first  trackID   // Chosen as the default; noTrack leaves it to the first one kept.
	// The defaults of several versions, from two groups of folders. None counts, and they stay
	// saved as they are until the person has chosen one.
	unsettled []trackID
	volume    int
	muted     bool
	place     map[int]int      // Where a release is in the list, once that is known.
	said      map[trackID]bool // Whether it is a commentary, by the person.
	files     map[int][]string // The separate files of each release, of the subtitles.
}

func newSoundBoard() soundBoard {
	return soundBoard{now: noTrack, last: noTrack, first: noTrack, nudge: map[trackID]int{}, place: map[int]int{}, said: map[trackID]bool{}, files: map[int][]string{}, volume: 100}
}

func newSubtitleBoard() soundBoard {
	b := newSoundBoard()
	b.subtitles = true
	return b
}

// add takes in the tracks of a release, as far as they are not there yet.
func (b *soundBoard) add(tracks []soundTrack) {
	for _, t := range tracks {
		if b.at(t.id) < 0 {
			b.tracks = append(b.tracks, t)
		}
	}
	b.sort()
}

// arrange has the tracks in the order in which the releases are listed.
func (b *soundBoard) arrange(rows []panelRow) {
	for i, r := range rows {
		b.place[i] = r.number
	}
	b.sort()
}

func (b *soundBoard) sort() {
	last := func(t soundTrack) int {
		if b.isCommentary(t) {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(b.tracks, func(x, y soundTrack) int {
		return cmp.Or(cmp.Compare(b.place[x.id.release], b.place[y.id.release]), cmp.Compare(x.id.release, y.id.release),
			cmp.Compare(last(x), last(y)), cmp.Compare(x.sub.file, y.sub.file), cmp.Compare(x.id.n, y.id.n))
	})
}

// isCommentary is what the person said, or else the file.
func (b *soundBoard) isCommentary(t soundTrack) bool {
	if said, ok := b.said[t.id]; ok {
		return said
	}
	return t.commentary
}

// changeCommentary makes a track a commentary, or not one any more. The one that is heard
// stays so.
func (b *soundBoard) changeCommentary(id trackID) {
	i := b.at(id)
	if i < 0 || b.subtitles {
		return
	}
	t := b.tracks[i]
	if on := !b.isCommentary(t); on == t.commentary {
		delete(b.said, id)
	} else {
		b.said[id] = on
	}
	b.chosen = b.chosen || b.now != noTrack
	b.sort()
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
	if b.at(id) < 0 && !(b.subtitles && id == noTrack) {
		return
	}
	if id != b.now {
		b.last, b.now = b.now, id
	}
	b.chosen = true
}

// step selects the next or previous track of the list, going round at the ends. For the
// subtitles, none is above the first one.
func (b *soundBoard) step(by int) {
	n := len(b.tracks)
	if b.subtitles {
		if i := (b.at(b.now)+1+by+n+1)%(n+1) - 1; i >= 0 {
			b.choose(b.tracks[i].id)
		} else {
			b.choose(noTrack)
		}
		return
	}
	if n > 0 {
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
		if at := slices.Index(b.unsettled, id); at >= 0 {
			if b.unsettled = slices.Delete(b.unsettled, at, at+1); len(b.unsettled) == 1 {
				b.first, b.unsettled = b.unsettled[0], nil
			}
		}
	} else if b.at(id) >= 0 {
		b.kept = append(b.kept, id)
	}
}

// makeFirst makes a track the default, which keeps it too. A commentary cannot be. A
// subtitle track that is it already is only a kept one then: no subtitles need to be it.
func (b *soundBoard) makeFirst(id trackID) {
	i := b.at(id)
	if i < 0 || b.isCommentary(b.tracks[i]) {
		return
	}
	if b.subtitles && b.first == id {
		b.first = noTrack
		return
	}
	if !slices.Contains(b.kept, id) {
		b.kept = append(b.kept, id)
	}
	b.first, b.unsettled = id, nil
}

// isDefault reports whether a kept track is saved as the default.
func (b *soundBoard) isDefault(id trackID) bool {
	if len(b.unsettled) > 0 {
		return slices.Contains(b.unsettled, id)
	}
	return id == b.defaultTrack()
}

// isUnsettled is that for a release, as long as that default does not count.
func (b *soundBoard) isUnsettled(release int) bool {
	return slices.ContainsFunc(b.unsettled, func(id trackID) bool { return id.release == release })
}

// keepOf is what is kept of release i for the final file, and what was said about its
// tracks, to be saved.
func keepOf(i, picked int, b, subs *soundBoard) titles.Keep {
	k := titles.Keep{Picture: i == picked, Unsettled: titles.Unsettled{Sound: b.isUnsettled(i), Subtitle: subs.isUnsettled(i)}}
	for _, id := range b.kept {
		if id.release == i {
			k.Sounds = append(k.Sounds, titles.Sound{Index: id.n, Nudge: b.nudge[id], Default: b.isDefault(id)})
		}
	}
	for _, id := range subs.kept {
		if id.release == i {
			s := subs.saved(id)
			s.Nudge, s.Default = subs.nudge[id], subs.isDefault(id)
			k.Subtitles = append(k.Subtitles, s)
		}
	}
	for id, is := range b.said {
		if id.release == i {
			if k.Commentary == nil {
				k.Commentary = map[int]bool{}
			}
			k.Commentary[id.n] = is
		}
	}
	return k
}

// takePick takes in what was picked the last time. Picks of several versions, from two groups of
// folders, do not count: they are unsettled, and stay saved until the person has picked one. So
// does one that was shown, of the first known releases, when such a version is added. But what
// the person picked before anything was known goes first.
func takePick(i int, k titles.Keep, picked int, unsettled []int, known int) (int, []int) {
	switch {
	case !k.Picture:
	case k.Unsettled.Picture && picked < 0:
		unsettled = append(unsettled, i)
	case k.Unsettled.Picture && picked < known:
		return -1, append(unsettled, picked, i)
	case picked < 0:
		return i, unsettled
	}
	return picked, unsettled
}

// keepWith is keepOf with these picks.
func keepWith(i, picked int, unsettled []int, b, subs *soundBoard) titles.Keep {
	k := keepOf(i, picked, b, subs)
	if picked < 0 && slices.Contains(unsettled, i) {
		k.Picture, k.Unsettled.Picture = true, true
	}
	return k
}

// restore keeps the tracks of release i that were kept the last time. They may not have
// been read yet. What was chosen since stays.
func (b *soundBoard) restore(i int, k titles.Keep) {
	for _, s := range k.Sounds {
		b.keepAgain(trackID{i, s.Index}, s.Nudge, s.Default, k.Unsettled.Sound)
	}
	for n, is := range k.Commentary {
		if _, ok := b.said[trackID{i, n}]; !ok {
			b.said[trackID{i, n}] = is
		}
	}
	b.sort()
}

func (b *soundBoard) keepAgain(id trackID, nudge int, first, unsettled bool) {
	if slices.Contains(b.kept, id) {
		return
	}
	if first && b.first == noTrack {
		if unsettled {
			b.unsettled = append(b.unsettled, id)
		} else {
			b.first = id
		}
	}
	b.kept = append(b.kept, id)
	if _, ok := b.nudge[id]; !ok && nudge != 0 {
		b.nudge[id] = nudge
	}
}

// defaultTrack is the kept track that is the default: of the sound the first one kept that
// is no commentary, unless the person has said which.
func (b *soundBoard) defaultTrack() trackID {
	can := func(id trackID) bool {
		i := b.at(id)
		return i < 0 || !b.isCommentary(b.tracks[i])
	}
	if b.first != noTrack && can(b.first) {
		return b.first
	}
	if !b.subtitles {
		if i := slices.IndexFunc(b.kept, can); i >= 0 {
			return b.kept[i]
		}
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

const otherSpeedText = "Runs at another speed than this picture: if it is the default sound, the final file's picture takes on its speed, without re-encoding. It cannot be heard here yet."

const unsettledText = "These versions come from two groups of folders, and each has its own pick or default track. None of them counts until you choose again."

const undoneText = "Not lined up: the sync of these two was undone. Shift+Y in the picture panel finds it again."

// searchFailedText says why a version could not be lined up.
func searchFailedText(err error) string {
	if errors.Is(err, quicksync.ErrNoMatch) {
		return "Cannot be lined up: the pictures do not look like the same video."
	}
	return "Cannot be lined up: a file could not be read."
}

// trackNote is what the panel says about a sound track besides its facts. percent is how far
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
		return fmt.Sprintf("Lining up: %d %%", percent)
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
	release            int  // The release's index,
	first              bool // and whether this is the first of its tracks, or of its commentaries.
	name, note, nudge  string
	ms                 int // The nudge.
	format             soundFormat
	sub                subtitleIs
	now, kept, isFirst bool
	commentary         bool
}

// soundRows is the list the panel shows. note gives trackNote for a track.
func (b *soundBoard) soundRows(note func(soundTrack) string) []trackRow {
	rows := make([]trackRow, len(b.tracks))
	for i, t := range b.tracks {
		other := b.isCommentary(t)
		rows[i] = trackRow{release: t.id.release, first: i == 0 || b.tracks[i-1].id.release != t.id.release || other != b.isCommentary(b.tracks[i-1]),
			commentary: other, name: t.name, format: t.format, sub: t.sub, note: note(t), nudge: nudgeText(b.nudge[t.id]), ms: b.nudge[t.id],
			now: t.id == b.now, kept: slices.Contains(b.kept, t.id), isFirst: len(b.unsettled) == 0 && t.id == b.defaultTrack()}
	}
	return rows
}

// soundTracks reads the tracks of a release from what was probed.
func soundTracks(release int, s media.Source) []soundTrack {
	out := make([]soundTrack, len(s.Audio))
	for i, a := range s.Audio {
		t := soundTrack{id: trackID{release, i}, name: trackName(a.Language.Or(""), a.Title.Or("")), flagged: a.Default.Value, commentary: a.Commentary.Value,
			language: trackLanguage(a.Language.Or("")), code: languageLetters(a.Language.Or("")), bits: float64(a.BitRate.Value), channels: a.Channels.Or(0)}
		if !knownCodec(a) {
			t.broken = "Cannot be played: its format is not known."
		}
		t.format = soundFormatOf(a)
		out[i] = t
	}
	return out
}

// trackName is the language and title of a track.
func trackName(tag, title string) string {
	name := "Language not given"
	if tag != "" && tag != "und" {
		name = tag
		if n, ok := settings.LanguageName(tag); ok {
			name = n
		}
	}
	if title = strings.TrimSpace(title); title != "" {
		name += " - " + title
	}
	return name
}

func knownCodec(a media.AudioStream) bool {
	codec := a.Codec.Or("none")
	return codec != "unknown" && codec != "none"
}
