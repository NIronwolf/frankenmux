// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func assertDrawable(t *testing.T, text string) {
	t.Helper()
	if len(text) > noticeMax {
		t.Errorf("%q is %d glyphs, over %d", text, len(text), noticeMax)
	}
	for _, r := range text {
		if !strings.ContainsRune(statusGlyphSet, r) {
			t.Errorf("%q: %q has no glyph in the status strip", text, r)
		}
	}
}

// The Go side's list of drawable characters is the one in native.c, glyph for glyph.
func TestStatusGlyphSetMatchesNative(t *testing.T) {
	src, err := os.ReadFile("native.c")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`status_chars\[\] = "([^"]*)";`).FindSubmatch(src)
	if m == nil {
		t.Fatal("status_chars not found in native.c")
	}
	if got, want := string(m[1])+"\n", statusGlyphSet; got != want {
		t.Fatalf("native.c draws %q, statusGlyphSet is %q", got, want)
	}
	if n := strings.Count(string(src[strings.Index(string(src), "status_glyphs[][7]"):strings.Index(string(src), "// draw_text draws")]), "\n  {"); n != len(m[1]) {
		t.Fatalf("%d glyph rows for %d characters", n, len(m[1]))
	}
}

func TestFitNotice(t *testing.T) {
	cases := []struct {
		in   string
		max  int
		want string
	}{
		{"wait: still indexing", 70, "WAIT: STILL INDEXING"},
		{"a,  b;\tc\nd", 70, "A B C D"},              // Undrawable and spacing characters become single spaces.
		{"  trailing — dash  ", 70, "TRAILING DASH"}, // Em dash has no glyph.
		{"B plays at 0.959x", 70, "B PLAYS AT 0.959X"},
		{"ONE TWO THREE FOUR", 14, "ONE TWO..."},         // Cut at a word boundary, never mid-word.
		{"ONE TWO THREE FOUR", 13, "ONE TWO..."},         // Boundary exactly at the cut.
		{"ONE TWO THREE FOUR", 18, "ONE TWO THREE FOUR"}, // Fits exactly.
		{"ABCDEFGHIJKLMNOP", 10, "ABCDEFG..."},           // One long word has nowhere to back up to.
	}
	for _, c := range cases {
		got := fitNotice(c.in, c.max)
		if got != c.want {
			t.Errorf("fitNotice(%q, %d) = %q, want %q", c.in, c.max, got, c.want)
		}
		assertDrawable(t, got)
	}
}

func TestNoticeBoardExpiresAfterFiveSeconds(t *testing.T) {
	var b noticeBoard
	t0 := time.Unix(100, 0)
	if b.active(t0) != "" {
		t.Fatal("empty board shows a notice")
	}
	b.post(t0, "FIRST")
	if b.active(t0.Add(noticeDuration-time.Millisecond)) != "FIRST" {
		t.Fatal("notice gone early")
	}
	if b.active(t0.Add(noticeDuration)) != "" {
		t.Fatal("notice outlived its time")
	}
	b.post(t0.Add(time.Second), "SECOND") // A newer notice replaces and restarts the time.
	if b.active(t0.Add(noticeDuration+time.Millisecond)) != "SECOND" {
		t.Fatal("newer notice did not restart the clock")
	}
	b.post(t0, "") // An empty text (nothing to say) must not blank a live notice.
	if b.active(t0.Add(noticeDuration+time.Millisecond)) != "SECOND" {
		t.Fatal("empty post cleared the notice")
	}
}

// skipsFor runs planSync as setSync does and returns the skips.
func skipsFor(t *testing.T, modes []syncMode, native [2]float64, constant [2]bool, indexInstalled bool) []syncSkip {
	t.Helper()
	var skips []syncSkip
	for _, m := range modes {
		var err error
		if m != syncTimestamp && !indexInstalled {
			err = refuse(refuseNeedsIndex, 0, "anchored modes need the packet index (still indexing, or unavailable)")
		} else {
			_, err = planSync(m, [2]float64{}, native, constant, [2]float64{1, 1}, nil)
		}
		if err != nil {
			skips = append(skips, syncSkip{m, err})
		}
	}
	return skips
}

func TestSyncRefusedNotice(t *testing.T) {
	both := []syncMode{syncAnchoredSame, syncAnchoredUnequal}
	cases := []struct {
		name           string
		native         [2]float64
		constant       [2]bool
		indexInstalled bool
		indexFailed    bool
		want           string
	}{
		{"still indexing", [2]float64{}, [2]bool{}, false, false, "WAIT: STILL INDEXING - SYNC UNCHANGED"},
		{"index failed", [2]float64{}, [2]bool{}, false, true, "INDEX UNAVAILABLE - ANCHORED SYNC UNCHANGED"},
		// Two reasons do not fit in one line; the oldest is dropped first.
		{"rates unknown", [2]float64{}, [2]bool{}, true, false, "SYNC UNCHANGED - UNEQUAL CADENCE: A RATE UNKNOWN"},
		{"B not constant", [2]float64{25, 24.7}, [2]bool{true, false}, true, false, "SYNC UNCHANGED - UNEQUAL CADENCE: B TIMING NOT CONSTANT"},
	}
	for _, c := range cases {
		got := syncRefusedNotice(skipsFor(t, both, c.native, c.constant, c.indexInstalled), c.indexFailed)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		assertDrawable(t, got)
	}
}

