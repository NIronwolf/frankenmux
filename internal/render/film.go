// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"math/rand/v2"
)

// The small film frame: what is chosen for the final file of a title, as a frame of 70 mm film. The
// picture is where it is on the film, the sound tracks are beside it, and the subtitles below it. It
// is wide by 700 units, and its height goes by the rows of subtitles only, so the picture never moves.
// docs/look.md has the rest; imgui_film.go draws it.

// filmFrame is what is in one.
type filmFrame struct {
	picture           int    // The version the picture is of, 0 for none.
	still             *still // Of that picture; nil until it is read.
	sounds, subtitles []filmTrack
}

// filmTrack is a track that is kept.
type filmTrack struct {
	number   int    // The version it is of.
	code     string // Its language in two letters, "" if that is not known.
	channels int    // Of a sound track.
}

const (
	filmWide                       = 700
	filmRoom                       = 297 // The height at most.
	filmTop, filmGap               = 6, 4
	filmSoundX, filmSoundWide      = 60, 196
	filmPictureX, filmPictureWide  = 264, 376
	filmPictureHigh                = 157
	filmCell                       = 38 // The height of a subtitle.
	filmPerRow                     = 5
	filmMostSounds, filmMostSubs   = 10, 15
	filmHoleLeft, filmHoleRight    = 30, 670
	filmHoleWide, filmHoleHigh     = 28, 18.5
	filmHoleEvery, filmHolesAtBest = 47.4, 4
)

// filmPart is the place of a track in the frame. The last one can say only how many more there are.
type filmPart struct {
	x, y, wide, high float32
	track            filmTrack
	more             int
}

// cut is how many of n tracks are shown, and how many the last place counts.
func filmCut(n, most int) (shown, more int) {
	if n <= most {
		return n, 0
	}
	return most - 1, n - most + 1
}

func filmRows(n int) int { return max(1, (n+filmPerRow-1)/filmPerRow) }

// high is the height of the frame, by filmWide.
func (f filmFrame) high() float32 {
	return 2*filmTop + filmPictureHigh + float32(filmRows(min(len(f.subtitles), filmMostSubs)))*(filmCell+filmGap)
}

// parts is where the tracks are.
func (f filmFrame) parts() (sounds, subtitles []filmPart) {
	place := func(tracks []filmTrack, most int, at func(i, n int) filmPart) (out []filmPart) {
		shown, more := filmCut(len(tracks), most)
		n := shown
		if more > 0 {
			n++
		}
		for i := range n {
			p := at(i, n)
			if i < shown {
				p.track = tracks[i]
			} else {
				p.more = more
			}
			out = append(out, p)
		}
		return out
	}
	inside := f.high() - 2*filmTop
	sounds = place(f.sounds, filmMostSounds, func(i, n int) filmPart {
		wide := float32(filmSoundWide-(filmPerRow-1)*filmGap) / filmPerRow
		switch {
		case n < 3:
			wide = 60
		case n == 3:
			wide += 20
		case n == 4:
			wide += 8
		}
		rows := filmRows(n)
		high := (inside - float32(rows-1)*filmGap) / float32(rows)
		return filmPart{x: filmSoundX + float32(i%filmPerRow)*(wide+filmGap), y: filmTop + float32(i/filmPerRow)*(high+filmGap), wide: wide, high: high}
	})
	subtitles = place(f.subtitles, filmMostSubs, func(i, n int) filmPart {
		across := min(n, filmPerRow)
		wide := float32(filmPictureWide-(across-1)*filmGap) / float32(across)
		return filmPart{x: filmPictureX + float32(i%filmPerRow)*(wide+filmGap), y: filmTop + filmPictureHigh + filmGap + float32(i/filmPerRow)*(filmCell+filmGap), wide: wide, high: filmCell}
	})
	return sounds, subtitles
}

// blocks is what a sound track with more than two channels looks like on the film: rows of data, of
// which each place is there or not. The same track always looks the same.
func filmBlocks(seed uint64, rows int) [][6]bool {
	r, out := rand.New(rand.NewPCG(seed, 7)), make([][6]bool, rows)
	for i := range out {
		for k := range out[i] {
			out[i][k] = r.Float32() > .5
		}
	}
	return out
}

// wave is how wide the sound of one channel is on the film, against its room, from the top down.
func filmWave(seed uint64, channel, points int) []float32 { return filmWaves(seed, channel, points, 1) }

// filmWaves is that so many times one after another. The last point is as the first.
func filmWaves(seed uint64, channel, points, times int) []float32 {
	r, out := rand.New(rand.NewPCG(seed, 11+uint64(channel))), make([]float32, points)
	for i := range out {
		u := float64(i) / float64(max(1, points-1)) * float64(times) * 2 * math.Pi
		out[i] = float32(.18 + .82*math.Abs(math.Sin(2*u+float64(channel)*.35)*math.Sin(u+1))*(.45+.55*r.Float64()))
	}
	if times > 1 {
		out[points-1] = out[0]
	}
	return out
}
