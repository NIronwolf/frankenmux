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
	"unicode"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

const pairUsage = `usage: frankenmux pair add [--title T] [--json] [--] A B
       frankenmux pair ls [--json]
       frankenmux pair show [--json] [--no-cache] [--original-language L] ID
       frankenmux pair open [--wait] [--comparator PATH] [--no-cache] ID
       frankenmux pair archive ID
       frankenmux pair unarchive ID

A pair is two media files to compare, kept in frankenmux.db (per-user data
directory; override with --data-dir or FRANKENMUX_DATA_DIR). Media files are
never written. Options may come before or after the file names; use -- before a
file name that starts with a dash.

add      Both files must exist, be regular files and differ. They are stored as
         absolute cleaned paths. Adding the same two files again, in either
         order, prints the existing pair and changes nothing (--title is then
         ignored).
ls       Every pair, archived ones included, in the order they were added.
show     Both files side by side: what ffprobe declares (through the probe
         cache; a missing file shows its last cached probe) and the file state:
           ok           as recorded
           changed      size or modification time differs from what was recorded
           missing      the file is gone
           unavailable  it cannot be checked now (unmounted share, permissions)
         Then the component table: every video, audio and subtitle component and
         the chapters of both files, each with a role, the reasons (fact, heuristic
         or judgment), what your preservation preferences say to do with it (keep,
         not needed, HELD for review; video is always your choice), what keeping
         only A or only B would lose, and advisory context (codec, bit rate, size,
         release labels) that never ranks a video. It is computed from the cached
         probes, so changing a preference ('frankenmux settings set') updates it
         without probing again. --original-language L gives the film's original
         language. 'frankenmux recommend A B' does the same for two files that
         are not a pair.
open     Check both files, then launch frankenmux-wipe A B (found next to this
         program or on PATH) and mark the pair opened. Fingerprinting never delays
         playback: after the comparator has started, the partial fingerprint of
         both files is computed (reading 3 MiB of each, read-only) and recorded
         with the file state it was computed for; a fingerprint that fails is
         reported and not recorded. The comparator is started detached; the
         command returns once fingerprinting is done. --wait waits for the
         comparator and shows its output; Ctrl-C then stops it and exits 130.
         If the comparator cannot be found the pair is still marked opened. A
         missing or unavailable file stops the command: nothing is launched or
         marked opened.
archive  Hide the pair from the queue. Only frankenmux.db changes; no file is touched.
unarchive  Put it back.

With --json, add, ls and show print the pair objects documented in
internal/inventory/view.go; field names are stable.
`

const queueUsage = `usage: frankenmux queue [--actionable] [--all] [--json]
       frankenmux queue next [--json]
       frankenmux queue probe [--jobs N] [--refresh]

queue    List the pairs with their state, and the progress ("12 of 40 decided").
         States: new, opened, decided, needs reconsideration, source missing,
         source unavailable. A pair whose file is gone shows that even if it was
         decided. Archived pairs are hidden unless --all. --actionable also
         hides decided pairs. Progress counts every pair that is not archived.
         A pair is decided once 'frankenmux decide' saved a decision other than
         unresolved. It is flagged 'needs reconsideration', with the reasons, when
         a source's identity changed or the file is missing, or when the
         preferences changed and the proposal for that pair is now different. A
         pair with a missing file shows 'source missing' and carries the same
         flag. The flag is worked out on every run and changes nothing.
next     Print the next actionable pair after the one opened most recently
         (resuming across runs), wrapping to the start. Pairs whose files are
         missing or unavailable are skipped, since they cannot be opened.
         Prints nothing and exits 0 when nothing is actionable.
probe    Probe every source of every queued pair through the probe cache, with a
         progress line on stderr. Files that are missing or unavailable are
         skipped. Ctrl-C stops promptly (exit 130); running it again continues,
         because finished probes are cached.

All three accept --data-dir; queue and queue next accept --config-dir (the
preferences decisions are checked against). Media files are only read.
`