func TestSyncChangedNotice(t *testing.T) {
	ntsc := 24000.0 / 1001
	// M from timestamp with an NTSC and a PAL source: same-cadence is skipped
	// (rates differ) and unequal-cadence is chosen.
	skips := skipsFor(t, []syncMode{syncAnchoredSame}, [2]float64{ntsc, 25}, [2]bool{true, true}, true)
	got := syncChangedNotice(syncAnchoredUnequal, skips, false)
	if want := "ANCHORED UNEQUAL-CADENCE - SKIPPED SAME CADENCE: NEEDS EQUAL RATES"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	assertDrawable(t, got)
	if got := syncChangedNotice(syncAnchoredSame, nil, false); got != "" {
		t.Errorf("a change that skipped nothing needs no notice, got %q", got)
	}
	// The rate key stepping over rates that do not fit.
	rates := []syncSkip{{syncAnchoredUnequal, errors.New("x")}, {syncAnchoredUnequal, errors.New("y")}}
	if got, want := syncChangedNotice(syncAnchoredUnequal, rates, false), "SKIPPED 2 RATES THAT DO NOT FIT PACKETS"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := syncChangedNotice(syncAnchoredUnequal, rates[:1], false), "SKIPPED 1 RATE THAT DO NOT FIT PACKETS"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Every refusal kind has its own short wording, and the wording survives the
// errors that planSync joins and wraps.
func TestReasonNoticeKinds(t *testing.T) {
	grid := &syncRefusal{kind: refuseGridMismatch, err: errors.New("source 0 has nonuniform cadence at frame 3 ...")}
	cases := []struct {
		err  error
		want string
	}{
		{refuse(refuseNeedsIndex, 0, "x"), "STILL INDEXING"},
		{refuse(refuseRateUnknown, 1, "x"), "B RATE UNKNOWN"},
		{refuse(refuseRateNotConst, 0, "x"), "A TIMING NOT CONSTANT"},
		{refuse(refuseUnequalRates, 0, "x"), "NEEDS EQUAL RATES"},
		{grid, "RATE DOES NOT FIT PACKETS"},
		{errors.Join(errors.New("other"), grid), "RATE DOES NOT FIT PACKETS"},
		{fmt.Errorf("wrapped: %w", grid), "RATE DOES NOT FIT PACKETS"},
		{errors.New("something else"), "something else"},
	}
	for _, c := range cases {
		if got := reasonNotice(c.err, false); got != c.want {
			t.Errorf("reasonNotice(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	if got := reasonNotice(refuse(refuseNeedsIndex, 0, "x"), true); got != "INDEX UNAVAILABLE" {
		t.Errorf("failed index: %q", got)
	}
}

// The console text of a refusal is unchanged by the classification.
func TestRefusalKeepsConsoleText(t *testing.T) {
	_, err := buildAlignment(syncAnchoredSame, [2]float64{25, 24000.0 / 1001}, [2]float64{})
	want := "same-cadence needs equal rates, but A is 25.000 fps and B is 23.976 fps"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
	_, err = resolveRate(1, 0, 0, false)
	if err == nil || !strings.HasPrefix(err.Error(), "B rate unknown: the packet index has not arrived") {
		t.Fatalf("got %v", err)
	}
}

func TestControlNotice(t *testing.T) {
	u := &syncUnchanged{text: "sync unchanged, nothing usable: long console text", notice: "WAIT: STILL INDEXING - SYNC UNCHANGED"}
	if got := controlNotice(fmt.Errorf("ctl: %w", u)); got != u.notice {
		t.Errorf("got %q", got)
	}
	got := controlNotice(errors.New("mpv command failed with an unusually long explanation that goes on and on past the width"))
	if !strings.HasPrefix(got, "CONTROL WARNING: MPV COMMAND FAILED") || !strings.HasSuffix(got, "...") {
		t.Errorf("got %q", got)
	}
	assertDrawable(t, got)
	if u.Error() != u.text {
		t.Errorf("console text changed: %q", u.Error())
	}
}

func TestIndexLine(t *testing.T) {
	if got, want := indexLine(indexBuilding, 0, 12400*time.Millisecond), "INDEXING PACKETS (A) 12 S"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := indexLine(indexBuilding, 1, 0); !strings.Contains(got, "(B) 0 S") {
		t.Errorf("got %q", got)
	}
	if got, want := indexLine(indexFailed, 0, time.Hour), "INDEX UNAVAILABLE"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := indexLine(indexReady, 0, time.Hour); got != "" {
		t.Errorf("a ready index shows nothing, got %q", got)
	}
	for _, p := range []indexPhase{indexBuilding, indexFailed} {
		assertDrawable(t, indexLine(p, 1, 3600*time.Second))
	}
	if noticeLine("LIVE", "INDEX") != "LIVE" || noticeLine("", "INDEX") != "INDEX" || noticeLine("", "") != "" {
		t.Error("a live notice must win over the index status")
	}
}

// Every fixed notice text in render.go fits the strip.
func TestFixedNoticesAreDrawable(t *testing.T) {
	src, err := os.ReadFile("render.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`notices\.post\(time\.Now\(\), ("[^"]*")\)`).FindAllSubmatch(src, -1) {
		text := strings.Trim(string(m[1]), `"`)
		if text != fitNotice(text, noticeMax) {
			t.Errorf("notice %q is not what fitNotice would draw (%q)", text, fitNotice(text, noticeMax))
		}
	}
}

func TestSpoken(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"63%":                    "Picture at 63 %",
		"SYNCING 7%":             "Syncing 7%",
		"WAIT: STILL INDEXING":   "Wait: still indexing",
		"RIGHT: LOADING 3 - 50%": "Right: loading 3. 50%",
		"B PLAYS AT 0.959X":      "Right plays at 0.959x",
	} {
		if got := spoken(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
