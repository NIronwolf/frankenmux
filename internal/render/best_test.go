// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"slices"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// bestVersion is a version for these tests.
type bestVersion struct {
	w, h   int
	hdr    string
	codec  string
	rate   int64
	marked bool
	sounds []bestSound
}

type bestSound struct {
	language   string
	lossless   bool
	channels   int
	commentary bool
}

func bestCase(l []bestVersion) ([]panelRow, *soundBoard) {
	rows, board := make([]panelRow, len(l)), newSoundBoard()
	for i, v := range l {
		size := media.VideoStream{Width: media.Some(v.w), Height: media.Some(v.h)}
		rows[i] = panelRow{number: i + 1, facts: "read", marked: v.marked}
		rows[i].is = measured{size: "a size", wide: pictureWidth(size), hdr: v.hdr, ranged: v.hdr != "" && v.hdr != "SDR", codec: v.codec, rate: v.rate}
		for n, s := range v.sounds {
			t := soundTrack{id: trackID{i, n}, language: s.language, channels: s.channels, commentary: s.commentary}
			t.format.short, t.format.lossless = "a format", s.lossless
			board.add([]soundTrack{t})
		}
	}
	board.arrange(rows)
	return rows, &board
}

func TestPickBest(t *testing.T) {
	full := bestVersion{w: 1920, h: 1080, hdr: "SDR", codec: "H.264", rate: 20e6}
	with := func(v bestVersion, change func(*bestVersion)) bestVersion { change(&v); return v }
	low := with(full, func(v *bestVersion) { v.rate = 8e6 })
	cut := with(low, func(v *bestVersion) { v.h = 804 })
	hdr := with(full, func(v *bestVersion) { v.hdr = "HDR10" })
	hevc := with(low, func(v *bestVersion) { v.codec = "HEVC" })
	uhd := with(hevc, func(v *bestVersion) { v.w, v.h = 3840, 1600 })
	sound := func(l ...bestSound) bestVersion { return with(full, func(v *bestVersion) { v.sounds = l }) }
	marked := func(v bestVersion) bestVersion { v.marked = true; return v }
	english := func(lossless bool, channels int) bestSound { return bestSound{"English", lossless, channels, false} }
	const pictureOpen = "picture (1 and 2 are alike)"

	for _, c := range []struct {
		name     string
		versions []bestVersion
		picked   int // The picture, -1 for none.
		sounds   []trackID
		line     string
	}{
		{"resolution, whatever the rate", []bestVersion{full, uhd}, 1, nil, "Picked: picture of 2 (higher resolution)."},
		{"HDR", []bestVersion{full, hdr}, 1, nil, "Picked: picture of 2 (HDR)."},
		{"more pixels against HDR", []bestVersion{uhd, hdr}, -1, nil, "Nothing is clearly the best. Left open: picture (1 has the higher resolution, 2 has HDR)."},
		{"the bit rate in one codec", []bestVersion{low, full}, 1, nil, "Picked: picture of 2 (higher bit rate)."},
		{"cut off bars are no lower resolution", []bestVersion{full, cut}, 0, nil, "Picked: picture of 1 (higher bit rate)."},
		{"two codecs", []bestVersion{full, hevc}, -1, nil, "Nothing is clearly the best. Left open: picture (1 and 2 have different codecs)."},
		{"alike", []bestVersion{full, full}, -1, nil, "Nothing is clearly the best. Left open: " + pictureOpen + "."},
		{"three alike but one lower", []bestVersion{full, low, full}, -1, nil, "Nothing is clearly the best. Left open: picture (1 and 3 are alike)."},
		{"three bit rates", []bestVersion{full, low, with(full, func(v *bestVersion) { v.rate = 30e6 })}, 2, nil, "Picked: picture of 3 (higher bit rate)."},
		{"both reasons", []bestVersion{hdr, full, with(hdr, func(v *bestVersion) { v.rate = 5e6 })}, 0, nil, "Picked: picture of 1 (HDR, higher bit rate)."},
		{"no bit rate of its own", []bestVersion{full, with(full, func(v *bestVersion) { v.rate = 0 })}, -1, nil, "Nothing is clearly the best. Left open: picture (the picture's own bit rate of 2 is not known)."},
		{"in a circle", []bestVersion{with(full, func(v *bestVersion) { v.rate = 30e6 }), with(full, func(v *bestVersion) { v.w = 1998 }), with(full, func(v *bestVersion) { v.w, v.rate = 2048, 10e6 })}, -1, nil, "Nothing is clearly the best. Left open: picture (none is ahead of all others)."},
		{"HDR or not is not known", []bestVersion{full, with(uhd, func(v *bestVersion) { v.hdr = "" })}, -1, nil, "Nothing is clearly the best. Left open: picture (the range of 2 is not known)."},
		{"the best is marked", []bestVersion{marked(uhd), full, low}, 1, nil, "Picked: picture of 2 (higher bit rate)."},
		{"one left", []bestVersion{marked(uhd), full}, 1, nil, "Picked: picture of 2 (the only one)."},

		{"lossless", []bestVersion{sound(english(false, 6)), sound(english(true, 6))}, -1, []trackID{{1, 0}}, "Picked: English sound of 2 (lossless). Left open: " + pictureOpen + "."},
		{"more channels", []bestVersion{sound(english(true, 6)), sound(english(true, 8))}, -1, []trackID{{1, 0}}, "Picked: English sound of 2 (more channels). Left open: " + pictureOpen + "."},
		{"lossless against channels", []bestVersion{sound(english(true, 2)), sound(english(false, 6))}, -1, nil,
			"Nothing is clearly the best. Left open: " + pictureOpen + "; English sound (1 has lossless sound, 2 has more channels)."},
		{"two alike in one", []bestVersion{sound(english(true, 6), english(true, 6)), sound(english(false, 6))}, -1, nil,
			"Nothing is clearly the best. Left open: " + pictureOpen + "; English sound (1 has more than one alike)."},
		{"each language", []bestVersion{sound(english(true, 6), bestSound{"French", false, 2, false}), sound(bestSound{"French", false, 6, false}, english(false, 6))}, -1, []trackID{{0, 0}, {1, 0}},
			"Picked: English sound of 1 (lossless); French sound of 2 (more channels). Left open: " + pictureOpen + "."},
		{"commentaries are left alone", []bestVersion{sound(english(false, 6), bestSound{"English", true, 8, true}), sound(bestSound{"French", true, 8, true})}, -1, []trackID{{0, 0}},
			"Picked: English sound of 1 (the only one). Left open: " + pictureOpen + "."},
		{"no language", []bestVersion{sound(bestSound{"", true, 8, false}), sound(bestSound{"", false, 2, false})}, -1, nil,
			"Nothing is clearly the best. Left open: " + pictureOpen + "; sound of 1 (language not given)."},
		{"channels are not known", []bestVersion{sound(english(true, 0)), sound(english(false, 6))}, -1, nil,
			"Nothing is clearly the best. Left open: " + pictureOpen + "; English sound (the number of channels of 1 is not known)."},
		{"the best sound is marked", []bestVersion{marked(sound(english(true, 8))), sound(english(false, 6)), low}, 1, []trackID{{1, 0}},
			"Picked: picture of 2 (higher bit rate); English sound of 2 (the only one)."},
	} {
		rows, board := bestCase(c.versions)
		p := pickBest(rows, false, board)
		if p.picture != c.picked || !slices.Equal(p.sounds, c.sounds) || p.line != c.line {
			t.Errorf("%s: %+v\nwant %d %v %q", c.name, p, c.picked, c.sounds, c.line)
		}

		// What is underlined never speaks against what is picked, whichever two are on screen.
		for _, sides := range [][2]int{{0, 1}, {0, len(rows) - 1}, {1, len(rows) - 1}} {
			markBest(rows, sides, board)
			for i, r := range rows {
				if p.picture >= 0 && i != p.picture && (r.best.size || r.best.hdr || r.best.rate) {
					t.Errorf("%s: the picture of %d is underlined, and that of %d picked", c.name, i+1, p.picture+1)
				}
				if r.marked && r.best != (best{}) {
					t.Errorf("%s: %d is marked, and underlined", c.name, i+1)
				}
				first := board.at(trackID{i, 0})
				if (r.best.lossless || r.best.channels) && slices.ContainsFunc(p.sounds, func(id trackID) bool {
					return id.release != i && board.tracks[board.at(id)].language == board.tracks[first].language
				}) {
					t.Errorf("%s: the sound of %d is underlined, and another one picked", c.name, i+1)
				}
			}
		}
	}
}