// parseInterleaved parses flags and returns the positional arguments in order,
// accepting flags before, between and after them; everything after a lone --
// is positional.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var tail []string
	for i, a := range args {
		if a == "--" {
			args, tail = args[:i], args[i+1:]
			break
		}
	}
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		pos = append(pos, rest[0])
		args = rest[1:]
	}
	return append(pos, tail...), nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func parsePairID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%q is not a pair id (a positive number, see `frankenmux pair ls`)", s)
	}
	return id, nil
}

// pairFlags creates a flag set with the options every pair command has.
func newFlags(name string, stderr io.Writer, usage string) (*flag.FlagSet, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "data directory (default: the OS per-user data directory; env FRANKENMUX_DATA_DIR)")
	fs.Usage = func() { fmt.Fprint(stderr, usage); fs.PrintDefaults() }
	return fs, dataDir
}

func pairCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, pairUsage)
		return 2
	}
	switch args[0] {
	case "add":
		return pairAdd(ctx, args[1:], stdout, stderr)
	case "ls", "list":
		return pairLs(ctx, args[1:], stdout, stderr)
	case "show":
		return pairShow(ctx, args[1:], stdout, stderr)
	case "open":
		return pairOpen(ctx, args[1:], stdout, stderr)
	case "archive":
		return pairArchive(ctx, args[1:], true, stdout, stderr)
	case "unarchive":
		return pairArchive(ctx, args[1:], false, stdout, stderr)
	case "-h", "-help", "--help":
		fmt.Fprint(stderr, pairUsage)
		return 0
	}
	fmt.Fprintf(stderr, "frankenmux: unknown pair command %q\n\n%s", args[0], pairUsage)
	return 2
}

// parse runs parseInterleaved and turns the outcome into an exit code: ok is
// false when the caller must return code.
func parse(fs *flag.FlagSet, args []string) (pos []string, code int, ok bool) {
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, 0, false
		}
		return nil, 2, false
	}
	return pos, 0, true
}

func pairAdd(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("pair add", stderr, pairUsage)
	title := fs.String("title", "", "free-text title for the pair")
	asJSON := fs.Bool("json", false, "print the pair as JSON")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fs.Usage()
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, created, err := inventory.Add(ctx, s, pos[0], pos[1], *title)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair add: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, inventory.ListJSON(p)); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	if created {
		fmt.Fprintf(stdout, "pair %d added\n", p.ID)
	} else {
		fmt.Fprintf(stdout, "pair %d already exists; nothing changed\n", p.ID)
	}
	printPairHeader(stdout, p, "")
	return 0
}

// printPairHeader prints a pair's id line (with state if given) and its two paths.
func printPairHeader(w io.Writer, p store.Pair, state string) {
	line := fmt.Sprintf("#%d", p.ID)
	if state != "" {
		line += "  " + state
	}
	if p.Archived && state != string(inventory.StateArchived) {
		line += "  [archived]"
	}
	if p.Title != "" {
		line += "  " + quoteText(p.Title)
	}
	fmt.Fprintln(w, line)
	fmt.Fprintf(w, "      A  %s\n      B  %s\n", quoteText(p.A.Path), quoteText(p.B.Path))
}

