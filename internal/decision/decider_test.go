// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// merge is the decision the reconsideration tests use: A's video and main audio,
// B's Spanish dub.
var merge = Flags{Video: "A", Audio: "A:1,B:2", OriginalLanguage: "eng"}

func reasons(e inventory.Entry) string { return strings.Join(e.Verdict.Reasons, " | ") }

func TestUndecidedAndUnresolvedPairsAreNotFlagged(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	e, err := w.verdict(t, prefs, inventory.Checker{})
	if err != nil || e.State != inventory.StateNew || e.Verdict.DecisionID != 0 || e.Reconsider() {
		t.Fatalf("no decision: %+v %v", e, err)
	}
	// An unresolved decision does not settle the pair: it stays open, shows the
	// decision, and is never flagged, even when the preferences change.
	w.decide(t, prefs, Flags{Outcome: "unresolved"})
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	for _, p := range []*settings.Settings{prefs, changed} {
		e, err = w.verdict(t, p, inventory.Checker{})
		if err != nil || e.State != inventory.StateNew || e.Verdict.Outcome != "unresolved" || e.Reconsider() || !e.State.Actionable() {
			t.Fatalf("unresolved: %+v %v", e, err)
		}
	}
}

func TestDecidedStaysDecidedWhileNothingChanged(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	d := w.decide(t, prefs, merge)
	e, err := w.verdict(t, prefs, inventory.Checker{})
	if err != nil || e.State != inventory.StateDecided || e.Reconsider() || len(e.Verdict.Reasons) != 0 ||
		e.Verdict.DecisionID != d.ID || e.Verdict.Seq != 1 || e.Verdict.Outcome != "merge" {
		t.Fatalf("%+v %v", e, err)
	}
	for _, o := range []string{"keep-both", "skip"} {
		w.decide(t, prefs, Flags{Outcome: o})
		if e, _ = w.verdict(t, prefs, inventory.Checker{}); e.State != inventory.StateDecided {
			t.Errorf("%s: %s", o, e.State)
		}
	}
}

func TestReconsiderationWhenASourceChanged(t *testing.T) {
	for name, change := range map[string]struct {
		mutate func(t *testing.T, path string)
		want   string
	}{
		"size": {func(t *testing.T, path string) {
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteString("x")
			f.Close()
		}, "source A changed since the decision (size and modification time differ)"},
		"mtime": {func(t *testing.T, path string) {
			if err := os.Chtimes(path, time.Unix(1_600_000_000, 123), time.Unix(1_600_000_000, 123)); err != nil {
				t.Fatal(err)
			}
		}, "source A changed since the decision (modification time differs)"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			prefs := settings.New()
			w.decide(t, prefs, merge)
			change.mutate(t, w.files[0])
			e, err := w.verdict(t, prefs, inventory.Checker{})
			if err != nil || e.State != inventory.StateNeedsReconsideration || !e.Reconsider() || !strings.Contains(reasons(e), change.want) {
				t.Fatalf("state %q, reasons %q (%v)", e.State, reasons(e), err)
			}
			// The flag is not sticky and rewrites nothing: another run of the
			// queue after `pair open` re-recorded the new identity still flags
			// it, because the decision's own identity is what is compared.
			srcs, _ := inventory.CheckPair(inventory.Checker{}, w.pair)
			if _, err := inventory.EnsureFingerprints(ctx, w.s, nil, nil, srcs); err != nil {
				t.Fatal(err)
			}
			if e, _ = w.verdict(t, prefs, inventory.Checker{}); e.State != inventory.StateNeedsReconsideration {
				t.Fatalf("after the new identity was recorded: %q", e.State)
			}
			// The saved decision is exactly what it was.
			cur, _, err := w.s.CurrentDecision(ctx, w.pair.ID)
			if err != nil || cur.Sources[0].Size != 5000 || cur.Seq != 1 {
				t.Fatalf("the decision changed: %+v %v", cur, err)
			}
			// A new decision on the changed file clears the flag.
			w.decide(t, prefs, merge)
			if e, _ = w.verdict(t, prefs, inventory.Checker{}); e.State != inventory.StateDecided || e.Verdict.Seq != 2 {
				t.Fatalf("after deciding again: %q seq %d", e.State, e.Verdict.Seq)
			}
		})
	}
}

