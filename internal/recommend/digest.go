// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"
	"sort"
	"strings"
)

// RulesVersion identifies the meaning of the rules in this package. A saved
// decision records it with its evidence. Bump it when a change to the rules can
// make Propose answer differently for the same sources and preferences.
// Reconsideration never relies on it: it re-runs Propose twice with the current
// code, so a rules change alone never flags a decision.
const RulesVersion = 1

// Digest is the part of a Result that says what to do, without the prose: the
// disposition and role of every component, what keeping one source alone would
// lose, and the merge suggestions. Two Results with equal digests make the same
// proposal, whatever their wording. A saved decision keeps the digest of the
// proposal it was made under, and the queue compares digests to find decisions
// that the preferences have since overtaken.
type Digest struct {
	Components []DigestComponent `json:"components"`
	KeepAOnly  []DigestLoss      `json:"keep_a_only"`
	KeepBOnly  []DigestLoss      `json:"keep_b_only"`
	// Notes are the merge suggestions of the result, in their own words.
	Notes []string `json:"notes"`
}

// DigestComponent is one component's place in a digest. Summary is a label for
// people; Diff ignores it.
type DigestComponent struct {
	Side        Side        `json:"side"`
	Kind        Kind        `json:"kind"`
	Index       int         `json:"index"`
	Role        Role        `json:"role,omitempty"`
	Disposition Disposition `json:"disposition"`
	Summary     string      `json:"summary"`
}

// DigestLoss is a component that keeping one source alone would lose.
type DigestLoss struct {
	Side  Side `json:"side"`
	Kind  Kind `json:"kind"`
	Index int  `json:"index"`
	Held  bool `json:"held,omitempty"`
}

// Digest reduces the result to its digest. Lists keep the result's order, which
// is stable (A then B; video, audio, subtitles, chapters).
func (r Result) Digest() Digest {
	d := Digest{Components: []DigestComponent{}, KeepAOnly: []DigestLoss{}, KeepBOnly: []DigestLoss{}, Notes: []string{}}
	for _, c := range r.Components {
		d.Components = append(d.Components, DigestComponent{
			Side: c.Side, Kind: c.Kind, Index: c.Index, Role: c.Role, Disposition: c.Disposition, Summary: c.Summary,
		})
	}
	loss := func(in []Loss) []DigestLoss {
		out := []DigestLoss{}
		for _, l := range in {
			out = append(out, DigestLoss{Side: l.Component.Side, Kind: l.Component.Kind, Index: l.Component.Index, Held: l.Held})
		}
		return out
	}
	d.KeepAOnly, d.KeepBOnly = loss(r.Losses.KeepAOnly), loss(r.Losses.KeepBOnly)
	d.Notes = append(d.Notes, r.Notes...)
	return d
}

// refText names a component the way a person reads it: "B audio #1 (English
// audio (AC-3 5.1))".
func refText(side Side, kind Kind, index int, summary string) string {
	id := fmt.Sprintf("%s %s", side, kind)
	if index >= 0 {
		id += fmt.Sprintf(" #%d", index)
	}
	if summary != "" {
		id += " (" + summary + ")"
	}
	return id
}

type compKey struct {
	side  Side
	kind  Kind
	index int
}

// Diff lists, in plain words, how now differs from then. It is empty when they
// make the same proposal. It compares dispositions, roles, the two loss lists
// and the merge suggestions; it ignores wording. The list is ordered
// (components first, in the order of now, then those only then had, then the
// losses and notes), so the same two digests always give the same text.
func (then Digest) Diff(now Digest) []string {
	var out []string
	before := map[compKey]DigestComponent{}
	for _, c := range then.Components {
		before[compKey{c.Side, c.Kind, c.Index}] = c
	}
	seen := map[compKey]bool{}
	for _, c := range now.Components {
		k := compKey{c.Side, c.Kind, c.Index}
		seen[k] = true
		old, ok := before[k]
		switch {
		case !ok:
			out = append(out, refText(c.Side, c.Kind, c.Index, c.Summary)+" was not part of the proposal and is now "+string(c.Disposition))
		case old.Disposition != c.Disposition:
			out = append(out, fmt.Sprintf("%s: %s → %s", refText(c.Side, c.Kind, c.Index, c.Summary), old.Disposition, c.Disposition))
		case old.Role != c.Role:
			out = append(out, fmt.Sprintf("%s: role %s → %s", refText(c.Side, c.Kind, c.Index, c.Summary), roleWord(old.Role), roleWord(c.Role)))
		}
	}
	for _, c := range then.Components {
		if !seen[compKey{c.Side, c.Kind, c.Index}] {
			out = append(out, refText(c.Side, c.Kind, c.Index, c.Summary)+" is no longer part of the proposal")
		}
	}
	out = append(out, lossDiff("keeping A alone", then.KeepAOnly, now.KeepAOnly)...)
	out = append(out, lossDiff("keeping B alone", then.KeepBOnly, now.KeepBOnly)...)
	if !sameStrings(then.Notes, now.Notes) {
		out = append(out, fmt.Sprintf("the merge suggestions changed (%d → %d)", len(then.Notes), len(now.Notes)))
	}
	return out
}

func roleWord(r Role) string {
	if r == "" {
		return "none"
	}
	return string(r)
}

func lossDiff(what string, then, now []DigestLoss) []string {
	key := func(l DigestLoss) string {
		return fmt.Sprintf("%s %s #%d held=%v", l.Side, l.Kind, l.Index, l.Held)
	}
	set := func(in []DigestLoss) map[string]bool {
		m := map[string]bool{}
		for _, l := range in {
			m[key(l)] = true
		}
		return m
	}
	a, b := set(then), set(now)
	var added, removed []string
	for _, l := range now {
		if !a[key(l)] {
			added = append(added, refText(l.Side, l.Kind, l.Index, ""))
		}
	}
	for _, l := range then {
		if !b[key(l)] {
			removed = append(removed, refText(l.Side, l.Kind, l.Index, ""))
		}
	}
	var out []string
	if len(added) > 0 {
		out = append(out, fmt.Sprintf("%s now also loses %s", what, strings.Join(added, ", ")))
	}
	if len(removed) > 0 {
		out = append(out, fmt.Sprintf("%s no longer loses %s", what, strings.Join(removed, ", ")))
	}
	return out
}

func sameStrings(a, b []string) bool {
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}
