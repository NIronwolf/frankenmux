// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"fmt"
	"io"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// This file is the code `pair show` and `recommend A B` share: reading the
// preservation preferences, building a proposal from two probed sources, and
// printing it. Neither command probes anything here; the sources come from the
// probe cache, so changing a preference never costs a probe.

// proposalPrefs names the preferences a proposal was made under.
type proposalPrefs struct {
	Revision int    `json:"revision"`
	Hash     string `json:"hash"`
	// Defaults is true when the preferences have never been changed (revision
	// 0): the built-in defaults are in use.
	Defaults bool `json:"defaults"`
}

// proposalJSON is the proposal as `pair show --json` and `recommend --json`
// print it.
type proposalJSON struct {
	Preferences    proposalPrefs    `json:"preferences"`
	Recommendation recommend.Result `json:"recommendation"`
}

// loadPreferences reads settings.json from the config directory (--config-dir,
// else the environment or the OS default) and warns, on stderr, when the
// settings in use are not the file's (damaged, partly invalid, or newer). It
// never changes the file, and always returns usable settings except when the
// config directory cannot be found at all.
func loadPreferences(configDirFlag string, stderr io.Writer) (*settings.Settings, error) {
	dir, err := settings.ResolveDir(configDirFlag)
	if err != nil {
		return nil, err
	}
	res := settings.NewStore(dir).Load()
	warnLoad(stderr, res)
	return res.Settings, nil
}

// propose builds the proposal for two probed sources under s's preferences.
// origLang is the --original-language value, empty if none.
func propose(s *settings.Settings, a, b media.Source, origLang string) (proposalJSON, error) {
	rec, err := recommend.Propose(recommend.Input{A: a, B: b, Prefs: s.Preservation, OriginalLanguage: origLang})
	if err != nil {
		return proposalJSON{}, err
	}
	pv := s.Preferences()
	return proposalJSON{
		Preferences:    proposalPrefs{Revision: pv.Revision, Hash: pv.Hash, Defaults: pv.Revision == 0},
		Recommendation: rec,
	}, nil
}

var dispositionLabel = map[recommend.Disposition]string{
	recommend.Keep:      "keep",
	recommend.NotNeeded: "not needed",
	recommend.Held:      "HELD",
	recommend.Choose:    "choose",
}

// printProposal prints the proposal: preferences, original language, one table
// per source with the reasons, what is held, potential losses and the advisory
// context. Every string in it was cleaned of control characters by the
// recommend package, so a hostile tag cannot reach the terminal.
func printProposal(w io.Writer, p proposalJSON) {
	r := p.Recommendation
	if p.Preferences.Defaults {
		fmt.Fprintf(w, "Preferences  defaults (never changed), hash %s\n", shortHash(p.Preferences.Hash))
	} else {
		fmt.Fprintf(w, "Preferences  revision %d, hash %s\n", p.Preferences.Revision, shortHash(p.Preferences.Hash))
	}
	if r.OriginalLanguage.Known {
		name := r.OriginalLanguage.Code
		if n, ok := settings.LanguageName(name); ok {
			name = n
		}
		fmt.Fprintf(w, "Original language  %s (you gave it)\n", name)
	} else {
		fmt.Fprintf(w, "Original language  not known (use --original-language)\n")
	}
	n := r.Counts()
	fmt.Fprintf(w, "\nProposal  keep %d, not needed %d, held for review %d. Video: your choice.\n", n[recommend.Keep], n[recommend.NotNeeded], n[recommend.Held])
	fmt.Fprintf(w, "Reasons are tagged: fact = read from the file, heuristic = a guess, judgment = from you.\n")

	for _, side := range []recommend.Side{recommend.SideA, recommend.SideB} {
		fmt.Fprintf(w, "\n== %s ==\n", side)
		for _, c := range r.Components {
			if c.Side != side {
				continue
			}
			id := c.Kind.String()
			if c.Index >= 0 {
				id += fmt.Sprintf(" #%d", c.Index)
			}
			fmt.Fprintf(w, "%-11s %-10s %s\n", id, dispositionLabel[c.Disposition], c.Summary)
			fmt.Fprintf(w, "    %s\n", c.Decision)
			for _, rs := range c.Reasons {
				fmt.Fprintf(w, "      %-9s %s\n", rs.Tag, rs.Text)
			}
		}
	}

	fmt.Fprintf(w, "\n== Held for review ==\n")
	held := 0
	for _, c := range r.Components {
		if c.Disposition == recommend.Held {
			held++
			fmt.Fprintf(w, "%s %s #%d: %s\n    %s\n", c.Side, c.Kind, c.Index, c.Summary, c.Decision)
		}
	}
	if held == 0 {
		fmt.Fprintln(w, "nothing")
	}

	fmt.Fprintf(w, "\n== Potential losses ==\n")
	for _, set := range []struct {
		name  string
		loses []recommend.Loss
	}{{"Keep A only", r.Losses.KeepAOnly}, {"Keep B only", r.Losses.KeepBOnly}} {
		fmt.Fprintf(w, "%s:\n", set.name)
		if len(set.loses) == 0 {
			fmt.Fprintln(w, "  nothing that your preferences want is lost")
		}
		for _, l := range set.loses {
			fmt.Fprintf(w, "  %s\n", l.Text)
		}
	}
	for _, note := range r.Notes {
		fmt.Fprintf(w, "\nNote: %s\n", note)
	}

	fmt.Fprintf(w, "\n== Video ==\n%s\n", r.VideoNote)
	fmt.Fprintf(w, "\n== Context (advisory) ==\n%s\n", r.Advisory.Note)
	for _, row := range r.Advisory.Rows {
		tag := ""
		if row.Tag == recommend.TagHeuristic {
			tag = "  [heuristic]"
		}
		if row.Same {
			fmt.Fprintf(w, "%-17s same: %s%s\n", row.Topic, row.A, tag)
		} else {
			fmt.Fprintf(w, "%-17s A: %s | B: %s%s\n", row.Topic, row.A, row.B, tag)
		}
		if row.Note != "" {
			fmt.Fprintf(w, "                  %s\n", strings.TrimSpace(row.Note))
		}
	}
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}
