// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/decision"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

const decideUsage = `usage: frankenmux decide [options] ID [OUTCOME]
       frankenmux decision show [--json] [--seq N] ID
       frankenmux decision history [--json] ID

decide  Save a decision about pair ID (see 'frankenmux pair ls'). OUTCOME is one of
          merge              one combined file from the components you select
          keep-both          both releases stay
          restore-candidate  the release given by --target is a candidate to restore
          removal-candidate  the release given by --target is a candidate for removal
          unresolved         you cannot decide yet; the pair stays in the queue
          skip               leave the pair alone
        The two candidate outcomes are labels. Nothing is deleted, moved or replaced:
        no outcome touches a media file. With any of --video, --audio, --subs or
        --chapters the outcome is merge and may be left out.

        Components are named by side and ffprobe stream index, as 'frankenmux pair
        show' lists them:
          --video A          the one video (A or B; A:N when the file has several)
          --audio A:1,B:2    audio streams, in the order they should appear
          --subs B:3         subtitle streams
          --chapters A       chapters from A or from B
        A merge needs exactly one video: frankenmux never picks one for you. Every
        selection is checked against the probed components of both files.

        --note TEXT          free text kept with the decision
        --override S:K:N:F=V your judgment about a stream, repeatable. S is the side,
                             K is audio or subtitle, N the stream index and F is
                             language or role: A:audio:1:language=eng,
                             B:subtitle:3:role=sdh. Roles: main-audio, commentary, dub,
                             audio-description (audio); forced-subs, sdh, full-subs
                             (subtitles). Overrides are recorded as judgments and are
                             not facts read from the file; they do not change the
                             proposal.
        --target A|B         the release a restore or removal label is about
        --original-language L  the film's original language, as for 'pair show'

        The decision copies its evidence into frankenmux.db: both probes, the ffprobe,
        frankenmux and schema versions, the preferences revision, hash and a snapshot
        of the preservation preferences, the comparison profile, both source
        identities, and the partial fingerprint of both files (computed now, reading
        3 MiB of each, read-only, when frankenmux.db does not have it). Clearing the
        cache never removes it.

        Decisions are append-only. A new decision for the pair supersedes the
        previous one; both stay. Nothing rewrites a saved decision. Both files must
        be readable now: nothing is saved for a missing or unavailable file.

decision show     Print the pair's current decision with its evidence, or the Nth
                  with --seq N. For the current one it also says whether it needs
                  reconsideration now, and why. --json prints the full document,
                  including both probes.
decision history  List every decision of the pair, oldest first, with what
                  superseded what. --json prints the same without the probes.

A decided pair is flagged 'needs reconsideration' in 'frankenmux queue' when a
source's identity changed or the file is missing, or when the preferences changed
and the proposal for this pair is now different. The flag is worked out on every
run, is never stored and changes nothing.

Also accepted: --data-dir, --cache-dir, --config-dir, --no-cache (decide); the
cache is only read and written for probes.
`

// selectionFlags is a repeatable flag.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ", ") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// onceFlag is a string flag that refuses to be given twice, so that
// `--video A --video B` is an error instead of silently keeping B.
type onceFlag struct {
	p   *string
	set bool
}

func (o *onceFlag) String() string {
	if o == nil || o.p == nil {
		return ""
	}
	return *o.p
}

func (o *onceFlag) Set(v string) error {
	if o.set {
		return errors.New("given more than once")
	}
	o.set = true
	*o.p = v
	return nil
}

func decideCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("decide", stderr, decideUsage)
	var f decision.Flags
	var overrides multiFlag
	fs.Var(&onceFlag{p: &f.Video}, "video", "the video to keep: A, B, or A:N")
	fs.Var(&onceFlag{p: &f.Audio}, "audio", "audio streams to keep, like A:1,B:2")
	fs.Var(&onceFlag{p: &f.Subs}, "subs", "subtitle streams to keep, like B:3")
	fs.Var(&onceFlag{p: &f.Chapters}, "chapters", "the side to take chapters from: A or B")
	fs.Var(&onceFlag{p: &f.Note}, "note", "free text kept with the decision")
	fs.Var(&onceFlag{p: &f.Target}, "target", "the release a restore-candidate or removal-candidate label is about: A or B")
	fs.Var(&overrides, "override", "a judgment about a stream, like A:audio:1:language=eng (repeatable)")
	fs.Var(&onceFlag{p: &f.OriginalLanguage}, "original-language", "the film's original language (a code such as jpn, or a name)")
	asJSON := fs.Bool("json", false, "print the saved decision as JSON (without the probes)")
	noCache := fs.Bool("no-cache", false, "neither read nor write the probe cache")
	cacheDir := fs.String("cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	configDir := fs.String("config-dir", "", "config directory with settings.json (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) < 1 || len(pos) > 2 {
		fs.Usage()
		return 2
	}
	id, err := parsePairID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		return 2
	}
	if len(pos) == 2 {
		f.Outcome = pos[1]
	}
	f.Overrides = overrides

	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, err := s.GetPair(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(stderr, "frankenmux: decide: no pair with id %d\n", id)
		} else {
			fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		}
		return 1
	}
	// Both files must be readable now: the evidence is a copy of what they are.
	srcs, err := inventory.CheckPair(sourceChecker, p)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %s; nothing was saved\n", printable(err.Error()))
		return 1
	}
	var c *cache.Cache
	if !*noCache {
		if c = openCache(ctx, *cacheDir, *configDir, stderr); c != nil {
			defer c.Close()
		}
	}
	probes := probeSides(ctx, c, inventory.Entry{Pair: p, A: srcs[0], B: srcs[1]}, stderr)
	for i, role := range [2]string{"A", "B"} {
		if probes[i].Source == nil || probes[i].Origin == "last-known" || probes[i].Origin == "none" {
			why := probes[i].Error
			if why == "" {
				why = "no probe"
			}
			fmt.Fprintf(stderr, "frankenmux: decide: cannot probe %s (%s): %s; nothing was saved\n", role, quoteText(srcs[i].Source.Path), printable(why))
			return 1
		}
	}
	prefs, err := loadPreferences(*configDir, stderr)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		return 1
	}
	req, err := decision.NewRequest(id, f, *probes[0].Source, *probes[1].Source)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		return 2
	}

	// The fingerprints are computed here, never on the playback path, and only
	// for a side that has none recorded for its current identity.
	fps, err := inventory.EnsureFingerprints(ctx, s, c, fingerprintHash, srcs)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %s; nothing was saved\n", printable(err.Error()))
		return 1
	}
	// The files must still be what they were when they were checked, probed and
	// hashed: evidence of a file that changed meanwhile is not evidence.
	for i := range srcs {
		after := sourceChecker.Check(srcs[i].Source)
		if !after.File.Usable() || after.Current != fps[i].Identity {
			fmt.Fprintf(stderr, "frankenmux: decide: %s changed while the decision was being prepared; nothing was saved. Run it again\n", quoteText(srcs[i].Source.Path))
			return 1
		}
	}
	in, err := decision.Build(req, decision.Facts{
		A:     decision.Side{Source: p.A, Identity: fps[0].Identity, Fingerprint: fps[0].Fingerprint, Probe: *probes[0].Source},
		B:     decision.Side{Source: p.B, Identity: fps[1].Identity, Fingerprint: fps[1].Fingerprint, Probe: *probes[1].Source},
		Prefs: prefs,
	})
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		return 1
	}
	d, err := s.AddDecision(ctx, in)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decide: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, d.Export(false)); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "decision %d saved for pair %d: %s", d.ID, d.PairID, outcomeWords(d))
	if d.Supersedes != 0 {
		fmt.Fprintf(stdout, "\n  number %d for this pair; it supersedes decision %d, which is kept", d.Seq, d.Supersedes)
	}
	fmt.Fprintln(stdout)
	printSelections(stdout, d, "  ")
	if d.Note != "" {
		fmt.Fprintf(stdout, "  note     %s\n", quoteText(d.Note))
	}
	fmt.Fprintf(stdout, "  evidence copied into frankenmux.db: both probes, fingerprints (%s), source identities, preferences %s, comparison profile\n",
		d.Sources[0].FingerprintAlgorithm, prefsWords(d.Evidence.PreferencesRevision, d.Evidence.PreferencesHash))
	if d.Outcome == store.OutcomeRemovalCandidate || d.Outcome == store.OutcomeRestoreCandidate {
		fmt.Fprintf(stdout, "  %s is a label only: no file was deleted, moved or replaced\n", d.Outcome)
	}
	return 0
}

