// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
)

// settingsRun runs one settings command against its own config directory.
func settingsRun(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	full := append([]string{"settings", args[0], "--config-dir", dir}, args[1:]...)
	return invoke(t, context.Background(), full...)
}

func TestSettingsPathHonorsFlagAndEnv(t *testing.T) {
	dir := t.TempDir()
	code, out, _ := settingsRun(t, dir, "path")
	if code != 0 || strings.TrimSpace(out) != filepath.Join(dir, "settings.json") {
		t.Errorf("flag: %d %q", code, out)
	}
	env := t.TempDir()
	t.Setenv(settings.EnvDir, env)
	code, out, _ = invoke(t, context.Background(), "settings", "path")
	if code != 0 || strings.TrimSpace(out) != filepath.Join(env, "settings.json") {
		t.Errorf("env: %d %q", code, out)
	}
	if _, err := os.Stat(filepath.Join(env, "settings.json")); err == nil {
		t.Error("path created a file")
	}
}

func TestSettingsShowHuman(t *testing.T) {
	dir := t.TempDir()
	code, out, errb := settingsRun(t, dir, "show")
	if code != 0 || errb != "" {
		t.Fatalf("%d %q", code, errb)
	}
	for _, k := range settings.Keys() {
		if !strings.Contains(out, "  "+k.Name+" = ") {
			t.Errorf("show omits %s", k.ID)
		}
	}
	for _, want := range []string{"[preservation]", "[comparison]", "[storage]", "[output]", "(default)",
		"main_audio_languages = eng,original  (default)", "(OS default)", "revision 0, hash 217ae7ec", "no file yet",
		`"und" is never matched`, "never matched by a language rule"} {
		if !strings.Contains(strings.ReplaceAll(out, "\n      ", " "), want) {
			t.Errorf("show output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(dir + "/settings.json"); err == nil {
		t.Error("show created a file")
	}
	// A changed key is marked, with the default beside it.
	if code, _, errb := settingsRun(t, dir, "set", "preservation.subtitle_languages", "fre"); code != 0 {
		t.Fatal(errb)
	}
	_, out, _ = settingsRun(t, dir, "show")
	if !strings.Contains(out, "subtitle_languages = fre  (changed; default eng)") || !strings.Contains(out, "revision 1,") {
		t.Errorf("changed key not marked:\n%s", out)
	}
}

func TestSettingsShowAndGetJSON(t *testing.T) {
	dir := t.TempDir()
	settingsRun(t, dir, "set", "preservation.subtitle_languages", "English,fr")
	code, out, _ := settingsRun(t, dir, "show", "--json")
	var doc struct {
		State       string `json:"state"`
		Preferences struct {
			Revision int
			Hash     string
		}
		Settings []struct {
			Key       string
			Value     any
			Default   any
			IsDefault bool `json:"is_default"`
			Help      string
		}
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || code != 0 {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.State != "ok" || doc.Preferences.Revision != 1 || len(doc.Preferences.Hash) != 64 || len(doc.Settings) != len(settings.Keys()) {
		t.Errorf("%+v", doc)
	}
	for _, s := range doc.Settings {
		if s.Help == "" {
			t.Errorf("%s: no help", s.Key)
		}
		if s.Key == "preservation.subtitle_languages" && (s.IsDefault || len(s.Value.([]any)) != 2) {
			t.Errorf("%+v", s)
		}
	}

	code, out, _ = settingsRun(t, dir, "get", "preservation.subtitle_languages")
	if code != 0 || out != "eng,fre\n" {
		t.Errorf("get: %d %q", code, out)
	}
	code, out, _ = settingsRun(t, dir, "get", "--json", "preservation.preserve_chapters")
	var one map[string]any
	if json.Unmarshal([]byte(out), &one) != nil || code != 0 || one["value"] != false || one["is_default"] != true || one["key"] != "preservation.preserve_chapters" {
		t.Errorf("get --json: %d %s", code, out)
	}
	// get of a default path key prints the path in use.
	code, out, _ = settingsRun(t, dir, "get", "storage.staging_dir")
	if code != 0 || !strings.Contains(out, "frankenmux") || strings.TrimSpace(out) == "" {
		t.Errorf("staging default: %d %q", code, out)
	}
}

func TestSettingsSetValidationErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cfg")
	for _, tc := range [][]string{
		{"preservation.subtitle_languages", "klingon"},
		{"preservation.main_audio_languages", "und"},
		{"preservation.subtitle_forced", "maybe"},
		{"storage.staging_dir", "relative"},
		{"no.such.key", "x"},
	} {
		code, out, errb := settingsRun(t, dir, append([]string{"set"}, tc...)...)
		if code != 1 || out != "" || !strings.Contains(errb, tc[0]) && !strings.Contains(errb, "unknown settings key") {
			t.Errorf("%v: %d %q %q", tc, code, out, errb)
		}
	}
	if _, err := os.Stat(dir + "/settings.json"); err == nil {
		t.Error("a rejected set created a file")
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a rejected set created the config directory")
	}
}

func TestSettingsUsageErrors(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"settings"}, {"settings", "bogus"}, {"settings", "get", "--config-dir", dir},
		{"settings", "set", "--config-dir", dir, "k"}, {"settings", "set", "--config-dir", dir, "a", "b", "c"},
		{"settings", "reset", "--config-dir", dir, "a", "b"}, {"settings", "path", "--config-dir", dir, "x"},
		{"settings", "show", "--nope"},
	} {
		code, out, errb := invoke(t, context.Background(), args...)
		if code != 2 || out != "" || errb == "" {
			t.Errorf("%v: %d %q %q", args, code, out, errb)
		}
	}
	if code, _, errb := invoke(t, context.Background(), "settings", "help"); code != 0 || !strings.Contains(errb, "frankenmux settings set") {
		t.Errorf("help: %d", code)
	}
}

func TestSettingsResetVariants(t *testing.T) {
	dir := t.TempDir()
	settingsRun(t, dir, "set", "preservation.preserve_chapters", "true")
	settingsRun(t, dir, "set", "preservation.subtitle_languages", "fre")
	settingsRun(t, dir, "set", "output.write_manifest", "false")

	code, out, _ := settingsRun(t, dir, "reset", "preservation.preserve_chapters")
	if code != 0 || !strings.Contains(out, "reset to the defaults: preservation.preserve_chapters") || !strings.Contains(out, "preferences revision 3 (was 2)") {
		t.Errorf("%d %q", code, out)
	}
	code, out, _ = settingsRun(t, dir, "reset", "output")
	if code != 0 || !strings.Contains(out, "output.write_manifest") || strings.Contains(out, "preferences revision") {
		t.Errorf("%d %q", code, out)
	}
	code, out, _ = settingsRun(t, dir, "reset", "output")
	if code != 0 || !strings.Contains(out, "nothing to reset") {
		t.Errorf("%d %q", code, out)
	}
	if code, _, errb := settingsRun(t, dir, "reset", "bogus"); code != 1 || !strings.Contains(errb, "unknown settings group or key") {
		t.Errorf("%d %q", code, errb)
	}
	code, out, _ = settingsRun(t, dir, "reset")
	if code != 0 || !strings.Contains(out, "preservation.subtitle_languages") {
		t.Errorf("%d %q", code, out)
	}
	_, out, _ = settingsRun(t, dir, "get", "preservation.subtitle_languages")
	if out != "eng\n" {
		t.Errorf("after reset: %q", out)
	}
}

func TestSettingsDamagedFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	// A value of a type no key takes cannot be decoded: the whole file is damaged.
	bad := `{"schema": 1, "preservation": {"subtitle_languages": [7]}}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	// The app still runs on defaults, says what is wrong, and does not touch the file.
	code, out, errb := settingsRun(t, dir, "show")
	if code != 0 || !strings.Contains(out, "subtitle_languages = eng  (default)") || !strings.Contains(out, "NOT VALID") ||
		!strings.Contains(errb, "preservation.subtitle_languages") || !strings.Contains(errb, "list of strings") {
		t.Errorf("show: %d\n%s\n%s", code, out, errb)
	}
	code, out, errb = settingsRun(t, dir, "validate")
	if code != 1 || out != "" || !strings.Contains(errb, "preservation.subtitle_languages") {
		t.Errorf("validate: %d %q %q", code, out, errb)
	}
	// Reading never moves it: show, get, validate and path, repeated.
	for _, args := range [][]string{{"show"}, {"get", "output.write_manifest"}, {"validate"}, {"path"}, {"show", "--json"}} {
		settingsRun(t, dir, args...)
	}
	if b, _ := os.ReadFile(path); string(b) != bad {
		t.Fatal("a read-only command changed the damaged file")
	}
	if left, _ := filepath.Glob(path + ".broken-*"); len(left) != 0 {
		t.Fatalf("a read-only command quarantined the file: %v", left)
	}
	// A write keeps the damaged file as settings.json.broken-<time>, never deletes
	// it, and writes a new file with the change.
	code, out, errb = settingsRun(t, dir, "set", "output.write_manifest", "false")
	if code != 0 || !strings.Contains(out, "settings.json.broken-") || !strings.Contains(out, "output.write_manifest = false") {
		t.Errorf("set: %d %q %q", code, out, errb)
	}
	matches, _ := filepath.Glob(path + ".broken-*")
	if len(matches) != 1 {
		t.Fatalf("broken files: %v", matches)
	}
	if b, _ := os.ReadFile(matches[0]); string(b) != bad {
		t.Error("the moved file differs")
	}
	if code, out, _ := settingsRun(t, dir, "get", "output.write_manifest"); code != 0 || out != "false\n" {
		t.Errorf("new file: %d %q", code, out)
	}
	if code, out, _ := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, "ok") {
		t.Errorf("validate after set: %d %q", code, out)
	}
	// A reset of a damaged file also keeps it and starts from the defaults.
	os.WriteFile(path, []byte(bad), 0o600)
	code, out, errb = settingsRun(t, dir, "reset")
	if code != 0 || !strings.Contains(out, "settings.json.broken-") {
		t.Errorf("reset: %d %q %q", code, out, errb)
	}
	if left, _ := filepath.Glob(path + ".broken-*"); len(left) != 2 {
		t.Errorf("broken files after reset: %v", left)
	}
	if code, out, _ := settingsRun(t, dir, "get", "output.write_manifest"); code != 0 || out != "true\n" {
		t.Errorf("after reset: %d %q", code, out)
	}

	// Not JSON at all.
	os.WriteFile(path, []byte("{{{"), 0o600)
	code, _, errb = settingsRun(t, dir, "validate")
	if code != 1 || !strings.Contains(errb, "not a valid JSON object") {
		t.Errorf("corrupt: %d %q", code, errb)
	}
}

func TestSettingsNewerSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	content := `{"schema": 9, "preservation": {"subtitle_languages": ["fre"]}}`
	os.WriteFile(path, []byte(content), 0o600)
	code, out, errb := settingsRun(t, dir, "show")
	if code != 0 || !strings.Contains(out, "subtitle_languages = eng  (default)") || !strings.Contains(out, "newer schema") || !strings.Contains(errb, "read-only") {
		t.Errorf("show: %d\n%s\n%s", code, out, errb)
	}
	for _, args := range [][]string{{"set", "output.write_manifest", "false"}, {"reset"}, {"reset", "output"}, {"validate"}} {
		code, _, errb := settingsRun(t, dir, args...)
		if code != 1 || !strings.Contains(errb, "schema 9") {
			t.Errorf("%v: %d %q", args, code, errb)
		}
	}
	if b, _ := os.ReadFile(path); string(b) != content {
		t.Error("the newer file was modified")
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) != 0 {
		t.Errorf("stray files %v", left)
	}
}

func TestSettingsValidateStates(t *testing.T) {
	dir := t.TempDir()
	if code, out, _ := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, "no settings file") {
		t.Errorf("missing: %d %q", code, out)
	}
	settingsRun(t, dir, "set", "preservation.preserve_chapters", "true")
	if code, out, _ := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, ": ok (schema 1, preferences revision 1)") {
		t.Errorf("ok: %d %q", code, out)
	}
	// Unknown keys are noted, not errors.
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"schema": 1, "later": 1}`), 0o600)
	if code, out, _ := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, `note: unknown entry "later"`) {
		t.Errorf("unknown: %d %q", code, out)
	}
}

