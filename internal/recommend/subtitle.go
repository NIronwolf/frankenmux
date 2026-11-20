// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// subtitleCodecName is the name used in labels.
func subtitleCodecName(codec string) string {
	switch strings.ToLower(codec) {
	case "subrip", "srt":
		return "SubRip"
	case "ass", "ssa":
		return "ASS"
	case "hdmv_pgs_subtitle":
		return "PGS"
	case "dvd_subtitle":
		return "VobSub"
	case "webvtt":
		return "WebVTT"
	case "mov_text":
		return "mov_text"
	}
	return clean(codec)
}

func (d decider) subtitle(side Side, t media.SubtitleStream) Component {
	code, lr := langReason(t.Language)
	c := Component{Side: side, Kind: KindSubtitle, Index: t.Index, Language: code}
	c.Reasons = append(c.Reasons, lr)
	detail := t.Codec.Or("unknown codec")
	detail = subtitleCodecName(detail)
	if f, ok := t.Format.Get(); ok {
		detail += ", " + string(f)
	}
	c.Reasons = append(c.Reasons, Reason{TagFact, "subtitle format " + detail})

	forced, sdh := on(t.Forced), on(t.HearingImpaired)
	switch {
	case forced && sdh:
		c.Role = RoleUnknown
		c.Reasons = append(c.Reasons,
			flagReason(t.Forced, t.Title, "forced subs"),
			flagReason(t.HearingImpaired, t.Title, "SDH"),
			Reason{TagFact, "marked as both forced and SDH: the role is ambiguous"})
	case forced:
		c.Role, c.RoleBasis = RoleForcedSubs, tagOf(t.Forced.Basis)
		c.roleGuess = t.Forced.Basis == media.BasisHeuristic
		c.Reasons = append(c.Reasons, flagReason(t.Forced, t.Title, "forced subs"))
	case sdh:
		c.Role, c.RoleBasis = RoleSDH, tagOf(t.HearingImpaired.Basis)
		c.roleGuess = t.HearingImpaired.Basis == media.BasisHeuristic
		c.Reasons = append(c.Reasons, flagReason(t.HearingImpaired, t.Title, "SDH"))
	default:
		c.Role, c.RoleBasis = RoleFullSubs, TagHeuristic
		c.Reasons = append(c.Reasons, Reason{TagHeuristic, "not marked forced or SDH: probably full subs"})
	}

	out := d.subtitleOutcome(c.Role, code, forced && sdh)
	if c.roleGuess && out.disp == NotNeeded {
		if alt := d.subtitleOutcome(RoleFullSubs, code, false); alt.disp != NotNeeded {
			out = outcome{Held, fmt.Sprintf("Dropping it would rest on a guess from the title (%s). If the guess is wrong, your preferences would not drop it. Held for review.", c.Role)}
		}
	}
	c.Disposition, c.Decision = out.disp, out.why

	l := who(code)
	var name string
	switch {
	case l == "" && c.Role == RoleUnknown:
		name = "subtitles, language not known"
	case l == "":
		name = string(c.Role) + ", language not known"
	case c.Role == RoleUnknown:
		name = l + " subtitles (marked as both forced and SDH)"
	default:
		name = l + " " + string(c.Role)
	}
	c.Summary = fmt.Sprintf("%s (%s)", name, detail)
	return c
}

func (d decider) subtitleOutcome(role Role, code string, ambiguous bool) outcome {
	p := d.p
	if ambiguous {
		return outcome{Held, "It is marked as both forced and SDH, so its role is ambiguous. Held for review."}
	}
	switch settings.MatchLanguage(p.SubtitleLanguages, code, d.orig) {
	case settings.Hold:
		return d.hold(code, code != "")
	case settings.NoMatch:
		if len(p.SubtitleLanguages) == 0 {
			return outcome{NotNeeded, "Your preferences do not keep subtitles."}
		}
		return outcome{NotNeeded, "Your preferences keep subtitles in " + ruleText(p.SubtitleLanguages) + ", not " + langName(code) + "."}
	}
	switch {
	case role == RoleForcedSubs && !p.SubtitleForced:
		return outcome{NotNeeded, "Your preferences do not keep forced subtitles."}
	case role == RoleSDH && !p.SubtitleSDH:
		return outcome{NotNeeded, "Your preferences do not keep SDH subtitles."}
	case role == RoleForcedSubs:
		return outcome{Keep, "Your preferences keep forced subtitles in " + ruleText(p.SubtitleLanguages) + "."}
	case role == RoleSDH:
		return outcome{Keep, "Your preferences keep SDH subtitles in " + ruleText(p.SubtitleLanguages) + "."}
	}
	return outcome{Keep, "Your preferences keep subtitles in " + ruleText(p.SubtitleLanguages) + "."}
}
