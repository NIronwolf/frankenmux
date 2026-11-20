// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// withMediaRoot gives the test its own settings with one media root and returns
// the root. The environment cache variable is cleared so each test chooses how
// the cache directory is picked.
func withMediaRoot(t *testing.T) string {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv(settings.EnvDir, cfg)
	media := filepath.Join(t.TempDir(), "media")
	if err := os.MkdirAll(media, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := invoke(t, t.Context(), "settings", "set", "--config-dir", cfg, "storage.media_roots", media); code != 0 {
		t.Fatalf("settings set: %s", errb)
	}
	t.Setenv(cache.EnvDir, "")
	return media
}

func TestCacheDirAllowedRefusesEveryWayToChooseAMediaRootCache(t *testing.T) {
	media := withMediaRoot(t)
	inside := filepath.Join(media, "cache")
	for name, c := range map[string]struct {
		setup   func(t *testing.T) (dir, dirFlag string)
		mention string
	}{
		"flag, inside": {func(t *testing.T) (string, string) { return inside, inside }, "--cache-dir"},
		"flag, equal":  {func(t *testing.T) (string, string) { return media, media }, "--cache-dir"},
		"flag, around": {func(t *testing.T) (string, string) { return filepath.Dir(media), filepath.Dir(media) }, "--cache-dir"},
		"environment": {func(t *testing.T) (string, string) {
			t.Setenv(cache.EnvDir, inside)
			return inside, ""
		}, cache.EnvDir},
		"OS default": {func(t *testing.T) (string, string) { return inside, "" }, "--cache-dir or " + cache.EnvDir},
	} {
		t.Run(name, func(t *testing.T) {
			dir, flag := c.setup(t)
			var errb bytes.Buffer
			if cacheDirAllowed(dir, flag, "", &errb) {
				t.Fatal("a cache directory in a media root was allowed")
			}
			for _, want := range []string{"cache is off for this run", "storage.media_roots", c.mention} {
				if !strings.Contains(errb.String(), want) {
					t.Errorf("the warning lacks %q:\n%s", want, errb.String())
				}
			}
		})
	}
}

func TestCacheDirAllowedOutsideAndWithDamagedSettings(t *testing.T) {
	withMediaRoot(t)
	var errb bytes.Buffer
	if !cacheDirAllowed(filepath.Join(t.TempDir(), "c"), "", "", &errb) || errb.Len() != 0 {
		t.Errorf("a directory outside the roots: %q", errb.String())
	}
	// Damaged, newer and unreadable settings never stop it: they only warn.
	for name, content := range map[string]string{"damaged": "{not json", "newer": `{"schema": 99}`} {
		t.Run(name, func(t *testing.T) {
			cfg := t.TempDir()
			t.Setenv(settings.EnvDir, cfg)
			if err := os.WriteFile(filepath.Join(cfg, settings.FileName), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			var errb bytes.Buffer
			if !cacheDirAllowed(filepath.Join(t.TempDir(), "c"), "", "", &errb) {
				t.Error("damaged settings stopped the cache")
			}
			if !strings.Contains(errb.String(), "not known whether") {
				t.Errorf("no warning:\n%s", errb.String())
			}
			if got, _ := os.ReadFile(filepath.Join(cfg, settings.FileName)); string(got) != content {
				t.Error("the settings file was changed")
			}
		})
	}
}

// The real probe: a cache in a media root is not opened, however it was chosen.
func TestProbeLeavesTheCacheOffInAMediaRoot(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	media := withMediaRoot(t)
	inside := filepath.Join(media, "cache")
	cases := map[string]struct {
		args    []string
		env     string
		xdg     string
		mention string
	}{
		"flag":        {args: []string{"--cache-dir", inside}, mention: "--cache-dir"},
		"environment": {env: inside, mention: cache.EnvDir},
	}
	if runtime.GOOS == "linux" {
		cases["OS default"] = struct {
			args    []string
			env     string
			xdg     string
			mention string
		}{xdg: media, mention: "--cache-dir or " + cache.EnvDir}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(cache.EnvDir, c.env)
			if c.xdg != "" {
				t.Setenv("XDG_CACHE_HOME", c.xdg)
			}
			res, code, errb := probeJSON(t, ctx, append(c.args, "--", rich)...)
			if code != 0 || len(res) != 1 || res[0].Source == nil || res[0].Cache != "off" {
				t.Fatalf("code %d, result %+v\n%s", code, res, errb)
			}
			if !strings.Contains(errb, "cache is off for this run") || !strings.Contains(errb, c.mention) {
				t.Errorf("stderr:\n%s", errb)
			}
			if entries, _ := os.ReadDir(media); len(entries) != 0 {
				t.Errorf("something was written into the media root: %v", entries)
			}
		})
	}
	// Outside the roots the cache still works.
	outside := filepath.Join(t.TempDir(), "cache")
	res, code, errb := probeJSON(t, ctx, "--cache-dir", outside, "--", rich)
	if code != 0 || errb != "" || res[0].Cache != "miss" {
		t.Errorf("outside the root: code %d, %+v\n%s", code, res, errb)
	}
	if _, err := os.Stat(filepath.Join(outside, "cache.db")); err != nil {
		t.Error(err)
	}
}

func TestProbeWithDamagedSettingsStillUsesTheCache(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	cfg := t.TempDir()
	t.Setenv(settings.EnvDir, cfg)
	if err := os.WriteFile(filepath.Join(cfg, settings.FileName), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "cache")
	res, code, errb := probeJSON(t, ctx, "--cache-dir", dir, "--", rich)
	if code != 0 || res[0].Cache != "miss" || !strings.Contains(errb, "not known whether") {
		t.Errorf("code %d, %+v\n%s", code, res, errb)
	}
	if _, err := os.Stat(filepath.Join(dir, "cache.db")); err != nil {
		t.Error(err)
	}
}

// probe --config-dir picks the settings the cache gate reads, with no
// environment variable set.
func TestProbeConfigDirFlagFeedsTheCacheGate(t *testing.T) {
	ctx, rich, _ := fixtures(t)
	media := withMediaRoot(t)
	cfg := os.Getenv(settings.EnvDir) // where withMediaRoot saved the root
	inside := filepath.Join(media, "cache")

	// The environment points at settings with no roots; only the flag finds the root.
	t.Setenv(settings.EnvDir, t.TempDir())
	res, code, errb := probeJSON(t, ctx, "--config-dir", cfg, "--cache-dir", inside, "--", rich)
	if code != 0 || len(res) != 1 || res[0].Source == nil || res[0].Cache != "off" || !strings.Contains(errb, "cache is off for this run") {
		t.Fatalf("with the flag: code %d, %+v\n%s", code, res, errb)
	}
	if entries, _ := os.ReadDir(media); len(entries) != 0 {
		t.Errorf("something was written into the media root: %v", entries)
	}
	// Without the flag the environment's (empty) settings apply, and the cache is used.
	other := filepath.Join(t.TempDir(), "cache")
	res, code, errb = probeJSON(t, ctx, "--cache-dir", other, "--", rich)
	if code != 0 || res[0].Cache != "miss" || errb != "" {
		t.Errorf("without the flag: code %d, %+v\n%s", code, res, errb)
	}
}
