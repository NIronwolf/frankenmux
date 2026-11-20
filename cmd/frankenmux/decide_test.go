// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

func fileSum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// decideEnv isolates the data, cache and config directories and adds the pair of
// two synthetic releases. Stream indexes of the files (see recommendPair): A has
// video 0, audio 1 (FLAC 5.1) and 2 (commentary), subtitle 3; B has video 0,
// audio 1 (AC-3 5.1), 2 (Spanish) and 3 (und), subtitle 4 (SDH).
type decideEnv struct {
	a, b          string
	cfg, cacheDir string
	dataDir       string
	sumA, sumB    [32]byte
}

func newDecideEnv(t *testing.T) *decideEnv {
	t.Helper()
	_, a, b := recommendPair(t)
	e := &decideEnv{a: a, b: b, cfg: t.TempDir()}
	e.dataDir = isolatedData(t)
	e.cacheDir = isolatedCache(t)
	t.Setenv(settings.EnvDir, e.cfg)
	e.sumA, e.sumB = fileSum(t, a), fileSum(t, b)
	ok(t, "pair", "add", a, b)
	return e
}

func (e *decideEnv) untouched(t *testing.T) {
	t.Helper()
	if fileSum(t, e.a) != e.sumA || fileSum(t, e.b) != e.sumB {
		t.Fatal("a media file was changed")
	}
}

func queueOf(t *testing.T) inventory.QueueJSON {
	t.Helper()
	return decode[inventory.QueueJSON](t, ok(t, "queue", "--json"))
}

