// SPDX-License-Identifier: GPL-3.0-or-later

package render

import "testing"

func TestVSyncMode(t *testing.T) {
	for in, want := range map[string]int{"": 3, "auto": 3, "on": 1, "off": 0, "adaptive": 2} {
		if got, err := vsyncMode(in); err != nil || got != want {
			t.Errorf("vsyncMode(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1", "On", "-1", "yes"} {
		if _, err := vsyncMode(in); err == nil {
			t.Errorf("vsyncMode(%q) accepted", in)
		}
	}
}

func TestVSyncSourceCode(t *testing.T) {
	for in, want := range map[string]int{"": 0, "default": 0, "setting": 1, "flag": 2} {
		if got, err := vsyncSourceCode(in); err != nil || got != want {
			t.Errorf("vsyncSourceCode(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"Flag", "env", "auto"} {
		if _, err := vsyncSourceCode(in); err == nil {
			t.Errorf("vsyncSourceCode(%q) accepted", in)
		}
	}
}
