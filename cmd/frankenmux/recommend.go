// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

const recommendUsage = `usage: frankenmux recommend [options] [--] A B

Propose which components of two alternate releases to keep, by your
preservation preferences (see 'frankenmux settings show'). Both files are only
read, through the probe cache; changing a preference never probes again.

For each source it lists every video, audio and subtitle component and the
chapters, with a role (main audio, commentary, dub, audio description, forced
subs, SDH, full subs, unknown) and the reasons for it. Each reason is tagged
fact (read from the file), heuristic (a guess, such as a track title or a codec
table) or judgment (from you). Each component is then:

  keep         your preferences want it
  not needed   your preferences do not ask for it (nothing is deleted)
  HELD         unknown or und language, an ambiguous role, or an original
               language that is needed and not known. Held for your review.
  choose       video only. No video is ever proposed.

Then it shows what keeping only A, or only B, would lose, and advisory context
(codec, bit rate, size, duration, release group, file-name labels). The context
is not a quality verdict and never changes the proposal.

--original-language L stands in for the film's original language until it can be
fetched from Radarr or Sonarr. Without it, a track that only the "original"
rule could keep is held.

With --json, stdout is one object: {"a", "b", "a_cache", "b_cache",
"recommendation": {...}}. Exit code 1 if a file cannot be probed, 2 for a usage
error.
`

type recommendOutput struct {
	A              string               `json:"a"`
	B              string               `json:"b"`
	ACache         cacheInfo            `json:"a_cache"`
	BCache         cacheInfo            `json:"b_cache"`
	Recommendation recommend.Result     `json:"recommendation"`
	Preferences    recommendPreferences `json:"preferences"`
}

type recommendPreferences struct {
	Revision int    `json:"revision"`
	Hash     string `json:"hash"`
}

func recommendCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("recommend", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		asJSON, noCache, refresh bool
		orig, cacheDir, cfgDir   string
	)
	fs.BoolVar(&asJSON, "json", false, "print JSON")
	fs.BoolVar(&noCache, "no-cache", false, "neither read nor write the probe cache")
	fs.BoolVar(&refresh, "refresh", false, "re-probe both files and overwrite the cached results")
	fs.StringVar(&orig, "original-language", "", "the film's original language (a code such as jpn, or a name)")
	fs.StringVar(&cacheDir, "cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	fs.StringVar(&cfgDir, "config-dir", "", "config directory (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	fs.Usage = func() { fmt.Fprint(stderr, recommendUsage); fs.PrintDefaults() }
	files, ok := parseFlagsAnywhere(fs, args)
	if !ok {
		return 2
	}
	if len(files) != 2 || (noCache && refresh) {
		fs.Usage()
		return 2
	}

	dir, err := settings.ResolveDir(cfgDir)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: recommend: %v\n", err)
		return 1
	}
	res := settings.NewStore(dir).Load()
	warnLoad(stderr, res)
	prefs := res.Settings.Preservation

	var c *cache.Cache
	if !noCache {
		if c = openCache(ctx, cacheDir, stderr); c != nil {
			defer c.Close()
		}
	}
	outs := probeAll(ctx, c, probeFlags{refresh: refresh}, files, nil)
	var infos [2]cacheInfo
	for i, o := range outs {
		if o.Err != nil {
			fmt.Fprintf(stderr, "frankenmux: probe %s: %v\n", strconv.Quote(o.Path), o.Err)
			return 1
		}
		warnCache(stderr, o)
		infos[i] = infoFor(c, o)
	}
	rec, err := recommend.Propose(recommend.Input{
		A: outs[0].Result.Source, B: outs[1].Result.Source, Prefs: prefs, OriginalLanguage: orig,
	})
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: recommend: %v\n", err)
		return 2
	}
	pv := res.Settings.Preferences()
	pref := recommendPreferences{Revision: pv.Revision, Hash: pv.Hash}
	if asJSON {
		if code := writeJSON(stdout, stderr, recommendOutput{A: files[0], B: files[1], ACache: infos[0], BCache: infos[1], Recommendation: rec, Preferences: pref}); code != 0 {
			return code
		}
		return 0
	}
	printRecommendation(stdout, files, infos, pref, rec)
	return 0
}

// parseFlagsAnywhere parses flags that may come before, between or after the
// positional arguments. "--" ends flags. ok is false after a usage error or
// -h (the usage has been printed).
func parseFlagsAnywhere(fs *flag.FlagSet, args []string) (pos []string, ok bool) {
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, false
			}
			return nil, false
		}
		rest := fs.Args()
		if len(rest) == 0 {
			return pos, true
		}
		// Parse stopped at the first non-flag, or consumed "--".
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			return append(pos, rest...), true
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
}

var dispositionLabel = map[recommend.Disposition]string{
	recommend.Keep:      "keep",
	recommend.NotNeeded: "not needed",
	recommend.Held:      "HELD",
	recommend.Choose:    "choose",
}

func printRecommendation(w io.Writer, files []string, infos [2]cacheInfo, pref recommendPreferences, r recommend.Result) {
	fmt.Fprintf(w, "A  %s  (cache %s)\nB  %s  (cache %s)\n", strconv.Quote(files[0]), infos[0].Cache, strconv.Quote(files[1]), infos[1].Cache)
	short := pref.Hash
	if len(short) > 12 {
		short = short[:12]
	}
	fmt.Fprintf(w, "Preferences  revision %d, hash %s\n", pref.Revision, short)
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
