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

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

const probeUsage = `usage: frankenmux probe [--json] [--] FILE...

Read each FILE with ffprobe and print what it declares. Files are only read.
A failure on one file is reported and the next file is still probed; the exit
code is 1 if any file failed, 2 for a usage error. Use -- before a file name
that starts with a dash.

Human output shows "?" for a value the file does not state. Values that are
not read directly are marked (derived) or (heuristic: rule).

With --json, stdout is one array with an entry per FILE, in order:
  {"path": "...", "source": {the media model} | null, "error": "..." (on failure)}
`

// probeResult is one entry of the --json array.
type probeResult struct {
	Path   string        `json:"path"`
	Source *media.Source `json:"source"`
	Error  string        `json:"error,omitempty"`
}

func probeCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the media model as JSON")
	fs.Usage = func() { fmt.Fprint(stderr, probeUsage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}
	failed := false
	var results []probeResult
	for i, path := range fs.Args() {
		src, err := media.Probe(ctx, path)
		if err != nil {
			failed = true
			fmt.Fprintf(stderr, "frankenmux: probe %s: %v\n", strconv.Quote(path), err)
			results = append(results, probeResult{Path: path, Error: err.Error()})
			continue
		}
		results = append(results, probeResult{Path: path, Source: &src})
		if !*asJSON {
			if i > 0 {
				fmt.Fprintln(stdout)
			}
			printSource(stdout, src)
		}
	}
	if *asJSON {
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
		fmt.Fprintf(w, "             color range %s  matrix %s  primaries %s  transfer %s\n",
			word(v.Color.Range), word(v.Color.Space), word(v.Color.Primaries), word(v.Color.Transfer))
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
