// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/sqlitex"
)

// pairForDecisions makes a store with one pair of two sources.
func pairForDecisions(t *testing.T) (*Store, Pair) {
	t.Helper()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "data"), Options{Now: func() time.Time { return time.Unix(1_700_000_000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	p, _, err := s.AddPair(ctx,
		SourceInput{Path: "/m/a.mkv", Size: 10, MTimeSec: 100, MTimeNsec: 5},
		SourceInput{Path: "/m/b.mkv", Size: 20, MTimeSec: 200}, "t")
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func decisionInput(p Pair, outcome string) DecisionInput {
	src := func(side string, s Source) DecisionSource {
		return DecisionSource{Side: side, SourceID: s.ID, Path: s.Path, Size: s.Size, MTimeSec: s.MTimeSec, MTimeNsec: s.MTimeNsec,
			FingerprintAlgorithm: "partial-sha256-v1", Fingerprint: "fp-" + side, FFprobeVersion: "ffprobe 7",
			ProbeSchemaVersion: 2, Probe: json.RawMessage(`{"path":"` + s.Path + `"}`)}
	}
	in := DecisionInput{
		PairID: p.ID, Outcome: outcome, Note: "n",
		Sources: [2]DecisionSource{src("A", p.A), src("B", p.B)},
		Evidence: DecisionEvidence{SchemaVersion: 1, FrankenmuxVersion: "dev", RecommendRulesVersion: 1,
			PreferencesRevision: 3, PreferencesHash: "abc", Preservation: json.RawMessage(`{"x":1}`),
			ComparisonProfile: json.RawMessage(`{"version":1}`), OriginalLanguage: "eng", Recommendation: json.RawMessage(`{"components":[]}`)},
	}
	if outcome == OutcomeMerge {
		in.Selections = []DecisionSelection{{"video", "A", 0}, {"audio", "B", 2}, {"audio", "A", 1}, {"chapters", "A", -1}}
		in.Overrides = []DecisionOverride{{"audio", "A", 1, "language", "eng"}, {"subtitle", "B", 3, "role", "SDH"}}
	}
	if outcome == OutcomeRemovalCandidate || outcome == OutcomeRestoreCandidate {
		in.Target = "B"
	}
	return in
}

func TestAddDecisionStoresEverythingAndReadsItBack(t *testing.T) {
	s, p := pairForDecisions(t)
	in := decisionInput(p, OutcomeMerge)
	d, err := s.AddDecision(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == 0 || d.PairID != p.ID || d.Seq != 1 || d.Supersedes != 0 || !d.Current || d.Outcome != OutcomeMerge || d.Note != "n" ||
		d.Created != time.Unix(1_700_000_000, 0).UTC() {
		t.Fatalf("decision: %+v", d)
	}
	if !reflect.DeepEqual(d.Sources, in.Sources) || d.Evidence.PreferencesHash != "abc" || d.Evidence.PreferencesRevision != 3 || d.Evidence.OriginalLanguage != "eng" {
		t.Fatalf("sources or evidence differ:\n got %+v\nwant %+v", d, in)
	}
	for _, f := range []struct {
		name      string
		got, want json.RawMessage
	}{{"preservation", d.Evidence.Preservation, in.Evidence.Preservation}, {"profile", d.Evidence.ComparisonProfile, in.Evidence.ComparisonProfile},
		{"recommendation", d.Evidence.Recommendation, in.Evidence.Recommendation}} {
		if !bytes.Equal(f.got, f.want) {
			t.Errorf("%s: %s, want %s", f.name, f.got, f.want)
		}
	}
	// The order the selections were given in is kept.
	if len(d.Selections) != 4 || d.Selections[1] != (DecisionSelection{"audio", "B", 2}) || d.Selections[3].Index != -1 {
		t.Fatalf("selections: %+v", d.Selections)
	}
	if len(d.Overrides) != 2 || d.Overrides[1] != (DecisionOverride{"subtitle", "B", 3, "role", "SDH"}) {
		t.Fatalf("overrides: %+v", d.Overrides)
	}
}

func TestDecisionsAreAppendOnlyAndSupersedeInOrder(t *testing.T) {
	s, p := pairForDecisions(t)
	var ids []int64
	for _, o := range []string{OutcomeKeepBoth, OutcomeMerge, OutcomeRemovalCandidate} {
		d, err := s.AddDecision(ctx, decisionInput(p, o))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	hist, err := s.DecisionHistory(ctx, p.ID)
	if err != nil || len(hist) != 3 {
		t.Fatalf("history: %v %v", hist, err)
	}
	for i, d := range hist {
		wantPrev := int64(0)
		if i > 0 {
			wantPrev = ids[i-1]
		}
		if d.ID != ids[i] || d.Seq != i+1 || d.Supersedes != wantPrev || d.Current != (i == 2) {
			t.Errorf("history[%d] = id %d seq %d supersedes %d current %v", i, d.ID, d.Seq, d.Supersedes, d.Current)
		}
	}
	// The first decision is exactly as it was saved: a later one changed nothing.
	first, err := s.GetDecision(ctx, ids[0])
	if err != nil || first.Outcome != OutcomeKeepBoth || first.Current {
		t.Fatalf("first: %+v %v", first, err)
	}
	cur, ok, err := s.CurrentDecision(ctx, p.ID)
	if err != nil || !ok || cur.ID != ids[2] || cur.Target != "B" {
		t.Fatalf("current: %+v %v %v", cur, ok, err)
	}
	sums, err := s.CurrentDecisionSummaries(ctx)
	if err != nil || len(sums) != 1 || sums[p.ID].ID != ids[2] || sums[p.ID].Seq != 3 ||
		sums[p.ID].Sources[0].Fingerprint != "fp-A" || sums[p.ID].Sources[1].Fingerprint != "fp-B" || sums[p.ID].PreferencesHash != "abc" {
		t.Fatalf("summaries: %+v %v", sums, err)
	}

	// The database itself refuses to change or remove a saved decision, through
	// any program: triggers abort every UPDATE and DELETE.
	for _, stmt := range []string{
		`UPDATE decisions SET outcome = 'skip' WHERE id = 1`,
		`UPDATE decisions SET note = 'rewritten' WHERE id = 1`,
		`DELETE FROM decisions WHERE id = 1`,
		`UPDATE decision_sources SET fingerprint = 'x'`,
		`DELETE FROM decision_sources`,
		`UPDATE decision_evidence SET preferences_hash = 'x'`,
		`DELETE FROM decision_evidence`,
		`UPDATE decision_selections SET side = 'B'`,
		`DELETE FROM decision_selections`,
		`UPDATE decision_overrides SET value = 'x'`,
		`DELETE FROM decision_overrides`,
	} {
		if _, err := s.x.SQL().ExecContext(ctx, stmt); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("%s: err = %v, want the append-only abort", stmt, err)
		}
	}
	again, _ := s.GetDecision(ctx, ids[0])
	if again.Outcome != OutcomeKeepBoth || again.Note != "n" || again.Evidence.PreferencesHash != "abc" {
		t.Fatalf("a refused rewrite still changed the decision: %+v", again)
	}
}

func TestAddDecisionRejectsInconsistentOrIncompleteDecisions(t *testing.T) {
	s, p := pairForDecisions(t)
	for name, mod := range map[string]func(*DecisionInput){
		"unknown outcome":          func(in *DecisionInput) { in.Outcome = "delete-it" },
		"removal without target":   func(in *DecisionInput) { in.Outcome, in.Target = OutcomeRemovalCandidate, "" },
		"restore with bad target":  func(in *DecisionInput) { in.Outcome, in.Target = OutcomeRestoreCandidate, "C" },
		"target on keep-both":      func(in *DecisionInput) { in.Outcome, in.Target = OutcomeKeepBoth, "A" },
		"selections on keep-both":  func(in *DecisionInput) { in.Outcome = OutcomeKeepBoth },
		"no fingerprint on A":      func(in *DecisionInput) { in.Sources[0].Fingerprint, in.Sources[0].FingerprintAlgorithm = "", "" },
		"probe not JSON":           func(in *DecisionInput) { in.Sources[1].Probe = json.RawMessage(`{nope`) },
		"sides swapped":            func(in *DecisionInput) { in.Sources[0].Side = "B" },
		"no preferences hash":      func(in *DecisionInput) { in.Evidence.PreferencesHash = "" },
		"snapshot not JSON":        func(in *DecisionInput) { in.Evidence.Preservation = json.RawMessage(`x`) },
		"source id does not exist": func(in *DecisionInput) { in.Sources[0].SourceID = 999 },
	} {
		in := decisionInput(p, OutcomeMerge)
		mod(&in)
		if _, err := s.AddDecision(ctx, in); !errors.Is(err, ErrDecisionInvalid) {
			t.Errorf("%s: err = %v, want ErrDecisionInvalid", name, err)
		}
	}
	if _, err := s.AddDecision(ctx, DecisionInput{}); !errors.Is(err, ErrDecisionInvalid) {
		t.Errorf("empty: %v", err)
	}
	in := decisionInput(p, OutcomeSkip)
	in.PairID = 999
	if _, err := s.AddDecision(ctx, in); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown pair: %v", err)
	}
	if hist, err := s.DecisionHistory(ctx, p.ID); err != nil || len(hist) != 0 {
		t.Fatalf("a rejected decision left rows behind: %v %v", hist, err)
	}
	var n int
	for _, tbl := range appendOnly {
		if err := s.x.SQL().QueryRow(`SELECT count(*) FROM ` + tbl).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d rows after rejected decisions (%v)", tbl, n, err)
		}
	}
	if _, err := s.DecisionHistory(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("history of a missing pair: %v", err)
	}
	if _, err := s.GetDecision(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Errorf("get missing: %v", err)
	}
	if _, ok, err := s.CurrentDecision(ctx, p.ID); ok || err != nil {
		t.Errorf("current of an undecided pair: %v %v", ok, err)
	}
}

func TestConcurrentDecisionsGetDistinctSequenceNumbers(t *testing.T) {
	s, p := pairForDecisions(t)
	other, err := Open(ctx, filepath.Dir(s.Path()), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		st := []*Store{s, other}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := st.AddDecision(ctx, decisionInput(p, OutcomeSkip))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	hist, err := s.DecisionHistory(ctx, p.ID)
	if err != nil || len(hist) != 20 {
		t.Fatalf("%d decisions, %v", len(hist), err)
	}
	for i, d := range hist {
		if d.Seq != i+1 || (i > 0 && d.Supersedes != hist[i-1].ID) {
			t.Fatalf("decision %d: seq %d supersedes %d (previous id %d)", i, d.Seq, d.Supersedes, hist[max(i-1, 0)].ID)
		}
	}
}

func TestExportIncludesDecisionsWithEvidence(t *testing.T) {
	s, p := pairForDecisions(t)
	if _, err := s.AddDecision(ctx, decisionInput(p, OutcomeMerge)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddDecision(ctx, decisionInput(p, OutcomeKeepBoth)); err != nil {
		t.Fatal(err)
	}
	render := func() string {
		ex, err := s.Export(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		if err := ex.WriteJSON(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	first := render()
	if first != render() {
		t.Fatal("two exports of the same database differ")
	}
	var ex Export
	if err := json.Unmarshal([]byte(first), &ex); err != nil {
		t.Fatal(err)
	}
	if len(ex.Decisions) != 2 {
		t.Fatalf("decisions: %+v", ex.Decisions)
	}
	d1, d2 := ex.Decisions[0], ex.Decisions[1]
	if d1.Current || !d2.Current || d2.Supersedes != d1.ID || d1.Seq != 1 || d2.Seq != 2 {
		t.Fatalf("history in the export: %+v %+v", d1, d2)
	}
	if len(d1.Sources) != 2 || d1.Sources[0].Fingerprint != "fp-A" || d1.Sources[1].FFprobeVersion != "ffprobe 7" ||
		!strings.Contains(string(d1.Sources[0].Probe), `"path"`) {
		t.Fatalf("sources in the export: %+v", d1.Sources)
	}
	if d1.Evidence.PreferencesHash != "abc" || d1.Evidence.FrankenmuxVersion != "dev" || compact(t, d1.Evidence.Preservation) != `{"x":1}` ||
		len(d1.Selections) != 4 || len(d1.Overrides) != 2 || d1.Overrides[0].Basis != "judgment" {
		t.Fatalf("evidence in the export: %+v", d1)
	}
	// Without probes (history) the probe documents are left out.
	if got := (Decision{Sources: [2]DecisionSource{{Probe: json.RawMessage(`{}`)}, {}}}).Export(false); got.Sources[0].Probe != nil {
		t.Fatal("Export(false) kept a probe")
	}
	// A database with no decisions exports an empty list, not null.
	empty, _ := Open(ctx, t.TempDir(), Options{})
	defer empty.Close()
	ex2, _ := empty.Export(ctx)
	var b bytes.Buffer
	ex2.WriteJSON(&b)
	if !strings.Contains(b.String(), `"decisions": []`) {
		t.Fatalf("empty export: %s", b.String())
	}
}

// compact removes the indentation the export adds to embedded JSON.
func compact(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestCheckCountsDecisions(t *testing.T) {
	s, p := pairForDecisions(t)
	s.AddDecision(ctx, decisionInput(p, OutcomeSkip))
	s.AddDecision(ctx, decisionInput(p, OutcomeSkip))
	r, err := s.Check(ctx)
	if err != nil || !r.OK() || r.Decisions != 2 || !strings.Contains(r.String(), "decisions       2") {
		t.Fatalf("%+v %v\n%s", r, err, r)
	}
}

// --- migration v1 to v2 --------------------------------------------------------

func TestMigrationToV2KeepsEverythingAndBacksUpFirst(t *testing.T) {
	dir := t.TempDir()
	// A real version-1 database: opened with only the first migration.
	v1, err := openWith(ctx, dir, Options{}, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := v1.AddPair(ctx, SourceInput{Path: "/m/a.mkv", Size: 10, MTimeSec: 100}, SourceInput{Path: "/m/b.mkv", Size: 20, MTimeSec: 200}, "keep me")
	if err != nil {
		t.Fatal(err)
	}
	if err := v1.MarkPairOpened(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	path := v1.Path()
	v1.Close()
	before := metaOf(t, path)
	if before["schema_version"] != 1 {
		t.Fatalf("setup: %v", before)
	}

	var warns []string
	s, err := Open(ctx, dir, Options{Warn: func(m string) { warns = append(warns, m) }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	m := metaOf(t, path)
	if m["schema_version"] != 2 || m["min_reader"] != 1 || m["min_writer"] != 2 || m["write_seq"] != before["write_seq"]+1 {
		t.Fatalf("meta after migration: %v (before %v)", m, before)
	}
	bks, err := sqlitex.Backups(s.BackupDir(), DBName)
	if err != nil || len(bks) != 1 || bks[0].Schema != 1 || !strings.HasPrefix(filepath.Base(bks[0].Path), "frankenmux-v1-") {
		t.Fatalf("a migration takes a backup of the old schema first: %+v %v", bks, err)
	}
	if bm := metaOf(t, bks[0].Path); bm["schema_version"] != 1 {
		t.Fatalf("the backup must be the pre-migration database: %v", bm)
	}
	got, err := s.GetPair(ctx, p.ID)
	if err != nil || got.Title != "keep me" || !got.Opened() || got.A.Path != "/m/a.mkv" || got.B.Size != 20 {
		t.Fatalf("the migration changed existing data: %+v %v", got, err)
	}
	// The new tables work and the integrity checks pass.
	if _, err := s.AddDecision(ctx, decisionInput(got, OutcomeSkip)); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Check(ctx); err != nil || !r.OK() || r.Decisions != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	// An older binary (schema 1) may read this database but not write it.
	old, err := openWith(ctx, dir, Options{Warn: func(m string) { warns = append(warns, m) }}, migrations[:1])
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if !old.ReadOnly() {
		t.Fatal("a schema-1 binary must open a schema-2 database read-only")
	}
	if _, err := old.GetPair(ctx, p.ID); err != nil {
		t.Fatalf("read: %v", err)
	}
	if _, err := old.UpsertSource(ctx, SourceInput{Path: "/late"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("write: %v", err)
	}
}

// --- replace-style rewrites ----------------------------------------------------

// snapshotTable is every row of a table, every column, in a deterministic order,
// rendered with its SQLite type so that two snapshots are equal only if the
// stored values are byte-identical.
func snapshotTable(t *testing.T, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, table string) string {
	t.Helper()
	rows, err := q.QueryContext(ctx, `SELECT * FROM `+table+` ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			fmt.Fprintf(&b, "%T:%#v|", v, v)
		}
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestReplaceStyleInsertsCannotRewriteASavedDecision: INSERT OR REPLACE, REPLACE
// and an upsert resolve a key collision by deleting the old row without firing
// the DELETE trigger (unless recursive_triggers is on). Every table must refuse
// such an insert on every primary and unique key, with the pragmas in any state,
// and leave the original rows byte-identical.
func TestReplaceStyleInsertsCannotRewriteASavedDecision(t *testing.T) {
	s, p := pairForDecisions(t)
	if _, err := s.AddDecision(ctx, decisionInput(p, OutcomeMerge)); err != nil {
		t.Fatal(err)
	}
	// Every key of every table, as the columns to override in a copy of the
	// first row so that the copy collides with it on that key only, plus the
	// column that is changed (what a rewrite would do).
	type variant struct {
		name     string
		override map[string]string // column -> SQL expression
		mutate   string            // a column the rewrite changes, set to mutateTo
		mutateTo string
	}
	tables := []struct {
		name     string
		variants []variant
	}{
		{"decisions", []variant{
			{"primary key id", map[string]string{"note": `'rewritten'`}, "note", `'rewritten'`},
			{"unique pair_id and seq", map[string]string{"id": `999`, "note": `'rewritten'`}, "note", `'rewritten'`},
		}},
		{"decision_sources", []variant{
			{"primary key decision_id and side", map[string]string{"fingerprint": `'rewritten'`}, "fingerprint", `'rewritten'`},
		}},
		{"decision_evidence", []variant{
			{"primary key decision_id", map[string]string{"preferences_hash": `'rewritten'`}, "preferences_hash", `'rewritten'`},
		}},
		{"decision_selections", []variant{
			{"primary key decision_id and position", map[string]string{"stream_index": `77`}, "stream_index", `77`},
			{"unique decision_id, kind, side and stream_index", map[string]string{"position": `99`}, "position", `99`},
		}},
		{"decision_overrides", []variant{
			{"primary key decision_id and position", map[string]string{"value": `'rewritten'`}, "value", `'rewritten'`},
			{"unique decision_id, kind, side, stream_index and field", map[string]string{"position": `99`, "value": `'rewritten'`}, "value", `'rewritten'`},
		}},
	}
	verbs := []string{"INSERT OR REPLACE", "REPLACE", "INSERT OR IGNORE", "INSERT OR ROLLBACK", "INSERT OR FAIL", "INSERT OR ABORT"}

	for _, pragmas := range []string{"", "PRAGMA recursive_triggers = ON", "PRAGMA recursive_triggers = OFF", "PRAGMA foreign_keys = OFF"} {
		conn, err := s.x.SQL().Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if pragmas != "" {
			if _, err := conn.ExecContext(ctx, pragmas); err != nil {
				t.Fatal(err)
			}
		}
		for _, tb := range tables {
			cols, err := tableColumns(conn, tb.name)
			if err != nil {
				t.Fatal(err)
			}
			before := snapshotTable(t, conn, tb.name)
			if before == "" {
				t.Fatalf("%s has no rows to protect", tb.name)
			}
			for _, v := range tb.variants {
				exprs := make([]string, len(cols))
				for i, c := range cols {
					exprs[i] = c
					if e, ok := v.override[c]; ok {
						exprs[i] = e
					}
				}
				insertSelect := ` INTO ` + tb.name + `(` + strings.Join(cols, ", ") + `) SELECT ` + strings.Join(exprs, ", ") + ` FROM ` + tb.name + ` WHERE true LIMIT 1`
				stmts := []string{}
				for _, verb := range verbs {
					stmts = append(stmts, verb+insertSelect)
				}
				// An upsert: the plain insert collides and the conflict clause would
				// rewrite the column.
				stmts = append(stmts,
					`INSERT`+insertSelect+` ON CONFLICT DO UPDATE SET `+v.mutate+` = `+v.mutateTo,
					`INSERT`+insertSelect+` ON CONFLICT DO NOTHING`)
				for _, stmt := range stmts {
					label := fmt.Sprintf("%s / %s / %q / [%s]", tb.name, v.name, pragmas, stmt[:strings.Index(stmt, " INTO")])
					if strings.HasSuffix(stmt, "DO NOTHING") {
						label += " DO NOTHING"
					} else if strings.Contains(stmt, "DO UPDATE") {
						label += " DO UPDATE"
					}
					_, err := conn.ExecContext(ctx, stmt)
					if err == nil || !strings.Contains(err.Error(), "append-only") {
						t.Errorf("%s: err = %v, want the append-only refusal", label, err)
					}
					if after := snapshotTable(t, conn, tb.name); after != before {
						t.Errorf("%s: the table changed:\nbefore %s\nafter  %s", label, before, after)
					}
				}
			}
		}
		conn.Close()
	}

	// Every other table is untouched too, and the store still reads its decision.
	d, ok, err := s.CurrentDecision(ctx, p.ID)
	if err != nil || !ok || d.Note != "n" || d.Evidence.PreferencesHash != "abc" || d.Sources[0].Fingerprint != "fp-A" ||
		len(d.Selections) != 4 || len(d.Overrides) != 2 {
		t.Fatalf("the decision after the attempts: %+v %v %v", d, ok, err)
	}
	// And a legitimate new decision still saves.
	if _, err := s.AddDecision(ctx, decisionInput(p, OutcomeKeepBoth)); err != nil {
		t.Fatalf("a legitimate decision no longer saves: %v", err)
	}
}

func tableColumns(conn *sql.Conn, table string) ([]string, error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_info('`+table+`') ORDER BY cid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		cols = append(cols, c)
	}
	return cols, rows.Err()
}

// Without the insert triggers the replace statements really do rewrite a row
// (the bug this test file guards against): prove the trigger is what stops it,
// not a constraint, by dropping the trigger inside a rolled-back transaction.
func TestReplaceRewritesWhenTheCollisionTriggerIsGone(t *testing.T) {
	s, p := pairForDecisions(t)
	if _, err := s.AddDecision(ctx, decisionInput(p, OutcomeSkip)); err != nil {
		t.Fatal(err)
	}
	tx, err := s.x.SQL().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DROP TRIGGER decision_evidence_no_collision`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO decision_evidence SELECT decision_id, evidence_schema, frankenmux_version,
		recommend_rules_version, preferences_revision, 'rewritten', preservation_json, comparison_profile_json, original_language,
		recommendation_json FROM decision_evidence`); err != nil {
		t.Fatalf("with the trigger dropped the replace should succeed (it is the trigger that refuses it): %v", err)
	}
	var h string
	if err := tx.QueryRowContext(ctx, `SELECT preferences_hash FROM decision_evidence`).Scan(&h); err != nil || h != "rewritten" {
		t.Fatalf("%q %v", h, err)
	}
}
