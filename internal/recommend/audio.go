// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

var (
	dtsESTitle     = regexp.MustCompile(`(?i)\bDTS[-. ]?ES\b`)
	losslessTitle  = regexp.MustCompile(`(?i)\b(lossless|truehd|dts-hd([ -]?ma)?|flac)\b`)
	flagTitleRules = map[string]string{
		"commentary":        "says commentary",
		"audio description": "says audio description",
		"SDH":               "says SDH or hearing impaired",
		"forced subs":       "says forced",
	}
)

// quote shortens and quotes text that came from a file, so a hostile title
// cannot carry control characters into output.
func quote(s string) string {
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "…"
	}
	return strconv.Quote(s)
}

// on reports whether a flag is known to be set.
func on(f media.Fact[bool]) bool { return f.Known() && f.Value }

// flagReason says why a flag is set: a container flag is a fact, a title match
// is a guess and names its rule.
func flagReason(f media.Fact[bool], title media.Opt[string], what string) Reason {
	if f.Basis == media.BasisHeuristic {
		t := title.Or("")
		return Reason{TagHeuristic, fmt.Sprintf("title %s %s (%s)", quote(t), flagTitleRules[what], f.Rule)}
	}
	return Reason{tagOf(f.Basis), "the container marks it as " + what}
}

// losslessCodec reports whether the codec is a lossless one. It reads the
// codec and, for DTS, the stream profile; never the title.
func losslessCodec(a media.AudioStream) bool {
	codec := strings.ToLower(a.Codec.Or(""))
	switch {
	case codec == "truehd", codec == "mlp", codec == "flac", codec == "alac",
		codec == "wavpack", codec == "tta", codec == "ape", codec == "mp4als",
		strings.HasPrefix(codec, "pcm_"):
		return true
	case codec == "dts":
		return strings.HasPrefix(strings.ToLower(a.Profile.Or("")), "dts-hd ma")
	}
	return false
}

// audioCodecName is the name used in labels.
func audioCodecName(a media.AudioStream) string {
	codec, ok := a.Codec.Get()
	if !ok {
		return "unknown codec"
	}
	codec = clean(codec)
	lc := strings.ToLower(codec)
	switch {
	case lc == "truehd":
		return "TrueHD"
	case lc == "mlp":
		return "MLP"
	case lc == "ac3":
		return "AC-3"
	case lc == "eac3":
		return "E-AC-3"
	case lc == "aac":
		return "AAC"
	case lc == "flac":
		return "FLAC"
	case lc == "alac":
		return "ALAC"
	case lc == "opus":
		return "Opus"
	case lc == "vorbis":
		return "Vorbis"
	case lc == "mp3":
		return "MP3"
	case lc == "mp2":
		return "MP2"
	case strings.HasPrefix(lc, "pcm_"):
		return "PCM"
	case lc == "dts":
		p := strings.ToLower(a.Profile.Or(""))
		switch {
		case strings.HasPrefix(p, "dts-hd ma"):
			return "DTS-HD MA"
		case strings.HasPrefix(p, "dts-hd hra"):
			return "DTS-HD HRA"
		case strings.HasPrefix(p, "dts-es"):
			return "DTS-ES"
		case strings.HasPrefix(p, "dts 96/24"):
			return "DTS 96/24"
		}
		return "DTS"
	}
	return codec
}

// layoutText names the channel layout the way a cinema engineer says it:
// "5.1", "2.0", "7.1". It uses the stream's layout string when that is of the
// form N.M, otherwise the channel count.
func layoutText(a media.AudioStream) string {
	if l, ok := a.ChannelLayout.Get(); ok {
		l = strings.ToLower(l)
		switch {
		case l == "mono":
			return "1.0"
		case l == "stereo":
			return "2.0"
		case len(l) >= 3 && l[0] >= '0' && l[0] <= '9' && l[1] == '.' && l[2] >= '0' && l[2] <= '9':
			return l[:3]
		}
	}
	if n, ok := a.Channels.Get(); ok {
		switch n {
		case 1:
			return "1.0"
		case 2:
			return "2.0"
		case 3:
			return "2.1"
		case 4:
			return "4.0"
		case 6:
			return "5.1"
		case 7:
			return "6.1"
		case 8:
			return "7.1"
		}
		return fmt.Sprintf("%d ch", n)
	}
	return "? ch"
}

