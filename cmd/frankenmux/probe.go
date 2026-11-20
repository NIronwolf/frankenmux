// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

const probeUsage = `usage: frankenmux probe [options] [--] FILE...
       frankenmux probe --compare [options] [--] A B

Read each FILE with ffprobe and print what it declares. Files are only read.
A failure on one file is reported and the next file is still probed; the exit
code is 1 if any file failed, 2 for a usage error. Use -- before a file name
that starts with a dash.

Results are cached in cache.db in the per-user cache directory (Linux:
$XDG_CACHE_HOME or ~/.cache; Windows: %LOCALAPPDATA%\frankenmux\cache; macOS:
~/Library/Caches; each in a frankenmux directory). Override it with --cache-dir
or the FRANKENMUX_CACHE_DIR environment variable. Nothing is written next to the
media. A cached result is used only while the file's path, size, modification
time and the ffprobe and model versions are unchanged; --refresh re-probes and
overwrites, --no-cache neither reads nor writes the cache. Each result says
whether it came from the cache: hit, miss, refreshed or off.

The cache is never put inside, equal to or around a directory listed in
storage.media_roots of settings.json, whatever chose it (--cache-dir, the
environment variable or the OS default): the run then continues with the cache
off and says what to change. Damaged settings only produce a warning. The
settings are read from --config-dir, else FRANKENMUX_CONFIG_DIR, else the OS
per-user config directory, as 'frankenmux settings' does.

--fingerprint also computes a content fingerprint of each file (partial-sha256-v1:
three 1 MiB samples; --fingerprint=full hashes the whole file) and stores it. If
a file with the same fingerprint was cached at another path that is now gone, it
is reported as a candidate move. Nothing is ever relinked automatically.

Human output shows "?" for a value the file does not state. Values that are
not read directly are marked (derived) or (heuristic: rule). Color fields show
their origin: (declared) when the file states them, (assumed: rule) when it
does not and mpv would assume the value by that rule, (override) when set by
the user. The probe also reads the first few video packets for HDR10+ metadata.

With --json, stdout is one array with an entry per FILE, in order:
  {"path": "...", "source": {the media model} | null, "error": "..." (on failure),
   "cache": "hit"|"miss"|"refreshed"|"off",
   "cache_state": "fresh"|"stale"|"absent"|"missing"|"unavailable"|"candidate-move",
   "cache_stale": ["size","mtime","ffprobe-version",...], "moved_from": ["..."],
   "fingerprint": {"algorithm": "...", "value": "..."}}
cache_state is what the cache knew before this run; the later fields appear only
when they apply.

--compare takes exactly two files and compares the color of the first video
stream of each, field by field: identical; differs but each side is interpreted
correctly on its own (fine for comparison); or a limitation to show the user
(an assumed field, HDR, Dolby Vision without a compatible base layer). The exit
code is 0 whatever the verdict. It also computes and stores the partial
fingerprint of both files. With --json it prints
  {"a": "...", "b": "...", "comparison": {"fields": [...], "overall": "..."},
   "a_cache": {...}, "b_cache": {...}}
where each cache entry has the fields above.
`

// cacheInfo says where a result came from. It is embedded in probeResult (so
// its fields sit beside path and source) and is the value of a_cache and
// b_cache in the --compare output.
type cacheInfo struct {
	Cache            string           `json:"cache"`
	State            string           `json:"cache_state,omitempty"`
	Stale            []string         `json:"cache_stale,omitempty"`
	MovedFrom        []string         `json:"moved_from,omitempty"`
	Fingerprint      *fingerprintInfo `json:"fingerprint,omitempty"`
	FingerprintError string           `json:"fingerprint_error,omitempty"`
}

type fingerprintInfo struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

// probeResult is one entry of the --json array.
type probeResult struct {
	Path   string        `json:"path"`
	Source *media.Source `json:"source"`
	Error  string        `json:"error,omitempty"`
	cacheInfo
}

// fingerprintFlag is --fingerprint: a boolean flag that also takes =full.
type fingerprintFlag struct{ algo string }

func (f *fingerprintFlag) String() string {
	if f == nil {
		return ""
	}
	return f.algo
}

func (f *fingerprintFlag) Set(s string) error {
	switch s {
	case "true", "partial":
		f.algo = cache.AlgoPartial
	case "full":
		f.algo = cache.AlgoFull
	case "false":
		f.algo = ""
	default:
		return fmt.Errorf("want --fingerprint, --fingerprint=partial or --fingerprint=full, not %q", s)
	}
	return nil
}

func (f *fingerprintFlag) IsBoolFlag() bool { return true }

