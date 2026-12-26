// SPDX-License-Identifier: GPL-3.0-or-later

// Package titles finds the titles in the person's folders that there is more than one
// version of (issue 122): films, or encodes of the person's own video. It walks the
// folders, matches the files by name, reads what is in the versions, and says which
// titles are easy ones. It chooses nothing and has no UI imports. It changes media
// files only through package cleanup, when the person asks for it.
package titles

import (
	"cmp"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// Kind is how the files of a folder are matched.
type Kind string

const (
	Movies  Kind = "movies"  // By IMDb ID, else by title and year.
	Generic Kind = "generic" // By name.
)

// name is what a path says about the title in it.
type name struct {
	id    string // IMDb, or "".
	title string
	year  int
	key   string // The same for every file with this title and year, or this name.
}

var (
	imdbID    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(tt[0-9]{7,9})(?:[^0-9]|$)`)
	yearInRow = regexp.MustCompile(`[(\[]((?:19|20)[0-9]{2})[)\]]`)
	yearAlone = regexp.MustCompile(`^(?:19|20)[0-9]{2}$`)
	// quality is where a version's name stops being the title: resolution, source, codec,
	// or how it was encoded, such as crf18 and 4000k.
	quality = regexp.MustCompile(`(?i)^(?:(?:480|576|720|1080|2160|4320)[pi]|[0-9]{3,4}x[0-9]{3,4}|[48]k|uhd|blu-?ray|bdrip|brrip|webrip|webdl|hdtv|dvdrip|remux` +
		`|[xh]26[45]|hevc|av1|vp9|xvid|divx|avc|prores|(?:crf|cq|qp)[0-9]*|[0-9]{3,6}k(?:bps|bit)?|[0-9]+m(?:bps|bit)|cbr|vbr|[12]pass|(?:8|10|12)bit)$`)
	article = regexp.MustCompile(`(?i)^(.*), (the|a|an)$`)
	leading = regexp.MustCompile(`^(?:the|a|an) `)
)

// extras are folders that media servers keep apart from the title, and disc structures,
// whose files are no versions of their own.
var extras = []string{"behind the scenes", "deleted scenes", "extras", "featurette", "featurettes", "interviews",
	"other", "sample", "samples", "scenes", "shorts", "trailer", "trailers", "bdmv", "video_ts"}

var extraFile = regexp.MustCompile(`(?i)(?:^|[-._ ])(?:sample|trailer|featurette|deleted|behindthescenes|interview)$`)

func isExtra(dir string) bool { return slices.Contains(extras, strings.ToLower(dir)) }

// identify matches a file by its name, and where that says too little by the folders it
// is in, up to root.
func identify(kind Kind, root, path string) name {
	path = cleanup.Original(path)
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if kind != Movies {
		t, _ := cutQuality(base)
		return name{title: t, key: "name:" + normal(t)}
	}
	var n name
	at := base
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if m := imdbID.FindStringSubmatch(at); m != nil && n.id == "" {
			n.id = strings.ToLower(m[1])
		}
		if n.year == 0 {
			if t, y, _ := titleYear(at); y > 0 {
				n.title, n.year = t, y
			}
		}
		if n.id != "" && n.year > 0 || len(dir) <= len(root) || dir == filepath.Dir(dir) {
			break
		}
		at = filepath.Base(dir)
	}
	if n.year == 0 {
		n.title, _ = cutQuality(base)
	}
	n.key = normal(n.title) + "|" + strconv.Itoa(n.year)
	return n
}

// identify matches a file of a folder.
func (f File) identify(in Folder) name {
	return identify(in.Kind, in.Path, cmp.Or(f.As, f.Path))
}

func isGap(r rune) bool { return strings.ContainsRune(" ._-()[]{}", r) }

// titleYear splits "Title (1999) ..." or "Title.1999.1080p...". The last year counts:
// some titles are one themselves. The year is 0 if there is none. rest is what comes after it.
func titleYear(s string) (title string, year int, rest string) {
	for _, m := range yearInRow.FindAllStringSubmatchIndex(s, -1) {
		if t := clean(s[:m[0]]); t != "" {
			y, _ := strconv.Atoi(s[m[2]:m[3]])
			return t, y, s[m[1]:]
		}
	}
	for at := 0; at < len(s); {
		end := strings.IndexFunc(s[at:], isGap)
		if end < 0 {
			end = len(s) - at
		}
		if word := s[at : at+end]; yearAlone.MatchString(word) {
			if t := clean(s[:at]); t != "" {
				title = t
				year, _ = strconv.Atoi(word)
				rest = s[at+end:]
			}
		}
		at += end + 1
	}
	return title, year, rest
}

// cutQuality is the name up to the first word about the version's quality, and the rest.
func cutQuality(s string) (title, rest string) {
	for at := 0; at < len(s); {
		end := strings.IndexFunc(s[at:], isGap)
		if end < 0 {
			end = len(s) - at
		}
		if at > 0 && quality.MatchString(s[at:at+end]) {
			if t := clean(s[:at]); t != "" {
				return t, s[at:]
			}
		}
		at += end + 1
	}
	return clean(s), ""
}

// clean makes a title readable: dots and underscores are spaces in many names.
func clean(s string) string {
	if !strings.Contains(strings.TrimSpace(s), " ") {
		s = strings.ReplaceAll(s, ".", " ")
	}
	s = strings.ReplaceAll(s, "_", " ")
	return strings.Trim(strings.Join(strings.Fields(s), " "), " -([{")
}

// normal is a title for comparing: no case, no punctuation, no article in front.
func normal(title string) string {
	s := strings.ToLower(title)
	if m := article.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	s = strings.ReplaceAll(leading.ReplaceAllString(s, ""), "&", " and ")
	only := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return r
		}
		return -1
	}, s)
	if only == "" {
		return s
	}
	return only
}
