// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
)

// isolatedCache gives the test its own cache directory through the environment.
func isolatedCache(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "cache")
	t.Setenv(cache.EnvDir, dir)
	return dir
}

func probeJSON(t *testing.T, ctx context.Context, args ...string) ([]probeResult, int, string) {
	t.Helper()
	code, out, errb := invoke(t, ctx, append([]string{"probe", "--json"}, args...)...)
	var res []probeResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %v\n%s\nstderr: %s", err, out, errb)
	}
	return res, code, errb
}

func listDir(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestProbeCacheHitMissRefreshOff(t *testing.T) {
	ctx, rich, bare := fixtures(t)
	dir := isolatedCache(t)

	res, code, errb := probeJSON(t, ctx, "--", rich, bare)
	if code != 0 || errb != "" {
		t.Fatalf("code %d: %s", code, errb)
	}
	for _, r := range res {
		if r.Cache != "miss" || r.State != "absent" {
			t.Errorf("first run: %+v", r.cacheInfo)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "cache.db")); err != nil {
		t.Fatalf("cache.db not created in the cache dir: %v", err)
	}

	res, _, _ = probeJSON(t, ctx, "--", rich, bare)
	for _, r := range res {
		if r.Cache != "hit" || r.State != "fresh" || r.Source == nil || r.Source.Path != r.Path {
			t.Errorf("second run: %+v", r.cacheInfo)
		}
	}
	_, out, _ := invoke(t, ctx, "probe", rich)
	if !strings.Contains(out, "cache      hit (fresh)") {
		t.Errorf("human output must say it came from the cache:\n%s", out)
	}

	res, _, _ = probeJSON(t, ctx, "--refresh", "--", rich)
	if res[0].Cache != "refreshed" || res[0].State != "fresh" {
		t.Errorf("refresh: %+v", res[0].cacheInfo)
	}
	res, _, _ = probeJSON(t, ctx, "--no-cache", "--", rich)
	if res[0].Cache != "off" || res[0].State != "" {
		t.Errorf("no-cache: %+v", res[0].cacheInfo)
	}

	// Touched: only the modification time changes.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(bare, later, later); err != nil {
		t.Fatal(err)
	}
	res, _, _ = probeJSON(t, ctx, "--", bare)
	if res[0].Cache != "miss" || res[0].State != "stale" || strings.Join(res[0].Stale, ",") != "mtime" {
		t.Errorf("touched: %+v", res[0].cacheInfo)
	}
	if _, out, _ := invoke(t, ctx, "probe", bare); !strings.Contains(out, "cache      hit (fresh)") {
		t.Errorf("re-probed file is fresh again:\n%s", out)
	}
}

func TestNoCacheNeitherReadsNorWrites(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	dir := isolatedCache(t)
	if code, _, errb := invoke(t, ctx, "probe", "--no-cache", "--fingerprint", rich); code != 0 || errb != "" {
		t.Fatalf("code %d: %s", code, errb)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatalf("--no-cache must not even create the cache directory: %v", listDir(t, dir))
	}
	// Populate, then --no-cache must not read the entry.
	invoke(t, ctx, "probe", rich)
	res, _, _ := probeJSON(t, ctx, "--no-cache", "--", rich)
	if res[0].Cache != "off" {
		t.Fatalf("%+v", res[0].cacheInfo)
	}
	if code, _, _ := invoke(t, ctx, "probe", "--no-cache", "--refresh", rich); code != 2 {
		t.Fatalf("--no-cache with --refresh: code %d, want 2", code)
	}
}

func TestCacheDirFlagOverridesEnvironment(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	envDir := isolatedCache(t)
	flagDir := filepath.Join(t.TempDir(), "from-flag")
	if code, _, errb := invoke(t, ctx, "probe", "--cache-dir", flagDir, rich); code != 0 {
		t.Fatalf("code %d: %s", code, errb)
	}
	if _, err := os.Stat(filepath.Join(flagDir, "cache.db")); err != nil {
		t.Fatalf("flag directory not used: %v", err)
	}
	if _, err := os.Stat(envDir); err == nil {
		t.Fatal("the environment directory must not be used when the flag is given")
	}
}