func TestReconsiderationWhenAFingerprintDiffers(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	d := w.decide(t, prefs, merge)
	// The source row holds a fingerprint for the unchanged identity that is not
	// the one the decision recorded (the same size and time, other content).
	if _, err := w.s.UpsertSource(ctx, sourceInput(w, 1, d.Sources[1].Fingerprint[:8]+"0000")); err != nil {
		t.Fatal(err)
	}
	e, err := w.verdict(t, prefs, inventory.Checker{})
	if err != nil || e.State != inventory.StateNeedsReconsideration || !strings.Contains(reasons(e), "source B has a different content fingerprint") {
		t.Fatalf("%q %q (%v)", e.State, reasons(e), err)
	}
}

func TestReconsiderationWhenASourceIsMissing(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)
	if err := os.Remove(w.files[1]); err != nil { // a synthetic test file
		t.Fatal(err)
	}
	e, err := w.verdict(t, prefs, inventory.Checker{})
	// A missing file keeps the queue state source missing; the flag rides with it.
	if err != nil || e.State != inventory.StateSourceMissing || !e.Reconsider() || reasons(e) != "source B is missing" {
		t.Fatalf("%q %q (%v)", e.State, reasons(e), err)
	}
	if p := (inventory.Queue{e}).Progress(); p.Reconsider != 1 || p.Decided != 0 || p.Total != 1 {
		t.Fatalf("progress: %+v", p)
	}
	if j := e.JSON(); j.Decision == nil || !j.Decision.NeedsReconsideration || len(j.Decision.Reasons) != 1 {
		t.Fatalf("json: %+v", j.Decision)
	}
}

func TestUnavailableSourceIsNotAReason(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)
	chk := inventory.Checker{Stat: func(path string) (cache.Identity, cache.Availability, error) {
		return cache.Identity{}, cache.Unreachable, errors.New("share not mounted")
	}}
	e, err := w.verdict(t, prefs, chk)
	if err != nil || e.State != inventory.StateSourceUnavailable || e.Reconsider() {
		t.Fatalf("%q %q (%v)", e.State, reasons(e), err)
	}
}

func TestPreferenceChangeThatChangesTheRecommendationFlags(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)

	// The Spanish dub on B was "not needed" for a film whose original language
	// is English. Asking for Spanish main audio makes it "keep".
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	e, err := w.verdict(t, changed, inventory.Checker{})
	if err != nil || e.State != inventory.StateNeedsReconsideration || !e.Reconsider() {
		t.Fatalf("%q %q (%v)", e.State, reasons(e), err)
	}
	r := reasons(e)
	for _, want := range []string{"the preferences changed (revision 0 → 0)", "recommendation for this pair now differs", "B audio #2", "not-needed → keep"} {
		if !strings.Contains(r, want) {
			t.Errorf("reason lacks %q: %s", want, r)
		}
	}
	// Putting the preferences back clears the flag: nothing was stored.
	if e, _ = w.verdict(t, prefs, inventory.Checker{}); e.State != inventory.StateDecided {
		t.Fatalf("after restoring the preferences: %q %q", e.State, reasons(e))
	}
	// Deciding again under the new preferences settles the pair at them.
	w.decide(t, changed, merge)
	if e, _ = w.verdict(t, changed, inventory.Checker{}); e.State != inventory.StateDecided {
		t.Fatalf("decided under the new preferences: %q %q", e.State, reasons(e))
	}
	// ...and now the old preferences are the ones that differ.
	if e, _ = w.verdict(t, prefs, inventory.Checker{}); e.State != inventory.StateNeedsReconsideration {
		t.Fatalf("back to the old preferences: %q", e.State)
	}
}

