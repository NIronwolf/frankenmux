// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/decision"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

func queueCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "next":
			return queueNext(ctx, args[1:], stdout, stderr)
		case "probe":
			return queueProbe(ctx, args[1:], stdout, stderr)
		}
	}
	return queueList(ctx, args, stdout, stderr)
}

// openDecider reads the preferences in use now (settings.json from --config-dir,
// else the environment or the OS default; warnings on stderr, nothing changed)
// and the current decision of every pair. It prints the reason and returns false
// when it cannot.
func openDecider(ctx context.Context, s *store.Store, configDir, cmd string, stderr io.Writer) (inventory.Decider, bool) {
	prefs, err := loadPreferences(configDir, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: %s: %v\n", cmd, err)
		return nil, false
	}
	d, err := decision.NewDecider(ctx, s, prefs)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: %s: %v\n", cmd, err)
		return nil, false
	}
	return d, true
}

// loadQueue reads the pairs and checks their files; d says which are decided and
// which need reconsideration. Cancelling ctx stops it before the next source is
// checked. With skipArchived the archived pairs are left out, and so are their
// files.
func loadQueue(ctx context.Context, s *store.Store, skipArchived bool, d inventory.Decider) (inventory.Queue, error) {
	pairs, err := s.ListPairs(ctx)
	if err != nil {
		return nil, err
	}
	if skipArchived {
		live := pairs[:0:0]
		for _, p := range pairs {
			if !p.Archived {
				live = append(live, p)
			}
		}
		pairs = live
	}
	return inventory.Build(ctx, pairs, sourceChecker, d)
}

// queueFailed reports a failed queue load: exit 130 if it was cancelled.
func queueFailed(ctx context.Context, cmd string, err error, stderr io.Writer) int {
	if ctx.Err() != nil {
		fmt.Fprintf(stderr, "frankenmux: %s: cancelled while checking the source files\n", cmd)
		return 130
	}
	fmt.Fprintf(stderr, "frankenmux: %s: %v\n", cmd, err)
	return 1
}

// printDecisionLines prints a pair's saved decision and, if it carries the
// reconsideration flag, why. A pair with no saved decision prints nothing.
func printDecisionLines(w io.Writer, e inventory.Entry) {
	v := e.Verdict
	if v.DecisionID == 0 {
		return
	}
	what := v.Outcome
	if v.Target != "" {
		what += " " + v.Target
	}
	line := fmt.Sprintf("      decision  %s (number %d for this pair)", what, v.Seq)
	if v.Outcome == "removal-candidate" || v.Outcome == "restore-candidate" {
		line += "; a label only, no file is touched"
	}
	fmt.Fprintln(w, line)
	for _, r := range v.Reasons {
		fmt.Fprintf(w, "      needs reconsideration: %s\n", r)
	}
}

func printEntry(w io.Writer, e inventory.Entry) {
	printPairHeader(w, e.Pair, string(e.State))
	printDecisionLines(w, e)
	for _, st := range []struct {
		role string
		s    inventory.SourceStatus
	}{{"A", e.A}, {"B", e.B}} {
		if st.s.File != inventory.FileOK {
			fmt.Fprintf(w, "      %s is %s\n", st.role, st.s.File)
		}
	}
}