func TestDecideEndToEndLoop(t *testing.T) {
	e := newDecideEnv(t)
	ok(t, "pair", "show", "--original-language", "eng", "1") // the comparison view, probes the files into the cache
	if q := queueOf(t); q.Progress.Decided != 0 || q.Pairs[0].Decision != nil {
		t.Fatalf("before: %+v", q)
	}

	out := ok(t, "decide", "1", "--video", "A", "--audio", "A:1,B:2", "--subs", "B:4",
		"--note", "the Spanish dub for the family", "--original-language", "eng",
		"--override", "B:audio:2:language=spa", "--override", "B:subtitle:4:role=sdh")
	for _, want := range []string{"decision 1 saved for pair 1: merge", "selected  video A:0; audio A:1, B:2; subtitle B:4",
		"override  B audio #2: language = \"spa\"  (your judgment)", `note     "the Spanish dub for the family"`,
		"evidence copied into frankenmux.db", "preferences defaults (never changed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("decide output lacks %q:\n%s", want, out)
		}
	}
	q := queueOf(t)
	d := q.Pairs[0].Decision
	if q.Pairs[0].State != inventory.StateDecided || q.Progress.Decided != 1 || d == nil || d.Outcome != "merge" || d.NeedsReconsideration || d.Seq != 1 {
		t.Fatalf("after deciding: %+v", q)
	}
	if out := ok(t, "queue"); !strings.Contains(out, "1 of 1 decided") || !strings.Contains(out, "decision  merge (number 1 for this pair)") {
		t.Errorf("queue:\n%s", out)
	}

	// A preference change that leaves this pair's proposal alone flags nothing.
	if code, _, errb := settingsRun(t, e.cfg, "set", "preservation.preserve_chapters", "true"); code != 0 {
		t.Fatalf("settings set: %s", errb)
	}
	if q := queueOf(t); q.Pairs[0].State != inventory.StateDecided || q.Pairs[0].Decision.NeedsReconsideration {
		t.Fatalf("a preference that changes nothing for this pair flagged it: %+v", q.Pairs[0])
	}

	// One that changes the proposal does: the Spanish dub is now wanted.
	if code, _, errb := settingsRun(t, e.cfg, "set", "preservation.main_audio_languages", "spa,eng"); code != 0 {
		t.Fatalf("settings set: %s", errb)
	}
	q = queueOf(t)
	d = q.Pairs[0].Decision
	if q.Pairs[0].State != inventory.StateNeedsReconsideration || !d.NeedsReconsideration || q.Progress.NeedsReconsideration != 1 || q.Progress.Decided != 0 {
		t.Fatalf("after the preference change: %+v", q)
	}
	if len(d.Reasons) != 1 || !strings.Contains(d.Reasons[0], "the preferences changed (revision 0 \u2192 2)") ||
		!strings.Contains(d.Reasons[0], "B audio #2") || !strings.Contains(d.Reasons[0], "not-needed \u2192 keep") {
		t.Fatalf("reasons: %q", d.Reasons)
	}
	out = ok(t, "queue")
	if !strings.Contains(out, "0 of 1 decided, 1 needs reconsideration") || !strings.Contains(out, "needs reconsideration: the preferences changed") {
		t.Errorf("queue:\n%s", out)
	}
	if out := ok(t, "queue", "--actionable"); !strings.Contains(out, "needs reconsideration") {
		t.Errorf("a flagged pair is actionable:\n%s", out)
	}
	if out := ok(t, "queue", "next"); !strings.Contains(out, "#1") {
		t.Errorf("queue next:\n%s", out)
	}
	if out := ok(t, "pair", "show", "1"); !strings.Contains(out, "pair 1  needs reconsideration") || !strings.Contains(out, "decision  merge") {
		t.Errorf("pair show:\n%s", out)
	}
	show := ok(t, "decision", "show", "1")
	for _, want := range []string{"decision 1: number 1 of 1 for this pair, the current one", "outcome  merge",
		"Selected components (what the preferences said then, in brackets)", "B audio #2", "[not-needed]",
		"language = \"spa\"", "role = \"SDH\"", "fingerprint partial-sha256-v1 ", "probed by ffprobe", "preferences  defaults (never changed)",
		"original language  eng (you gave it)", "Status now  needs reconsideration", "the preferences changed"} {
		if !strings.Contains(show, want) {
			t.Errorf("decision show lacks %q:\n%s", want, show)
		}
	}

	// Deciding again supersedes the first decision; both are kept.
	out = ok(t, "decide", "1", "keep-both", "--original-language", "eng")
	if !strings.Contains(out, "decision 2 saved for pair 1: keep-both") || !strings.Contains(out, "supersedes decision 1, which is kept") {
		t.Errorf("second decide:\n%s", out)
	}
	if q := queueOf(t); q.Pairs[0].State != inventory.StateDecided || q.Pairs[0].Decision.Seq != 2 || q.Pairs[0].Decision.Outcome != "keep-both" {
		t.Fatalf("after deciding again: %+v", q.Pairs[0])
	}
	hist := ok(t, "decision", "history", "1")
	if !strings.Contains(hist, "2 decision(s)") || !strings.Contains(hist, "#1  decision 1") || !strings.Contains(hist, "superseded by decision 2") ||
		!strings.Contains(hist, "#2  decision 2") || !strings.Contains(hist, "[current]") || !strings.Contains(hist, "preferences revision 2") {
		t.Errorf("history:\n%s", hist)
	}
	old := ok(t, "decision", "show", "--seq", "1", "1")
	if !strings.Contains(old, "number 1 of 2 for this pair, superseded by decision 2") || !strings.Contains(old, "outcome  merge") ||
		!strings.Contains(old, "Status now  superseded") || !strings.Contains(old, "preferences  defaults (never changed)") {
		t.Errorf("the first decision, as it was saved:\n%s", old)
	}

	// The export carries both, with their evidence.
	ex := decode[store.Export](t, ok(t, "export"))
	if len(ex.Decisions) != 2 || ex.Decisions[0].Outcome != "merge" || ex.Decisions[1].Outcome != "keep-both" || ex.Decisions[0].Current ||
		!ex.Decisions[1].Current || ex.Decisions[1].Supersedes != ex.Decisions[0].ID {
		t.Fatalf("export decisions: %+v", ex.Decisions)
	}
	first := ex.Decisions[0]
	if first.Evidence.PreferencesRevision != 0 || len(first.Evidence.Preservation) == 0 || first.Sources[0].Fingerprint == "" ||
		first.Sources[1].FingerprintAlgorithm != "partial-sha256-v1" || len(first.Sources[0].Probe) == 0 || len(first.Overrides) != 2 {
		t.Fatalf("export evidence: %+v", first)
	}
	e.untouched(t)
}