func pairLs(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("pair ls", stderr, pairUsage)
	asJSON := fs.Bool("json", false, "print the pairs as a JSON array")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 0 {
		fs.Usage()
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	pairs, err := s.ListPairs(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair ls: %v\n", err)
		return 1
	}
	if *asJSON {
		out := make([]inventory.PairJSON, 0, len(pairs))
		for _, p := range pairs {
			out = append(out, inventory.ListJSON(p))
		}
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	for _, p := range pairs {
		printPairHeader(stdout, p, "")
	}
	return 0
}

func pairArchive(ctx context.Context, args []string, archive bool, stdout, stderr io.Writer) int {
	name := "pair unarchive"
	if archive {
		name = "pair archive"
	}
	fs, dataDir := newFlags(name, stderr, pairUsage)
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return 2
	}
	id, err := parsePairID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: %s: %v\n", name, err)
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	if err := s.SetPairArchived(ctx, id, archive); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(stderr, "frankenmux: %s: no pair with id %d\n", name, id)
		} else {
			fmt.Fprintf(stderr, "frankenmux: %s: %v\n", name, err)
		}
		return 1
	}
	if archive {
		fmt.Fprintf(stdout, "pair %d archived (hidden from the queue; no file was touched)\n", id)
	} else {
		fmt.Fprintf(stdout, "pair %d is back in the queue\n", id)
	}
	return 0
}

