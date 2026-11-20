// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// VideoNote is the fixed statement that no video is proposed.
const VideoNote = "No video is proposed. Your preferences do not rank videos, and bitrate, codec, file size, release group and file names are not quality verdicts. Compare the pictures and choose."

// Propose builds the component inventory and the proposal. It is pure: the
// sources are used as given and nothing is probed. It returns an error only
// when OriginalLanguage is given and is not a language.
func Propose(in Input) (Result, error) {
	d := decider{p: in.Prefs}
	res := Result{PreferencesHash: in.Prefs.Hash(), VideoNote: VideoNote}
	if s := strings.TrimSpace(in.OriginalLanguage); s != "" {
		code, err := settings.NormalizeLanguage(s)
		if err != nil {
			return Result{}, fmt.Errorf("original language: %w", err)
		}
		d.orig = code
		res.OriginalLanguage = OriginalLanguage{Known: true, Code: code}
	}
	res.Components = append(res.Components, d.source(SideA, in.A)...)
	res.Components = append(res.Components, d.source(SideB, in.B)...)
	res.Losses = losses(res.Components)
	res.Notes = mergeNotes(in.Prefs, res.Components, res.Losses)
	res.Advisory = advisory(in.A, in.B)
	return res, nil
}

// decider holds what every decision needs.
type decider struct {
	p    settings.Preservation
	orig string // normalized original language, "" when not known
}

func (d decider) source(side Side, s media.Source) []Component {
	var out []Component
	for _, v := range s.Video {
		out = append(out, d.video(side, v))
	}
	for _, a := range s.Audio {
		out = append(out, d.audio(side, a))
	}
	for _, t := range s.Subtitles {
		out = append(out, d.subtitle(side, t))
	}
	if len(s.Chapters) > 0 {
		out = append(out, d.chapters(side, len(s.Chapters)))
	}
	return out
}

// tagOf maps how a media fact was learned to a reason tag.
func tagOf(b media.Basis) Tag {
	switch b {
	case media.BasisHeuristic:
		return TagHeuristic
	case media.BasisOverride:
		return TagJudgment
	}
	return TagFact
}

// outcome is a disposition with its one-sentence reason.
type outcome struct {
	disp Disposition
	why  string
}

// verdict applies a language rule. Match and NoMatch are the caller's to
// handle; a Hold becomes held, or keep when the preferences say to keep
// tracks whose language cannot be decided. Neither discards.
func (d decider) hold(lang string, langKnown bool) outcome {
	var why string
	if !langKnown {
		why = "The language is not known, so no language rule can decide it."
	} else {
		why = "Your rule names the original language, and the original language is not known."
	}
	if d.p.UnknownLanguageTracks == settings.UnknownTracksKeep {
		return outcome{Keep, why + " Your preferences keep such tracks."}
	}
	return outcome{Held, why + " Held for review."}
}

func (d decider) match(rule []string, lang string) (settings.Verdict, bool) {
	_, ok := settings.LanguageCode(lang)
	return settings.MatchLanguage(rule, lang, d.orig), ok
}

// ruleText names a language rule in words.
func ruleText(rule []string) string {
	if len(rule) == 0 {
		return "no language"
	}
	var names []string
	for _, r := range rule {
		switch r {
		case settings.TokenAny:
			names = append(names, "any language")
		case settings.TokenOriginal:
			names = append(names, "the original language")
		default:
			names = append(names, langName(r))
		}
	}
	switch len(names) {
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func langName(code string) string {
	if n, ok := settings.LanguageName(code); ok {
		return n
	}
	return code
}

// ---- video ----

func (d decider) video(side Side, v media.VideoStream) Component {
	c := Component{Side: side, Kind: KindVideo, Index: v.Index, Disposition: Choose,
		Decision: "Your preferences do not rank videos. Compare them and choose."}
	var parts []string
	if codec, ok := v.Codec.Get(); ok {
		name := clean(codec)
		if p, ok := v.Profile.Get(); ok {
			name += " " + clean(p)
		}
		parts = append(parts, name)
		c.Reasons = append(c.Reasons, Reason{TagFact, "codec " + name})
	}
	if w, ok := v.Width.Get(); ok {
		if h, ok := v.Height.Get(); ok {
			parts = append(parts, fmt.Sprintf("%dx%d", w, h))
			c.Reasons = append(c.Reasons, Reason{TagFact, fmt.Sprintf("picture size %dx%d", w, h)})
		}
	}
	if len(parts) == 0 {
		c.Summary = "video"
	} else {
		c.Summary = "video (" + strings.Join(parts, ", ") + ")"
	}
	return c
}

// ---- chapters ----

func (d decider) chapters(side Side, n int) Component {
	c := Component{Side: side, Kind: KindChapters, Index: -1,
		Summary: fmt.Sprintf("chapters (%d)", n),
		Reasons: []Reason{{TagFact, fmt.Sprintf("the container lists %d chapters", n)}}}
	if d.p.PreserveChapters {
		c.Disposition, c.Decision = Keep, "Your preferences keep chapters."
	} else {
		c.Disposition, c.Decision = NotNeeded, "Your preferences do not keep chapters just because they exist."
	}
	return c
}

// ---- language evidence ----

// langReason describes a stream's language tag as a fact and returns the
// normalized code ("" when the tag is not a usable language).
func langReason(tag media.Opt[string]) (code string, r Reason) {
	t, ok := tag.Get()
	if !ok {
		return "", Reason{TagFact, "no language tag"}
	}
	if c, ok := settings.LanguageCode(t); ok {
		if n, named := settings.LanguageName(c); named {
			return c, Reason{TagFact, fmt.Sprintf("language tag %q (%s)", t, n)}
		}
		return c, Reason{TagFact, fmt.Sprintf("language tag %q", t)}
	}
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "und":
		return "", Reason{TagFact, `language tag "und" (undetermined)`}
	case "":
		return "", Reason{TagFact, "language tag is empty"}
	}
	return "", Reason{TagFact, fmt.Sprintf("language tag %q is not a specific language", t)}
}

func (d decider) origReason() Reason {
	return Reason{TagJudgment, fmt.Sprintf("you gave the original language as %s (%s)", langName(d.orig), d.orig)}
}

// who returns the language part of a summary: "English", or a phrase for a
// track with no usable language.
func who(code string) string {
	if code == "" {
		return ""
	}
	return langName(code)
}