// What the person chose is never replaced, and nothing in its place is said to be open.
func TestPickBestLeavesChoices(t *testing.T) {
	l := []bestVersion{
		{w: 1280, h: 720, hdr: "SDR", codec: "H.264", rate: 1e6, sounds: []bestSound{{"English", false, 2, false}, {"French", false, 2, false}, {"English", false, 2, true}}},
		{w: 1920, h: 1080, hdr: "SDR", codec: "H.264", rate: 9e6, sounds: []bestSound{{"English", true, 6, false}, {"French", true, 6, false}}},
	}
	rows, board := bestCase(l)
	board.keep(trackID{0, 0})
	p := pickBest(rows, true, board)
	if p.picture >= 0 || !slices.Equal(p.sounds, []trackID{{1, 1}}) || p.line != "Picked: French sound of 2 (lossless)." {
		t.Errorf("%+v", p)
	}
	board.keep(p.sounds[0])
	if board.defaultTrack() != (trackID{0, 0}) {
		t.Errorf("the default is %v", board.defaultTrack())
	}
	if p := pickBest(rows, true, board); p.picture >= 0 || p.sounds != nil || p.line != "Nothing left to pick: the picture and the sound are chosen already." {
		t.Errorf("%+v", p)
	}

	// A kept commentary is no choice of the sound in its language, and the first good sound is the default.
	rows, board = bestCase(l)
	board.keep(trackID{0, 2})
	p = pickBest(rows, true, board)
	if !slices.Equal(p.sounds, []trackID{{1, 0}, {1, 1}}) {
		t.Errorf("%+v", p)
	}
	for _, id := range p.sounds {
		board.keep(id)
	}
	if board.defaultTrack() != (trackID{1, 0}) {
		t.Errorf("the default is %v", board.defaultTrack())
	}
}

