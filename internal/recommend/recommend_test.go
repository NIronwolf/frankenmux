// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"encoding/json"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

func TestAudioRoleAndDisposition(t *testing.T) {
	cases := []struct {
		name     string
		a        media.AudioStream
		prefs    func(*settings.Preservation)
		orig     string
		wantRole Role
		wantBase Tag
		wantDisp Disposition
		wantTag  Tag    // a reason with this tag must exist ...
		wantText string // ... and contain this text
	}{
		{name: "commentary by container flag, any language kept",
			a:        audio(1, "ac3", "eng", 2, aCommentary(decl(true))),
			wantRole: RoleCommentary, wantBase: TagFact, wantDisp: Keep, wantTag: TagFact, wantText: "container marks it as commentary"},
		{name: "commentary by title only is a heuristic",
			a:        audio(1, "ac3", "eng", 2, aTitle("Director Commentary"), aCommentary(heur("title-mentions-commentary"))),
			wantRole: RoleCommentary, wantBase: TagHeuristic, wantDisp: Keep, wantTag: TagHeuristic, wantText: "title-mentions-commentary"},
		{name: "commentary in a language the preferences skip is not needed",
			a:        audio(1, "ac3", "spa", 2, aCommentary(decl(true))),
			prefs:    func(p *settings.Preservation) { p.CommentaryLanguages = []string{"eng"} },
			wantRole: RoleCommentary, wantBase: TagFact, wantDisp: NotNeeded},
		{name: "commentary guessed from the title is held rather than dropped when main audio rule would keep it",
			a:        audio(1, "ac3", "eng", 2, aTitle("Commentary"), aCommentary(heur("title-mentions-commentary"))),
			prefs:    func(p *settings.Preservation) { p.CommentaryLanguages = []string{} },
			wantRole: RoleCommentary, wantBase: TagHeuristic, wantDisp: Held, wantText: "guess from the title"},
		{name: "declared commentary is dropped when the preferences keep none",
			a:        audio(1, "ac3", "eng", 2, aCommentary(decl(true))),
			prefs:    func(p *settings.Preservation) { p.CommentaryLanguages = []string{} },
			wantRole: RoleCommentary, wantBase: TagFact, wantDisp: NotNeeded},
		{name: "audio description is not asked for",
			a:        audio(1, "aac", "eng", 2, aAD(decl(true))),
			wantRole: RoleAudioDescription, wantBase: TagFact, wantDisp: NotNeeded},
		{name: "commentary and audio description together is ambiguous and held",
			a:        audio(1, "aac", "eng", 2, aAD(decl(true)), aCommentary(decl(true))),
			wantRole: RoleUnknown, wantDisp: Held, wantText: "ambiguous"},
		{name: "und language is held",
			a:        audio(1, "ac3", "und", 6),
			wantRole: RoleUnknown, wantDisp: Held, wantTag: TagFact, wantText: "undetermined"},
		{name: "missing language tag is held",
			a:        audio(1, "ac3", "", 6),
			wantRole: RoleUnknown, wantDisp: Held, wantTag: TagFact, wantText: "no language tag"},
		{name: "und language is kept when the preferences say keep unknown",
			a:        audio(1, "ac3", "und", 6),
			prefs:    func(p *settings.Preservation) { p.UnknownLanguageTracks = settings.UnknownTracksKeep },
			wantRole: RoleUnknown, wantDisp: Keep},
		{name: "foreign dub, original language not known, is held (the rule says original)",
			a:        audio(1, "ac3", "spa", 6),
			wantRole: RoleUnknown, wantDisp: Held, wantText: "original language is not known"},
		{name: "foreign dub, original language known, is a dub and not needed",
			a:        audio(1, "ac3", "spa", 6),
			orig:     "eng",
			wantRole: RoleDub, wantBase: TagHeuristic, wantDisp: NotNeeded, wantTag: TagJudgment, wantText: "original language as English"},
		{name: "foreign original language, known, is kept as main audio",
			a:        audio(1, "ac3", "jpn", 6),
			orig:     "jpn",
			wantRole: RoleMainAudio, wantBase: TagHeuristic, wantDisp: Keep, wantTag: TagJudgment},
		{name: "original given as a name and as a 2-letter code",
			a:        audio(1, "ac3", "fre", 6),
			orig:     "fr",
			wantRole: RoleMainAudio, wantBase: TagHeuristic, wantDisp: Keep},
		{name: "english audio with unknown original is kept by the explicit english rule",
			a:        audio(1, "ac3", "eng", 6),
			wantRole: RoleUnknown, wantDisp: Keep},
		{name: "lossless foreign audio is kept by the lossless rule when listed",
			a:        audio(1, "flac", "ger", 6),
			orig:     "eng",
			prefs:    func(p *settings.Preservation) { p.LosslessAudioLanguages = []string{"eng", "ger"} },
			wantRole: RoleDub, wantDisp: Keep, wantText: "lossless audio"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := prefs()
			if tc.prefs != nil {
				tc.prefs(&p)
			}
			r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{tc.a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: p, OriginalLanguage: tc.orig})
			c := find(t, r, SideA, KindAudio, 1)
			if c.Role != tc.wantRole {
				t.Errorf("role = %q, want %q", c.Role, tc.wantRole)
			}
			if tc.wantBase != "" && c.RoleBasis != tc.wantBase {
				t.Errorf("role basis = %q, want %q", c.RoleBasis, tc.wantBase)
			}
			if c.Disposition != tc.wantDisp {
				t.Errorf("disposition = %q (%s), want %q", c.Disposition, c.Decision, tc.wantDisp)
			}
			if tc.wantText != "" {
				found := strings.Contains(c.Decision, tc.wantText)
				for _, rs := range c.Reasons {
					if (tc.wantTag == "" || rs.Tag == tc.wantTag) && strings.Contains(rs.Text, tc.wantText) {
						found = true
					}
				}
				if !found {
					t.Errorf("no decision or reason (tag %q) contains %q\ndecision: %s\nreasons: %+v", tc.wantTag, tc.wantText, c.Decision, c.Reasons)
				}
			} else if tc.wantTag != "" {
				ok := false
				for _, rs := range c.Reasons {
					ok = ok || rs.Tag == tc.wantTag
				}
				if !ok {
					t.Errorf("no reason tagged %q: %+v", tc.wantTag, c.Reasons)
				}
			}
		})
	}
}

