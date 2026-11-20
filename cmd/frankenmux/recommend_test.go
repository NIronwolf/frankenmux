// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"flag"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/recommend"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// recommendPair writes the two synthetic releases of the issue's example:
// A has lossless English 5.1, an English commentary and forced subtitles; B has
// English 5.1 AC-3, a Spanish dub, a track with no language and English SDH.
func recommendPair(t *testing.T) (ctx context.Context, a, b string) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	base := testmedia.TracksSpec{Width: 320, Height: 180, Seconds: 2}
	specA, specB := base, base
	specA.Audio = []testmedia.AudioTrack{
		{Codec: "flac", Layout: "5.1", Language: "eng", Title: "Main 5.1", Disposition: []string{"default"}},
		{Codec: "ac3", Layout: "stereo", Language: "eng", Title: "Commentary"},
	}
	specA.Subtitles = []testmedia.SubtitleTrack{{Kind: "srt", Language: "eng", Disposition: []string{"forced"}}}
	specB.Audio = []testmedia.AudioTrack{
		{Codec: "ac3", Layout: "5.1", Language: "eng", Disposition: []string{"default"}},
		{Codec: "ac3", Layout: "5.1", Language: "spa"},
		{Codec: "ac3", Layout: "stereo", Language: "und"},
	}
	specB.Subtitles = []testmedia.SubtitleTrack{{Kind: "srt", Language: "eng", Title: "English SDH", Disposition: []string{"hearing_impaired"}}}
	dir := t.TempDir()
	var err error
	if a, err = testmedia.GenerateTracks(ctx, "A", specA, dir); err != nil {
		t.Fatal(err)
	}
	if b, err = testmedia.GenerateTracks(ctx, "B", specB, dir); err != nil {
		t.Fatal(err)
	}
	return ctx, a, b
}

func TestRecommendCommand(t *testing.T) {
	ctx, a, b := recommendPair(t)
	isolatedCache(t)
	cfg := t.TempDir()
	t.Setenv(settings.EnvDir, cfg)

	code, out, errb := invoke(t, ctx, "recommend", a, b)
	if code != 0 || errb != "" {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	for _, want := range []string{
		"Preferences  defaults (never changed)",
		"Original language  not known",
		"audio #1    keep       English audio (FLAC 5.1, lossless)",
		"heuristic lossless codec (FLAC)",
		"audio #2    keep       English commentary (AC-3 2.0)",
		"subtitle #3 keep       English forced subs (SubRip, text)",
		"HELD",
		"Keeping B alone loses A's English commentary (AC-3 2.0).",
		"Keeping A alone may lose B's audio, language not known (AC-3 2.0). It is held for review.",
		"No video is proposed.",
		"Context only.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// Flags may follow the files.
	code, out, errb = invoke(t, ctx, "recommend", a, b, "--original-language", "eng", "--json")
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	var res recommendOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if res.ACache.Cache != "hit" || res.BCache.Cache != "hit" {
		t.Errorf("second run should read the cache: %q %q", res.ACache.Cache, res.BCache.Cache)
	}
	if !res.Recommendation.OriginalLanguage.Known || res.Recommendation.OriginalLanguage.Code != "eng" {
		t.Errorf("original language %+v", res.Recommendation.OriginalLanguage)
	}
	var spa recommend.Disposition
	for _, c := range res.Recommendation.Components {
		if c.Side == recommend.SideB && c.Language == "spa" {
			spa = c.Disposition
		}
	}
	if spa != recommend.NotNeeded {
		t.Errorf("Spanish dub with original language eng: %q", spa)
	}
	hash1 := res.Preferences.Hash

	// Change a preference: the proposal changes, and both files still come
	// from the cache.
	if code, _, errb := settingsRun(t, cfg, "set", "preservation.main_audio_languages", "spa,eng"); code != 0 {
		t.Fatalf("settings set: %d %s", code, errb)
	}
	code, out, errb = invoke(t, ctx, "recommend", "--json", "--original-language", "eng", a, b)
	if code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb)
	}
	res = recommendOutput{}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.ACache.Cache != "hit" || res.BCache.Cache != "hit" {
		t.Errorf("changed preferences must not re-probe: %q %q", res.ACache.Cache, res.BCache.Cache)
	}
	if res.Preferences.Hash == hash1 {
		t.Error("preferences hash did not change")
	}
	for _, c := range res.Recommendation.Components {
		if c.Side == recommend.SideB && c.Language == "spa" && c.Disposition != recommend.Keep {
			t.Errorf("Spanish dub with spa in main audio languages: %q", c.Disposition)
		}
	}
}

func TestRecommendUsageAndErrors(t *testing.T) {
	ctx := context.Background()
	isolatedCache(t)
	for _, args := range [][]string{
		{"recommend"}, {"recommend", "one"}, {"recommend", "a", "b", "c"},
		{"recommend", "--no-cache", "--refresh", "a", "b"}, {"recommend", "--bogus", "a", "b"},
	} {
		if code, _, _ := invoke(t, ctx, args...); code != 2 {
			t.Errorf("%v: code %d, want 2", args, code)
		}
	}
	missing := filepath.Join(t.TempDir(), "missing.mkv")
	code, _, errb := invoke(t, ctx, "recommend", missing, missing)
	if code != 1 || !strings.Contains(errb, "frankenmux: probe") {
		t.Errorf("missing file: code %d, stderr %q", code, errb)
	}
}

func TestRecommendBadOriginalLanguage(t *testing.T) {
	ctx, a, b := recommendPair(t)
	isolatedCache(t)
	t.Setenv(settings.EnvDir, t.TempDir())
	code, _, errb := invoke(t, ctx, "recommend", "--original-language", "klingon", a, b)
	if code != 2 || !strings.Contains(errb, "original language") {
		t.Errorf("code %d, stderr %q", code, errb)
	}
}

func TestParseFlagsAnywhere(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"a", "b"}, []string{"a", "b"}},
		{[]string{"--json", "a", "b"}, []string{"a", "b"}},
		{[]string{"a", "--json", "b"}, []string{"a", "b"}},
		{[]string{"a", "b", "--original-language", "eng"}, []string{"a", "b"}},
		{[]string{"--", "-a", "-b"}, []string{"-a", "-b"}},
		{[]string{"a", "--", "-b"}, []string{"a", "-b"}},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.Bool("json", false, "")
		fs.String("original-language", "", "")
		got, ok := parseFlagsAnywhere(fs, tc.args)
		if !ok || strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%v: got %v ok=%v, want %v", tc.args, got, ok, tc.want)
		}
	}
}