func TestNothingIsWrittenNextToMedia(t *testing.T) {
	ctx, rich, bare := fixtures(t)
	isolatedCache(t)
	mediaDir := filepath.Dir(rich)
	before := listDir(t, mediaDir)
	invoke(t, ctx, "probe", "--fingerprint", rich, bare)
	invoke(t, ctx, "probe", "--compare", rich, bare)
	invoke(t, ctx, "probe", "--refresh", rich)
	if after := listDir(t, mediaDir); strings.Join(after, "\x00") != strings.Join(before, "\x00") {
		t.Fatalf("media directory changed:\n before %q\n after  %q", before, after)
	}
}

func TestProbeFingerprint(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	isolatedCache(t)
	res, _, _ := probeJSON(t, ctx, "--", rich)
	if res[0].Fingerprint != nil {
		t.Fatalf("a plain probe must not fingerprint: %+v", res[0].Fingerprint)
	}
	data, err := os.ReadFile(rich)
	if err != nil {
		t.Fatal(err)
	}
	partial, err := cache.PartialSum(context.Background(), strings.NewReader(string(data)), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	res, _, _ = probeJSON(t, ctx, "--fingerprint", "--", rich)
	if fp := res[0].Fingerprint; fp == nil || fp.Algorithm != "partial-sha256-v1" || fp.Value != partial {
		t.Fatalf("partial: %+v want %s", fp, partial)
	}
	full := sha256.Sum256(data)
	res, _, _ = probeJSON(t, ctx, "--fingerprint=full", "--", rich)
	if fp := res[0].Fingerprint; fp == nil || fp.Algorithm != "sha256" || fp.Value != hex.EncodeToString(full[:]) {
		t.Fatalf("full: %+v", fp)
	}
	_, out, _ := invoke(t, ctx, "probe", "--fingerprint", rich)
	if !strings.Contains(out, "fingerprint partial-sha256-v1 "+partial) {
		t.Errorf("human output:\n%s", out)
	}
	if code, _, _ := invoke(t, ctx, "probe", "--fingerprint=nope", rich); code != 2 {
		t.Errorf("bad --fingerprint value: code %d", code)
	}
}

func TestCompareFingerprintsAndReportsCache(t *testing.T) {
	ctx, p := colorFixtures(t, "untagged_hd", "tags_bt709_full")
	isolatedCache(t)
	run := func() compareResult {
		code, out, errb := invoke(t, ctx, "probe", "--compare", "--json", p[0], p[1])
		if code != 0 || errb != "" {
			t.Fatalf("code %d: %s", code, errb)
		}
		var res compareResult
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	first := run()
	if first.ACache.Cache != "miss" || first.BCache.Cache != "miss" ||
		first.ACache.Fingerprint == nil || first.BCache.Fingerprint == nil ||
		first.ACache.Fingerprint.Value == first.BCache.Fingerprint.Value {
		t.Fatalf("first: %+v %+v", first.ACache, first.BCache)
	}
	second := run()
	if second.ACache.Cache != "hit" || second.BCache.Cache != "hit" || *second.ACache.Fingerprint != *first.ACache.Fingerprint {
		t.Fatalf("second: %+v %+v", second.ACache, second.BCache)
	}
	_, out, _ := invoke(t, ctx, "probe", "--compare", p[0], p[1])
	if !strings.Contains(out, "overall:") || !strings.Contains(out, "fingerprint partial-sha256-v1 "+first.ACache.Fingerprint.Value) {
		t.Errorf("compare output lacks the cache lines:\n%s", out)
	}
	// With --no-cache there is nowhere to store a fingerprint, and none is made.
	code, out, _ := invoke(t, ctx, "probe", "--compare", "--no-cache", "--json", p[0], p[1])
	var third compareResult
	if err := json.Unmarshal([]byte(out), &third); err != nil || code != 0 || third.ACache.Cache != "off" || third.ACache.Fingerprint != nil {
		t.Errorf("no-cache compare: %d %v %+v", code, err, third.ACache)
	}
}

func TestRenamedSourceReportedMissingThenCandidateMove(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	isolatedCache(t)
	if res, code, _ := probeJSON(t, ctx, "--fingerprint", "--", rich); code != 0 || res[0].Fingerprint == nil {
		t.Fatalf("setup: %d %+v", code, res)
	}
	moved := filepath.Join(filepath.Dir(rich), "renamed 映画.mkv")
	if err := os.Rename(rich, moved); err != nil {
		t.Fatal(err)
	}
	res, code, errb := probeJSON(t, ctx, "--", rich)
	if code != 1 || res[0].State != "missing" || res[0].Error == "" || !strings.Contains(errb, "no such file") && !strings.Contains(errb, "cannot find") {
		t.Fatalf("old path: code %d, %+v, stderr %s", code, res[0], errb)
	}
	res, code, _ = probeJSON(t, ctx, "--fingerprint", "--", moved)
	if code != 0 || res[0].State != "candidate-move" || len(res[0].MovedFrom) != 1 || res[0].MovedFrom[0] != rich {
		t.Fatalf("new path: code %d, %+v", code, res[0].cacheInfo)
	}
	_, out, _ := invoke(t, ctx, "probe", "--fingerprint", moved)
	if !strings.Contains(out, "candidate move: same fingerprint as") || !strings.Contains(out, "(not relinked)") {
		t.Errorf("human output:\n%s", out)
	}
	// Without --fingerprint nothing links the two.
	res, _, _ = probeJSON(t, ctx, "--", moved)
	if len(res[0].MovedFrom) != 0 {
		t.Errorf("no fingerprint was asked for: %+v", res[0].cacheInfo)
	}
}

func TestUnusableCacheDoesNotStopTheProbe(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, code, errb := probeJSON(t, ctx, "--cache-dir", notADir, "--", rich)
	if code != 0 || res[0].Source == nil || res[0].Cache != "off" || !strings.Contains(errb, "cache unavailable") {
		t.Fatalf("code %d, %+v, stderr %q", code, res[0].cacheInfo, errb)
	}
}

func TestCancelledProbeExitsNonZero(t *testing.T) {
	ctx, rich, bare := fixtures(t)
	isolatedCache(t)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	res, code, _ := probeJSON(t, cctx, "--", rich, bare)
	if code != 1 || res[0].Error == "" || res[1].Error == "" {
		t.Fatalf("code %d, %+v", code, res)
	}
	// The cache is intact: the next run works and fills it.
	if res, code, _ := probeJSON(t, ctx, "--", rich, bare); code != 0 || res[0].Cache != "miss" {
		t.Fatalf("after cancel: %d %+v", code, res)
	}
}

func TestHostileNameThroughTheCache(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	isolatedCache(t)
	t.Chdir(filepath.Dir(rich))
	name := filepath.Base(rich) // starts with "-"
	for _, want := range []string{"miss", "hit"} {
		res, code, errb := probeJSON(t, ctx, "--", name)
		if code != 0 || res[0].Cache != want || res[0].Path != name {
			t.Fatalf("%s: code %d %+v %s", want, code, res[0].cacheInfo, errb)
		}
	}
}

// A cache that cannot take the fingerprint (here: a newer frankenmux made it
// read-only for this one) is reported on stderr, the same way as a probe that
// could not be stored. The digest is still printed and the exit code is unchanged.
func TestFingerprintCacheWriteFailureIsReported(t *testing.T) {
	ctx, p := colorFixtures(t, "untagged_hd", "tags_bt709_full")
	dir := isolatedCache(t)
	if code, _, errb := invoke(t, ctx, "probe", p[0]); code != 0 {
		t.Fatalf("priming run: %d %s", code, errb)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, cache.DBName)))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`UPDATE meta SET value = 99 WHERE key = 'min_writer'`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	res, code, errb := probeJSON(t, ctx, "--fingerprint", "--", p[0])
	if code != 0 {
		t.Fatalf("a cache write failure must not change the exit code: %d\n%s", code, errb)
	}
	if fp := res[0].Fingerprint; fp == nil || fp.Value == "" {
		t.Fatalf("the digest must still be reported: %+v", res[0].cacheInfo)
	}
	if !strings.Contains(errb, "cache fingerprint for") || !strings.Contains(errb, "read-only") {
		t.Fatalf("the fingerprint write failure must be warned about on stderr:\n%s", errb)
	}

	var out, errc strings.Builder
	if code := run(ctx, []string{"probe", "--compare", "--json", p[0], p[1]}, &out, &errc); code != 0 ||
		strings.Count(errc.String(), "cache fingerprint for") != 2 {
		t.Fatalf("compare: code %d\n%s", code, errc.String())
	}
}