func TestSubtitleRoleAndDisposition(t *testing.T) {
	cases := []struct {
		name     string
		s        media.SubtitleStream
		prefs    func(*settings.Preservation)
		wantRole Role
		wantBase Tag
		wantDisp Disposition
	}{
		{"full subs in english kept", sub(1, "subrip", "eng"), nil, RoleFullSubs, TagHeuristic, Keep},
		{"forced by container flag, kept", sub(1, "subrip", "eng", sForced(decl(true))), nil, RoleForcedSubs, TagFact, Keep},
		{"forced by title only is a heuristic", sub(1, "subrip", "eng", sTitle("Forced"), sForced(heur("title-mentions-forced"))), nil, RoleForcedSubs, TagHeuristic, Keep},
		{"SDH by container flag, kept", sub(1, "subrip", "eng", sSDH(decl(true))), nil, RoleSDH, TagFact, Keep},
		{"SDH declared, preferences skip SDH", sub(1, "subrip", "eng", sSDH(decl(true))),
			func(p *settings.Preservation) { p.SubtitleSDH = false }, RoleSDH, TagFact, NotNeeded},
		{"forced declared, preferences skip forced", sub(1, "subrip", "eng", sForced(decl(true))),
			func(p *settings.Preservation) { p.SubtitleForced = false }, RoleForcedSubs, TagFact, NotNeeded},
		{"SDH guessed from the title is held when full subs would be kept", sub(1, "subrip", "eng", sTitle("English SDH"), sSDH(heur("title-mentions-sdh"))),
			func(p *settings.Preservation) { p.SubtitleSDH = false }, RoleSDH, TagHeuristic, Held},
		{"forced and SDH together is ambiguous", sub(1, "subrip", "eng", sForced(decl(true)), sSDH(decl(true))), nil, RoleUnknown, "", Held},
		{"other language not needed", sub(1, "subrip", "spa"), nil, RoleFullSubs, TagHeuristic, NotNeeded},
		{"und language held", sub(1, "subrip", "und"), nil, RoleFullSubs, TagHeuristic, Held},
		{"forced und held, not dropped", sub(1, "subrip", "und", sForced(decl(true))), nil, RoleForcedSubs, TagFact, Held},
		{"no subtitle languages: nothing kept", sub(1, "subrip", "eng"),
			func(p *settings.Preservation) { p.SubtitleLanguages = []string{} }, RoleFullSubs, TagHeuristic, NotNeeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := prefs()
			if tc.prefs != nil {
				tc.prefs(&p)
			}
			r := mustPropose(t, Input{A: src("a.mkv", nil, nil, []media.SubtitleStream{tc.s}), B: src("b.mkv", nil, nil, nil), Prefs: p})
			c := find(t, r, SideA, KindSubtitle, 1)
			if c.Role != tc.wantRole || c.RoleBasis != tc.wantBase || c.Disposition != tc.wantDisp {
				t.Errorf("role %q/%q disposition %q (%s); want %q/%q %q", c.Role, c.RoleBasis, c.Disposition, c.Decision, tc.wantRole, tc.wantBase, tc.wantDisp)
			}
		})
	}
}

