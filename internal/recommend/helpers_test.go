// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

func decl(v bool) media.Fact[bool] { return media.Fact[bool]{Value: v, Basis: media.BasisDeclared} }
func heur(rule string) media.Fact[bool] {
	return media.Fact[bool]{Value: true, Basis: media.BasisHeuristic, Rule: rule}
}

type aopt func(*media.AudioStream)

func audio(idx int, codec, lang string, ch int, opts ...aopt) media.AudioStream {
	a := media.AudioStream{}
	a.Index = idx
	a.Codec = media.Some(codec)
	if lang != "" {
		a.Language = media.Some(lang)
	}
	a.Channels = media.Some(ch)
	for _, o := range opts {
		o(&a)
	}
	return a
}

func aTitle(t string) aopt   { return func(a *media.AudioStream) { a.Title = media.Some(t) } }
func aProfile(p string) aopt { return func(a *media.AudioStream) { a.Profile = media.Some(p) } }
func aLayout(l string) aopt  { return func(a *media.AudioStream) { a.ChannelLayout = media.Some(l) } }
func aCommentary(f media.Fact[bool]) aopt {
	return func(a *media.AudioStream) { a.Commentary = f }
}
func aAD(f media.Fact[bool]) aopt { return func(a *media.AudioStream) { a.VisualImpaired = f } }

type sopt func(*media.SubtitleStream)

func sub(idx int, codec, lang string, opts ...sopt) media.SubtitleStream {
	s := media.SubtitleStream{}
	s.Index = idx
	s.Codec = media.Some(codec)
	if lang != "" {
		s.Language = media.Some(lang)
	}
	for _, o := range opts {
		o(&s)
	}
	return s
}

func sTitle(t string) sopt { return func(s *media.SubtitleStream) { s.Title = media.Some(t) } }
func sForced(f media.Fact[bool]) sopt {
	return func(s *media.SubtitleStream) { s.Forced = f }
}
func sSDH(f media.Fact[bool]) sopt {
	return func(s *media.SubtitleStream) { s.HearingImpaired = f }
}

func video(idx int, codec string, w, h int) media.VideoStream {
	v := media.VideoStream{}
	v.Index = idx
	v.Codec = media.Some(codec)
	v.Width, v.Height = media.Some(w), media.Some(h)
	return v
}

func src(path string, v []media.VideoStream, a []media.AudioStream, s []media.SubtitleStream) media.Source {
	return media.Source{Path: path, Video: v, Audio: a, Subtitles: s}
}

func prefs() settings.Preservation { return settings.DefaultPreservation() }

func mustPropose(t *testing.T, in Input) Result {
	t.Helper()
	r, err := Propose(in)
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	return r
}

// find returns the component of a side and kind with the stream index.
func find(t *testing.T, r Result, side Side, kind Kind, idx int) Component {
	t.Helper()
	for _, c := range r.Components {
		if c.Side == side && c.Kind == kind && c.Index == idx {
			return c
		}
	}
	t.Fatalf("no component %s %s #%d in %+v", side, kind, idx, r.Components)
	return Component{}
}

func hasReason(c Component, tag Tag, sub string) bool {
	for _, r := range c.Reasons {
		if r.Tag == tag && contains(r.Text, sub) {
			return true
		}
	}
	return false
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
