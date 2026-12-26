// SPDX-License-Identifier: GPL-3.0-or-later

// Package subfiles finds the subtitles that lie as files of their own next to a video, and
// reads from their names what they are. It only looks at names, and into the small index of
// VobSub files for the languages in it.
package subfiles

import (
	"bufio"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/opening"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// Track is one subtitle track of a separate file.
type Track struct {
	Path     string
	Index    int    // Which one in the file, from 0. Only a VobSub index has several.
	Format   string // The ending of the file in small letters, without the dot.
	Language string // As the name or the index has it, "" if neither does.
	Title    string // What else the name says.
	Forced   bool
	SDH      bool // For the hearing impaired.
}

var formats = []string{".srt", ".ass", ".ssa", ".vtt", ".sup", ".idx", ".sub"}

// Beside finds those of a video: they are in its folder and their names begin with its name.
// Where that is so for several videos the longest name has it, so that the extended
// version's file is not taken for one of the other.
func Beside(video string) []Track {
	dir, base := filepath.Dir(video), stem(cleanup.Original(filepath.Base(video)))
	entries, _ := os.ReadDir(dir) // Sorted. What could be read of it is used.
	var videos, names []string
	for _, e := range entries {
		name := e.Name()
		switch ext := strings.ToLower(filepath.Ext(cleanup.Original(name))); {
		case e.IsDir() || strings.HasPrefix(name, "."):
		case slices.Contains(opening.Extensions, ext):
			videos = append(videos, stem(cleanup.Original(name)))
		case slices.Contains(formats, ext):
			names = append(names, name)
		}
	}
	var out []Track
	for _, name := range names {
		rest, ok := after(stem(name), base)
		if !ok || slices.ContainsFunc(videos, func(v string) bool {
			_, its := after(stem(name), v)
			return its && len(v) > len(base)
		}) {
			continue
		}
		if strings.EqualFold(filepath.Ext(name), ".sub") && slices.ContainsFunc(names, func(n string) bool {
			return strings.EqualFold(n, stem(name)+".idx")
		}) {
			continue // The pictures that belong to the index.
		}
		out = append(out, read(filepath.Join(dir, name), rest)...)
	}
	return out
}

// Read is the tracks of a file that was next to the video once, before that got another
// folder or name.
func Read(path, video string) []Track {
	if s, err := os.Stat(path); err != nil || !s.Mode().IsRegular() {
		return nil
	}
	name := stem(filepath.Base(path))
	rest, ok := after(name, stem(cleanup.Original(filepath.Base(video))))
	if !ok {
		rest = filepath.Ext(name)
	}
	return read(path, rest)
}

func stem(name string) string { return strings.TrimSuffix(name, filepath.Ext(name)) }

// after is what follows base in name, if that begins with it as a whole.
func after(name, base string) (string, bool) {
	if len(name) < len(base) || !strings.EqualFold(name[:len(base)], base) {
		return "", false
	}
	rest := name[len(base):]
	r, _ := utf8.DecodeRuneInString(rest)
	return rest, rest == "" || !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func read(path, suffix string) []Track {
	t := Track{Path: path, Format: strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")}
	t.name(suffix)
	if t.Format != "idx" {
		return []Track{t}
	}
	var out []Track
	for i, language := range indexed(path) {
		one := t
		one.Index, one.Language = i, cmp.Or(language, t.Language)
		out = append(out, one)
	}
	return out
}

// name reads what is in a file's name behind that of the video.
func (t *Track) name(suffix string) {
	var title []string
	for _, word := range strings.FieldsFunc(suffix, func(r rune) bool { return strings.ContainsRune(" ._[](){}", r) }) {
		low := strings.Trim(strings.ToLower(word), "-")
		tag, _, _ := strings.Cut(low, "-") // Such as pt-BR.
		_, language := settings.LanguageName(tag)
		switch {
		case low == "" || low == "default":
		case low == "forced":
			t.Forced = true
		case low == "sdh" || low == "cc" || low == "hi" && t.Language != "": // Alone it is Hindi.
			t.SDH = true
		case language && t.Language == "":
			t.Language = tag
			if tag != low {
				title = append(title, strings.Trim(word, "-"))
			}
		default:
			title = append(title, strings.Trim(word, "-"))
		}
	}
	t.Title = strings.Join(title, " ")
}

// indexed is the languages of the tracks in a VobSub index, "" for one without. A track
// without a picture does not count, as it does not for ffmpeg.
func indexed(path string) (out []string) {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	language, open := "", true
	for s := bufio.NewScanner(f); s.Scan(); {
		line := strings.TrimSpace(s.Text())
		if id, ok := strings.CutPrefix(line, "id:"); ok {
			id, _, _ = strings.Cut(id, ",")
			if language, open = strings.TrimSpace(id), true; language == "--" {
				language = ""
			}
		} else if strings.HasPrefix(line, "timestamp:") && open {
			out, open = append(out, language), false
		}
	}
	return out
}
