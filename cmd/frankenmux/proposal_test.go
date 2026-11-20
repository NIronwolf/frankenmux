// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

func dispositionOf(r recommend.Result, side recommend.Side, kind recommend.Kind, lang string) recommend.Disposition {
	for _, c := range r.Components {
		if c.Side == side && c.Kind == kind && c.Language == lang {
			return c.Disposition
		}
	}
	return ""
}

func TestPairShowComponentTableAndPreferenceChange(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	cfg := t.TempDir()
	t.Setenv(settings.EnvDir, cfg)
	ok(t, "pair", "add", a, b)

	out := ok(t, "pair", "show", "1")
	for _, want := range []string{
		"A  \"" + a, // the side-by-side summary still comes first
		"Preferences  defaults (never changed)",
		"Original language  not known",
		"audio #1    keep       English audio (FLAC 5.1, lossless)",
		"Keeping B alone loses A's English commentary (AC-3 2.0).",
		"== Held for review ==",
		"== Context (advisory) ==",
		"No video is proposed.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("pair show lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "revision 0") {
		t.Errorf("untouched preferences must not print 'revision 0':\n%s", out)
	}
	if strings.Index(out, "container ") > strings.Index(out, "Preferences  ") {
		t.Errorf("the component table must follow the side-by-side summary")
	}

	sh := decode[showJSON](t, ok(t, "pair", "show", "--json", "--original-language", "eng", "1"))
	if sh.Proposal == nil || sh.ProposalNote != "" {
		t.Fatalf("no proposal: %+v", sh)
	}
	if !sh.Proposal.Preferences.Defaults || sh.Proposal.Preferences.Revision != 0 {
		t.Errorf("preferences: %+v", sh.Proposal.Preferences)
	}
	if got := dispositionOf(sh.Proposal.Recommendation, recommend.SideB, recommend.KindAudio, "spa"); got != recommend.NotNeeded {
		t.Errorf("Spanish dub, original language eng: %q", got)
	}
	if len(sh.Proposal.Recommendation.Losses.KeepBOnly) == 0 {
		t.Error("keeping B only should list a loss")
	}
	hash0 := sh.Proposal.Preferences.Hash

	// A changed preference changes the proposal; both probes come from the
	// cache (no ffprobe).
	if code, _, errb := settingsRun(t, cfg, "set", "preservation.main_audio_languages", "spa,eng"); code != 0 {
		t.Fatalf("settings set: %d %s", code, errb)
	}
	sh = decode[showJSON](t, ok(t, "pair", "show", "--json", "--original-language", "eng", "1"))
	if sh.Probes.A.Origin != "hit" || sh.Probes.B.Origin != "hit" {
		t.Errorf("a changed preference must not re-probe: %q %q", sh.Probes.A.Origin, sh.Probes.B.Origin)
	}
	if sh.Proposal == nil || sh.Proposal.Preferences.Revision != 1 || sh.Proposal.Preferences.Defaults || sh.Proposal.Preferences.Hash == hash0 {
		t.Fatalf("preferences after set: %+v", sh.Proposal)
	}
	if got := dispositionOf(sh.Proposal.Recommendation, recommend.SideB, recommend.KindAudio, "spa"); got != recommend.Keep {
		t.Errorf("Spanish dub with spa in main_audio_languages: %q", got)
	}
	out = ok(t, "pair", "show", "1")
	if !strings.Contains(out, "Preferences  revision 1, hash ") {
		t.Errorf("changed preferences:\n%s", out)
	}
}

// pair show and recommend A B share the same code, so they agree.
func TestPairShowAndRecommendAgree(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	ok(t, "pair", "add", a, b)
	sh := decode[showJSON](t, ok(t, "pair", "show", "--json", "1"))
	rec := decode[recommendOutput](t, ok(t, "recommend", "--json", a, b))
	if sh.Proposal == nil {
		t.Fatal("no proposal")
	}
	x, y := sh.Proposal.Recommendation, rec.Recommendation
	if len(x.Components) != len(y.Components) || len(x.Losses.KeepAOnly) != len(y.Losses.KeepAOnly) || len(x.Losses.KeepBOnly) != len(y.Losses.KeepBOnly) || x.PreferencesHash != y.PreferencesHash {
		t.Errorf("pair show and recommend differ:\n%+v\n%+v", x, y)
	}
	for i := range x.Components {
		if x.Components[i].Disposition != y.Components[i].Disposition || x.Components[i].Summary != y.Components[i].Summary {
			t.Errorf("component %d differs: %+v vs %+v", i, x.Components[i], y.Components[i])
		}
	}
	if !rec.Preferences.Defaults {
		t.Errorf("recommend preferences: %+v", rec.Preferences)
	}
}

