// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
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
	tagPicture // Size and codec.
	tagHDR
	tagSound
	tagGroup
)

type cardTag struct {
	kind tagKind
	text string
}

// measured is what a card says that was read from the file.
type measured struct {
	time             string
	size, hdr, codec string
	sound            string // The first track, and how many more there are.
	rest             string // In a line below the tags.
}

func measure(s media.Source) (m measured) {
	if len(s.Video) == 0 {
		return m
	}
	v := s.Video[0]
	if long, ok := s.Container.Duration.Get(); ok && long > 0 {
		m.time = clock(long, max(long, 3600)) // All of them with hours, to compare them.
	}
	m.size, m.codec = pictureSize(v), codecName(v)
	m.hdr = kindNames[v.Color.Class.Kind]
	if len(s.Audio) == 0 {
		m.sound = "No sound"
	} else {
		m.sound = strings.Join(soundFormat(s.Audio[0]), " ")
		if more := len(s.Audio) - 1; more > 0 && m.sound != "" {
			m.sound += fmt.Sprintf(" +%d more", more)
		}
	}
	var rest []string
	if rate := pictureRate(v); rate != "" {
		rest = append(rest, rate)
	}
	m.rest = strings.Join(append(rest, dataFacts(s)...), ", ")
	return m
}

// tags are those of a version, in the order in which they are shown.
func (r panelRow) tags() []cardTag {
	var out []cardTag
	for _, t := range []cardTag{
		{tagSource, r.said.Source}, {tagEdition, r.said.Edition},
		{tagPicture, r.is.size}, {tagHDR, r.is.hdr}, {tagPicture, r.is.codec}, {tagSound, r.is.sound},
		{tagGroup, r.said.Group},
	} {
		if t.text != "" {
			out = append(out, t)
		}
	}
	return out
}

// nameRows gives the rows what goes by the names of their files.
func nameRows(rows []panelRow, paths []string) {
	for i, name := range shortNames(paths) {
		rows[i].name, rows[i].file, rows[i].said = name, filepath.Base(paths[i]), titles.ReadName(paths[i])
	}
}

// tellApart has the rows show their names where the tags and the running time are the
// same as those of another one, or there are none yet.
func tellApart(rows []panelRow) {
	type look struct {
		said titles.Release
		is   measured
	}
	of := func(r panelRow) look {
		r.is.rest = ""
		return look{r.said, r.is}
	}
	count := map[look]int{}
	for _, r := range rows {
		count[of(r)]++
	}
	for i, r := range rows {
		rows[i].named = r.is == (measured{}) || count[of(r)] > 1
	}
}

// headingText is the title that is compared, "" if it is not known.
func headingText(title string, year int) string {
	if title != "" && year > 0 {
		return fmt.Sprintf("%s (%d)", title, year)
	}
	return title
}
