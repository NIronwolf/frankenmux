// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestVSyncDefaultsToAutoAndAcceptsTheFourModes(t *testing.T) {
	s := newSettings(testEnv(t))
	if s.Comparison.VSync != VSyncAuto || !s.IsDefault("comparison.vsync") || s.IsExplicit("comparison.vsync") {
		t.Fatalf("new settings: %q", s.Comparison.VSync)
	}
	k, ok := LookupKey("comparison.vsync")
	if !ok || k.Kind != KindEnum || !slices.Equal(k.Values, []string{"auto", "on", "off", "adaptive"}) || k.Default() != "auto" {
		t.Fatalf("key: %+v", k)
	}
	for _, v := range []string{"on", "off", "adaptive", "auto"} {
		if err := s.Set("comparison.vsync", v); err != nil || s.Comparison.VSync != v {
			t.Errorf("set %q: %v, holds %q", v, err, s.Comparison.VSync)
		}
	}
	for _, v := range []string{"", "1", "On", "true", "yes", "-1"} {
		before := s.Comparison.VSync
		if err := s.Set("comparison.vsync", v); err == nil || s.Comparison.VSync != before {
			t.Errorf("set %q accepted or changed the value: %v", v, err)
		}
	}
	if err := CheckText("comparison.vsync", "sometimes"); err == nil {
		t.Error("CheckText accepted an unknown mode")
	}
}

func TestVSyncSaveLoadResetRoundTrip(t *testing.T) {
	st := testStore(t)
	info := mustSet(t, st, "comparison.vsync", "off")
	if info.Before != info.After {
		t.Errorf("a comparison key changed the preferences version: %+v", info)
	}
	if got := fileValue(t, st, "comparison", "vsync"); got != "off" {
		t.Errorf("file holds %v", got)
	}
	res := st.Load()
	if res.State != StateOK || res.Settings.Comparison.VSync != "off" || !res.Settings.IsExplicit("comparison.vsync") {
		t.Fatalf("reload: %s %v %q", res.State, res.Problems, res.Settings.Comparison.VSync)
	}
	// A struct edit goes through the validator and is persisted.
	edit(t, st, func(s *Settings) { s.Comparison.VSync = "adaptive" })
	if got := st.Load().Settings.Comparison.VSync; got != "adaptive" {
		t.Errorf("struct edit not saved: %q", got)
	}
	if _, err := st.Modify(context.Background(), func(s *Settings) error { s.Comparison.VSync = "never"; return nil }); err == nil {
		t.Error("a struct edit to an unknown mode was saved")
	}
	// Reset returns to auto and drops the key from the file.
	edit(t, st, func(s *Settings) {
		if _, err := s.Reset("comparison.vsync"); err != nil {
			t.Fatal(err)
		}
	})
	res = st.Load()
	if res.Settings.Comparison.VSync != "auto" || res.Settings.IsExplicit("comparison.vsync") {
		t.Errorf("after reset: %q explicit=%v", res.Settings.Comparison.VSync, res.Settings.IsExplicit("comparison.vsync"))
	}
}

// A schema-1 file written before comparison.vsync existed has no comparison
// group; it reads as auto with no problem, and keeps its other keys on a save.
func TestVSyncAbsentInAnOlderFileReadsAsAuto(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "output": {"write_manifest": false}}`)
	res := st.Load()
	if res.State != StateOK || res.Settings.Comparison.VSync != "auto" {
		t.Fatalf("%s %v %q", res.State, res.Problems, res.Settings.Comparison.VSync)
	}
	mustSet(t, st, "comparison.vsync", "on")
	res = st.Load()
	if res.State != StateOK || res.Settings.Comparison.VSync != "on" || res.Settings.Output.WriteManifest {
		t.Errorf("after set: %s %v %q %+v", res.State, res.Problems, res.Settings.Comparison.VSync, res.Settings.Output)
	}
}

// A bad value in the file is that key's problem alone: auto is used, the other
// keys are used, the text stays in the file until the key is set or reset, and
// the file is not moved.
func TestVSyncInvalidValueFallsBackToAutoAndIsKept(t *testing.T) {
	for _, bad := range []string{`"sometimes"`, `true`, `1`, `null`} {
		st := testStore(t)
		writeRaw(t, st, `{"schema": 1, "comparison": {"vsync": `+bad+`}, "output": {"write_manifest": false}}`)
		res := st.Load()
		if res.State != StatePartial || res.ContentDamaged() || len(res.Problems) != 1 || res.Problems[0].Key != "comparison.vsync" {
			t.Fatalf("%s: %s %v", bad, res.State, res.Problems)
		}
		if res.Settings.Comparison.VSync != "auto" || res.Settings.Output.WriteManifest || !res.Settings.IsInvalid("comparison.vsync") {
			t.Errorf("%s: %q %+v", bad, res.Settings.Comparison.VSync, res.Settings.Output)
		}
		mustSet(t, st, "output.write_container_tags", "false")
		noBrokenFiles(t, st)
		if got := readRaw(t, st.Path()); !strings.Contains(got, `"vsync": `+bad) {
			t.Errorf("%s: the typed value was not kept:\n%s", bad, got)
		}
		mustSet(t, st, "comparison.vsync", "off")
		if res := st.Load(); res.State != StateOK || res.Settings.Comparison.VSync != "off" {
			t.Errorf("%s: set did not repair: %s %v", bad, res.State, res.Problems)
		}
	}
}

// A binary that knows the key keeps the unknown keys a newer release adds to the
// comparison group, next to vsync.
func TestVSyncKeepsUnknownComparisonKeys(t *testing.T) {
	st := testStore(t)
	writeRaw(t, st, `{"schema": 1, "comparison": {"future_key": 7, "vsync": "on"}}`)
	mustSet(t, st, "comparison.vsync", "off")
	if got := fileValue(t, st, "comparison", "future_key"); got != float64(7) {
		t.Errorf("future_key: %v", got)
	}
}
