// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// What the side of the list says about the selected title: what is chosen of it so far. That takes
// a moment, and the picture longer, so it is done in the background for the title that is
// selected at last.

// aside is that.
type aside struct {
	key   string // Of the title.
	frame filmFrame
	about int64 // The size of what is chosen, about. 0 if it is not known.
}

// any reports whether anything is chosen.
func (a aside) any() bool {
	return a.frame.picture > 0 || len(a.frame.sounds) > 0 || len(a.frame.subtitles) > 0
}

func (a aside) text() string {
	switch {
	case !a.any():
		return "Nothing chosen yet"
	case a.about > 0:
		return "Chosen so far, " + aboutText(spaceText(a.about))
	}
	return "Chosen so far"
}

func shortLanguage(tag string) string {
	code, ok := settings.LanguageShort(tag)
	if !ok {
		return ""
	}
	return strings.ToUpper(code)
}

// asideOf is what is kept of the versions of t. outside is the language of a subtitle track in a
// separate file.
func asideOf(key string, files []titles.File, kept []titles.Keep, outside func(video int, s titles.Subtitle) string) aside {
	type track struct {
		filmTrack
		later int // The default one is the first, and commentaries are the last.
	}
	a := aside{key: key}
	var sounds, subtitles []track
	var bytes float64
	whole := true
	for i, f := range files {
		k := kept[i]
		var of [2][]titles.Track // The subtitle and the sound tracks of the file.
		if f.Facts != nil {
			for _, t := range f.Facts.Tracks {
				at := 0
				if t.Sound {
					at = 1
				}
				of[at] = append(of[at], t)
			}
		}
		if k.Picture && !k.Unsettled.Picture {
			a.frame.picture = f.Number
			n, ok := pictureBytes(f, of[1])
			bytes, whole = bytes+n, whole && ok
		}
		for _, s := range k.Sounds {
			t := track{filmTrack: filmTrack{number: f.Number}, later: 1}
			comment := false
			if s.Index < len(of[1]) {
				is := of[1][s.Index]
				t.code, t.channels, comment = shortLanguage(is.Language), is.Channels, is.Type == "commentary"
				bytes, whole = bytes+float64(is.Rate)/8*f.Facts.Seconds, whole && is.Rate > 0
			}
			if said, ok := k.Commentary[s.Index]; ok {
				comment = said
			}
			switch {
			case comment:
				t.later = 2
			case s.Default && !k.Unsettled.Sound:
				t.later = 0
			}
			sounds = append(sounds, t)
		}
		for _, s := range k.Subtitles {
			t := track{filmTrack: filmTrack{number: f.Number}, later: 1}
			if s.File != "" {
				t.code = shortLanguage(outside(i, s))
			} else if s.Index < len(of[0]) {
				t.code = shortLanguage(of[0][s.Index].Language)
			}
			if s.Default && !k.Unsettled.Subtitle {
				t.later = 0
			}
			subtitles = append(subtitles, t)
		}
	}
	in := func(tracks []track) (out []filmTrack) {
		slices.SortStableFunc(tracks, func(a, b track) int { return cmp.Compare(a.later, b.later) })
		for _, t := range tracks {
			out = append(out, t.filmTrack)
		}
		return out
	}
	a.frame.sounds, a.frame.subtitles = in(sounds), in(subtitles)
	if a.frame.picture > 0 && whole {
		a.about = int64(bytes)
	}
	return a
}

// pictureBytes is how large the picture of a file is: all of it without its sound.
func pictureBytes(f titles.File, sounds []titles.Track) (float64, bool) {
	if f.Facts == nil {
		return 0, false
	}
	if f.Facts.VideoRate > 0 && f.Facts.Seconds > 0 {
		return min(float64(f.Size), float64(f.Facts.VideoRate)/8*f.Facts.Seconds), true
	}
	n := float64(f.Size)
	for _, s := range sounds {
		n -= float64(s.Rate) / 8 * f.Facts.Seconds
	}
	return max(0, n), true
}

// asides finds that out. Only the last title that was asked for counts.
type asides struct {
	lib   *titles.Library
	found chan aside

	jobs sync.WaitGroup
	stop context.CancelFunc

	mu     sync.Mutex
	stills map[string]*still // By file; nil for one that has none.
	order  []string
}

// mostStills are kept in memory, about one megabyte each. stillWait is how long a title has to be selected
// before its picture is read, so that going through the list reads nothing.
const (
	mostStills = 40
	stillWait  = 200 * time.Millisecond
)

func newAsides(lib *titles.Library) *asides {
	return &asides{lib: lib, found: make(chan aside), stop: func() {}, stills: map[string]*still{}}
}

// end waits until nothing runs.
func (a *asides) end() {
	a.stop()
	a.jobs.Wait()
}

func (a *asides) ask(t titles.Title) {
	a.stop()
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	a.jobs.Go(func() {
		send := func(s aside) bool {
			select {
			case a.found <- s:
				return true
			case <-ctx.Done():
				return false
			}
		}
		files := t.Files()
		kept := a.lib.Chosen(files)
		for i, f := range files {
			kept[i] = followFiles(f.Path, kept[i])
		}
		s := asideOf(t.Key, files, kept, func(i int, u titles.Subtitle) string {
			for _, f := range keptFiles(files[i].Path, titles.Keep{Subtitles: []titles.Subtitle{u}}) {
				if f.Path == u.File && f.Index == u.Index {
					return f.Language
				}
			}
			return ""
		})
		at := slices.IndexFunc(files, func(f titles.File) bool { return f.Number == s.frame.picture })
		if at < 0 {
			send(s)
			return
		}
		f := files[at]
		id := fmt.Sprint(f.Path, "|", f.Size, "|", f.Time)
		picture, known := a.still(id)
		s.frame.still = picture
		if !send(s) || known {
			return
		}
		select {
		case <-time.After(stillWait):
		case <-ctx.Done():
			return
		}
		source, err := a.lib.Probe(ctx, f.Path)
		if err == nil {
			picture, err = readStill(ctx, f.Path, source)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			picture = nil // The frame has none then.
		}
		a.keep(id, picture)
		s.frame.still = picture
		send(s)
	})
}

func (a *asides) still(id string) (s *still, known bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, known = a.stills[id]
	return s, known
}

func (a *asides) keep(id string, s *still) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.stills[id]; !ok {
		a.order = append(a.order, id)
	}
	a.stills[id] = s
	for len(a.order) > mostStills {
		delete(a.stills, a.order[0])
		a.order = a.order[1:]
	}
}

// sourcesText is where the versions of a title are from, each once. UHD is said with it.
func sourcesText(files []titles.File) string {
	var out []string
	for _, f := range files {
		s := titles.ReadName(f.Path).Source
		if f.Facts != nil && f.Facts.Width > 3648 && f.Facts.Width <= 3840 {
			s = strings.TrimSpace("UHD " + s)
		}
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return strings.Join(out, ", ")
}

// versionFacts is a version in a few words: its source, size and range.
func versionFacts(f titles.File) string {
	var out []string
	if s := titles.ReadName(f.Path).Source; s != "" {
		out = append(out, s)
	}
	if f.Facts != nil && f.Facts.Width > 0 {
		out = append(out, fmt.Sprintf("%dx%d", f.Facts.Width, f.Facts.Height))
		if k := media.Kind(f.Facts.Range); (media.Classification{Kind: k}).HDR() {
			out = append(out, kindNames[k])
		}
	}
	return strings.Join(out, ", ")
}