func TestSettingsSetListForms(t *testing.T) {
	dir := t.TempDir()
	root := t.TempDir()
	a, b := filepath.Join(root, "a,b"), filepath.Join(root, "c")
	list, _ := json.Marshal([]string{a, b})
	if code, _, errb := settingsRun(t, dir, "set", "storage.media_roots", string(list)); code != 0 {
		t.Fatal(errb)
	}
	_, out, _ := settingsRun(t, dir, "get", "--json", "storage.media_roots")
	var one struct{ Value []string }
	if json.Unmarshal([]byte(out), &one) != nil || len(one.Value) != 2 || one.Value[0] != a {
		t.Errorf("%s", out)
	}
	// Staging inside a root is refused, naming the key.
	code, _, errb := settingsRun(t, dir, "set", "storage.staging_dir", filepath.Join(b, "out"))
	if code != 1 || !strings.Contains(errb, "storage.staging_dir") || !strings.Contains(errb, "overlaps the media root") {
		t.Errorf("%d %q", code, errb)
	}
	// An empty value clears a list.
	if code, _, errb := settingsRun(t, dir, "set", "preservation.subtitle_languages", ""); code != 0 {
		t.Fatal(errb)
	}
	if _, out, _ := settingsRun(t, dir, "get", "preservation.subtitle_languages"); out != "\n" {
		t.Errorf("%q", out)
	}
}

