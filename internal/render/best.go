// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// Which version is clearly better (issue 206). "Pick the best" and what is underlined on the cards both go by
// this file, so they never say different things. One thing is better than another if it is ahead in a quality
// and behind in none. The bit rate counts only between pictures that are level in all else and have the same codec.

// keyPickBest is P.
const keyPickBest = 80

// clearly is by how much more something must be to count. A little cut off at the edges makes no picture smaller.
const clearly = 1.05

type quality struct{ name, ahead, has string }

var (
	pictureQualities = []quality{{"resolution", "higher resolution", "the higher resolution"}, {"range", "HDR", "HDR"}}
	soundQualities   = []quality{{"format", "lossless", "lossless sound"}, {"number of channels", "more channels", "more channels"}}
)

// contender is a picture or a sound track, with its qualities in the order of one of these lists.
type contender struct {
	version int       // Its number.
	has     []float64 // -1 for one that is not known.
	codec   string    // Of a picture only,
	rate    float64   // and so is its own bit rate, 0 if it is not known.
}

// by is the quality in which a is better than b, or len(a.has) for the bit rate. ok is false if a is not better.
func (a contender) by(b contender) (q int, ok bool) {
	q = -1
	for i := range a.has {
		switch {
		case a.has[i] < 0 || b.has[i] < 0 || b.has[i] > clearly*a.has[i]:
			return 0, false
		case q < 0 && a.has[i] > clearly*b.has[i]:
			q = i
		}
	}
	if q >= 0 {
		return q, true
	}
	return len(a.has), a.codec != "" && a.codec == b.codec && b.rate > 0 && a.rate > clearly*b.rate
}

// clearest is the one of l that is better than each of the others, and why, or -1 and why there is none.
func clearest(l []contender, names []quality) (win int, why string) {
	if len(l) == 1 {
		return 0, "the only one"
	}
	for i, q := range names {
		if at := slices.IndexFunc(l, func(c contender) bool { return c.has[i] < 0 }); at >= 0 {
			return -1, fmt.Sprintf("the %s of %d is not known", q.name, l[at].version)
		}
	}
	var top []contender // Those that no other is better than.
	for i, a := range l {
		var reasons []string
		all, beaten := true, false
		for j, b := range l {
			if i == j {
				continue
			}
			q, ok := a.by(b)
			all = all && ok
			if reason := append(aheads(names), "higher bit rate")[q]; ok && !slices.Contains(reasons, reason) {
				reasons = append(reasons, reason)
			}
			_, worse := b.by(a)
			beaten = beaten || worse
		}
		if all {
			return i, strings.Join(reasons, ", ")
		}
		if !beaten {
			top = append(top, a)
		}
	}
	if len(top) == 0 { // Small differences can go round in a circle.
		return -1, "none is ahead of all others"
	}
	var leads []string
	for i, q := range names {
		most := slices.MaxFunc(top, func(a, b contender) int { return cmp.Compare(a.has[i], b.has[i]) })
		if slices.ContainsFunc(top, func(c contender) bool { return most.has[i] > clearly*c.has[i] }) {
			leads = append(leads, fmt.Sprintf("%d has %s", most.version, q.has))
		}
	}
	if len(leads) > 0 {
		return -1, strings.Join(leads, ", ")
	}
	var versions []string
	for _, c := range top {
		if s := fmt.Sprint(c.version); !slices.Contains(versions, s) {
			versions = append(versions, s)
		}
	}
	who := joinAnd(versions)
	switch {
	case len(versions) == 1:
		return -1, who + " has more than one alike"
	case slices.ContainsFunc(top, func(c contender) bool { return c.codec != top[0].codec }):
		return -1, who + " have different codecs"
	}
	if at := slices.IndexFunc(top, func(c contender) bool { return c.codec != "" && c.rate <= 0 }); at >= 0 {
		return -1, fmt.Sprintf("the picture's own bit rate of %d is not known", top[at].version)
	}
	return -1, who + " are alike"
}

func aheads(names []quality) (out []string) {
	for _, q := range names {
		out = append(out, q.ahead)
	}
	return out
}