func (d decider) audio(side Side, a media.AudioStream) Component {
	code, lr := langReason(a.Language)
	c := Component{Side: side, Kind: KindAudio, Index: a.Index, Language: code, Lossless: losslessCodec(a)}
	if n, ok := a.Channels.Get(); ok {
		c.channels, c.chKnown = n, true
	}
	codec, layout := audioCodecName(a), layoutText(a)
	c.Reasons = append(c.Reasons, lr,
		Reason{TagFact, fmt.Sprintf("codec %s, %s", codec, layout)})
	if c.Lossless {
		c.Reasons = append(c.Reasons, Reason{TagHeuristic, fmt.Sprintf("lossless codec (%s)", codec)})
	} else if t, ok := a.Title.Get(); ok && losslessTitle.MatchString(t) {
		c.Reasons = append(c.Reasons, Reason{TagHeuristic,
			fmt.Sprintf("title %s mentions a lossless format, but codec %s is not a lossless codec; the title is not used", quote(t), codec)})
	}
	if t, ok := a.Title.Get(); ok && dtsESTitle.MatchString(t) {
		c.Reasons = append(c.Reasons, Reason{TagHeuristic,
			fmt.Sprintf("title %s says DTS-ES; a title is not proof of a discrete extra channel, and the file declares %s", quote(t), layout)})
	}

	// Role.
	comm, ad := on(a.Commentary), on(a.VisualImpaired)
	switch {
	case comm && ad:
		c.Role = RoleUnknown
		c.Reasons = append(c.Reasons,
			flagReason(a.Commentary, a.Title, "commentary"),
			flagReason(a.VisualImpaired, a.Title, "audio description"),
			Reason{TagFact, "marked as both commentary and audio description: the role is ambiguous"})
	case comm:
		c.Role, c.RoleBasis = RoleCommentary, tagOf(a.Commentary.Basis)
		c.roleGuess = a.Commentary.Basis == media.BasisHeuristic
		c.Reasons = append(c.Reasons, flagReason(a.Commentary, a.Title, "commentary"))
	case ad:
		c.Role, c.RoleBasis = RoleAudioDescription, tagOf(a.VisualImpaired.Basis)
		c.roleGuess = a.VisualImpaired.Basis == media.BasisHeuristic
		c.Reasons = append(c.Reasons, flagReason(a.VisualImpaired, a.Title, "audio description"))
	case code != "" && d.orig != "":
		c.RoleBasis = TagHeuristic
		c.Reasons = append(c.Reasons, d.origReason())
		if code == d.orig {
			c.Role = RoleMainAudio
			c.Reasons = append(c.Reasons, Reason{TagHeuristic, "language is the original language, and no commentary or audio description marker: probably main audio"})
		} else {
			c.Role = RoleDub
			c.Reasons = append(c.Reasons, Reason{TagHeuristic, "language is not the original language: probably a dub"})
		}
	default:
		c.Role = RoleUnknown
		if code == "" {
			c.Reasons = append(c.Reasons, Reason{TagHeuristic, "role not decided: the language is not known"})
		} else {
			c.Reasons = append(c.Reasons, Reason{TagHeuristic, "role not decided: the original language is not known, so main audio cannot be told from a dub"})
		}
	}

	// Decision.
	out := d.audioOutcome(c.Role, code, c.Lossless, comm && ad)
	if c.roleGuess && out.disp == NotNeeded {
		if alt := d.audioOutcome(RoleUnknown, code, c.Lossless, false); alt.disp != NotNeeded {
			out = outcome{Held, fmt.Sprintf("Dropping it would rest on a guess from the title (%s). If the guess is wrong, your preferences would not drop it. Held for review.", c.Role)}
		}
	}
	c.Disposition, c.Decision = out.disp, out.why

	// Summary.
	l := who(code)
	var name string
	switch {
	case c.Role == RoleUnknown && l == "":
		name = "audio, language not known"
	case c.Role == RoleUnknown && comm && ad:
		name = l + " audio (marked as both commentary and audio description)"
	case c.Role == RoleUnknown:
		name = l + " audio"
	case l == "":
		name = string(c.Role)
	default:
		name = l + " " + string(c.Role)
	}
	detail := codec + " " + layout
	if c.Lossless {
		detail += ", lossless"
	}
	c.Summary = fmt.Sprintf("%s (%s)", name, detail)
	return c
}

// audioOutcome applies the preferences to an audio role and language. code is
// "" when the language is not usable.
func (d decider) audioOutcome(role Role, code string, lossless, ambiguous bool) outcome {
	p := d.p
	switch {
	case ambiguous:
		return outcome{Held, "It is marked as both commentary and audio description, so its role is ambiguous. Held for review."}
	case role == RoleAudioDescription:
		// A track whose language is missing or und is not decided by anything
		// else about it: the unknown-language policy comes before the role.
		if code == "" {
			return d.hold(code, false)
		}
		return outcome{NotNeeded, "Your preferences have no setting that keeps audio description."}
	case role == RoleCommentary:
		switch settings.MatchLanguage(p.CommentaryLanguages, code, d.orig) {
		case settings.Match:
			return outcome{Keep, "Your preferences keep commentary in " + ruleText(p.CommentaryLanguages) + "."}
		case settings.Hold:
			return d.hold(code, code != "")
		}
		if len(p.CommentaryLanguages) == 0 {
			return outcome{NotNeeded, "Your preferences do not keep commentary."}
		}
		return outcome{NotNeeded, "Your preferences keep commentary only in " + ruleText(p.CommentaryLanguages) + "."}
	}
	// Main audio and (for a lossless track) lossless audio are two ways to be
	// kept. A definite match on either keeps the track. Otherwise a hold from
	// either goes through the unknown-language policy: a rule that cannot decide
	// is never read as "no".
	mainV := settings.MatchLanguage(p.MainAudioLanguages, code, d.orig)
	losslessV := settings.NoMatch
	if lossless {
		losslessV = settings.MatchLanguage(p.LosslessAudioLanguages, code, d.orig)
	}
	switch {
	case mainV == settings.Match:
		return outcome{Keep, "Your preferences keep main audio in " + ruleText(p.MainAudioLanguages) + "."}
	case losslessV == settings.Match:
		return outcome{Keep, "Your preferences keep lossless audio in " + ruleText(p.LosslessAudioLanguages) + "."}
	case mainV == settings.Hold || losslessV == settings.Hold:
		return d.hold(code, code != "")
	}
	why := "Your preferences keep main audio in " + ruleText(p.MainAudioLanguages) + ", not " + langName(code) + "."
	if lossless {
		why = "Your preferences keep main audio in " + ruleText(p.MainAudioLanguages) + " and lossless audio in " + ruleText(p.LosslessAudioLanguages) + ", not " + langName(code) + "."
	}
	return outcome{NotNeeded, why}
}
