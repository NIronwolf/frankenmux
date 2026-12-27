// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// View files: every version of a title with all there is to say about its file, and what can be
// done with it, over the list (imgui_viewfiles.go draws it).

// filesView is what it shows.
type filesView struct {
	id    int // 0 while it is not open. Each time it opens it is another.
	title titles.Title
	rows  []fileRow
}

// fileRow is one version.
type fileRow struct {
	titles.File
	name, folder string
	date         string
	care         fileCare
	marked       bool
	picked       bool
	kept         string // Why it cannot be marked: something is kept of it. "" if nothing is.
	last         bool   // It is the only one that is not marked.
	only         bool   // It is the only one of those in the main folder.
	read         bool   // What follows is known.
	broken       bool   // It could not be read.

	tags, sounds, subtitles []cardTag
}

// markOff is why the version cannot be marked for deletion, "" if it can or already is.
func (r fileRow) markOff() string {
	switch {
	case r.care.off != "":
		return r.care.off
	case r.marked:
		return ""
	case r.kept != "":
		return r.kept
	case r.last:
		return sentence(cleanup.ErrLast)
	case r.only:
		return sentence(cleanup.ErrMain)
	}
	return ""
}

// moveOff is why it cannot be moved into the main folder.
func (r fileRow) moveOff() string {
	switch {
	case r.care.main:
		return "It is in the main folder of its group already."
	case r.care.off != "":
		return r.care.off
	case !r.care.move:
		return "This group has no main folder."
	}
	return ""
}

// readFiles makes the rows. Those files that are not in known (a media.Source by fileID) are read, which
// waits for the disk; with read nil they are left as they are.
func readFiles(ctx context.Context, lib *titles.Library, t titles.Title, known *sync.Map, read func(titles.File) (media.Source, error)) (rows []fileRow) {
	files := t.Files()
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	places, kept, now := lib.Places(paths), lib.Chosen(files), lib.Moving()
	for i, f := range files {
		r := fileRow{File: f, name: baseName(f.Path), folder: filepath.Dir(f.Path), date: time.Unix(0, f.Time).Format(time.DateOnly),
			care: careOf(places[i], now), marked: cleanup.IsMarked(f.Path), kept: kept[i].Reason(), picked: kept[i].Picture && !kept[i].Unsettled.Picture}
		r.last = !r.marked && len(t.Versions) == 1
		was, ok := known.Load(fileID(f))
		s, _ := was.(media.Source)
		if !ok && read != nil && ctx.Err() == nil {
			var err error
			s, err = read(f)
			if ok = err == nil; ok {
				known.Store(fileID(f), s)
			} else {
				r.broken = true
			}
		}
		if ok {
			r.read = true
			r.tags, r.sounds, r.subtitles = fileTags(f, s, kept[i])
		} else {
			r.tags = panelRow{said: titles.ReadName(f.Path)}.tags()
		}
		rows = append(rows, r)
	}
	isMain := func(r fileRow) bool { return r.care.main && !r.marked }
	if at := slices.IndexFunc(rows, isMain); at >= 0 && !slices.ContainsFunc(rows[at+1:], isMain) {
		rows[at].only = true
	}
	return rows
}

// fileID changes when the file does.
func fileID(f titles.File) string {
	return fmt.Sprint(cleanup.Original(f.Path), "|", f.Size, "|", f.Time)
}