func joinAnd(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// pictureWidth is how wide a picture would be with nothing cut off at the top and bottom, or at the sides:
// 1920x804 and 1440x1080 have the resolution of 1920x1080. It is -1 if the size is not known.
func pictureWidth(v media.VideoStream) float64 {
	w, h := v.Width.Or(0), v.Height.Or(0)
	if w <= 0 || h <= 0 {
		return -1
	}
	return max(float64(w), float64(h)*16/9)
}

// yesNo is a quality that something has or not. ok is that this is known.
func yesNo(is, ok bool) float64 {
	switch {
	case !ok:
		return -1
	case is:
		return 1
	}
	return 0
}

// picture is that of a version. ok is false if there is none in the file.
func (r panelRow) picture() (c contender, ok bool) {
	return contender{r.number, []float64{r.is.wide, yesNo(r.is.ranged, r.is.hdr != "")}, r.is.codec, float64(r.is.rate)}, r.is != (measured{})
}

func (t soundTrack) contender(rows []panelRow) contender {
	channels := float64(t.channels)
	if t.channels <= 0 {
		channels = -1
	}
	return contender{version: rows[t.id.release].number, has: []float64{yesNo(t.format.lossless, t.format.short != ""), channels}}
}

// rivals are the sound tracks that are compared with each other: those in one language that can be played, without
// commentaries and without those of versions marked for deletion.
func rivals(rows []panelRow, board *soundBoard, language string) (out []soundTrack) {
	for _, t := range board.tracks {
		if t.language == language && t.broken == "" && !board.isCommentary(t) && !rows[t.id.release].marked {
			out = append(out, t)
		}
	}
	return out
}

// best is in what the card of a version says something better than every other one. Only clear wins count.
type best struct{ size, hdr, lossless, channels, rate bool }

// markBest sets that for the cards. The card has the first sound track, which is compared with those of the other
// versions in its language. The bit rate is compared only between the two files on screen,
// and not underlined where a third one is better.
func markBest(rows []panelRow, sides [2]int, board *soundBoard) {
	// ahead reports whether a is ahead of all others in quality q.
	ahead := func(a contender, others []contender, q int) bool {
		return len(others) > 0 && !slices.ContainsFunc(others, func(b contender) bool { return b.has[q] < 0 || a.has[q] <= clearly*b.has[q] })
	}
	for i := range rows {
		rows[i].best = best{}
		a, ok := rows[i].picture()
		if !ok || rows[i].marked {
			continue
		}
		b := &rows[i].best
		var others []contender
		for j, r := range rows {
			if c, ok := r.picture(); ok && j != i && !r.marked {
				others = append(others, c)
			}
		}
		b.size, b.hdr = ahead(a, others, 0), ahead(a, others, 1)
		if other := sides[0] + sides[1] - i; sides[0] != sides[1] && slices.Contains(sides[:], i) && !rows[other].marked {
			c, _ := rows[other].picture()
			q, ok := a.by(c)
			b.rate = ok && q == len(a.has) && !slices.ContainsFunc(others, func(c contender) bool { _, better := c.by(a); return better })
		}
		at := board.at(trackID{i, 0})
		if at < 0 || board.tracks[at].language == "" {
			continue
		}
		first, sounds := board.tracks[at], []contender(nil)
		l := rivals(rows, board, first.language)
		if !slices.ContainsFunc(l, func(t soundTrack) bool { return t.id == first.id }) {
			continue
		}
		for _, t := range l {
			if t.id.release != i {
				sounds = append(sounds, t.contender(rows))
			}
		}
		b.lossless, b.channels = ahead(first.contender(rows), sounds, 0), ahead(first.contender(rows), sounds, 1)
	}
}

// bestPick is what "Pick the best" would do.
type bestPick struct {
	picture int // The version, -1 for none.
	sounds  []trackID
	line    string // What is said of it.
}

// pickBest finds the picture and the sound of each language that are clearly the best, for all that the person has not chosen
// yet. chosen is that a picture is picked. A version marked for deletion is as if it was not there.
func pickBest(rows []panelRow, chosen bool, board *soundBoard) (p bestPick) {
	p.picture = -1
	var picked, open []string
	if !chosen {
		var l []contender
		var at []int
		for _, i := range inOrder(rows) {
			if c, ok := rows[i].picture(); ok && !rows[i].marked {
				l, at = append(l, c), append(at, i)
			}
		}
		if len(l) > 0 {
			if win, why := clearest(l, pictureQualities); win >= 0 {
				p.picture = at[win]
				picked = append(picked, fmt.Sprintf("picture of %d (%s)", l[win].version, why))
			} else {
				open = append(open, "picture ("+why+")")
			}
		}
	}
	var seen []string
	for _, t := range board.tracks {
		if slices.Contains(seen, t.language) {
			continue
		}
		l := rivals(rows, board, t.language)
		if len(l) == 0 {
			continue
		}
		seen = append(seen, t.language)
		if slices.ContainsFunc(board.kept, func(id trackID) bool {
			i := board.at(id)
			return i >= 0 && board.tracks[i].language == t.language && !board.isCommentary(board.tracks[i])
		}) {
			continue
		}
		if t.language == "" { // They can be in any language, so they are not compared.
			open = append(open, fmt.Sprintf("sound of %d (language not given)", rows[l[0].id.release].number))
			continue
		}
		var c []contender
		for _, t := range l {
			c = append(c, t.contender(rows))
		}
		if win, why := clearest(c, soundQualities); win >= 0 {
			p.sounds = append(p.sounds, l[win].id)
			picked = append(picked, fmt.Sprintf("%s sound of %d (%s)", t.language, c[win].version, why))
		} else {
			open = append(open, fmt.Sprintf("%s sound (%s)", t.language, why))
		}
	}
	rest := ""
	if len(open) > 0 {
		rest = " Left open: " + strings.Join(open, "; ") + "."
	}
	switch {
	case len(picked) > 0:
		p.line = "Picked: " + strings.Join(picked, "; ") + "." + rest
	case rest != "":
		p.line = "Nothing is clearly the best." + rest
	default:
		p.line = "Nothing left to pick: the picture and the sound are chosen already."
	}
	return p
}

// trackLanguage is the name of a track's language, or its tag where that has no name. "" is that it is not given,
// or that the tag stands for no language or for several.
func trackLanguage(tag string) string {
	if name, ok := settings.LanguageName(tag); ok {
		return name
	}
	switch strings.ToLower(strings.TrimSpace(tag)) {
	case "und", "mul", "mis", "zxx":
		return ""
	}
	return tag
}
