// SPDX-License-Identifier: GPL-3.0-or-later

package decision

import (
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
)

func TestNewRequestMerge(t *testing.T) {
	a, b := probeA("/a"), probeB("/b")
	req, err := NewRequest(7, Flags{Video: "A", Audio: "A:1, B:2,A:2", Subs: "B:3", Chapters: "B", Note: "  keep the dub  ",
		Overrides: []string{"B:audio:2:language=Spanish", "A:subtitle:3:role=SDH", "A:audio:1:role=main-audio"}, OriginalLanguage: " eng "}, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if req.PairID != 7 || req.Outcome != Merge || req.Note != "keep the dub" || req.OriginalLanguage != "eng" || req.Target != "" {
		t.Fatalf("request: %+v", req)
	}
	want := []Ref{
		{recommend.SideA, recommend.KindVideo, 0},
		{recommend.SideA, recommend.KindAudio, 1}, {recommend.SideB, recommend.KindAudio, 2}, {recommend.SideA, recommend.KindAudio, 2},
		{recommend.SideB, recommend.KindSubtitle, 3},
		{recommend.SideB, recommend.KindChapters, -1},
	}
	if len(req.Selections) != len(want) {
		t.Fatalf("selections: %+v", req.Selections)
	}
	for i := range want {
		if req.Selections[i] != want[i] {
			t.Errorf("selection %d = %v, want %v", i, req.Selections[i], want[i])
		}
	}
	wantO := []Override{
		{Ref{recommend.SideB, recommend.KindAudio, 2}, FieldLanguage, "spa"},
		{Ref{recommend.SideA, recommend.KindSubtitle, 3}, FieldRole, "SDH"},
		{Ref{recommend.SideA, recommend.KindAudio, 1}, FieldRole, "main audio"},
	}
	for i := range wantO {
		if req.Overrides[i] != wantO[i] {
			t.Errorf("override %d = %+v, want %+v", i, req.Overrides[i], wantO[i])
		}
	}
}

func TestNewRequestOutcomes(t *testing.T) {
	a, b := probeA("/a"), probeB("/b")
	ok := func(name string, f Flags, want Outcome, target recommend.Side) {
		t.Helper()
		req, err := NewRequest(1, f, a, b)
		if err != nil || req.Outcome != want || req.Target != target || len(req.Selections) != 0 {
			t.Errorf("%s: %+v %v", name, req, err)
		}
	}
	ok("keep-both", Flags{Outcome: "keep-both"}, KeepBoth, "")
	ok("case", Flags{Outcome: " Keep-Both "}, KeepBoth, "")
	ok("unresolved", Flags{Outcome: "unresolved"}, Unresolved, "")
	ok("skip with a note", Flags{Outcome: "skip", Note: "later"}, Skip, "")
	ok("removal", Flags{Outcome: "removal-candidate", Target: "b"}, RemovalCandidate, recommend.SideB)
	ok("restore", Flags{Outcome: "restore-candidate", Target: "A"}, RestoreCandidate, recommend.SideA)
}

func TestNewRequestRefusals(t *testing.T) {
	a, b := probeA("/a"), probeB("/b")
	for name, c := range map[string]struct {
		f    Flags
		want string
	}{
		"nothing":                       {Flags{}, "say what you decided"},
		"unknown outcome":               {Flags{Outcome: "delete"}, "not an outcome"},
		"merge without video":           {Flags{Outcome: "merge", Audio: "A:1"}, "exactly one video"},
		"two videos":                    {Flags{Video: "A:0,B:0"}, "exactly one video"},
		"bare side with two videos":     {Flags{Video: "B"}, "B has 2 video streams (0, 5)"},
		"video that is not there":       {Flags{Video: "A:5"}, "A has no video stream #5 (it has 0)"},
		"audio not there":               {Flags{Video: "A", Audio: "B:9"}, "B has no audio stream #9"},
		"a subtitle given as audio":     {Flags{Video: "A", Audio: "A:3"}, "A has no audio stream #3"},
		"bare audio is ambiguous":       {Flags{Video: "A", Audio: "A"}, "A has 2 audio streams"},
		"duplicate":                     {Flags{Video: "A", Audio: "A:1,A:1"}, "listed twice"},
		"not a side":                    {Flags{Video: "C"}, "not a side and stream"},
		"not a number":                  {Flags{Video: "A", Audio: "A:x"}, "not a stream number"},
		"chapters where there are none": {Flags{Video: "A", Chapters: "A"}, "A has no chapters"},
		"chapters by number":            {Flags{Video: "A", Chapters: "B:1"}, "chosen by side only"},
		"selections on keep-both":       {Flags{Outcome: "keep-both", Video: "A"}, "select components for a merge"},
		"removal without target":        {Flags{Outcome: "removal-candidate"}, "say which with --target"},
		"restore with a bad target":     {Flags{Outcome: "restore-candidate", Target: "C"}, "say which with --target"},
		"target on a merge":             {Flags{Video: "A", Target: "A"}, "--target only goes with"},
		"override syntax":               {Flags{Outcome: "skip", Overrides: []string{"A:audio:1"}}, "use SIDE:KIND:INDEX:FIELD=VALUE"},
		"override on video":             {Flags{Outcome: "skip", Overrides: []string{"A:video:0:language=eng"}}, "use audio or subtitle"},
		"override of a missing stream":  {Flags{Outcome: "skip", Overrides: []string{"A:audio:9:language=eng"}}, "no audio stream #9"},
		"override language unknown":     {Flags{Outcome: "skip", Overrides: []string{"A:audio:1:language=Klingon"}}, "Klingon"},
		"override language und":         {Flags{Outcome: "skip", Overrides: []string{"A:audio:1:language=und"}}, "und"},
		"override role of wrong kind":   {Flags{Outcome: "skip", Overrides: []string{"A:audio:1:role=sdh"}}, "not a role for a audio stream"},
		"override field":                {Flags{Outcome: "skip", Overrides: []string{"A:audio:1:color=red"}}, "not a field"},
		"override twice":                {Flags{Outcome: "skip", Overrides: []string{"A:audio:1:language=eng", "A:audio:1:language=fre"}}, "overridden twice"},
		"note too long":                 {Flags{Outcome: "skip", Note: strings.Repeat("x", MaxNote+1)}, "limit"},
		"note not UTF-8":                {Flags{Outcome: "skip", Note: "a\xffb"}, "not valid UTF-8"},
	} {
		if _, err := NewRequest(1, c.f, a, b); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to contain %q", name, err, c.want)
		}
	}
	// User input in an error never carries a control character to the terminal.
	_, err := NewRequest(1, Flags{Outcome: "skip", Overrides: []string{"A:audio:1:language=\x1b[31mred"}}, a, b)
	if err == nil || strings.ContainsRune(err.Error(), 0x1b) {
		t.Errorf("error leaks a control character: %q", err)
	}
}

func TestOutcomeHelpers(t *testing.T) {
	for _, o := range Outcomes {
		if got, ok := ParseOutcome(string(o)); !ok || got != o {
			t.Errorf("ParseOutcome(%q) = %q, %v", o, got, ok)
		}
	}
	if !RemovalCandidate.NeedsTarget() || !RestoreCandidate.NeedsTarget() || Merge.NeedsTarget() || Skip.NeedsTarget() {
		t.Error("NeedsTarget")
	}
	if Unresolved.Concluded() || !Skip.Concluded() || !Merge.Concluded() {
		t.Error("Concluded")
	}
}