func TestDecisionShowAndHistoryJSON(t *testing.T) {
	e := newDecideEnv(t)
	ok(t, "decide", "1", "--video", "B:0", "--audio", "A:1", "--original-language", "eng")
	_ = e
	type showOut struct {
		PairID int64 `json:"pair_id"`
		Status struct {
			State                string   `json:"state"`
			NeedsReconsideration bool     `json:"needs_reconsideration"`
			Reasons              []string `json:"reasons"`
		} `json:"status"`
		Decision store.ExportDecision `json:"decision"`
	}
	sh := decode[showOut](t, ok(t, "decision", "show", "--json", "1"))
	d := sh.Decision
	if sh.PairID != 1 || sh.Status.State != "decided" || sh.Status.NeedsReconsideration || !d.Current || d.Seq != 1 || d.Outcome != "merge" {
		t.Fatalf("show: %+v", sh)
	}
	if len(d.Sources) != 2 || len(d.Sources[0].Probe) == 0 || len(d.Sources[1].Probe) == 0 || d.Sources[0].Fingerprint == "" ||
		d.Evidence.PreferencesHash == "" || len(d.Evidence.Preservation) == 0 || len(d.Evidence.ComparisonProfile) == 0 ||
		d.Evidence.OriginalLanguage != "eng" || d.Evidence.FrankenmuxVersion == "" || d.Sources[0].FFprobeVersion == "" {
		t.Fatalf("evidence: %+v", d)
	}
	if len(d.Selections) != 2 || d.Selections[0].Kind != "video" || d.Selections[1].Index != 1 {
		t.Fatalf("selections: %+v", d.Selections)
	}
	var hist struct {
		PairID    int64                  `json:"pair_id"`
		Decisions []store.ExportDecision `json:"decisions"`
	}
	hist = decode[struct {
		PairID    int64                  `json:"pair_id"`
		Decisions []store.ExportDecision `json:"decisions"`
	}](t, ok(t, "decision", "history", "--json", "1"))
	if len(hist.Decisions) != 1 || len(hist.Decisions[0].Sources[0].Probe) != 0 {
		t.Fatalf("history JSON keeps the probes out: %+v", hist)
	}
	// A pair with no decision.
	ok(t, "decision", "history", "1") // decided: fine
	_, a, b := recommendPair(t)
	ok(t, "pair", "add", a, b)
	if out := ok(t, "decision", "history", "2"); !strings.Contains(out, "no decisions") {
		t.Errorf("history of an undecided pair:\n%s", out)
	}
	if code, _, errb := invoke(t, context.Background(), "decision", "show", "2"); code != 1 || !strings.Contains(errb, "pair 2 has no decision") {
		t.Errorf("show of an undecided pair: %d %q", code, errb)
	}
	if code, _, errb := invoke(t, context.Background(), "decision", "show", "9"); code != 1 || !strings.Contains(errb, "no pair with id 9") {
		t.Errorf("show of a missing pair: %d %q", code, errb)
	}
	if code, _, errb := invoke(t, context.Background(), "decision", "show", "--seq", "5", "1"); code != 1 || !strings.Contains(errb, "there is no number 5") {
		t.Errorf("show --seq 5: %d %q", code, errb)
	}
}