func TestPairShowWithoutProbesSaysWhy(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	ok(t, "pair", "add", a, b)
	if err := os.Remove(b); err != nil { // never probed, now gone: nothing cached either
		t.Fatal(err)
	}
	out := ok(t, "pair", "show", "1")
	if !strings.Contains(out, "Components  not shown: no probe for B") || strings.Contains(out, "Proposal  keep") {
		t.Errorf("show:\n%s", out)
	}
	sh := decode[showJSON](t, ok(t, "pair", "show", "--json", "1"))
	if sh.Proposal != nil || !strings.Contains(sh.ProposalNote, "no probe for B") {
		t.Errorf("json: %+v %q", sh.Proposal, sh.ProposalNote)
	}
}

func TestPairShowLastKnownProbeStillGivesAProposal(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	ok(t, "pair", "add", a, b)
	ok(t, "pair", "show", "1") // fills the cache
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	out := ok(t, "pair", "show", "1")
	if !strings.Contains(out, "shown from its last cached probe") || !strings.Contains(out, "== Held for review ==") {
		t.Errorf("show:\n%s", out)
	}
}

func TestPairShowProposalWithDamagedAndPartialSettings(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	ok(t, "pair", "add", a, b)
	cfg := t.TempDir()
	path := filepath.Join(cfg, settings.FileName)

	// Damaged: warns, proposal from the defaults.
	if err := os.WriteFile(path, []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb := invoke(t, context.Background(), "pair", "show", "--config-dir", cfg, "1")
	if code != 0 || !strings.Contains(errb, "cannot be read as settings") || !strings.Contains(out, "Preferences  defaults (never changed)") {
		t.Fatalf("damaged: code %d\n%s\n%s", code, out, errb)
	}
	// Partial: one invalid key falls back to its default, the valid ones count.
	body := `{"schema":1,"preservation":{"main_audio_languages":["klingon"],"subtitle_languages":["eng","spa"]}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errb = invoke(t, context.Background(), "pair", "show", "--json", "--config-dir", cfg, "1")
	if code != 0 || !strings.Contains(errb, "invalid values") {
		t.Fatalf("partial: code %d\n%s\n%s", code, out, errb)
	}
	sh := decode[showJSON](t, out)
	if sh.Proposal == nil {
		t.Fatal("no proposal")
	}
	if got := dispositionOf(sh.Proposal.Recommendation, recommend.SideB, recommend.KindSubtitle, "eng"); got == "" {
		t.Error("subtitle component missing")
	}
	// --config-dir selects the settings the proposal uses.
	if f, err := os.ReadFile(path); err != nil || string(f) != body {
		t.Errorf("reading must not change the file: %v %q", err, f)
	}
}

func TestPairShowBadOriginalLanguage(t *testing.T) {
	_, a, b := recommendPair(t)
	isolatedData(t)
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	ok(t, "pair", "add", a, b)
	code, _, errb := invoke(t, context.Background(), "pair", "show", "--original-language", "klingon", "1")
	if code != 2 || !strings.Contains(errb, "original language") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}

func TestRecommendKeepsTheCacheOutOfAMediaRoot(t *testing.T) {
	_, a, b := recommendPair(t)
	media, cfg, inside := gateEnv(t)
	code, out, errb := invoke(t, context.Background(), "recommend", "--config-dir", cfg, "--cache-dir", inside, a, b)
	if code != 0 || !strings.Contains(errb, "cache is off for this run") || !strings.Contains(out, "(cache off)") {
		t.Fatalf("code %d\n%s\n%s", code, out, errb)
	}
	requireMediaRootClean(t, media)
}

// The path in an error message reads as the path: a Windows path keeps its
// single backslashes, and a control character in a name is still escaped.
func TestRecommendProbeErrorQuotesThePathPlainly(t *testing.T) {
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	missing := `C:\media\no such film.mkv`
	code, _, errb := invoke(t, context.Background(), "recommend", missing, missing)
	if code != 1 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	if want := `frankenmux: probe "C:\media\no such film.mkv":`; !strings.Contains(errb, want) {
		t.Errorf("stderr lacks %q:\n%s", want, errb)
	}
	if strings.Contains(errb, `C:\\media`) {
		t.Errorf("backslashes doubled:\n%s", errb)
	}
	// The path itself is escaped. (The wrapped OS error text is printed as is,
	// like `probe` does.)
	code, _, errb = invoke(t, context.Background(), "recommend", "bad\x1b[31mname.mkv", missing)
	if code != 1 || !strings.Contains(errb, `frankenmux: probe "bad\x1b[31mname.mkv":`) {
		t.Errorf("path not escaped: code %d %q", code, errb)
	}
}
