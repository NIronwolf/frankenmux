// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// gateEnv is a media root in the settings, with the environment's settings
// pointed at an empty directory so only --config-dir finds the root. It returns
// the root, the config directory that lists it and a cache directory inside it.
func gateEnv(t *testing.T) (media, cfg, inside string) {
	t.Helper()
	media = withMediaRoot(t)
	cfg = os.Getenv(settings.EnvDir)
	t.Setenv(settings.EnvDir, t.TempDir())
	return media, cfg, filepath.Join(media, "cache")
}

func requireMediaRootClean(t *testing.T, media string) {
	t.Helper()
	if entries, _ := os.ReadDir(media); len(entries) != 0 {
		t.Errorf("something was written into the media root: %v", entries)
	}
}

func TestPairShowKeepsTheCacheOutOfAMediaRoot(t *testing.T) {
	isolatedData(t)
	_, rich, bare := fixtures(t)
	media, cfg, inside := gateEnv(t)
	ok(t, "pair", "add", rich, bare)

	for name, args := range map[string][]string{
		"flags":       {"--config-dir", cfg, "--cache-dir", inside},
		"environment": {"--config-dir", cfg},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "environment" {
				t.Setenv(cache.EnvDir, inside)
			}
			code, out, errb := invoke(t, context.Background(), append([]string{"pair", "show", "--json"}, append(args, "1")...)...)
			if code != 0 {
				t.Fatalf("code %d\n%s\n%s", code, out, errb)
			}
			if !strings.Contains(errb, "cache is off for this run") {
				t.Errorf("no warning:\n%s", errb)
			}
			sh := decode[showJSON](t, out)
			// Still probed, just not through the cache.
			if sh.Probes.A.Source == nil || sh.Probes.A.Origin != "off" || sh.Probes.B.Source == nil || sh.Probes.B.Origin != "off" {
				t.Errorf("probes: %+v", sh.Probes)
			}
			requireMediaRootClean(t, media)
		})
	}
}

func TestQueueProbeKeepsTheCacheOutOfAMediaRoot(t *testing.T) {
	isolatedData(t)
	_, rich, bare := fixtures(t)
	media, cfg, inside := gateEnv(t)
	ok(t, "pair", "add", rich, bare)

	code, _, errb := invoke(t, context.Background(), "queue", "probe", "--config-dir", cfg, "--cache-dir", inside)
	// Probing is only worth doing into the cache, so the command stops, and says why.
	if code != 1 || !strings.Contains(errb, "cache is off for this run") || !strings.Contains(errb, "--cache-dir") || !strings.Contains(errb, "cache is the whole point") {
		t.Fatalf("code %d\n%s", code, errb)
	}
	requireMediaRootClean(t, media)

	// With a directory outside the root the same command works.
	outside := filepath.Join(t.TempDir(), "cache")
	code, out, errb := invoke(t, context.Background(), "queue", "probe", "--config-dir", cfg, "--cache-dir", outside)
	if code != 0 || !strings.Contains(out, "2 of 2 probed") || strings.Contains(errb, "cache is off") {
		t.Fatalf("outside: code %d\n%s\n%s", code, out, errb)
	}
	if _, err := os.Stat(filepath.Join(outside, "cache.db")); err != nil {
		t.Error(err)
	}
	requireMediaRootClean(t, media)
}

func TestPairOpenKeepsTheCacheOutOfAMediaRoot(t *testing.T) {
	isolatedData(t)
	tickingClock(t)
	fakeComparator(t, 0)
	media, cfg, inside := gateEnv(t)
	f := plain(t, "a.mkv", "b.mkv")
	ok(t, "pair", "add", f[0], f[1])

	code, out, errb := invoke(t, context.Background(), "pair", "open", "--config-dir", cfg, "--cache-dir", inside, "1")
	if code != 0 || !strings.Contains(out, "pair 1 opened") || !strings.Contains(errb, "cache is off for this run") {
		t.Fatalf("code %d\n%s\n%s", code, out, errb)
	}
	requireMediaRootClean(t, media)
}

// Damaged settings never fail these commands: the roots are unknown, so they warn
// and use the cache.
func TestPairCommandsWithDamagedSettingsStillUseTheCache(t *testing.T) {
	isolatedData(t)
	_, rich, bare := fixtures(t)
	cfg := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfg, settings.FileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "cache")
	ok(t, "pair", "add", rich, bare)
	code, out, errb := invoke(t, context.Background(), "queue", "probe", "--config-dir", cfg, "--cache-dir", dir)
	if code != 0 || !strings.Contains(out, "2 of 2 probed") || !strings.Contains(errb, "not known whether") {
		t.Fatalf("queue probe: code %d\n%s\n%s", code, out, errb)
	}
	code, out, errb = invoke(t, context.Background(), "pair", "show", "--json", "--config-dir", cfg, "--cache-dir", dir, "1")
	if code != 0 || decode[showJSON](t, out).Probes.A.Origin != "hit" || !strings.Contains(errb, "not known whether") {
		t.Fatalf("pair show: code %d\n%s\n%s", code, out, errb)
	}
}