func TestMarkBest(t *testing.T) {
	v := func(w, h int, codec string, rate int64) bestVersion {
		return bestVersion{w: w, h: h, hdr: "SDR", codec: codec, rate: rate, sounds: []bestSound{{"English", w > 1300, 6, false}}}
	}
	rows, board := bestCase([]bestVersion{v(1920, 804, "H.264", 5e6), v(1280, 720, "H.264", 9e6), v(1280, 720, "H.264", 4e6)})
	markBest(rows, [2]int{0, 1}, board)
	if rows[0].best != (best{size: true, lossless: true}) || rows[1].best != (best{}) || rows[2].best != (best{}) {
		t.Errorf("a higher bit rate at a lower resolution: %+v %+v %+v", rows[0].best, rows[1].best, rows[2].best)
	}
	markBest(rows, [2]int{1, 2}, board)
	if rows[1].best != (best{}) || rows[2].best != (best{}) {
		t.Errorf("the two on screen, with a better one: %+v %+v", rows[1].best, rows[2].best)
	}
	rows[0].marked = true
	markBest(rows, [2]int{0, 1}, board)
	if rows[0].best != (best{}) || rows[1].best != (best{}) {
		t.Errorf("with a marked one: %+v %+v", rows[0].best, rows[1].best)
	}
	markBest(rows, [2]int{1, 2}, board)
	if rows[1].best != (best{rate: true}) || rows[2].best != (best{}) {
		t.Errorf("the two on screen: %+v %+v", rows[1].best, rows[2].best)
	}
}

func TestTrackLanguage(t *testing.T) {
	for tag, want := range map[string]string{"eng": "English", "": "", "und": "", "UND": "", "mul": "", "zxx": "", "pt-BR": "pt-BR"} {
		if got := trackLanguage(tag); got != want {
			t.Errorf("%q: %q, want %q", tag, got, want)
		}
	}
}