func TestOriginalLanguageRule(t *testing.T) {
	// Preferences that keep only the original language.
	p := prefs()
	p.MainAudioLanguages = []string{settings.TokenOriginal}
	p.LosslessAudioLanguages = []string{}
	jpn := audio(1, "ac3", "jpn", 6)
	eng := audio(2, "ac3", "eng", 6)
	in := Input{A: src("a.mkv", nil, []media.AudioStream{jpn, eng}, nil), B: src("b.mkv", nil, nil, nil), Prefs: p}

	t.Run("original unknown: both held", func(t *testing.T) {
		r := mustPropose(t, in)
		if r.OriginalLanguage.Known {
			t.Error("original language reported as known")
		}
		for _, idx := range []int{1, 2} {
			if c := find(t, r, SideA, KindAudio, idx); c.Disposition != Held {
				t.Errorf("#%d: %q (%s), want held", idx, c.Disposition, c.Decision)
			}
		}
	})
	t.Run("original known: match kept, other not needed", func(t *testing.T) {
		in := in
		in.OriginalLanguage = "Japanese"
		r := mustPropose(t, in)
		if !r.OriginalLanguage.Known || r.OriginalLanguage.Code != "jpn" {
			t.Errorf("original = %+v", r.OriginalLanguage)
		}
		if c := find(t, r, SideA, KindAudio, 1); c.Disposition != Keep || c.Role != RoleMainAudio {
			t.Errorf("jpn: %q %q", c.Disposition, c.Role)
		}
		if c := find(t, r, SideA, KindAudio, 2); c.Disposition != NotNeeded || c.Role != RoleDub {
			t.Errorf("eng: %q %q", c.Disposition, c.Role)
		}
	})
	t.Run("invalid original language is an error", func(t *testing.T) {
		in := in
		in.OriginalLanguage = "klingon"
		if _, err := Propose(in); err == nil {
			t.Error("want an error")
		}
		in.OriginalLanguage = "und"
		if _, err := Propose(in); err == nil {
			t.Error("und must not be accepted as an original language")
		}
	})
}

func TestLosslessIsByCodecNotTitle(t *testing.T) {
	cases := []struct {
		name string
		a    media.AudioStream
		want bool
	}{
		{"truehd", audio(1, "truehd", "eng", 6), true},
		{"flac", audio(1, "flac", "eng", 2), true},
		{"pcm", audio(1, "pcm_s24le", "eng", 2), true},
		{"dts-hd ma by profile", audio(1, "dts", "eng", 6, aProfile("DTS-HD MA")), true},
		{"core dts is lossy", audio(1, "dts", "eng", 6, aProfile("DTS")), false},
		{"dts without a profile is not shown as lossless", audio(1, "dts", "eng", 6), false},
		{"ac3 whose title claims truehd is lossy", audio(1, "ac3", "eng", 6, aTitle("TrueHD 7.1 Lossless")), false},
		{"eac3 is lossy", audio(1, "eac3", "eng", 6), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{tc.a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: prefs()})
			c := find(t, r, SideA, KindAudio, 1)
			if c.Lossless != tc.want {
				t.Errorf("Lossless = %v, want %v (%+v)", c.Lossless, tc.want, c.Reasons)
			}
			if tc.want && !hasReason(c, TagHeuristic, "lossless codec") {
				t.Errorf("lossless claim must be tagged heuristic: %+v", c.Reasons)
			}
			if !tc.want && hasReason(c, TagHeuristic, "lossless codec (") {
				t.Errorf("claimed lossless: %+v", c.Reasons)
			}
			if strings.Contains(c.Summary, "lossless") != tc.want {
				t.Errorf("summary %q", c.Summary)
			}
		})
	}
}