// printable escapes the control characters of a message that may carry a file
// name (an error from the operating system, say), so a hostile name cannot move
// the cursor or recolor the terminal.
func printable(s string) string {
	q := quoteText(s)
	return q[1 : len(q)-1]
}

func outcomeWords(d store.Decision) string {
	if d.Target != "" {
		return d.Outcome + " " + d.Target
	}
	return d.Outcome
}

func prefsWords(rev int, hash string) string {
	if rev == 0 {
		return "defaults (never changed), hash " + shortHash(hash)
	}
	return fmt.Sprintf("revision %d, hash %s", rev, shortHash(hash))
}

// printSelections prints the components a merge selected, and the overrides.
func printSelections(w io.Writer, d store.Decision, indent string) {
	if len(d.Selections) > 0 {
		var parts []string
		for _, kind := range []string{"video", "audio", "subtitle", "chapters"} {
			var items []string
			for _, s := range d.Selections {
				if s.Kind != kind {
					continue
				}
				if s.Index < 0 {
					items = append(items, s.Side)
				} else {
					items = append(items, fmt.Sprintf("%s:%d", s.Side, s.Index))
				}
			}
			if len(items) > 0 {
				parts = append(parts, kind+" "+strings.Join(items, ", "))
			}
		}
		fmt.Fprintf(w, "%sselected  %s\n", indent, strings.Join(parts, "; "))
	}
	for _, o := range d.Overrides {
		fmt.Fprintf(w, "%soverride  %s %s #%d: %s = %s  (your judgment)\n", indent, o.Side, o.Kind, o.Index, o.Field, quoteText(o.Value))
	}
}

func decisionCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, decideUsage)
		return 2
	}
	switch args[0] {
	case "show":
		return decisionShow(ctx, args[1:], stdout, stderr)
	case "history":
		return decisionHistory(ctx, args[1:], stdout, stderr)
	case "-h", "-help", "--help":
		fmt.Fprint(stderr, decideUsage)
		return 0
	}
	fmt.Fprintf(stderr, "frankenmux: unknown decision command %q\n\n%s", args[0], decideUsage)
	return 2
}

func decisionHistory(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("decision history", stderr, decideUsage)
	asJSON := fs.Bool("json", false, "print the decisions as JSON, without the probes")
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
		fmt.Fprintf(stderr, "frankenmux: decision history: %v\n", err)
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, err := s.GetPair(ctx, id)
	if err != nil {
		return pairLookupFailed("decision history", id, err, stderr)
	}
	hist, err := s.DecisionHistory(ctx, id)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decision history: %v\n", err)
		return 1
	}
	if *asJSON {
		out := struct {
			PairID    int64                  `json:"pair_id"`
			Decisions []store.ExportDecision `json:"decisions"`
		}{PairID: id, Decisions: []store.ExportDecision{}}
		for _, d := range hist {
			out.Decisions = append(out.Decisions, d.Export(false))
		}
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "pair %d", p.ID)
	if p.Title != "" {
		fmt.Fprintf(stdout, "  %s", quoteText(p.Title))
	}
	if len(hist) == 0 {
		fmt.Fprintln(stdout, "\nno decisions")
		return 0
	}
	fmt.Fprintf(stdout, "  %d decision(s)\n", len(hist))
	for i, d := range hist {
		status := "current"
		if !d.Current {
			status = fmt.Sprintf("superseded by decision %d", hist[i+1].ID)
		}
		fmt.Fprintf(stdout, "  #%d  decision %d  %s UTC  %-24s preferences %s  [%s]\n", d.Seq, d.ID,
			d.Created.Format("2006-01-02 15:04:05"), outcomeWords(d),
			prefsWords(d.Evidence.PreferencesRevision, d.Evidence.PreferencesHash), status)
		if d.Note != "" {
			fmt.Fprintf(stdout, "        note %s\n", quoteText(d.Note))
		}
	}
	return 0
}

