// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/render"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeSettings makes a config directory holding a settings.json.
func writeSettings(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if content != "" {
		if err := os.WriteFile(filepath.Join(dir, settings.FileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResolveVSync(t *testing.T) {
	const on = `{"schema": 1, "comparison": {"vsync": "on"}}`
	cases := []struct {
		name       string
		file       string // settings.json content; empty means no file
		flag       string
		flagSet    bool
		mode, from string
		warns      string // substring of the warning; empty means none
		wantErr    bool
	}{
		{name: "no file, no flag", mode: "auto", from: "default"},
		{name: "file without the key", file: `{"schema": 1, "output": {"write_manifest": false}}`, mode: "auto", from: "default"},
		{name: "setting", file: on, mode: "on", from: "setting"},
		{name: "setting chosen as auto", file: `{"schema": 1, "comparison": {"vsync": "auto"}}`, mode: "auto", from: "setting"},
		{name: "flag overrides setting", file: on, flag: "off", flagSet: true, mode: "off", from: "flag"},
		{name: "flag equal to setting is still the flag", file: on, flag: "on", flagSet: true, mode: "on", from: "flag"},
		{name: "flag with no file", flag: "adaptive", flagSet: true, mode: "adaptive", from: "flag"},
		{name: "empty flag means auto", file: on, flag: "", flagSet: true, mode: "auto", from: "flag"},
		{name: "invalid flag is an error", file: on, flag: "yes", flagSet: true, wantErr: true},
		{name: "invalid setting falls back", file: `{"schema": 1, "comparison": {"vsync": "sometimes"}}`, mode: "auto", from: "default", warns: "comparison.vsync"},
		{name: "invalid setting, flag wins silently", file: `{"schema": 1, "comparison": {"vsync": "sometimes"}}`, flag: "on", flagSet: true, mode: "on", from: "flag"},
		{name: "unreadable file", file: `{not json`, mode: "auto", from: "default", warns: "cannot be read"},
		{name: "newer schema", file: `{"schema": 99, "comparison": {"vsync": "on"}}`, mode: "auto", from: "default", warns: "newer"},
		{name: "other invalid key is not our problem", file: `{"schema": 1, "comparison": {"vsync": "off"}, "output": {"write_manifest": "no"}}`, mode: "off", from: "setting"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := writeSettings(t, c.file)
			var warn strings.Builder
			mode, from, err := resolveVSync(c.flag, c.flagSet, dir, &warn)
			if (err != nil) != c.wantErr {
				t.Fatalf("error %v, want error %v", err, c.wantErr)
			}
			if c.wantErr {
				return
			}
			if mode != c.mode || from != c.from {
				t.Errorf("got %s from %s, want %s from %s", mode, from, c.mode, c.from)
			}
			if c.warns == "" && warn.Len() != 0 || c.warns != "" && !strings.Contains(warn.String(), c.warns) {
				t.Errorf("warning %q, want one containing %q", warn.String(), c.warns)
			}
			if err := render.ValidateVSync(mode); err != nil {
				t.Errorf("resolved %q is not a mode the renderer accepts: %v", mode, err)
			}
			if c.file != "" {
				if got, _ := os.ReadFile(filepath.Join(dir, settings.FileName)); string(got) != c.file {
					t.Errorf("resolving changed settings.json: %s", got)
				}
				if left, _ := filepath.Glob(filepath.Join(dir, "*broken*")); len(left) != 0 {
					t.Errorf("a file was moved aside: %v", left)
				}
			}
		})
	}
}

// The setting and the flag take the same four modes: the key's list is the
// renderer's.
func TestVSyncSettingAndFlagAcceptTheSameModes(t *testing.T) {
	k, ok := settings.LookupKey(vsyncKey)
	if !ok {
		t.Fatal("no " + vsyncKey)
	}
	for _, v := range k.Values {
		if err := render.ValidateVSync(v); err != nil {
			t.Errorf("setting allows %q, the flag does not: %v", v, err)
		}
	}
	for _, v := range []string{"auto", "on", "off", "adaptive"} {
		if !slices.Contains(k.Values, v) {
			t.Errorf("the flag allows %q, the setting does not", v)
		}
	}
	if err := render.ValidateVSync(k.Default().(string)); err != nil || k.Default() != "auto" {
		t.Errorf("default %v: %v", k.Default(), err)
	}
}