func TestDTSESTitleIsNotProofOfDiscreteSixPointOne(t *testing.T) {
	a := audio(1, "dts", "eng", 6, aTitle("DTS-ES 6.1 Discrete"), aLayout("5.1(side)"), aProfile("DTS"))
	r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: prefs()})
	c := find(t, r, SideA, KindAudio, 1)
	if !hasReason(c, TagHeuristic, "not proof of a discrete extra channel") {
		t.Errorf("missing DTS-ES caution: %+v", c.Reasons)
	}
	if !strings.Contains(c.Summary, "5.1") || strings.Contains(c.Summary, "6.1") {
		t.Errorf("summary must use the declared layout: %q", c.Summary)
	}
	if c.Lossless {
		t.Error("DTS-ES title must not make it lossless")
	}
	// Same through the file name: advisory only, with the caution.
	a2 := src("Film.2001.1080p.BluRay.DTS-ES.x264-GRP.mkv", nil, nil, nil)
	r = mustPropose(t, Input{A: a2, B: src("other.mkv", nil, nil, nil), Prefs: prefs()})
	row := row(t, r, "file-name labels")
	if row.Tag != TagHeuristic || !strings.Contains(row.A, "DTS-ES") || !strings.Contains(row.Note, "not proof of a discrete extra channel") {
		t.Errorf("row = %+v", row)
	}
}

func row(t *testing.T, r Result, topic string) AdvisoryRow {
	t.Helper()
	for _, x := range r.Advisory.Rows {
		if x.Topic == topic {
			return x
		}
	}
	t.Fatalf("no advisory row %q in %+v", topic, r.Advisory.Rows)
	return AdvisoryRow{}
}

// pair builds the two sources of the issue's example.
func examplePair() Input {
	a := src("a.mkv", []media.VideoStream{video(0, "hevc", 1920, 1080)},
		[]media.AudioStream{
			audio(1, "truehd", "eng", 6, aLayout("5.1(side)")),
			audio(2, "ac3", "eng", 2, aTitle("Commentary"), aCommentary(heur("title-mentions-commentary"))),
		},
		[]media.SubtitleStream{sub(3, "subrip", "eng", sForced(decl(true)))})
	b := src("b.mkv", []media.VideoStream{video(0, "h264", 1920, 1080)},
		[]media.AudioStream{
			audio(1, "ac3", "eng", 6, aLayout("5.1(side)")),
			audio(2, "ac3", "spa", 6),
			audio(3, "ac3", "und", 2),
		},
		[]media.SubtitleStream{sub(4, "subrip", "eng", sSDH(decl(true)))})
	return Input{A: a, B: b, Prefs: prefs()}
}