func TestPreferenceChangeThatLeavesTheRecommendationAloneDoesNotFlag(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)
	for name, mod := range map[string]func(*settings.Settings){
		// The proposal reads neither key for this pair: no rule uses alternate
		// cuts, and neither file has an SDH subtitle.
		"alternate cuts":        func(s *settings.Settings) { s.Preservation.AlternateCuts = settings.AlternateCutsHold },
		"unneeded subtitle sdh": func(s *settings.Settings) { s.Preservation.SubtitleSDH = false },
		"a language list in another order": func(s *settings.Settings) {
			s.Preservation.MainAudioLanguages = []string{settings.TokenOriginal, "eng"}
		},
	} {
		changed := settings.New()
		mod(changed)
		if changed.Preferences().Hash == prefs.Preferences().Hash && name != "a language list in another order" {
			t.Fatalf("%s: setup: the hash did not change", name)
		}
		e, err := w.verdict(t, changed, inventory.Checker{})
		if err != nil || e.State != inventory.StateDecided || e.Reconsider() {
			t.Errorf("%s: %q %q (%v)", name, e.State, reasons(e), err)
		}
	}
}

func TestDecidingAndFlaggingNeverWriteTheMediaFiles(t *testing.T) {
	w := newWorld(t)
	before := [2][32]byte{sha(t, w.files[0]), sha(t, w.files[1])}
	idBefore := [2]cache.Identity{}
	for i := range w.files {
		idBefore[i], _, _ = cache.Stat(w.files[i])
	}
	prefs := settings.New()
	for _, f := range []Flags{merge,
		{Outcome: "removal-candidate", Target: "A"}, {Outcome: "restore-candidate", Target: "B"}, {Outcome: "keep-both"}} {
		w.decide(t, prefs, f)
		w.verdict(t, prefs, inventory.Checker{})
	}
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	w.verdict(t, changed, inventory.Checker{})
	for i := range w.files {
		id, _, _ := cache.Stat(w.files[i])
		if sha(t, w.files[i]) != before[i] || id != idBefore[i] {
			t.Errorf("file %d was written (identity %+v -> %+v)", i, idBefore[i], id)
		}
	}
	hist, _ := w.s.DecisionHistory(ctx, w.pair.ID)
	if len(hist) != 4 || hist[1].Target != "A" || hist[2].Target != "B" {
		t.Fatalf("labels: %+v", hist)
	}
}

func TestOriginalLanguageOfTheDecisionIsKept(t *testing.T) {
	// The proposal depends on the film's original language, so reconsideration
	// uses the one the decision recorded, not none.
	w := newWorld(t)
	prefs := settings.New()
	d := w.decide(t, prefs, merge)
	then, now, err := Recompute(d, settings.New().Preservation)
	if err != nil || len(then.Diff(now)) != 0 {
		t.Fatalf("same preferences must give the same proposal: %v %v", then.Diff(now), err)
	}
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	then, now, err = Recompute(d, changed.Preservation)
	if err != nil || len(then.Diff(now)) == 0 {
		t.Fatalf("a real change: %v %v", then.Diff(now), err)
	}
}

func TestDeciderReadsOnlyTheDatabaseAndFileMetadata(t *testing.T) {
	// The queue must work with no cache and no ffprobe: Decide is given statted
	// sources and reads the saved evidence from frankenmux.db.
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)
	t.Setenv("PATH", "")
	t.Setenv(cache.EnvDir, "/nonexistent/cache")
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	if e, err := w.verdict(t, changed, inventory.Checker{}); err != nil || e.State != inventory.StateNeedsReconsideration {
		t.Fatalf("%q (%v)", e.State, err)
	}
}

func TestLongReasonListsAreShortened(t *testing.T) {
	w := newWorld(t)
	prefs := settings.New()
	w.decide(t, prefs, merge)
	changed := settings.New()
	changed.Preservation.MainAudioLanguages = []string{"eng", "spa"}
	changed.Preservation.SubtitleLanguages = []string{}
	changed.Preservation.CommentaryLanguages = []string{}
	changed.Preservation.PreserveChapters = true
	e, err := w.verdict(t, changed, inventory.Checker{})
	if err != nil || !e.Reconsider() || !strings.Contains(reasons(e), "; and ") || !strings.Contains(reasons(e), " more") {
		t.Fatalf("%q (%v)", reasons(e), err)
	}
}