func TestDecideRefusalsSaveNothing(t *testing.T) {
	e := newDecideEnv(t)
	for name, c := range map[string]struct {
		args []string
		code int
		want string
	}{
		"no outcome":               {[]string{"decide", "1"}, 2, "say what you decided"},
		"unknown outcome":          {[]string{"decide", "1", "delete-b"}, 2, "not an outcome"},
		"merge with no video":      {[]string{"decide", "1", "merge", "--audio", "A:1"}, 2, "exactly one video"},
		"stream that is not there": {[]string{"decide", "1", "--video", "A", "--audio", "B:9"}, 2, "B has no audio stream #9"},
		"a subtitle as audio":      {[]string{"decide", "1", "--video", "A", "--audio", "B:4"}, 2, "no audio stream #4"},
		"removal with no target":   {[]string{"decide", "1", "removal-candidate"}, 2, "say which with --target"},
		"selections on keep-both":  {[]string{"decide", "1", "keep-both", "--video", "A"}, 2, "select components for a merge"},
		"bad override":             {[]string{"decide", "1", "skip", "--override", "A:audio:1:language=Klingon"}, 2, "Klingon"},
		"bad pair id":              {[]string{"decide", "zero", "skip"}, 2, "not a pair id"},
		"no such pair":             {[]string{"decide", "9", "skip"}, 1, "no pair with id 9"},
		"too many arguments":       {[]string{"decide", "1", "skip", "extra"}, 2, "usage: frankenmux decide"},
		"video given twice":        {[]string{"decide", "1", "--video", "A", "--video", "B"}, 2, "given more than once"},
	} {
		code, out, errb := invoke(t, context.Background(), c.args...)
		if code != c.code || !strings.Contains(errb, c.want) || strings.Contains(out, "saved") {
			t.Errorf("%s: code %d, stdout %q, stderr %q (want %d and %q)", name, code, out, errb, c.code, c.want)
		}
	}
	if out := ok(t, "db", "check"); !strings.Contains(out, "decisions       0") {
		t.Errorf("a refused decision was saved:\n%s", out)
	}
	if q := queueOf(t); q.Pairs[0].Decision != nil || q.Pairs[0].State == inventory.StateDecided {
		t.Fatalf("queue: %+v", q.Pairs[0])
	}
	e.untouched(t)
}

func TestRemovalAndRestoreCandidatesAreLabelsOnly(t *testing.T) {
	e := newDecideEnv(t)
	out := ok(t, "decide", "1", "removal-candidate", "--target", "B", "--note", "A has the commentary")
	if !strings.Contains(out, "removal-candidate B") || !strings.Contains(out, "a label only: no file was deleted, moved or replaced") {
		t.Errorf("removal output:\n%s", out)
	}
	if q := ok(t, "queue"); !strings.Contains(q, "decision  removal-candidate B (number 1 for this pair); a label only, no file is touched") ||
		!strings.Contains(q, "1 of 1 decided") {
		t.Errorf("queue:\n%s", q)
	}
	ok(t, "decide", "1", "restore-candidate", "--target", "A")
	sh := decode[struct {
		Decision store.ExportDecision `json:"decision"`
	}](t, ok(t, "decision", "show", "--json", "1"))
	if sh.Decision.Outcome != "restore-candidate" || sh.Decision.Target != "A" || sh.Decision.Seq != 2 {
		t.Fatalf("%+v", sh.Decision)
	}
	e.untouched(t)
	for _, p := range []string{e.a, e.b} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("a candidate label touched a file: %v", err)
		}
	}
	// Nothing in the media directory was added, moved or removed.
	if entries, _ := os.ReadDir(filepath.Dir(e.a)); len(entries) != 2 {
		t.Fatalf("media directory: %v", entries)
	}
}

