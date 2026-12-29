// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The cards of the versions in the panel (issue 152): what each says at a glance. Source,
// edition and group come from the file's name, as the file does not have them; all else is
// measured. What is not known is left out.

// tagKind is what a tag is about, which gives it its color.
type tagKind int

const (
	tagSource tagKind = iota
	tagEdition
	tagSize
	tagRange
	tagCodec
	tagSound
	tagObjects     // Dolby Atmos and DTS:X,
	tagObjectsSaid // also where only a name says so,
	tagSubtitles
	tagOther // What a track is for.
	tagState
	tagGroup // A name in capitals.
	tagRate  // These have only a line around them.
	tagPlain
)

type cardTag struct {
	kind tagKind
	text string
	less string    // Instead of text where the tags would need a second line; "" for text.
	of   string    // What it is about, where that is not text (tagabout.go).
	says []tagLine // What there is to say about it, where the table does not know.
	best []string  // The parts of the text in which it is better than every other version.
}

// measured is what a card says that was read from the file.
type measured struct {
	time, pictures   string // The running time, and the pictures after its last full second.
	count            string // All of the pictures, in words.
	size, hdr, codec string
	sizeSays         tagLine
	sound            string    // The first track, and how many more there are.
	soundParts       [2]string // The format and the channels of the first one.
	atmos, dtsX      bool      // Any of the tracks has it,
	said             string    // or only its title says so.
	rest             string    // In a line below the tags.
	fps, bits, disk  string    // The same apart: pictures per second, bit rate and size.
	stated           string    // The running time that the file states,
	exact            bool      // and that time is that of the picture track instead.
	seconds          float64

	// What tells whether it is the best one there (best.go).
	wide   float64 // pictureWidth.
	ranged bool    // It has HDR.
	rate   int64   // The bit rate of the picture alone, 0 if only that of the whole file is known.
}

func measure(s media.Source) (m measured) {
	if len(s.Video) == 0 {
		return m
	}
	v := s.Video[0]
	if long, ok := s.Container.Duration.Get(); ok && long > 0 {
		m.time = clock(long, max(long, 3600)) // All of them with hours, to compare them.
		m.stated, m.seconds = m.time, long
	}
	m.size, m.sizeSays, m.codec = pictureSize(v), sizeLine(v), codecName(v)
	m.hdr = kindNames[v.Color.Class.Kind]
	m.wide, m.rate, m.ranged = pictureWidth(v), v.BitRate.Value, m.hdr != "" && v.Color.Class.Kind != media.KindSDR
	if len(s.Audio) == 0 {
		m.sound = "No sound"
	} else {
		f := soundFormatOf(s.Audio[0])
		m.sound = f.card()
		m.soundParts = [2]string{f.short, f.channels}
		if more := len(s.Audio) - 1; more > 0 && m.sound != "" {
			m.sound += fmt.Sprintf(" +%d more", more)
		}
	}
	for _, a := range s.Audio {
		f := soundFormatOf(a)
		m.atmos, m.dtsX = m.atmos || f.objects == dolbyAtmos, m.dtsX || f.objects == dtsX
		m.said = cmp.Or(m.said, f.said)
	}
	var rest []string
	if m.fps = pictureRate(v); m.fps != "" {
		rest = append(rest, m.fps)
	}
	m.rest = strings.Join(append(rest, dataFacts(s)...), ", ")
	if bits, _ := s.BitRate(); bits > 0 {
		m.bits = fmt.Sprintf("%.1f Mb/s", float64(bits)/1e6)
	}
	if size, ok := s.Container.Size.Get(); ok {
		m.disk = sizeText(math.Ceil(float64(size)/1e5) * 1e5)
	}
	return m
}

// lasts sets the running time to that of the picture track.
func (m *measured) lasts(l pictureLength) {
	m.time, m.pictures = l.clock()
	m.exact = true
	if m.count = ""; l.Pictures > 0 {
		m.count = grouped(l.Pictures) + " pictures"
		if l.Rate > 0 {
			m.count += " at " + rateName(l.Rate) + " fps"
		}
	}
}

// grouped is n with its thousands apart.
func grouped(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// tags are those of a version, in the order in which they are shown.
func (r panelRow) tags() []cardTag {
	var out []cardTag
	for _, t := range []cardTag{
		{kind: tagSource, text: r.said.Source}, {kind: tagEdition, text: r.said.Edition},
		{kind: tagSize, text: r.is.size, says: []tagLine{r.is.sizeSays}, best: bestPart(r.best.size, r.is.size)},
		{kind: tagRange, text: r.is.hdr, best: bestPart(r.best.hdr, r.is.hdr)}, {kind: tagCodec, text: r.is.codec},
		{kind: tagSound, text: r.is.sound, best: append(bestPart(r.best.lossless, r.is.soundParts[0]), bestPart(r.best.channels, r.is.soundParts[1])...)}, r.objects(dolbyAtmos, r.is.atmos), r.objects(dtsX, r.is.dtsX),
		{kind: tagGroup, text: r.said.Group},
	} {
		if t.text != "" {
			out = append(out, t)
		}
	}
	return out
}

func bestPart(is bool, part string) []string {
	if !is || part == "" {
		return nil
	}
	return []string{part}
}

// objects is the tag for Dolby Atmos or DTS:X. Where only a name says so the tag looks
// different: the name may be wrong.
func (r panelRow) objects(what string, found bool) cardTag {
	switch {
	case found:
		return objectsTag(what)
	case r.is == (measured{}):
	case r.saidObjects == what:
		return objectsSaidTag(what, "The file name")
	case r.is.said == what:
		return objectsSaidTag(what, "The title of a sound track")
	}
	return cardTag{}
}

// nameRows gives the rows what goes by the names of their files.
func nameRows(rows []panelRow, paths []string) {
	for i, name := range shortNames(paths) {
		rows[i].name, rows[i].file, rows[i].said = name, filepath.Base(paths[i]), titles.ReadName(paths[i])
		rows[i].saidObjects = saidObjects(titles.NameSaysObjects(paths[i]))
	}
}

// tellApart has the rows show their names where the tags and the running time are the
// same as those of another one, or there are none yet.
func tellApart(rows []panelRow) {
	for i, r := range rows {
		rows[i].named = r.is == (measured{})
		for j := range rows {
			rows[i].named = rows[i].named || i != j && looksLike(r, rows[j])
		}
	}
}

// looksLike compares the running times of the picture tracks only once both are known. They come one
// after the other, and until then a name would go and come back, and move what is below it.
func looksLike(a, b panelRow) bool {
	if !a.is.exact || !b.is.exact {
		a.is.time, b.is.time = a.is.stated, b.is.stated
	}
	for _, m := range []*measured{&a.is, &b.is} {
		m.rest, m.pictures, m.count, m.stated, m.exact, m.bits, m.disk, m.seconds, m.rate = "", "", "", "", false, "", "", 0, 0
	}
	return a.said == b.said && a.is == b.is
}

// headingText is the title that is compared, "" if it is not known.
func headingText(title string, year int) string {
	if title != "" && year > 0 {
		return fmt.Sprintf("%s (%d)", title, year)
	}
	return title
}