func pairLookupFailed(cmd string, id int64, err error, stderr io.Writer) int {
	if errors.Is(err, store.ErrNotFound) {
		fmt.Fprintf(stderr, "frankenmux: %s: no pair with id %d\n", cmd, id)
	} else {
		fmt.Fprintf(stderr, "frankenmux: %s: %v\n", cmd, err)
	}
	return 1
}

// decisionStatus is the "status now" of a decision in `decision show --json`.
type decisionStatus struct {
	// State is "decided", "needs reconsideration", "unresolved" or "superseded".
	State                string   `json:"state"`
	NeedsReconsideration bool     `json:"needs_reconsideration"`
	Reasons              []string `json:"reasons,omitempty"`
	SupersededBy         int64    `json:"superseded_by,omitempty"`
}

func decisionShow(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("decision show", stderr, decideUsage)
	asJSON := fs.Bool("json", false, "print the decision with its evidence, probes included, as JSON")
	seq := fs.Int("seq", 0, "show the Nth decision of the pair instead of the current one")
	configDir := fs.String("config-dir", "", "config directory with settings.json, for the status of the current decision (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 || *seq < 0 {
		fs.Usage()
		return 2
	}
	id, err := parsePairID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decision show: %v\n", err)
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, err := s.GetPair(ctx, id)
	if err != nil {
		return pairLookupFailed("decision show", id, err, stderr)
	}
	hist, err := s.DecisionHistory(ctx, id)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: decision show: %v\n", err)
		return 1
	}
	if len(hist) == 0 {
		fmt.Fprintf(stderr, "frankenmux: decision show: pair %d has no decision\n", id)
		return 1
	}
	d := hist[len(hist)-1]
	if *seq != 0 {
		if *seq > len(hist) {
			fmt.Fprintf(stderr, "frankenmux: decision show: pair %d has %d decision(s); there is no number %d\n", id, len(hist), *seq)
			return 1
		}
		d = hist[*seq-1]
	}
	var st decisionStatus
	if d.Current {
		prefs, err := loadPreferences(*configDir, stderr)
		if err != nil {
			fmt.Fprintf(stderr, "frankenmux: decision show: %v\n", err)
			return 1
		}
		dec, err := decision.NewDecider(ctx, s, prefs)
		if err != nil {
			fmt.Fprintf(stderr, "frankenmux: decision show: %v\n", err)
			return 1
		}
		q, err := inventory.Build(ctx, []store.Pair{p}, sourceChecker, dec)
		if err != nil {
			fmt.Fprintf(stderr, "frankenmux: decision show: %v\n", err)
			return 1
		}
		v := q[0].Verdict
		st = decisionStatus{State: "decided", Reasons: v.Reasons}
		switch {
		case v.State == inventory.NeedsReconsideration:
			st.State, st.NeedsReconsideration = "needs reconsideration", true
		case decision.Outcome(d.Outcome) == decision.Unresolved:
			st.State = "unresolved"
		}
	} else {
		st = decisionStatus{State: "superseded", SupersededBy: hist[d.Seq].ID}
	}
	if *asJSON {
		out := struct {
			PairID   int64                `json:"pair_id"`
			Status   decisionStatus       `json:"status"`
			Decision store.ExportDecision `json:"decision"`
		}{PairID: id, Status: st, Decision: d.Export(true)}
		if err := writeJSON(stdout, out); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write output: %v\n", err)
			return 1
		}
		return 0
	}
	printDecision(stdout, p, d, len(hist), st)
	return 0
}