// openCache opens the cache, or returns nil after a warning when it cannot be
// used: a cache problem never stops a probe. A directory that is inside, equal
// to or around a media root of the settings is not used (see cacheDirAllowed).
func openCache(ctx context.Context, dirFlag, configDirFlag string, stderr io.Writer) *cache.Cache {
	dir, err := cache.ResolveDir(dirFlag)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: warning: cache unavailable, continuing without it: %v\n", err)
		return nil
	}
	if !cacheDirAllowed(dir, dirFlag, configDirFlag, stderr) {
		return nil
	}
	c, err := cache.Open(ctx, dir, cache.Options{Warn: func(m string) { fmt.Fprintf(stderr, "frankenmux: warning: %s\n", m) }})
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: warning: cache unavailable, continuing without it: %v\n", err)
		return nil
	}
	return c
}

// infoFor builds the cache description of one outcome. c is nil when the cache
// is off.
func infoFor(c *cache.Cache, o cache.Outcome) cacheInfo {
	info := cacheInfo{Cache: "off"}
	if c != nil {
		info.Cache = string(o.Result.Kind)
		if info.Cache == "" {
			info.Cache = string(cache.Miss)
		}
		lk := o.Result.Lookup
		info.State, info.Stale = string(lk.State), lk.Reasons
		info.MovedFrom = lk.MovedFrom
	}
	if o.FP != nil {
		info.Fingerprint = &fingerprintInfo{Algorithm: o.FP.Algorithm, Value: o.FP.Value}
		if len(o.FP.MovedFrom) > 0 {
			info.MovedFrom = o.FP.MovedFrom
			if info.State == string(cache.Absent) || info.State == "" {
				info.State = string(cache.CandidateMove)
			}
		}
	}
	if o.FPErr != nil {
		info.FingerprintError = o.FPErr.Error()
	}
	return info
}

// warnCache reports the non-fatal cache failures of one outcome on stderr: a
// probe that could not be read from or stored in the cache, and a fingerprint
// that could not be stored. The result itself is still printed.
func warnCache(stderr io.Writer, o cache.Outcome) {
	if o.Result.CacheErr != nil {
		fmt.Fprintf(stderr, "frankenmux: warning: cache for %s: %v\n", strconv.Quote(o.Path), o.Result.CacheErr)
	}
	if o.FP != nil && o.FP.CacheErr != nil {
		fmt.Fprintf(stderr, "frankenmux: warning: cache fingerprint for %s: %v\n", strconv.Quote(o.Path), o.FP.CacheErr)
	}
}

// printCache prints the cache lines of the human output. Everything printed is
// a fixed word, a hex digest, or a quoted path.
func printCache(w io.Writer, info cacheInfo) {
	line := info.Cache
	if info.Cache != "off" && info.State != "" {
		line += " (" + info.State
		if len(info.Stale) > 0 {
			line += ": " + strings.Join(info.Stale, ", ")
		}
		line += ")"
	}
	fmt.Fprintf(w, "  cache      %s\n", line)
	if info.Fingerprint != nil {
		fmt.Fprintf(w, "  fingerprint %s %s\n", info.Fingerprint.Algorithm, info.Fingerprint.Value)
	}
	if info.FingerprintError != "" {
		fmt.Fprintf(w, "  fingerprint failed: %s\n", strconv.Quote(info.FingerprintError))
	}
	for _, p := range info.MovedFrom {
		fmt.Fprintf(w, "  candidate move: same fingerprint as %s, which is gone (not relinked)\n", strconv.Quote(p))
	}
}

// probeFlags are the options shared by probe and probe --compare.
type probeFlags struct {
	asJSON      bool
	compare     bool
	noCache     bool
	refresh     bool
	cacheDir    string
	configDir   string
	jobs        int
	fingerprint fingerprintFlag
}

func probeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var f probeFlags
	fs.BoolVar(&f.asJSON, "json", false, "print the media model as JSON")
	fs.BoolVar(&f.compare, "compare", false, "compare the color of the first video stream of two files")
	fs.BoolVar(&f.noCache, "no-cache", false, "neither read nor write the cache")
	fs.BoolVar(&f.refresh, "refresh", false, "re-probe and overwrite the cached result")
	fs.StringVar(&f.cacheDir, "cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	fs.StringVar(&f.configDir, "config-dir", "", "config directory whose settings.json lists the media roots the cache must stay out of (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	fs.IntVar(&f.jobs, "jobs", 0, "files probed at once (default min(4, CPUs))")
	fs.Var(&f.fingerprint, "fingerprint", "also compute and store a content fingerprint; =full hashes the whole file")
	fs.Usage = func() { fmt.Fprint(stderr, probeUsage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() == 0 || (f.compare && fs.NArg() != 2) || (f.noCache && f.refresh) || f.jobs < 0 {
		fs.Usage()
		return 2
	}
	var c *cache.Cache
	if !f.noCache {
		if c = openCache(ctx, f.cacheDir, f.configDir, stderr); c != nil {
			defer c.Close()
		}
	}
	if f.compare {
		return compareCommand(ctx, c, f, fs.Arg(0), fs.Arg(1), stdout, stderr)
	}
	return probeFiles(ctx, c, f, fs.Args(), stdout, stderr)
}

// probeAll runs the batch. With a nil cache the files are probed one by one,
// straight from ffprobe, and a requested fingerprint is computed but not stored.
func probeAll(ctx context.Context, c *cache.Cache, f probeFlags, paths []string, each func(int, cache.Outcome)) []cache.Outcome {
	mode := cache.UseCache
	if f.refresh {
		mode = cache.Refresh
	}
	if c != nil {
		return c.ProbeAll(ctx, paths, cache.BatchOptions{Mode: mode, Jobs: f.jobs, Fingerprint: f.fingerprint.algo, Each: each})
	}
	out := make([]cache.Outcome, len(paths))
	for i, p := range paths {
		o := cache.Outcome{Path: p}
		if ctx.Err() != nil {
			o.Err = ctx.Err()
		} else {
			o.Result.Source, o.Err = media.Probe(ctx, p)
			if o.Err == nil && f.fingerprint.algo != "" {
				abs, err := cache.Key(p)
				var v string
				if err == nil {
					v, _, err = cache.ComputeFingerprint(ctx, abs, f.fingerprint.algo)
				}
				if err != nil {
					o.FPErr = err
				} else {
					o.FP = &cache.FP{Algorithm: f.fingerprint.algo, Value: v}
				}
			}
		}
		out[i] = o
		if each != nil {
			each(i, o)
		}
	}
	return out
}

func probeFiles(ctx context.Context, c *cache.Cache, f probeFlags, paths []string, stdout, stderr io.Writer) int {
	failed := false
	var results []probeResult
	printed := 0
	probeAll(ctx, c, f, paths, func(i int, o cache.Outcome) {
		info := infoFor(c, o)
		if o.Err != nil {
			failed = true
			fmt.Fprintf(stderr, "frankenmux: probe %s: %v\n", strconv.Quote(o.Path), o.Err)
			results = append(results, probeResult{Path: o.Path, Error: o.Err.Error(), cacheInfo: info})
			return
		}
		warnCache(stderr, o)
		src := o.Result.Source
		results = append(results, probeResult{Path: o.Path, Source: &src, cacheInfo: info})
		if !f.asJSON {
			if printed > 0 {
				fmt.Fprintln(stdout)
			}
			printed++
			printSource(stdout, src)
			printCache(stdout, info)
		}
	})
	if f.asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(results); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
	}
	if failed {
		return 1
	}
	return 0
}

// The human summary prints every string that came from the file (path, title,
// language) through strconv.Quote, so escape sequences in a hostile tag cannot
// reach the terminal.

const unknown = "?"

func q(o media.Opt[string]) string {
	if v, ok := o.Get(); ok {
		return strconv.Quote(v)
	}
	return unknown
}

func word(o media.Opt[string]) string { return o.Or(unknown) }

func num[T int | int64](o media.Opt[T], format string) string {
	if v, ok := o.Get(); ok {
		return fmt.Sprintf(format, v)
	}
	return unknown
}

func seconds(o media.Opt[float64]) string {
	if v, ok := o.Get(); ok {
		return strconv.FormatFloat(v, 'f', 3, 64) + " s"
	}
	return unknown
}

func rate(o media.Opt[media.Rational]) string {
	if v, ok := o.Get(); ok {
		return v.String()
	}
	return unknown
}

func kbps(f media.Fact[int64]) string {
	v, ok := f.Get()
	if !ok {
		return unknown
	}
	s := fmt.Sprintf("%d kb/s", v/1000)
	if f.Rule != "" {
		s += " (" + f.Rule + ")"
	}
	return s
}

// basis marks a fact that was not read directly.
func basis[T any](f media.Fact[T]) string {
	switch f.Basis {
	case media.BasisDerived:
		return " (derived)"
	case media.BasisHeuristic:
		return " (heuristic: " + f.Rule + ")"
	}
	return ""
}

// flags lists the set flags. A flag whose bit the file does not state shows as
// "name=?".
func flags(names []string, facts ...media.Fact[bool]) string {
	var out []string
	for i, f := range facts {
		switch {
		case !f.Known():
			out = append(out, names[i]+"=?")
		case f.Value:
			out = append(out, names[i]+basis(f))
		}
	}
	if len(out) == 0 {
		return "-"
	}
	return strings.Join(out, " ")
}

func printSource(w io.Writer, s media.Source) {
	c := s.Container
	fmt.Fprintf(w, "%s\n", strconv.Quote(s.Path))
	fmt.Fprintf(w, "  container  %s  duration %s  start %s  size %s  bitrate %s  chapters %d\n",
		word(c.Format), seconds(c.Duration), seconds(c.Start), num(c.Size, "%d B"), bitrate(c.BitRate), len(s.Chapters))
	for _, v := range s.Video {
		dar := unknown
		if d, ok := v.DisplayAspect.Get(); ok {
			dar = d.String() + basis(v.DisplayAspect)
		}
		depth := unknown
		if d, ok := v.BitDepth.Get(); ok {
			depth = fmt.Sprintf("%d-bit%s", d, basis(v.BitDepth))
		}
		fmt.Fprintf(w, "  video #%d   %s (%s)  %sx%s  sar %s  dar %s  fps avg %s real %s  %s  %s  %s  %s\n",
			v.Index, word(v.Codec), word(v.Profile), num(v.Width, "%d"), num(v.Height, "%d"),
			rate(v.SampleAspect), dar, rate(v.AvgFrameRate), rate(v.RealFrameRate),
			word(v.FieldOrder), word(v.PixelFormat), depth, kbps(v.BitRate))
		printColor(w, v.Color)
	}
	for _, a := range s.Audio {
		fmt.Fprintf(w, "  audio #%d   %s (%s)  %s ch %s  %s Hz  %s  lang %s  title %s  [%s]\n",
			a.Index, word(a.Codec), word(a.Profile), num(a.Channels, "%d"), word(a.ChannelLayout),
			num(a.SampleRate, "%d"), kbps(a.BitRate), q(a.Language), q(a.Title),
			flags([]string{"default", "forced", "commentary", "hearing-impaired", "visual-impaired"},
				a.Default, a.Forced, a.Commentary, a.HearingImpaired, a.VisualImpaired))
	}
	for _, t := range s.Subtitles {
		format := unknown
		if f, ok := t.Format.Get(); ok {
			format = string(f) + basis(t.Format)
		}
		fmt.Fprintf(w, "  sub   #%d   %s  %s  lang %s  title %s  [%s]\n",
			t.Index, word(t.Codec), format, q(t.Language), q(t.Title),
			flags([]string{"default", "forced", "hearing-impaired"}, t.Default, t.Forced, t.HearingImpaired))
	}
	for _, o := range s.Other {
		fmt.Fprintf(w, "  other #%d   %s  %s\n", o.Index, word(o.Type), word(o.Codec))
	}
	for _, c := range s.Chapters {
		fmt.Fprintf(w, "  chapter    %s - %s  %s\n", seconds(c.Start), seconds(c.End), q(c.Title))
	}
	for _, m := range s.Warnings {
		fmt.Fprintf(w, "  warning    %s\n", strconv.Quote(m))
	}
	fmt.Fprintf(w, "  ffprobe %s  schema %d\n", word(s.FFprobeVersion), s.SchemaVersion)
}

func bitrate(o media.Opt[int64]) string {
	if v, ok := o.Get(); ok {
		return fmt.Sprintf("%d kb/s", v/1000)
	}
	return unknown
}

// printColor prints the color record: the classification, then each field with
// its origin. Everything printed is either from a fixed table or quoted.
func printColor(w io.Writer, c media.Color) {
	cl := c.Class
	kind := string(cl.Kind)
	if cl.Detail != "" {
		kind += " (" + cl.Detail + ")"
	}
	fmt.Fprintf(w, "             color  %s\n", kind)
	for _, f := range []struct {
		name string
		fact media.Fact[string]
	}{
		{"range", c.Range}, {"matrix", c.Matrix}, {"primaries", c.Primaries},
		{"transfer", c.Transfer}, {"chroma location", c.ChromaLocation},
	} {
		fmt.Fprintf(w, "                    %-16s %s\n", f.name, media.DescribeTag(f.fact))
	}
	if m, ok := c.Mastering.Get(); ok {
		fmt.Fprintf(w, "                    %-16s %s%s\n", "mastering", mastering(m), origin(c.Mastering))
	}
	if cl, ok := c.ContentLight.Get(); ok {
		fmt.Fprintf(w, "                    %-16s MaxCLL %s MaxFALL %s%s\n", "content light",
			num(cl.MaxCLL, "%d"), num(cl.MaxFALL, "%d"), origin(c.ContentLight))
	}
	if dv, ok := c.DolbyVision.Get(); ok {
		fmt.Fprintf(w, "                    %-16s profile %s level %s  bl compat id %s (%s)  rpu %s el %s bl %s%s\n", "dolby vision",
			num(dv.Profile, "%d"), num(dv.Level, "%d"), num(dv.BLCompatibilityID, "%d"), word(dv.BaseLayer),
			yesNo(dv.RPUPresent), yesNo(dv.ELPresent), yesNo(dv.BLPresent), origin(c.DolbyVision))
	}
	switch {
	case c.HDR10Plus.Known() && c.HDR10Plus.Value:
		fmt.Fprintf(w, "                    %-16s present%s\n", "hdr10+", origin(c.HDR10Plus))
	case c.HDR10Plus.Known() && cl.HDR():
		fmt.Fprintf(w, "                    %-16s not seen in the first %d video packets (assumed absent)\n", "hdr10+", media.HDR10PlusFrames)
	}
	for _, n := range c.Notes {
		fmt.Fprintf(w, "                    note: %s\n", n)
	}
}

func origin[T any](f media.Fact[T]) string {
	if f.Rule != "" {
		return "  (" + string(f.Basis) + ": " + f.Rule + ")"
	}
	return "  (" + string(f.Basis) + ")"
}

func yesNo(o media.Opt[bool]) string {
	if v, ok := o.Get(); ok {
		if v {
			return "yes"
		}
		return "no"
	}
	return unknown
}

func mastering(m media.MasteringDisplay) string {
	var parts []string
	if p, ok := m.Primaries.Get(); ok {
		parts = append(parts, fmt.Sprintf("R(%.4f,%.4f) G(%.4f,%.4f) B(%.4f,%.4f) W(%.4f,%.4f)",
			p.Red.X, p.Red.Y, p.Green.X, p.Green.Y, p.Blue.X, p.Blue.Y, p.White.X, p.White.Y))
	}
	if l, ok := m.Luminance.Get(); ok {
		parts = append(parts, fmt.Sprintf("%g-%g cd/m2", l.Min, l.Max))
	}
	if len(parts) == 0 {
		return unknown
	}
	return strings.Join(parts, " ")
}

// compareResult is the --json output of --compare.
type compareResult struct {
	A          string                `json:"a"`
	B          string                `json:"b"`
	Comparison media.ColorComparison `json:"comparison"`
	ACache     cacheInfo             `json:"a_cache"`
	BCache     cacheInfo             `json:"b_cache"`
}

// compareCommand compares the color of the first video stream of each file.
// Comparing is acting on both files, so it also fingerprints them (partial
// unless --fingerprint=full) and stores the fingerprints; with --no-cache there
// is nowhere to store them and it does not.
func compareCommand(ctx context.Context, c *cache.Cache, f probeFlags, pathA, pathB string, stdout, stderr io.Writer) int {
	if c != nil && f.fingerprint.algo == "" {
		f.fingerprint.algo = cache.AlgoPartial
	}
	outs := probeAll(ctx, c, f, []string{pathA, pathB}, nil)
	var colors [2]media.Color
	var infos [2]cacheInfo
	for i, o := range outs {
		if o.Err != nil {
			fmt.Fprintf(stderr, "frankenmux: probe %s: %v\n", strconv.Quote(o.Path), o.Err)
			return 1
		}
		warnCache(stderr, o)
		if len(o.Result.Source.Video) == 0 {
			fmt.Fprintf(stderr, "frankenmux: %s has no video stream\n", strconv.Quote(o.Path))
			return 1
		}
		colors[i] = o.Result.Source.Video[0].Color
		infos[i] = infoFor(c, o)
	}
	res := media.CompareColor(colors[0], colors[1])
	if f.asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(compareResult{A: pathA, B: pathB, Comparison: res, ACache: infos[0], BCache: infos[1]}); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "A  %s\nB  %s\n(first video stream of each)\n\n", strconv.Quote(pathA), strconv.Quote(pathB))
	for _, fr := range res.Fields {
		fmt.Fprintf(stdout, "%-16s %s\n    A: %s\n    B: %s\n    %s\n", fr.Field, strings.ToUpper(string(fr.Verdict)), fr.A, fr.B, fr.Why)
	}
	fmt.Fprintf(stdout, "\noverall: %s\n\nA:\n", strings.ToUpper(string(res.Overall)))
	printCache(stdout, infos[0])
	fmt.Fprintf(stdout, "B:\n")
	printCache(stdout, infos[1])
	return 0
}