// A readable file with invalid values keeps its valid keys and is never moved;
// set and reset fix the invalid keys, and other writes keep them as typed.
func TestSettingsInvalidValuesAreKeptNotQuarantined(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	content := `{
  "schema": 1,
  "preservation": {"subtitle_languages": ["fre"], "main_audio_languages": ["klingon"]},
  "storage": {"media_roots": ["/frankenmux-test-media"], "staging_dir": "/frankenmux-test-media/out"},
  "output": {"write_manifest": false}
}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	noBroken := func(when string) {
		t.Helper()
		if left, _ := filepath.Glob(path + ".broken-*"); len(left) != 0 {
			t.Fatalf("%s: the file was moved aside: %v", when, left)
		}
	}

	// Reading: the valid keys are in use, the invalid ones are named and at their defaults.
	code, out, errb := settingsRun(t, dir, "show")
	flat := strings.ReplaceAll(out, "\n      ", " ")
	for _, want := range []string{"subtitle_languages = fre  (changed", "write_manifest = false  (changed", "main_audio_languages = eng,original  (INVALID in the file, default in use)",
		"staging_dir = (OS default)  (INVALID in the file, default in use)", "defaults are in use for those keys only"} {
		if !strings.Contains(flat, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if code != 0 || !strings.Contains(errb, "preservation.main_audio_languages") || !strings.Contains(errb, "klingon") ||
		!strings.Contains(errb, "storage.staging_dir") || !strings.Contains(errb, "settings reset KEY") {
		t.Errorf("show warning: %d %q", code, errb)
	}
	code, out, errb = settingsRun(t, dir, "validate")
	if code != 1 || out != "" || !strings.Contains(errb, "storage.staging_dir") || !strings.Contains(errb, "every other key is as in the file") {
		t.Errorf("validate: %d %q %q", code, out, errb)
	}
	if code, out, _ := settingsRun(t, dir, "show", "--json"); code != 0 || !strings.Contains(out, `"state": "partial"`) || !strings.Contains(out, `"invalid_in_file"`) {
		t.Errorf("show --json: %d %s", code, out)
	}
	noBroken("reads")
	if b, _ := os.ReadFile(path); string(b) != content {
		t.Fatal("a read-only command changed the file")
	}

	// Setting another key keeps every other key, keeps the invalid values as typed and warns.
	code, out, errb = settingsRun(t, dir, "set", "output.write_container_tags", "false")
	if code != 0 || !strings.Contains(out, "output.write_container_tags = false") || strings.Contains(out, "broken") {
		t.Errorf("set: %d %q %q", code, out, errb)
	}
	if !strings.Contains(errb, "still holds invalid values") || !strings.Contains(errb, "klingon") || !strings.Contains(errb, "storage.staging_dir") {
		t.Errorf("set did not warn: %q", errb)
	}
	noBroken("set of another key")
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `["klingon"]`) || !strings.Contains(string(b), `"/frankenmux-test-media/out"`) || !strings.Contains(string(b), `"fre"`) {
		t.Errorf("file after set:\n%s", b)
	}

	// Fixing an invalid key with set works, and the other invalid key is still reported.
	code, out, errb = settingsRun(t, dir, "set", "preservation.main_audio_languages", "eng,fre")
	if code != 0 || !strings.Contains(out, "main_audio_languages = eng,fre") || strings.Contains(errb, "klingon") || !strings.Contains(errb, "storage.staging_dir") {
		t.Errorf("fix by set: %d %q %q", code, out, errb)
	}
	// Reset fixes the other, and the file is whole again.
	code, out, errb = settingsRun(t, dir, "reset", "storage.staging_dir")
	if code != 0 || !strings.Contains(out, "reset to the defaults: storage.staging_dir") || errb != "" {
		t.Errorf("fix by reset: %d %q %q", code, out, errb)
	}
	if code, out, errb := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, "ok") {
		t.Errorf("validate: %d %q %q", code, out, errb)
	}
	if code, out, _ := settingsRun(t, dir, "get", "preservation.subtitle_languages"); code != 0 || out != "fre\n" {
		t.Errorf("a valid key was lost: %d %q", code, out)
	}
	noBroken("fixes")
}

// A media root that cannot be resolved is removable through the CLI.
func TestSettingsUnresolvableMediaRootIsRemovable(t *testing.T) {
	for _, fix := range [][]string{{"set", "storage.media_roots", ""}, {"reset", "storage.media_roots"}, {"reset", "storage"}} {
		t.Run(strings.Join(fix, " "), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			broken := filepath.ToSlash(filepath.Join(file, "gone"))
			content := `{"schema": 1, "preservation": {"preserve_chapters": true}, "storage": {"media_roots": ["` + broken + `"]}}`
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			code, _, errb := settingsRun(t, dir, "validate")
			if code != 1 || !strings.Contains(errb, "storage.media_roots") || !strings.Contains(errb, "cannot resolve") {
				t.Fatalf("validate: %d %q", code, errb)
			}
			if code, _, errb := settingsRun(t, dir, "set", "output.write_manifest", "false"); code != 0 || !strings.Contains(errb, "storage.media_roots") {
				t.Fatalf("an unrelated set: %d %q", code, errb)
			}
			if b, _ := os.ReadFile(path); !strings.Contains(string(b), broken) {
				t.Fatalf("the root was dropped:\n%s", b)
			}
			if code, out, errb := settingsRun(t, dir, fix...); code != 0 || errb != "" {
				t.Fatalf("%v: %d %q %q", fix, code, out, errb)
			}
			if code, out, errb := settingsRun(t, dir, "validate"); code != 0 || !strings.Contains(out, "ok") {
				t.Errorf("validate after the fix: %d %q %q", code, out, errb)
			}
			if left, _ := filepath.Glob(path + ".broken-*"); len(left) != 0 {
				t.Errorf("moved aside: %v", left)
			}
		})
	}
}