func TestPotentialLosses(t *testing.T) {
	in := examplePair()
	in.OriginalLanguage = "eng"
	r := mustPropose(t, in)
	texts := func(ls []Loss) string {
		var s []string
		for _, l := range ls {
			s = append(s, l.Text)
		}
		return strings.Join(s, "\n")
	}
	keepB := texts(r.Losses.KeepBOnly)
	for _, want := range []string{
		"Keeping B alone loses A's English commentary (AC-3 2.0).",
		"Keeping B alone loses A's English main audio (TrueHD 5.1, lossless).",
		"Keeping B alone loses A's English forced subs (SubRip)",
	} {
		if !strings.Contains(keepB, want) {
			t.Errorf("keep B only: missing %q in\n%s", want, keepB)
		}
	}
	keepA := texts(r.Losses.KeepAOnly)
	for _, want := range []string{
		"Keeping A alone loses B's English SDH (SubRip)",
		"Keeping A alone may lose B's audio, language not known (AC-3 2.0). It is held for review.",
	} {
		if !strings.Contains(keepA, want) {
			t.Errorf("keep A only: missing %q in\n%s", want, keepA)
		}
	}
	// B's English 5.1 AC-3 is covered by A's TrueHD 5.1; Spanish is not needed.
	if strings.Contains(keepA, "5.1") {
		t.Errorf("A's TrueHD covers B's English 5.1, yet: %s", keepA)
	}
	if strings.Contains(keepA, "Spanish") {
		t.Errorf("not-needed Spanish listed as a loss: %s", keepA)
	}
	for _, l := range r.Losses.KeepAOnly {
		if l.Held != strings.Contains(l.Text, "held for review") {
			t.Errorf("Held flag disagrees with text: %+v", l)
		}
	}
	// With the original language unknown, B's Spanish track is held, not dropped.
	in.OriginalLanguage = ""
	r2 := mustPropose(t, in)
	var heldSpa bool
	for _, l := range r2.Losses.KeepAOnly {
		heldSpa = heldSpa || (l.Held && strings.Contains(l.Text, "Spanish audio"))
	}
	if !heldSpa {
		t.Errorf("unknown original: Spanish should be a held loss: %+v", r2.Losses.KeepAOnly)
	}
	// Lossless merge suggestion appears, once, for A's TrueHD.
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "TrueHD 5.1") {
		t.Errorf("notes = %q", r.Notes)
	}
}

func TestIdenticalSourcesHaveNoLosses(t *testing.T) {
	in := examplePair()
	// Drop the held und track from both, so every wanted track has a twin.
	in.B.Audio = in.A.Audio
	in.B.Subtitles = in.A.Subtitles
	in.B.Video = in.A.Video
	r := mustPropose(t, in)
	if len(r.Losses.KeepAOnly) != 0 || len(r.Losses.KeepBOnly) != 0 {
		t.Errorf("identical sources lose something: %+v", r.Losses)
	}
	// Two twin commentaries in A are not covered by one in B.
	in.A.Audio = append(slicesClone(in.A.Audio), audio(9, "ac3", "eng", 2, aCommentary(decl(true))))
	r = mustPropose(t, in)
	if len(r.Losses.KeepBOnly) != 1 || !strings.Contains(r.Losses.KeepBOnly[0].Text, "commentary") {
		t.Errorf("one extra commentary should be a loss: %+v", r.Losses)
	}
}

func slicesClone[T any](s []T) []T { return append([]T(nil), s...) }

func TestChapters(t *testing.T) {
	a := src("a.mkv", nil, nil, nil)
	a.Chapters = []media.Chapter{{}, {}, {}}
	b := src("b.mkv", nil, nil, nil)
	for _, keep := range []bool{false, true} {
		p := prefs()
		p.PreserveChapters = keep
		r := mustPropose(t, Input{A: a, B: b, Prefs: p})
		c := find(t, r, SideA, KindChapters, -1)
		want := NotNeeded
		if keep {
			want = Keep
		}
		if c.Disposition != want {
			t.Errorf("preserve=%v: %q", keep, c.Disposition)
		}
		if got := len(r.Losses.KeepBOnly) > 0; got != keep {
			t.Errorf("preserve=%v: keep-B-only loses chapters = %v", keep, got)
		}
	}
	for _, c := range mustPropose(t, Input{A: b, B: b, Prefs: prefs()}).Components {
		if c.Kind == KindChapters {
			t.Error("a source without chapters has no chapters component")
		}
	}
}

func TestNoAutomaticVideoWinner(t *testing.T) {
	r := mustPropose(t, examplePair())
	n := 0
	for _, c := range r.Components {
		if c.Kind != KindVideo {
			continue
		}
		n++
		if c.Disposition != Choose {
			t.Errorf("video %s disposition %q, want choose", c.Side, c.Disposition)
		}
		if c.Role != "" {
			t.Errorf("video has a role: %q", c.Role)
		}
	}
	if n != 2 {
		t.Fatalf("videos = %d", n)
	}
	if !strings.Contains(r.VideoNote, "No video is proposed") {
		t.Errorf("video note: %q", r.VideoNote)
	}
	// Losses never mention video.
	for _, l := range append(r.Losses.KeepAOnly, r.Losses.KeepBOnly...) {
		if l.Component.Kind == KindVideo {
			t.Errorf("video listed as a loss: %+v", l)
		}
	}
}

