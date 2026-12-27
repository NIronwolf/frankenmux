// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"fmt"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// What the panel says of the final file so far: its film frame and about how large it gets.

// filmOf is the frame of what is chosen. still is that of the picked picture.
func filmOf(rows []panelRow, picked int, picture *still, board, subs *soundBoard) (f filmFrame) {
	if picked >= 0 {
		f.picture, f.still = rows[picked].number, picture
	}
	tracks := func(b *soundBoard) (out []filmTrack) {
		for _, id := range b.kept {
			t := filmTrack{number: rows[id.release].number}
			if i := b.at(id); i >= 0 {
				t.code, t.channels = b.tracks[i].code, b.tracks[i].channels
			}
			out = append(out, t)
		}
		return out
	}
	f.sounds, f.subtitles = tracks(board), tracks(subs)
	return f
}

// aboutSize is about how large the final file gets, "" without a picture: the picked file without its
// other sound tracks, and those that come in. The plan of the final file has it more exactly.
func aboutSize(rows []panelRow, picked int, board *soundBoard) string {
	if picked < 0 || rows[picked].size == 0 {
		return ""
	}
	bytes := float64(rows[picked].size)
	kept := map[trackID]bool{}
	for _, id := range board.kept {
		kept[id] = true
	}
	for _, t := range board.tracks {
		size := t.bits / 8 * rows[t.id.release].is.seconds
		switch {
		case t.id.release == picked && !kept[t.id]:
			bytes -= size
		case t.id.release != picked && kept[t.id]:
			bytes += size
		}
	}
	return firstUpper(aboutText(sizeText(max(bytes, float64(rows[picked].size)/10))))
}

func sizeText(bytes float64) string {
	if bytes >= 1e9 {
		return fmt.Sprintf("%.1f GB", bytes/1e9)
	}
	if bytes < 1e6 {
		return tinySize
	}
	return fmt.Sprintf("%.0f MB", bytes/1e6)
}

// languageLetters is a language for the film frame, "" if it is not known.
func languageLetters(tag string) string {
	code, _ := settings.LanguageShort(tag)
	return strings.ToUpper(code)
}

// best is what a version has that is better than in every other one. Only clear wins count: more
// is not always better, but these are.
type best struct{ size, hdr, lossless, channels, rate bool }

// markBest sets that for the cards. The bit rate says something only between the two files that are
// compared, and only if they are compressed the same way.
func markBest(rows []panelRow, sides [2]int) {
	for i := range rows {
		a := rows[i].is
		b := best{size: a.pixels > 0, hdr: a.ranged, lossless: a.lossless, channels: a.channels > 0}
		others := 0
		for j, r := range rows {
			if j == i || r.is == (measured{}) {
				continue
			}
			others++
			// A little cut off at the edges makes no picture smaller.
			b.size = b.size && float64(a.pixels) > 1.1*float64(r.is.pixels)
			b.hdr, b.lossless, b.channels = b.hdr && !r.is.ranged, b.lossless && !r.is.lossless, b.channels && a.channels > r.is.channels
		}
		if other := sides[0] + sides[1] - i; sides[0] != sides[1] && (i == sides[0] || i == sides[1]) {
			b.rate = a.codec != "" && a.codec == rows[other].is.codec && rows[i].rate > rows[other].rate && rows[other].rate > 0
		}
		if others == 0 {
			b = best{}
		}
		rows[i].best = b
	}
}

// trackSaid says in the help line which track is heard or shown, and over which picture.
func trackSaid(rows []panelRow, shown, picked int, sound, subtitles *soundBoard, subbing bool) string {
	b, verb := sound, "You hear"
	if subbing {
		b, verb = subtitles, "You see"
	}
	i := b.at(b.now)
	if i < 0 {
		return ""
	}
	t := b.tracks[i]
	s := fmt.Sprintf("%s %s of version %d", verb, t.name, rows[t.id.release].number)
	if kind := cmp.Or(t.format.card(), t.sub.short); kind != "" {
		s += ", " + kind
	}
	s += fmt.Sprintf(". The picture is that of version %d", rows[shown].number)
	if shown == picked {
		s += ", the picked one"
	}
	return s + "."
}
