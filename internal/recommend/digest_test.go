// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"encoding/json"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

func digestInput() Input {
	a := src("/a", []media.VideoStream{video(0, "h264", 1920, 1080)},
		[]media.AudioStream{audio(1, "flac", "eng", 6), audio(2, "ac3", "eng", 2, aCommentary(decl(true)))}, nil)
	b := src("/b", []media.VideoStream{video(0, "hevc", 1920, 1080)},
		[]media.AudioStream{audio(1, "ac3", "eng", 6), audio(2, "ac3", "spa", 6)}, []media.SubtitleStream{sub(3, "subrip", "eng")})
	return Input{A: a, B: b, Prefs: prefs(), OriginalLanguage: "eng"}
}

func TestDigestIgnoresWordingAndEqualProposalsHaveNoDiff(t *testing.T) {
	in := digestInput()
	d1 := mustPropose(t, in).Digest()
	d2 := mustPropose(t, in).Digest()
	if diff := d1.Diff(d2); len(diff) != 0 {
		t.Fatalf("the same proposal differs from itself: %v", diff)
	}
	// Reworded summaries and notes are not a difference of proposal.
	d3 := mustPropose(t, in).Digest()
	for i := range d3.Components {
		d3.Components[i].Summary = "reworded"
	}
	if diff := d1.Diff(d3); len(diff) != 0 {
		t.Fatalf("summaries are labels, not the proposal: %v", diff)
	}
	// The digest is JSON that survives a round trip unchanged.
	raw, err := json.Marshal(d1)
	if err != nil {
		t.Fatal(err)
	}
	var back Digest
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if diff := d1.Diff(back); len(diff) != 0 {
		t.Fatalf("round trip: %v", diff)
	}
}

func TestDigestDiffNamesWhatChanged(t *testing.T) {
	in := digestInput()
	then := mustPropose(t, in).Digest()
	in.Prefs.MainAudioLanguages = []string{"eng", "spa"}
	now := mustPropose(t, in).Digest()
	diff := then.Diff(now)
	if len(diff) == 0 {
		t.Fatal("asking for Spanish main audio must change the proposal")
	}
	joined := strings.Join(diff, "\n")
	if !strings.Contains(joined, "B audio #2") || !strings.Contains(joined, "not-needed → keep") {
		t.Fatalf("diff does not name the dub: %s", joined)
	}
	// Merge suggestions are part of the proposal.
	in = digestInput()
	in.Prefs.ProposeLosslessMerge = false
	off := mustPropose(t, in).Digest()
	then = mustPropose(t, digestInput()).Digest()
	if len(then.Notes) == 0 {
		t.Skip("this pair makes no merge suggestion")
	}
	if diff := then.Diff(off); len(diff) == 0 || !strings.Contains(strings.Join(diff, ";"), "merge suggestions changed") {
		t.Fatalf("diff: %v", diff)
	}
	// A key no rule reads does not show.
	in = digestInput()
	in.Prefs.AlternateCuts = settings.AlternateCutsHold
	if diff := then.Diff(mustPropose(t, in).Digest()); len(diff) != 0 {
		t.Fatalf("alternate cuts: %v", diff)
	}
}

func TestDigestDiffHandlesComponentsThatAppearOrVanish(t *testing.T) {
	a := Digest{Components: []DigestComponent{{Side: SideA, Kind: KindAudio, Index: 1, Disposition: Keep, Summary: "x"}}}
	b := Digest{Components: []DigestComponent{{Side: SideA, Kind: KindAudio, Index: 2, Disposition: Held, Summary: "y"}}}
	got := strings.Join(a.Diff(b), "|")
	if !strings.Contains(got, "A audio #2 (y) was not part of the proposal and is now held") ||
		!strings.Contains(got, "A audio #1 (x) is no longer part of the proposal") {
		t.Fatalf("%s", got)
	}
	r1 := Digest{Components: []DigestComponent{{Side: SideA, Kind: KindAudio, Index: 1, Role: RoleDub, Disposition: Keep}}}
	r2 := Digest{Components: []DigestComponent{{Side: SideA, Kind: KindAudio, Index: 1, Disposition: Keep}}}
	if got := strings.Join(r1.Diff(r2), "|"); !strings.Contains(got, "role dub → none") {
		t.Fatalf("%s", got)
	}
	l1 := Digest{KeepBOnly: []DigestLoss{{Side: SideA, Kind: KindAudio, Index: 1}}}
	l2 := Digest{KeepBOnly: []DigestLoss{{Side: SideA, Kind: KindAudio, Index: 2, Held: true}}}
	got = strings.Join(l1.Diff(l2), "|")
	if !strings.Contains(got, "keeping B alone now also loses A audio #2") || !strings.Contains(got, "keeping B alone no longer loses A audio #1") {
		t.Fatalf("%s", got)
	}
}