func TestAdvisoryContextNeverDrivesDecisions(t *testing.T) {
	base := examplePair()
	base.A.Path = "Film.2001.1080p.BluRay.REMUX.x265-GRPA.mkv"
	base.B.Path = "Film.2001.1080p.WEB-DL.x264-GRPB.mkv"
	base.A.Container.BitRate = media.Some(int64(40_000_000))
	base.B.Container.BitRate = media.Some(int64(4_000_000))
	base.A.Container.Size = media.Some(int64(30) << 30)
	base.B.Container.Size = media.Some(int64(3) << 30)
	r1 := mustPropose(t, base)

	// Swap every advisory input: the decisions must not move.
	alt := base
	alt.A.Path, alt.B.Path = "plain-a.mkv", "plain-b.mkv"
	alt.A.Container.BitRate, alt.B.Container.BitRate = alt.B.Container.BitRate, alt.A.Container.BitRate
	alt.A.Container.Size, alt.B.Container.Size = alt.B.Container.Size, alt.A.Container.Size
	r2 := mustPropose(t, alt)
	if len(r1.Components) != len(r2.Components) {
		t.Fatal("component count changed")
	}
	for i := range r1.Components {
		if r1.Components[i].Disposition != r2.Components[i].Disposition || r1.Components[i].Decision != r2.Components[i].Decision {
			t.Errorf("component %d changed with advisory input: %+v vs %+v", i, r1.Components[i], r2.Components[i])
		}
	}
	if r1.Losses.KeepAOnly[0].Text != r2.Losses.KeepAOnly[0].Text {
		t.Error("losses changed with advisory input")
	}

	if !strings.Contains(r1.Advisory.Note, "Context only") {
		t.Errorf("advisory note: %q", r1.Advisory.Note)
	}
	if g := row(t, r1, "release group"); g.A != "GRPA" || g.B != "GRPB" || g.Tag != TagHeuristic {
		t.Errorf("release group row: %+v", g)
	}
	if g := row(t, r1, "overall bit rate"); g.A != "40000 kb/s" || g.B != "4000 kb/s" || g.Tag != TagFact {
		t.Errorf("bit rate row: %+v", g)
	}
	if g := row(t, r1, "video codec"); g.A != "hevc" || g.B != "h264" || g.Same {
		t.Errorf("codec row: %+v", g)
	}
	// Reasons never mention quality words.
	for _, c := range r1.Components {
		for _, rs := range c.Reasons {
			for _, bad := range []string{"better", "worse", "higher quality", "best", "winner"} {
				if strings.Contains(strings.ToLower(rs.Text+c.Decision), bad) {
					t.Errorf("quality verdict %q in %q / %q", bad, rs.Text, c.Decision)
				}
			}
		}
	}
}

func TestReleaseGroupNeedsKnownLabel(t *testing.T) {
	if l, g := nameLabels("/x/Spider-Man.mkv"); len(l) != 0 || g != "" {
		t.Errorf("labels=%v group=%q", l, g)
	}
	if l, g := nameLabels("/x/Film.2020.2160p.WEB-DL.HEVC-Grp.mkv"); g != "Grp" || len(l) != 2 {
		t.Errorf("labels=%v group=%q", l, g)
	}
}

func TestDurationNote(t *testing.T) {
	in := examplePair()
	in.A.Container.Duration = media.Some(6000.0)
	in.B.Container.Duration = media.Some(6004.2)
	if n := row(t, mustPropose(t, in), "duration").Note; !strings.Contains(n, "4.2 s") || !strings.Contains(n, "not judged") {
		t.Errorf("note %q", n)
	}
	in.B.Container.Duration = media.Some(6000.4)
	if n := row(t, mustPropose(t, in), "duration").Note; n != "" {
		t.Errorf("small difference noted: %q", n)
	}
}