func queueList(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("queue", stderr, queueUsage)
	actionable := fs.Bool("actionable", false, "hide decided pairs")
	all := fs.Bool("all", false, "include archived pairs")
	asJSON := fs.Bool("json", false, "print the progress and the pairs as JSON")
	configDir := fs.String("config-dir", "", "config directory with settings.json, whose preferences decisions are checked against (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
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
	dec, ok := openDecider(ctx, s, *configDir, "queue", stderr)
	if !ok {
		return 1
	}
	q, err := loadQueue(ctx, s, false, dec)
	if err != nil {
		return queueFailed(ctx, "queue", err, stderr)
	}
	shown := q.Filter(*actionable, *all)
	if *asJSON {
		if err := writeJSON(stdout, q.JSON(shown)); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	prog := q.Progress()
	line := prog.String()
	if prog.Reconsider > 0 {
		verb := "needs"
		if prog.Reconsider > 1 {
			verb = "need"
		}
		line += fmt.Sprintf(", %d %s reconsideration", prog.Reconsider, verb)
	}
	if *actionable {
		line += fmt.Sprintf(", %d actionable", len(shown))
	}
	fmt.Fprintln(stdout, line)
	for _, e := range shown {
		printEntry(stdout, e)
	}
	return 0
}

func queueNext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("queue next", stderr, queueUsage)
	asJSON := fs.Bool("json", false, "print the pair as JSON (null when nothing is actionable)")
	configDir := fs.String("config-dir", "", "config directory with settings.json, whose preferences decisions are checked against (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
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
	dec, ok := openDecider(ctx, s, *configDir, "queue next", stderr)
	if !ok {
		return 1
	}
	q, err := loadQueue(ctx, s, false, dec)
	if err != nil {
		return queueFailed(ctx, "queue next", err, stderr)
	}
	e, skipped, found := q.Next()
	if skipped > 0 {
		fmt.Fprintf(stderr, "frankenmux: %d actionable pair(s) skipped because a source file is missing or unavailable (see `frankenmux queue`)\n", skipped)
	}
	if *asJSON {
		var v any
		if found {
			v = e.JSON()
		}
		if err := writeJSON(stdout, v); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	if !found {
		fmt.Fprintln(stderr, "frankenmux: nothing to review: no actionable pair can be opened")
		return 0
	}
	printEntry(stdout, e)
	return 0
}

// probeTally counts the outcomes of a queue probe.
type probeTally struct {
	Total, Done                       int
	Hit, Miss, Refreshed, Failed, Cut int // Cut: cancelled before it finished
}

func (t probeTally) String() string {
	return fmt.Sprintf("%d of %d probed (%d from cache, %d new, %d failed)", t.Done, t.Total, t.Hit, t.Miss+t.Refreshed, t.Failed)
}

// probeQueued probes paths through the cache and calls each, in order, after
// every path that finished, with the tally so far. Cancelling ctx stops promptly: the paths not
// finished are counted in Cut, and finished probes stay cached, so a later run
// continues where this one stopped.
func probeQueued(ctx context.Context, c *cache.Cache, paths []string, jobs int, refresh bool, each func(o cache.Outcome, t probeTally)) probeTally {
	mode := cache.UseCache
	if refresh {
		mode = cache.Refresh
	}
	t := probeTally{Total: len(paths)}
	c.ProbeAll(ctx, paths, cache.BatchOptions{Mode: mode, Jobs: jobs, Each: func(_ int, o cache.Outcome) {
		switch {
		case o.Err != nil && ctx.Err() != nil:
			// Whatever failed after the cancel was cut short by it (a killed
			// ffprobe does not report ctx's error itself).
			t.Cut++
			return
		case o.Err != nil:
			t.Done++
			t.Failed++
		default:
			t.Done++
			switch o.Result.Kind {
			case cache.Hit:
				t.Hit++
			case cache.Refreshed:
				t.Refreshed++
			default:
				t.Miss++
			}
		}
		if each != nil {
			each(o, t)
		}
	}})
	return t
}

// progressLine writes the probe progress to w: one rewritten line on a
// terminal, one line per file otherwise (a log).
type progressLine struct {
	w     io.Writer
	tty   bool
	dirty bool
}

func newProgressLine(w io.Writer) *progressLine {
	f, ok := w.(*os.File)
	tty := false
	if ok {
		if fi, err := f.Stat(); err == nil {
			tty = fi.Mode()&os.ModeCharDevice != 0
		}
	}
	return &progressLine{w: w, tty: tty}
}

func (p *progressLine) update(t probeTally, path string) {
	if p.tty {
		fmt.Fprintf(p.w, "\r\x1b[Kprobing %d/%d  %s", t.Done+t.Cut, t.Total, quoteText(path))
		p.dirty = true
		return
	}
	fmt.Fprintf(p.w, "probing %d/%d  %s\n", t.Done+t.Cut, t.Total, quoteText(path))
}

// note prints a message on its own line, clearing the progress line first.
func (p *progressLine) note(format string, a ...any) {
	p.finish()
	fmt.Fprintf(p.w, format+"\n", a...)
}

func (p *progressLine) finish() {
	if p.dirty {
		fmt.Fprint(p.w, "\r\x1b[K")
		p.dirty = false
	}
}

func queueProbe(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("queue probe", stderr, queueUsage)
	jobs := fs.Int("jobs", 0, "files probed at once (default min(4, CPUs))")
	refresh := fs.Bool("refresh", false, "re-probe and overwrite the cached results")
	cacheDir := fs.String("cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	configDir := fs.String("config-dir", "", "config directory whose settings.json lists the media roots the cache must stay out of (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 0 || *jobs < 0 {
		fs.Usage()
		return 2
	}
	// Opening the database and the cache is quick and not worth interrupting.
	// Checking the source files is not: on a slow share it can take long, so it
	// stays cancellable (it stops before the next file).
	setup := context.WithoutCancel(ctx)
	s, ok := openStore(setup, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	// Which pairs are decided is not what a probe run needs; only archived pairs
	// are left out.
	q, err := loadQueue(ctx, s, true, inventory.NoDecisions{})
	if err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(stdout, "cancelled while checking the source files; nothing was probed. Run it again to continue.")
		}
		return queueFailed(ctx, "queue probe", err, stderr)
	}
	// Every source of every queued (not archived) pair, once each, in queue order.
	var paths []string
	seen := map[string]bool{}
	skipped := 0
	for _, e := range q {
		if e.State == inventory.StateArchived {
			continue
		}
		for _, st := range []inventory.SourceStatus{e.A, e.B} {
			if seen[st.Source.Path] {
				continue
			}
			seen[st.Source.Path] = true
			if st.File.Usable() {
				paths = append(paths, st.Source.Path)
			} else {
				skipped++
			}
		}
	}
	c := openCache(setup, *cacheDir, *configDir, stderr)
	if c == nil {
		fmt.Fprintln(stderr, "frankenmux: queue probe: the probe cache is the whole point of this command and it is unavailable")
		return 1
	}
	defer c.Close()
	prog := newProgressLine(stderr)
	t := probeQueued(ctx, c, paths, *jobs, *refresh, func(o cache.Outcome, t probeTally) {
		if o.Err != nil {
			prog.note("frankenmux: probe %s: %v", quoteText(o.Path), o.Err)
		}
		warnCache(stderr, o)
		prog.update(t, o.Path)
	})
	prog.finish()
	if skipped > 0 {
		fmt.Fprintf(stdout, "%d source(s) skipped: file missing or unavailable\n", skipped)
	}
	if t.Cut > 0 || ctx.Err() != nil {
		fmt.Fprintf(stdout, "cancelled: %s; %d not started or interrupted. Run it again to continue: finished probes are cached.\n", t, t.Cut)
		return 130
	}
	fmt.Fprintf(stdout, "%s\n", t)
	if t.Failed > 0 {
		return 1
	}
	return 0
}