func TestClearingTheCacheKeepsEvidenceIntact(t *testing.T) {
	e := newDecideEnv(t)
	ok(t, "decide", "1", "--video", "A", "--audio", "A:1,B:2", "--original-language", "eng")
	before := ok(t, "decision", "show", "--json", "1")

	if err := os.RemoveAll(e.cacheDir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.cacheDir); err == nil {
		t.Fatal("setup: the cache is still there")
	}
	// The evidence, the status and the queue need neither the cache nor ffprobe.
	t.Setenv("PATH", t.TempDir())
	after := ok(t, "decision", "show", "--json", "1")
	if after != before {
		t.Fatalf("the saved evidence changed when the cache was cleared:\n%s\n---\n%s", before, after)
	}
	if q := queueOf(t); q.Pairs[0].State != inventory.StateDecided {
		t.Fatalf("queue without the cache: %+v", q.Pairs[0])
	}
	// And a preference change is still noticed from the saved probes.
	settingsRun(t, e.cfg, "set", "preservation.main_audio_languages", "spa,eng")
	if q := queueOf(t); q.Pairs[0].State != inventory.StateNeedsReconsideration {
		t.Fatalf("reconsideration without the cache: %+v", q.Pairs[0])
	}
	if _, err := os.Stat(e.cacheDir); err == nil {
		t.Error("reading decisions recreated the cache")
	}
	if ex := decode[store.Export](t, ok(t, "export")); len(ex.Decisions) != 1 || len(ex.Decisions[0].Sources[0].Probe) == 0 {
		t.Fatalf("export after clearing the cache: %+v", ex.Decisions)
	}
}

func TestDecideComputesAMissingFingerprintAndRecordsIt(t *testing.T) {
	e := newDecideEnv(t)
	// `pair add` does not fingerprint: the rows have none.
	var pj inventory.PairJSON
	if err := json.Unmarshal([]byte(ok(t, "pair", "ls", "--json")), &[]*inventory.PairJSON{&pj}); err != nil || pj.A.Fingerprint != nil {
		t.Fatalf("setup: %+v %v", pj, err)
	}
	ok(t, "decide", "1", "keep-both")
	sh := decode[struct {
		Decision store.ExportDecision `json:"decision"`
	}](t, ok(t, "decision", "show", "--json", "1"))
	for i, path := range []string{e.a, e.b} {
		want, _, err := cache.ComputeFingerprint(context.Background(), path, cache.AlgoPartial)
		if err != nil || sh.Decision.Sources[i].Fingerprint != want {
			t.Errorf("side %d: fingerprint %q, want %q (%v)", i, sh.Decision.Sources[i].Fingerprint, want, err)
		}
	}
	// The same fingerprints are now recorded for the sources, as `pair open` does.
	pairs := decode[[]inventory.PairJSON](t, ok(t, "pair", "ls", "--json"))
	if pairs[0].A.Fingerprint == nil || pairs[0].A.Fingerprint.Value != sh.Decision.Sources[0].Fingerprint {
		t.Fatalf("the fingerprint was not recorded for the source: %+v", pairs[0].A)
	}
	// A second decision reads nothing again: it uses the recorded fingerprints
	// (the hash function would fail the test if it were called).
	stubHash(t, func(context.Context, *cache.Cache, string) (inventory.Fingerprint, cache.Identity, error, error) {
		t.Error("a fingerprint that is recorded for the current identity was computed again")
		return inventory.Fingerprint{}, cache.Identity{}, nil, nil
	})
	ok(t, "decide", "1", "skip")
	e.untouched(t)
}

func TestDecideNeedsBothFilesNow(t *testing.T) {
	e := newDecideEnv(t)
	ok(t, "decide", "1", "keep-both")
	if err := os.Remove(e.b); err != nil { // a synthetic test file
		t.Fatal(err)
	}
	code, out, errb := invoke(t, context.Background(), "decide", "1", "skip")
	if code != 1 || !strings.Contains(errb, "nothing was saved") || strings.Contains(out, "saved") {
		t.Fatalf("%d %q %q", code, out, errb)
	}
	// The earlier decision is flagged, not rewritten: the file is missing.
	q := queueOf(t)
	d := q.Pairs[0].Decision
	if q.Pairs[0].State != inventory.StateSourceMissing || d == nil || !d.NeedsReconsideration || len(d.Reasons) != 1 || d.Reasons[0] != "source B is missing" {
		t.Fatalf("queue: %+v %+v", q.Pairs[0], d)
	}
	if out := ok(t, "queue"); !strings.Contains(out, "source missing") || !strings.Contains(out, "needs reconsideration: source B is missing") ||
		!strings.Contains(out, "0 of 1 decided, 1 needs reconsideration") {
		t.Errorf("queue:\n%s", out)
	}
	if out := ok(t, "decision", "history", "1"); !strings.Contains(out, "1 decision(s)") {
		t.Errorf("history:\n%s", out)
	}
}