func TestPreferenceChangeRecomputesFromSameSources(t *testing.T) {
	in := examplePair()
	before := mustPropose(t, in)
	in.Prefs.CommentaryLanguages = []string{}
	after := mustPropose(t, in)
	if before.PreferencesHash == after.PreferencesHash {
		t.Error("preferences hash did not change")
	}
	if c := find(t, before, SideA, KindAudio, 2); c.Disposition != Keep {
		t.Errorf("before: %q", c.Disposition)
	}
	// The commentary role is a title guess, so dropping it is held, not decided.
	if c := find(t, after, SideA, KindAudio, 2); c.Disposition != Held {
		t.Errorf("after: %q (%s)", c.Disposition, c.Decision)
	}
}

func TestLanguageNamesAndUnknownCodes(t *testing.T) {
	a := audio(1, "ac3", "xyz", 2)
	r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: prefs(), OriginalLanguage: "eng"})
	c := find(t, r, SideA, KindAudio, 1)
	if c.Language != "xyz" || c.Disposition != NotNeeded {
		t.Errorf("unlisted but well-formed language: %+v", c)
	}
	if !strings.Contains(c.Summary, "xyz") {
		t.Errorf("summary %q", c.Summary)
	}
}

func TestHostileTitleIsQuoted(t *testing.T) {
	a := audio(1, "ac3", "eng", 2, aTitle("Commentary \x1b[31mred\n"), aCommentary(heur("title-mentions-commentary")))
	r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: prefs()})
	for _, rs := range find(t, r, SideA, KindAudio, 1).Reasons {
		if strings.ContainsAny(rs.Text, "\x1b\n") {
			t.Errorf("control character in %q", rs.Text)
		}
	}
}

func TestJSONShape(t *testing.T) {
	r := mustPropose(t, examplePair())
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"preferences_hash", "original_language", "components", "losses", "notes", "advisory", "video_note"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	// Empty loss lists encode as [], never null.
	r = mustPropose(t, Input{A: src("a.mkv", nil, nil, nil), B: src("b.mkv", nil, nil, nil), Prefs: prefs()})
	b, _ = json.Marshal(r)
	if !strings.Contains(string(b), `"keep_a_only":[]`) || !strings.Contains(string(b), `"notes":[]`) {
		t.Errorf("empty lists: %s", b)
	}
}

func TestFileSourcedNamesAreCleaned(t *testing.T) {
	a := audio(1, "x\x1b[2Jcodec", "eng", 2)
	v := video(0, "h\x1b264", 1920, 1080)
	v.Profile = media.Some("Hi\x07gh")
	s := src("a.mkv", []media.VideoStream{v}, []media.AudioStream{a}, []media.SubtitleStream{sub(2, "su\x1bb", "eng")})
	s.Container.Format = media.Some("mat\x1broska")
	r := mustPropose(t, Input{A: s, B: s, Prefs: prefs(), OriginalLanguage: "eng"})
	var all []string
	for _, c := range r.Components {
		all = append(all, c.Summary, c.Decision)
		for _, rs := range c.Reasons {
			all = append(all, rs.Text)
		}
	}
	for _, row := range r.Advisory.Rows {
		all = append(all, row.A, row.B, row.Note)
	}
	for _, x := range all {
		if strings.ContainsAny(x, "\x1b\x07") {
			t.Errorf("control character in %q", x)
		}
	}
}

func TestNameLabelThatTheFileContradictsIsNoted(t *testing.T) {
	in := examplePair() // A is hevc, B is h264
	in.A.Path = "Film.2001.1080p.WEB-DL.x264-GRP.mkv"
	in.B.Path = "Film.2001.1080p.BluRay.x265-GRP.mkv"
	n := row(t, mustPropose(t, in), "file-name labels").Note
	for _, want := range []string{"name of A says x264, but the file declares hevc", "name of B says x265, but the file declares h264"} {
		if !strings.Contains(n, want) {
			t.Errorf("note lacks %q: %s", want, n)
		}
	}
	in.A.Path, in.B.Path = "Film.x265-GRP.mkv", "Film.x264-GRP.mkv"
	if n := row(t, mustPropose(t, in), "file-name labels").Note; strings.Contains(n, "but the file declares") {
		t.Errorf("matching labels noted: %s", n)
	}
}