func printDecision(w io.Writer, p store.Pair, d store.Decision, total int, st decisionStatus) {
	fmt.Fprintf(w, "pair %d", p.ID)
	if p.Title != "" {
		fmt.Fprintf(w, "  %s", quoteText(p.Title))
	}
	fmt.Fprintf(w, "\ndecision %d: number %d of %d for this pair", d.ID, d.Seq, total)
	if d.Current {
		fmt.Fprint(w, ", the current one")
	} else {
		fmt.Fprintf(w, ", superseded by decision %d", st.SupersededBy)
	}
	fmt.Fprintf(w, "\nsaved    %s UTC\n", d.Created.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(w, "outcome  %s\n", outcomeWords(d))
	if d.Outcome == store.OutcomeRemovalCandidate || d.Outcome == store.OutcomeRestoreCandidate {
		fmt.Fprintf(w, "         a label only: nothing is deleted, moved or replaced\n")
	}
	if d.Note != "" {
		fmt.Fprintf(w, "note     %s\n", quoteText(d.Note))
	}
	var dig recommend.Digest
	_ = json.Unmarshal(d.Evidence.Recommendation, &dig)
	disp := map[string]recommend.Disposition{}
	for _, c := range dig.Components {
		disp[fmt.Sprintf("%s|%s|%d", c.Side, c.Kind, c.Index)] = c.Disposition
	}
	if len(d.Selections) > 0 {
		fmt.Fprintln(w, "\nSelected components (what the preferences said then, in brackets)")
		for _, sel := range d.Selections {
			label := fmt.Sprintf("%s %s", sel.Side, sel.Kind)
			if sel.Index >= 0 {
				label += fmt.Sprintf(" #%d", sel.Index)
			}
			then := "not in the proposal"
			if x, ok := disp[fmt.Sprintf("%s|%s|%d", sel.Side, sel.Kind, sel.Index)]; ok {
				then = string(x)
			}
			fmt.Fprintf(w, "  %-18s [%s]\n", label, then)
		}
	}
	if len(d.Overrides) > 0 {
		fmt.Fprintln(w, "\nOverrides (your judgments, not facts from the files)")
		for _, o := range d.Overrides {
			fmt.Fprintf(w, "  %s %s #%d: %s = %s\n", o.Side, o.Kind, o.Index, o.Field, quoteText(o.Value))
		}
	}
	fmt.Fprintln(w, "\nEvidence (copied into frankenmux.db when the decision was saved)")
	for _, src := range d.Sources {
		fmt.Fprintf(w, "  %s  %s\n", src.Side, quoteText(src.Path))
		fmt.Fprintf(w, "     source %d, %d bytes, modified %s UTC, fingerprint %s %s\n", src.SourceID, src.Size,
			time.Unix(src.MTimeSec, src.MTimeNsec).UTC().Format("2006-01-02 15:04:05.000000000"), src.FingerprintAlgorithm, src.Fingerprint)
		ver := src.FFprobeVersion
		if ver == "" {
			ver = "not stated"
		}
		fmt.Fprintf(w, "     probed by ffprobe %s, probe schema %d\n", quoteText(ver), src.ProbeSchemaVersion)
	}
	e := d.Evidence
	fmt.Fprintf(w, "  preferences  %s\n", prefsWords(e.PreferencesRevision, e.PreferencesHash))
	var pres settings.Preservation
	if json.Unmarshal(e.Preservation, &pres) == nil {
		fmt.Fprintf(w, "               snapshot of the preservation group: %s\n", pres.Canonical())
	}
	if e.OriginalLanguage != "" {
		fmt.Fprintf(w, "  original language  %s (you gave it)\n", e.OriginalLanguage)
	} else {
		fmt.Fprintln(w, "  original language  not known")
	}
	fmt.Fprintf(w, "  comparison profile  %s\n", e.ComparisonProfile)
	fmt.Fprintf(w, "  versions     frankenmux %s, recommendation rules %d, evidence schema %d\n",
		quoteText(e.FrankenmuxVersion), e.RecommendRulesVersion, e.SchemaVersion)
	n := map[recommend.Disposition]int{}
	for _, c := range dig.Components {
		n[c.Disposition]++
	}
	fmt.Fprintf(w, "  proposal then  keep %d, not needed %d, held for review %d (video is always your choice)\n",
		n[recommend.Keep], n[recommend.NotNeeded], n[recommend.Held])
	fmt.Fprintf(w, "\nStatus now  %s\n", st.State)
	if st.State == "unresolved" {
		fmt.Fprintln(w, "  an unresolved decision leaves the pair in the queue")
	}
	for _, r := range st.Reasons {
		fmt.Fprintf(w, "  %s\n", r)
	}
}
