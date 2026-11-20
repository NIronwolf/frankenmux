// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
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

This is the same proposal 'frankenmux pair show ID' prints for a queued pair; use
recommend for two files that are not in the queue.

With --json, stdout is one object: {"a", "b", "a_cache", "b_cache",
"preferences": {"revision", "hash", "defaults"}, "recommendation": {...}}. Exit code 1 if a file cannot be probed, 2 for a usage
error.
`

type recommendOutput struct {
	A              string           `json:"a"`
	B              string           `json:"b"`
	ACache         cacheInfo        `json:"a_cache"`
	BCache         cacheInfo        `json:"b_cache"`
	Preferences    proposalPrefs    `json:"preferences"`
	Recommendation recommend.Result `json:"recommendation"`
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

	st, err := loadPreferences(cfgDir, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: recommend: %v\n", err)
		return 1
	}

	var c *cache.Cache
	if !noCache {
		if c = openCache(ctx, cacheDir, cfgDir, stderr); c != nil {
			defer c.Close()
		}
	}
	outs := probeAll(ctx, c, probeFlags{refresh: refresh}, files, nil)
	var infos [2]cacheInfo
	for i, o := range outs {
		if o.Err != nil {
			fmt.Fprintf(stderr, "frankenmux: probe %s: %v\n", quoteText(o.Path), o.Err)
			return 1
		}
		warnCache(stderr, o)
		infos[i] = infoFor(c, o)
	}
	prop, err := propose(st, outs[0].Result.Source, outs[1].Result.Source, orig)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: recommend: %v\n", err)
		return 2
	}
	if asJSON {
		if err := writeJSON(stdout, recommendOutput{A: files[0], B: files[1], ACache: infos[0], BCache: infos[1], Preferences: prop.Preferences, Recommendation: prop.Recommendation}); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "A  %s  (cache %s)\nB  %s  (cache %s)\n", quoteText(files[0]), infos[0].Cache, quoteText(files[1]), infos[1].Cache)
	printProposal(stdout, prop)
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