// Main audio and lossless audio are two ways to be kept: a definite match on
// either keeps the track, and otherwise a hold from either rule is a hold, never
// a "not needed".
func TestMainAndLosslessVerdictsAreCombined(t *testing.T) {
	cases := []struct {
		name     string
		main     []string
		lossless []string
		orig     string
		track    media.AudioStream
		unknown  string // UnknownLanguageTracks; "" = default (hold)
		want     Disposition
	}{
		{"main no, lossless original with the original unknown: held", []string{"eng"}, []string{"original"}, "", audio(1, "flac", "ger", 2), "", Held},
		{"same, policy keep: kept", []string{"eng"}, []string{"original"}, "", audio(1, "flac", "ger", 2), settings.UnknownTracksKeep, Keep},
		{"main original (unknown), lossless names the language: kept", []string{"original"}, []string{"ger"}, "", audio(1, "flac", "ger", 2), "", Keep},
		{"same, policy keep: kept", []string{"original"}, []string{"ger"}, "", audio(1, "flac", "ger", 2), settings.UnknownTracksKeep, Keep},
		{"main original (unknown), lossless does not name it: held", []string{"original"}, []string{"eng"}, "", audio(1, "flac", "ger", 2), "", Held},
		{"both rules say no: not needed", []string{"eng"}, []string{"eng"}, "", audio(1, "flac", "ger", 2), "", NotNeeded},
		{"lossless rule does not apply to a lossy track", []string{"eng"}, []string{"original"}, "", audio(1, "ac3", "ger", 2), "", NotNeeded},
		{"lossless original, original known and different: not needed", []string{"eng"}, []string{"original"}, "fre", audio(1, "flac", "ger", 2), "", NotNeeded},
		{"lossless original, original known and the same: kept", []string{"eng"}, []string{"original"}, "ger", audio(1, "flac", "ger", 2), "", Keep},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := prefs()
			p.MainAudioLanguages, p.LosslessAudioLanguages = tc.main, tc.lossless
			if tc.unknown != "" {
				p.UnknownLanguageTracks = tc.unknown
			}
			r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{tc.track}, nil), B: src("b.mkv", nil, nil, nil), Prefs: p, OriginalLanguage: tc.orig})
			c := find(t, r, SideA, KindAudio, 1)
			if c.Disposition != tc.want {
				t.Fatalf("disposition %q, want %q: %s", c.Disposition, tc.want, c.Decision)
			}
			// What the preferences want, or hold, would be lost by keeping B only.
			lost := len(r.Losses.KeepBOnly) > 0
			if want := tc.want != NotNeeded; lost != want {
				t.Errorf("keep-B-only losses %v, want %v: %+v", r.Losses.KeepBOnly, want, r.Losses.KeepBOnly)
			}
			if tc.want == Held && !strings.Contains(r.Losses.KeepBOnly[0].Text, "may lose") {
				t.Errorf("a held track is a possible loss: %q", r.Losses.KeepBOnly[0].Text)
			}
		})
	}
}

// Audio description is not kept by any preference, but a track whose language
// is missing or und follows the unknown-language policy first.
func TestAudioDescriptionFollowsTheUnknownLanguagePolicy(t *testing.T) {
	cases := []struct {
		name    string
		lang    string
		unknown string
		want    Disposition
	}{
		{"missing language, default policy", "", "", Held},
		{"und, default policy", "und", "", Held},
		{"missing language, policy keep", "", settings.UnknownTracksKeep, Keep},
		{"und, policy keep", "und", settings.UnknownTracksKeep, Keep},
		{"missing language, policy hold", "", settings.UnknownTracksHold, Held},
		{"known language is not needed", "eng", "", NotNeeded},
		{"known language, policy keep: still not needed", "eng", settings.UnknownTracksKeep, NotNeeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := prefs()
			if tc.unknown != "" {
				p.UnknownLanguageTracks = tc.unknown
			}
			a := audio(1, "ac3", tc.lang, 2, aAD(decl(true)))
			r := mustPropose(t, Input{A: src("a.mkv", nil, []media.AudioStream{a}, nil), B: src("b.mkv", nil, nil, nil), Prefs: p, OriginalLanguage: "eng"})
			c := find(t, r, SideA, KindAudio, 1)
			if c.Role != RoleAudioDescription {
				t.Fatalf("role %q", c.Role)
			}
			if c.Disposition != tc.want {
				t.Errorf("disposition %q, want %q: %s", c.Disposition, tc.want, c.Decision)
			}
		})
	}
}