// showProbe is what `pair show` knows about one side's probe.
type showProbe struct {
	Source *media.Source `json:"source"`
	// Origin: hit, miss, refreshed, off (probed, cache not used), last-known
	// (the file is not readable; this is the cached probe from earlier) or none.
	Origin     string   `json:"origin"`
	CacheState string   `json:"cache_state,omitempty"`
	CacheStale []string `json:"cache_stale,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// showJSON is the --json output of `pair show`.
type showJSON struct {
	Pair   inventory.PairJSON `json:"pair"`
	Probes struct {
		A showProbe `json:"a"`
		B showProbe `json:"b"`
	} `json:"probes"`
	// Proposal is the component inventory and the preference-driven proposal
	// (see internal/recommend). Absent when either side has no probe;
	// ProposalNote then says why.
	Proposal     *proposalJSON `json:"proposal,omitempty"`
	ProposalNote string        `json:"proposal_note,omitempty"`
}

func pairShow(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("pair show", stderr, pairUsage)
	asJSON := fs.Bool("json", false, "print the pair and both probes as JSON")
	noCache := fs.Bool("no-cache", false, "neither read nor write the probe cache")
	cacheDir := fs.String("cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	configDir := fs.String("config-dir", "", "config directory whose settings.json lists the media roots the cache must stay out of (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	orig := fs.String("original-language", "", "the film's original language (a code such as jpn, or a name), for the proposal")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return 2
	}
	id, err := parsePairID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair show: %v\n", err)
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, err := s.GetPair(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(stderr, "frankenmux: pair show: no pair with id %d\n", id)
		} else {
			fmt.Fprintf(stderr, "frankenmux: pair show: %v\n", err)
		}
		return 1
	}
	dec, ok := openDecider(ctx, s, *configDir, "pair show", stderr)
	if !ok {
		return 1
	}
	q, err := inventory.Build(ctx, []store.Pair{p}, inventory.Checker{}, dec)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair show: %v\n", err)
		return 1
	}
	e := q[0]
	var c *cache.Cache
	if !*noCache {
		if c = openCache(ctx, *cacheDir, *configDir, stderr); c != nil {
			defer c.Close()
		}
	}
	probes := probeSides(ctx, c, e, stderr)
	prop, note, code := showProposal(*configDir, *orig, probes, stderr)
	if code != 0 {
		return code
	}
	if *asJSON {
		var out showJSON
		out.Pair = e.JSON()
		out.Probes.A, out.Probes.B = probes[0], probes[1]
		out.Proposal, out.ProposalNote = prop, note
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	printShow(stdout, e, probes)
	fmt.Fprintln(stdout)
	if prop == nil {
		fmt.Fprintf(stdout, "Components  not shown: %s\n", note)
		return 0
	}
	if probes[0].Origin == "last-known" || probes[1].Origin == "last-known" {
		fmt.Fprintln(stdout, "Components  (a side whose file cannot be read now is shown from its last cached probe)")
	}
	printProposal(stdout, *prop)
	return 0
}

// showProposal builds the proposal for a pair from its two probes and the
// preferences. It returns a nil proposal, with a note saying why, when a side
// has no probe. Exit code 2 is for a bad --original-language, 1 for settings
// that cannot be found at all; both are 0 otherwise.
func showProposal(configDir, orig string, probes [2]showProbe, stderr io.Writer) (*proposalJSON, string, int) {
	var missing []string
	for i, name := range [2]string{"A", "B"} {
		if probes[i].Source == nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, "no probe for " + strings.Join(missing, " and ") + " (the file could not be probed and has no cached probe)", 0
	}
	st, err := loadPreferences(configDir, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair show: %v\n", err)
		return nil, "", 1
	}
	prop, err := propose(st, *probes[0].Source, *probes[1].Source, orig)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair show: %v\n", err)
		return nil, "", 2
	}
	return &prop, "", 0
}

// probeSides probes the sides that can be read (one batch, through the cache),
// and recalls the last cached probe of the ones that cannot.
func probeSides(ctx context.Context, c *cache.Cache, e inventory.Entry, stderr io.Writer) [2]showProbe {
	var out [2]showProbe
	var paths []string
	var idx []int
	for i, st := range [2]inventory.SourceStatus{e.A, e.B} {
		if st.File.Usable() {
			paths = append(paths, st.Source.Path)
			idx = append(idx, i)
			continue
		}
		out[i] = showProbe{Origin: "none"}
		if c != nil {
			if lk, err := c.Lookup(ctx, st.Source.Path); err == nil && lk.Entry != nil && lk.Entry.Source.SchemaVersion != -1 {
				src := lk.Entry.Source
				src.Path = st.Source.Path
				out[i] = showProbe{Source: &src, Origin: "last-known"}
			}
		}
	}
	if len(paths) > 0 {
		outs := probeAll(ctx, c, probeFlags{jobs: len(paths)}, paths, nil)
		for k, o := range outs {
			warnCache(stderr, o)
			info := infoFor(c, o)
			sp := showProbe{Origin: info.Cache, CacheState: info.State, CacheStale: info.Stale}
			if o.Err != nil {
				sp.Origin, sp.Error = "none", o.Err.Error()
			} else {
				src := o.Result.Source
				sp.Source = &src
			}
			out[idx[k]] = sp
		}
	}
	return out
}

// printShow prints the pair and its two sides in two columns.
func printShow(w io.Writer, e inventory.Entry, probes [2]showProbe) {
	p := e.Pair
	fmt.Fprintf(w, "pair %d  %s", p.ID, e.State)
	if p.Title != "" {
		fmt.Fprintf(w, "  %s", quoteText(p.Title))
	}
	fmt.Fprintf(w, "\ncreated %s UTC", p.Created.Format("2006-01-02 15:04:05"))
	if p.Opened() {
		fmt.Fprintf(w, "   last opened %s UTC", p.LastOpened.Format("2006-01-02 15:04:05"))
	} else {
		fmt.Fprint(w, "   never opened")
	}
	fmt.Fprintln(w)
	printDecisionLines(w, e)
	fmt.Fprintf(w, "\nA  %s\nB  %s\n\n", quoteText(p.A.Path), quoteText(p.B.Path))
	cols := [2][]string{sideLines(e.A, probes[0]), sideLines(e.B, probes[1])}
	width := 0
	for _, l := range cols[0] {
		width = max(width, utf8.RuneCountInString(l))
	}
	fmt.Fprintf(w, "%s   %s\n", pad("A", width), "B")
	for i := 0; i < max(len(cols[0]), len(cols[1])); i++ {
		var l, r string
		if i < len(cols[0]) {
			l = cols[0][i]
		}
		if i < len(cols[1]) {
			r = cols[1][i]
		}
		fmt.Fprintf(w, "%s   %s\n", pad(l, width), r)
	}
}

func pad(s string, width int) string {
	if n := utf8.RuneCountInString(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// sideLines is the summary of one side. Everything that came from the file is
// quoted, like the probe output, so a hostile tag cannot reach the terminal.
func sideLines(st inventory.SourceStatus, pr showProbe) []string {
	file := string(st.File)
	switch st.File {
	case inventory.FileChanged:
		file += " (" + strings.Join(st.ChangedBy, ", ") + " differ from the record)"
	case inventory.FileMissing, inventory.FileUnavailable:
		file += " (" + quoteText(st.Why) + ")"
	}
	lines := []string{"file         " + file}
	if st.Source.Fingerprint != "" {
		fp := st.Source.Fingerprint
		lines = append(lines, "fingerprint  "+st.Source.FingerprintAlgorithm+" "+fp[:min(12, len(fp))]+"…")
	} else {
		lines = append(lines, "fingerprint  not computed yet (opening the pair does it)")
	}
	switch {
	case pr.Error != "":
		lines = append(lines, "probe        failed: "+quoteText(pr.Error))
	case pr.Origin == "last-known":
		lines = append(lines, "probe        last cached probe (the file cannot be read now)")
	case pr.Source == nil:
		lines = append(lines, "probe        none")
	default:
		line := "probe        " + pr.Origin
		if pr.CacheState != "" {
			line += " (" + pr.CacheState + ")"
		}
		lines = append(lines, line)
	}
	if pr.Source != nil {
		lines = append(lines, sourceSummary(*pr.Source)...)
	}
	return lines
}

// sourceSummary is a compact, column-friendly description of a probed file. The
// full output of `frankenmux probe` has more.
func sourceSummary(s media.Source) []string {
	c := s.Container
	lines := []string{fmt.Sprintf("container    %s  %s  %s  %s",
		word(c.Format), seconds(c.Duration), num(c.Size, "%d B"), bitrate(c.BitRate))}
	for _, v := range s.Video {
		depth := unknown
		if d, ok := v.BitDepth.Get(); ok {
			depth = fmt.Sprintf("%d-bit", d)
		}
		lines = append(lines, fmt.Sprintf("video #%d     %s %sx%s  %s fps  %s %s  color %s",
			v.Index, word(v.Codec), num(v.Width, "%d"), num(v.Height, "%d"), rate(v.AvgFrameRate),
			word(v.PixelFormat), depth, v.Color.Class.Kind))
	}
	for _, a := range s.Audio {
		lines = append(lines, fmt.Sprintf("audio #%d     %s %s ch (%s)  lang %s  title %s  [%s]",
			a.Index, word(a.Codec), num(a.Channels, "%d"), word(a.ChannelLayout), q(a.Language), q(a.Title),
			flags([]string{"default", "forced", "commentary", "hearing-impaired", "visual-impaired"},
				a.Default, a.Forced, a.Commentary, a.HearingImpaired, a.VisualImpaired)))
	}
	for _, t := range s.Subtitles {
		lines = append(lines, fmt.Sprintf("sub #%d       %s  lang %s  title %s  [%s]",
			t.Index, word(t.Codec), q(t.Language), q(t.Title),
			flags([]string{"default", "forced", "hearing-impaired"}, t.Default, t.Forced, t.HearingImpaired)))
	}
	lines = append(lines, fmt.Sprintf("chapters     %d", len(s.Chapters)))
	for _, m := range s.Warnings {
		lines = append(lines, "warning      "+quoteText(m))
	}
	return lines
}

// quoteText wraps s in plain double quotes for human output. Unlike
// strconv.Quote it leaves backslashes and quotes alone, so a Windows path reads
// as the path (C:\media\a.mkv, not C:\\media\\a.mkv). Control characters and
// invalid UTF-8 are still escaped, so a hostile file name cannot move the
// cursor or recolor the terminal. JSON output does its own escaping.
func quoteText(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			if r == utf8.RuneError {
				if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
					fmt.Fprintf(&b, `\x%02x`, s[i])
					continue
				}
			}
			q := strconv.QuoteRune(r) // 'x' with Go escapes
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}
