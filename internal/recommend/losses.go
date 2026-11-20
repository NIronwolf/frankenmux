// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// equivalent reports whether y can stand in for x when x's source is dropped.
// It is deliberately strict: same kind, same role, same known language, and for
// audio at least the same channel count and no loss of lossless coding. A pair
// of tracks with no usable language is never equivalent, because two unknown
// languages may differ. Codec and bit rate do not matter here; they are not
// verdicts.
func equivalent(x, y Component) bool {
	if x.Kind != y.Kind || x.Role != y.Role {
		return false
	}
	switch x.Kind {
	case KindChapters:
		return true
	case KindAudio:
		if x.Language == "" || x.Language != y.Language {
			return false
		}
		if x.Lossless && !y.Lossless {
			return false
		}
		if x.chKnown != y.chKnown {
			return false
		}
		return !x.chKnown || y.channels >= x.channels
	case KindSubtitle:
		return x.Language != "" && x.Language == y.Language
	}
	return false
}

func losses(cs []Component) Losses {
	return Losses{KeepAOnly: lostBy(cs, SideA), KeepBOnly: lostBy(cs, SideB)}
}

// lostBy lists what is lost by keeping only `kept`: the wanted or held
// components of the other source with no equivalent in kept. Each component of
// kept covers at most one component, so two commentaries are not covered by
// one.
func lostBy(cs []Component, kept Side) []Loss {
	var have []Component
	for _, c := range cs {
		if c.Side == kept {
			have = append(have, c)
		}
	}
	used := make([]bool, len(have))
	out := []Loss{}
	for _, x := range cs {
		if x.Side == kept || (x.Disposition != Keep && x.Disposition != Held) {
			continue
		}
		covered := false
		for i, y := range have {
			if !used[i] && equivalent(x, y) {
				used[i], covered = true, true
				break
			}
		}
		if covered {
			continue
		}
		l := Loss{Component: Ref{x.Side, x.Kind, x.Index}}
		if x.Disposition == Held {
			l.Held = true
			l.Text = fmt.Sprintf("Keeping %s alone may lose %s's %s. It is held for review.", kept, x.Side, x.Summary)
		} else {
			l.Text = fmt.Sprintf("Keeping %s alone loses %s's %s.", kept, x.Side, x.Summary)
		}
		out = append(out, l)
	}
	return out
}

// mergeNotes turns the lossless audio that only one source has into a
// suggestion, when the preferences ask for one. It plans nothing.
func mergeNotes(p settings.Preservation, cs []Component, ls Losses) []string {
	out := []string{}
	if !p.ProposeLosslessMerge {
		return out
	}
	byRef := map[Ref]Component{}
	for _, c := range cs {
		byRef[Ref{c.Side, c.Kind, c.Index}] = c
	}
	for _, list := range [][]Loss{ls.KeepBOnly, ls.KeepAOnly} {
		for _, l := range list {
			c := byRef[l.Component]
			if c.Kind != KindAudio || !c.Lossless || c.Disposition != Keep {
				continue
			}
			out = append(out, fmt.Sprintf("%s has %s, and %s has no equivalent. Your preferences propose adding such a track to the other video where practical. Merge planning is a later step.", c.Side, c.Summary, c.Side.Other()))
		}
	}
	return out
}
