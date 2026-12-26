// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"fmt"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// Facts are the few things about a file's content that the easy rules look at.
type Facts struct {
	Width     int     `json:"w,omitempty"`
	Height    int     `json:"h,omitempty"`
	VideoRate int64   `json:"vr,omitempty"` // Bits per second; 0 if the file does not say.
	Rate      int64   `json:"r,omitempty"`  // Of the whole file.
	Tracks    []Track `json:"t,omitempty"`
}

// Track is a sound or subtitle track, as far as one can stand for another.
type Track struct {
	Sound    bool   `json:"s,omitempty"`
	Language string `json:"l,omitempty"` // "" if the file does not say.
	Type     string `json:"y,omitempty"` // Such as commentary; "" for the ordinary one.
	Channels int    `json:"c,omitempty"`
}

func newFacts(s media.Source) *Facts {
	f := &Facts{Rate: s.Container.BitRate.Or(0)}
	if len(s.Video) > 0 {
		v := s.Video[0]
		f.Width, f.Height = v.Width.Or(0), v.Height.Or(0)
		f.VideoRate, _ = v.BitRate.Get()
	}
	language := func(tag media.Opt[string]) string {
		code, ok := settings.LanguageCode(tag.Or(""))
		if !ok {
			return ""
		}
		return code
	}
	is := func(f media.Fact[bool]) bool { return f.Known() && f.Value }
	for _, a := range s.Audio {
		t := Track{Sound: true, Language: language(a.Language), Channels: a.Channels.Or(0)}
		switch {
		case is(a.Commentary):
			t.Type = "commentary"
		case is(a.VisualImpaired):
			t.Type = "described"
		}
		f.Tracks = append(f.Tracks, t)
	}
	for _, u := range s.Subtitles {
		t := Track{Language: language(u.Language)}
		switch {
		case is(u.Forced):
			t.Type = "forced"
		case is(u.HearingImpaired):
			t.Type = "hearing impaired"
		}
		f.Tracks = append(f.Tracks, t)
	}
	return f
}

// has reports whether f has a track that can stand for t: the same language and type, and
// for sound at least as many channels. Nothing stands for a track of unknown language.
func (f *Facts) has(t Track) bool {
	if t.Language == "" {
		return false
	}
	for _, u := range f.Tracks {
		if u.Sound == t.Sound && u.Language == t.Language && u.Type == t.Type && u.Channels >= t.Channels {
			return true
		}
	}
	return false
}

// less reports whether f is lower than g in resolution and bit rate and has no track that
// g lacks. What is not known is never lower.
func (f *Facts) less(g *Facts) bool {
	if f == nil || g == nil || f.Width == 0 || f.Height == 0 || f.Width >= g.Width || f.Height > g.Height {
		return false
	}
	low, high := f.VideoRate, g.VideoRate
	if low == 0 || high == 0 {
		low, high = f.Rate, g.Rate
	}
	if low == 0 || low >= high {
		return false
	}
	for _, t := range f.Tracks {
		if !g.has(t) {
			return false
		}
	}
	return true
}

// easy says why a title is an easy one, "" if it is not. The numbers are those of the
// versions in the order of files.
func easy(files []File) string {
	for i := range files {
		for j := i + 1; j < len(files); j++ {
			if a, b := files[i], files[j]; a.Size == b.Size && a.Look != "" && a.Look == b.Look {
				// Only pieces of them were compared, so no more is said.
				return fmt.Sprintf("Versions %d and %d look the same", i+1, j+1)
			}
		}
	}
	for i := range files {
		for j := range files {
			if files[i].Facts.less(files[j].Facts) {
				return fmt.Sprintf("Version %d is lower in resolution and bit rate than %d, with no sound or subtitles that %d lacks", i+1, j+1, j+1)
			}
		}
	}
	return ""
}