func TestDecideRefusesAFileThatChangesWhileItIsPrepared(t *testing.T) {
	e := newDecideEnv(t)
	stubHash(t, func(ctx context.Context, c *cache.Cache, path string) (inventory.Fingerprint, cache.Identity, error, error) {
		fp, id, w, err := inventory.DefaultHash(ctx, c, path)
		if path == e.a {
			f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("tail") // a synthetic test file
			f.Close()
		}
		return fp, id, w, err
	})
	code, _, errb := invoke(t, context.Background(), "decide", "1", "keep-both")
	if code != 1 || !strings.Contains(errb, "changed while the decision was being prepared") || !strings.Contains(errb, "nothing was saved") {
		t.Fatalf("%d %q", code, errb)
	}
	if out := ok(t, "db", "check"); !strings.Contains(out, "decisions       0") {
		t.Errorf("a decision was saved on a file that changed:\n%s", out)
	}
}

func TestDecisionUsageErrors(t *testing.T) {
	isolatedData(t)
	for _, args := range [][]string{{"decision"}, {"decision", "frob"}, {"decision", "show"}, {"decision", "history"}, {"decision", "show", "x"}, {"decision", "show", "--seq", "-1", "1"}} {
		if code, _, errb := invoke(t, context.Background(), args...); code != 2 || errb == "" {
			t.Errorf("%v: %d %q", args, code, errb)
		}
	}
	for _, args := range [][]string{{"decision", "--help"}, {"decide", "--help"}} {
		if code, _, errb := invoke(t, context.Background(), args...); code != 0 || !strings.Contains(errb, "append-only") {
			t.Errorf("%v: %d %q", args, code, errb)
		}
	}
}

func TestPrintableEscapesControlCharacters(t *testing.T) {
	got := printable("open /m/\x1b[31mred\x07 .mkv: permission denied \xff")
	if strings.ContainsAny(got, "\x1b\x07\xff") || strings.HasPrefix(got, `"`) || !strings.Contains(got, `\x1b`) || !strings.Contains(got, "permission denied") {
		t.Fatalf("%q", got)
	}
}

func TestUnresolvedDecisionLeavesThePairInTheQueue(t *testing.T) {
	e := newDecideEnv(t)
	ok(t, "decide", "1", "unresolved", "--note", "need to watch the ending")
	q := queueOf(t)
	if q.Pairs[0].State == inventory.StateDecided || q.Progress.Decided != 0 || !*q.Pairs[0].Actionable ||
		q.Pairs[0].Decision == nil || q.Pairs[0].Decision.Outcome != "unresolved" || q.Pairs[0].Decision.NeedsReconsideration {
		t.Fatalf("%+v", q.Pairs[0])
	}
	if out := ok(t, "queue", "next"); !strings.Contains(out, "decision  unresolved") {
		t.Errorf("queue next:\n%s", out)
	}
	sh := decode[struct {
		Status decisionStatus `json:"status"`
	}](t, ok(t, "decision", "show", "--json", "1"))
	if sh.Status.State != "unresolved" || sh.Status.NeedsReconsideration {
		t.Fatalf("%+v", sh.Status)
	}
	// Changing preferences never flags an unresolved decision.
	settingsRun(t, e.cfg, "set", "preservation.main_audio_languages", "spa,eng")
	if q := queueOf(t); q.Pairs[0].Decision.NeedsReconsideration || q.Progress.NeedsReconsideration != 0 {
		t.Fatalf("%+v", q.Pairs[0])
	}
	// Keeping both afterwards settles it.
	ok(t, "decide", "1", "keep-both")
	if q := queueOf(t); q.Pairs[0].State != inventory.StateDecided {
		t.Fatalf("%+v", q.Pairs[0])
	}
}
