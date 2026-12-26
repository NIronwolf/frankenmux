// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"path/filepath"
	"regexp"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// Release is what the name of a file says about it that the file itself does not. What
// the name does not say is empty.
type Release struct {
	Source  string // Such as Blu-ray.
	Edition string // Such as Extended.
	Group   string // Who made it.
}

// words matches one of the alternatives in p as whole words. A gap is one of ` ._-`.
func words(p string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:` + strings.ReplaceAll(p, "~", `[ ._-]?`) + `)(?:$|[^\pL\pN])`)
}

type wording struct {
	is   *regexp.Regexp
	name string
}

// The first one that is in the name counts: a remux often says of what, too.
var sources = []wording{
	{words(`(?:bd|uhd|dvd)?remux`), "Remux"},
	{words(`blu~ray|bdrip|brrip`), "Blu-ray"},
	{words(`web~dl`), "WEB-DL"},
	{words(`web~rip`), "WEBRip"},
	{words(`web`), "WEB"},
	{words(`hdtv(?:rip)?`), "HDTV"},
	{words(`sdtv(?:rip)?`), "SDTV"},
	{words(`dvd(?:~rip|[59])?`), "DVD"},
}

// All that are in the name count.
var editions = []wording{
	{words(`director'?s~cut`), "Director's Cut"},
	{words(`final~cut`), "Final Cut"},
	{words(`theatrical`), "Theatrical"},
	{words(`extended`), "Extended"},
	{words(`unrated`), "Unrated"},
	{words(`uncut`), "Uncut"},
	{words(`special~edition`), "Special Edition"},
	{words(`ultimate~(?:cut|edition)`), "Ultimate"},
	{words(`collector'?s~edition`), "Collector's Edition"},
	{words(`anniversary~edition`), "Anniversary"},
	{words(`criterion`), "Criterion"},
	{words(`remaster(?:ed)?`), "Remastered"},
	{words(`imax`), "IMAX"},
	{words(`open~matte`), "Open Matte"},
}

var (
	saysEdition = regexp.MustCompile(`(?i)\{edition-([^{}]+)\}`)
	inBraces    = regexp.MustCompile(`\{[^{}]*\}`)
	numbered    = regexp.MustCompile(` \([0-9]{1,2}\)$`)                 // The name was taken where it was put.
	lastDash    = regexp.MustCompile(`[\pL\pN\])] ?-([\pL\pN_]{2,20})$`) // One space before it is a slip; one after it makes it a dash between words.
	allDigits   = regexp.MustCompile(`^[0-9]+$`)
	// notGroup is what can be after the last dash without being a group, as in WEB-DL.
	notGroup = regexp.MustCompile(`(?i)^(?:dl|ray|rip|hd|ma|hra|es|x|cut|edition|extended|theatrical|unrated|uncut|remastered|imax|proper|repack` +
		`|web|dvd|sdr|hdr|hdr10|hdr10plus|hlg|dv|dovi|atmos|truehd|dts|flac|opus|e?ac-?3|aac|ddp?|mp3|pcm|lpcm|mpeg-?[24]|vc-?1|26[45]|3d)$`)
)

// behindTitle is the name of a file without its ending, and what is behind the title in it.
func behindTitle(path string) (base, rest string) {
	path = cleanup.Original(path)
	base = numbered.ReplaceAllString(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), "")
	_, year, rest := titleYear(base)
	if year == 0 {
		_, rest = cutQuality(base)
	}
	return base, rest
}

var (
	atmos = words(`atmos`)
	dtsX  = words(`dts[ :-]?x`)
)

// SaysObjects reports whether words about a sound track have Dolby Atmos and DTS:X in them.
func SaysObjects(s string) (saysAtmos, saysDTSX bool) {
	return atmos.MatchString(s), dtsX.MatchString(s)
}

// NameSaysObjects does so for the name of a file, behind the title.
func NameSaysObjects(path string) (saysAtmos, saysDTSX bool) {
	_, rest := behindTitle(path)
	return SaysObjects(rest)
}

// ReadName reads the name of a file. It looks behind the title only, as a title can have
// any word in it, and guesses nothing.
func ReadName(path string) (r Release) {
	base, rest := behindTitle(path)
	if m := saysEdition.FindStringSubmatch(base); m != nil {
		r.Edition = clean(m[1])
	}
	rest = strings.TrimSpace(inBraces.ReplaceAllString(rest, " "))
	// A group is only where the name says something about the quality before it: anything
	// can be after a dash.
	if m := lastDash.FindStringSubmatchIndex(rest); m != nil {
		before, group := rest[:m[2]-1], rest[m[2]:m[3]]
		if saysQuality(before) && !quality.MatchString(group) && !notGroup.MatchString(group) && !allDigits.MatchString(group) {
			r.Group, rest = group, before
		}
	}
	for _, s := range sources {
		if s.is.MatchString(rest) {
			r.Source = s.name
			break
		}
	}
	if r.Edition == "" {
		var said []string
		for _, e := range editions {
			if e.is.MatchString(rest) {
				said = append(said, e.name)
			}
		}
		r.Edition = strings.Join(said, ", ")
	}
	return r
}

func saysQuality(s string) bool {
	for _, w := range strings.FieldsFunc(s, isGap) {
		if quality.MatchString(w) {
			return true
		}
	}
	for _, w := range sources {
		if w.is.MatchString(s) {
			return true
		}
	}
	return false
}

// Heading is the title and year of files that are compared: as the list has it for the
// first of them that is in it, else what their names agree on, else "".
func Heading(files []File) (title string, year int) {
	for _, f := range files {
		if n := f.name; n.title != "" && (title == "" || year == 0 && n.year != 0) {
			title, year = n.title, n.year
		}
	}
	if title != "" {
		return title, year
	}
	for _, f := range files {
		path := cmp.Or(f.As, f.Path)
		n := identify(Movies, filepath.Dir(path), path) // By the file's name alone.
		switch {
		case title == "" || year == 0 && n.year != 0 && normal(n.title) == normal(title):
			title, year = n.title, n.year
		case normal(n.title) != normal(title) || n.year != 0 && n.year != year:
			return "", 0
		}
	}
	return title, year
}