// fileTags are those of a version, and of each of its sound and subtitle tracks.
func fileTags(f titles.File, s media.Source, k titles.Keep) (tags, sounds, subtitles []cardTag) {
	row := panelRow{said: titles.ReadName(f.Path), is: measure(s), saidObjects: saidObjects(titles.NameSaysObjects(f.Path))}
	tags = row.tags()
	if n := len(tags); n > 0 && tags[n-1].kind == tagGroup { // It comes first here.
		tags = slices.Concat(tags[n-1:], tags[:n-1])
	}
	if len(s.Video) > 0 {
		if rate := pictureRate(s.Video[0]); rate != "" {
			tags = append(tags, cardTag{kind: tagPlain, text: rate, says: []tagLine{{rate, "pictures each second."}}})
		}
	}
	if data := dataFacts(s); len(data) > 0 {
		if bits, _ := s.BitRate(); bits > 0 {
			tags = append(tags, cardTag{kind: tagPlain, text: data[0], says: []tagLine{{data[0], "how much data the picture gets each second, or with \"total\" the whole file."}}})
		}
	}
	// one makes a single tag of those of a track, with what each part means.
	one := func(kind tagKind, language string, parts []cardTag, more ...string) cardTag {
		t := cardTag{kind: kind, text: language}
		for _, p := range parts {
			if p.kind != tagRate && p.text != subtitleText && p.text != subtitlePicture {
				t.text += " " + cmp.Or(p.of, p.text)
				t.says = append(t.says, p.about()...)
			}
		}
		t.text = strings.Join(strings.Fields(t.text), " ")
		for _, m := range more {
			if m != "" {
				t.text += ", " + m
			}
		}
		return t
	}
	word := func(is bool, s string) string {
		if is {
			return s
		}
		return ""
	}
	for i, a := range s.Audio {
		comment := a.Commentary.Value
		if said, ok := k.Commentary[i]; ok {
			comment = said
		}
		is := slices.ContainsFunc(k.Sounds, func(s titles.Sound) bool { return s.Index == i })
		sounds = append(sounds, one(tagSound, trackName(a.Language.Or(""), ""), soundFormatOf(a).tags(), word(comment, "commentary"), word(is, "kept")))
	}
	for i, u := range subtitleTracks(0, s) {
		is := slices.ContainsFunc(k.Subtitles, func(s titles.Subtitle) bool { return s.File == "" && s.Index == i })
		subtitles = append(subtitles, one(tagSubtitles, trackName(s.Subtitles[i].Language.Or(""), ""), u.sub.tags(), word(is, "kept")))
	}
	return tags, sounds, subtitles
}

// openFiles opens the page for a title.
func (b *browser) openFiles(t titles.Title) {
	b.forms++
	b.files = filesView{id: b.forms, title: t}
}

// filesKey does what a key or click asks for while it is open. It returns the title to open; what
// waits for the disk is for the caller.
func (b *browser) filesKey(key int, clicked string) (open *titles.Title) {
	f := &b.files
	switch key {
	case keyEnter, keyEnter2, keyFileRight:
		if b.right = ""; key == keyFileRight {
			b.right = clicked
		}
		t := f.title
		b.files = filesView{}
		return &t
	case keyFilesClose, keyEscape, keyView:
		b.files = filesView{}
	}
	return nil
}

// followFilesView keeps the title of the page as it is now. It is closed when that is gone.
func (b *browser) followFilesView() {
	if b.files.id == 0 {
		return
	}
	i := slices.IndexFunc(b.view.Titles, func(t titles.Title) bool { return t.Key == b.files.title.Key })
	if i < 0 {
		b.files = filesView{}
		return
	}
	b.files.title = b.view.Titles[i]
}

// row is that of a file, nil if it is not there.
func (f *filesView) row(path string) *fileRow {
	if i := slices.IndexFunc(f.rows, func(r fileRow) bool { return r.Path == path }); i >= 0 {
		return &f.rows[i]
	}
	return nil
}

// sameFiles reports whether nothing has changed about the files of a title.
func sameFiles(a, b titles.Title) bool {
	same := func(a, b titles.File) bool {
		return a.Path == b.Path && a.Size == b.Size && a.Time == b.Time && a.Facts == b.Facts && a.Number == b.Number
	}
	return a.Key == b.Key && slices.EqualFunc(a.Versions, b.Versions, same) && slices.EqualFunc(a.Marked, b.Marked, same)
}

// sidesFor is the pair to begin with so that a version is on the right: the first other one that is not marked is
// on the left. ok is false if there is no such version.
func sidesFor(paths []string, right string) (sides [2]int, ok bool) {
	at := slices.Index(paths, right)
	if at < 0 || len(paths) < 2 {
		return sides, false
	}
	left := slices.IndexFunc(paths, func(p string) bool { return p != right && !cleanup.IsMarked(p) })
	if left < 0 {
		left = (at + 1) % len(paths)
	}
	return [2]int{left, at}, true
}
