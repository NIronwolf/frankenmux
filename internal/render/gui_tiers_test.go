// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

// GUI test tiers (see docs/validation.md).
//
// FRANKENMUX_GUI_SYNC selects what the sync GUI tests run, all in one process:
//
//	smoke   identical, mixed, retimed (TestComposedSync) + the "retimed" case of
//	        TestAnchorsInApp
//	all     every TestComposedSync mode, every TestAnchorsInApp case,
//	        TestInitialLanding and TestPauseAtEOF; the negative diagnostics run as
//	        expected-failure subtests
//	<mode>  one TestComposedSync mode, as before (the other sync tests skip)
//
// FRANKENMUX_GUI_VISIBLE=1 forces every window visible (watching a run, or ruling
// the hidden path out when debugging); =0 forces every window hidden (measuring
// what hiding changes). Unset, each test uses its own documented choice.
//
// FRANKENMUX_GUI_VSYNC=on|off|auto|adaptive sets the swap interval of the windows
// of the tests that go through guiVSync (the scoped-alignment tests and the anchor
// exercises). Unset, they use the program's default (auto). Windows runs at
// interval 1 where this Linux machine's auto is interval 0, so "on" reproduces it.
const (
	guiSyncEnv    = "FRANKENMUX_GUI_SYNC"
	guiVisibleEnv = "FRANKENMUX_GUI_VISIBLE"
	guiVSyncEnv   = "FRANKENMUX_GUI_VSYNC"
)

// guiVSync is the swap-interval setting the test environment asks for ("" is the default).
func guiVSync() string { return os.Getenv(guiVSyncEnv) }

// syncSmokeModes is the smoke tier of TestComposedSync. Order matters in every
// tier: one process runs all modes, so a crash ends the run. The two visible
// fullscreen-stress modes (identical, uhd) go last, so a crash in a GL driver
// during a fullscreen transition cannot hide the results before it.
var syncSmokeModes = []string{"retimed", "mixed", "identical"}

// syncAllModes is the all tier, in run order.
var syncAllModes = []string{
	"bframes", "missing",
	"cadence", "cadence-trim", "cadence-unanchored",
	"retimed", "retimed-reverse", "retimed-immediate", "retimed-unanchored",
	"mixed",
	"identical", "uhd",
}

// syncNegativeModes are intentional negative diagnostics: the unanchored
// relation cannot be repaired from packet truth, so Run must fail with a
// measurement failure. In a tier a subtest passes only if it does.
var syncNegativeModes = map[string]bool{"cadence-unanchored": true, "retimed-unanchored": true}

func guiSyncSetting() string { return os.Getenv(guiSyncEnv) }

// guiSyncTier reports the selected tier and, for a single mode, its name.
func guiSyncTier() (tier, mode string) {
	switch v := guiSyncSetting(); v {
	case "":
		return "", ""
	case "smoke", "all":
		return v, ""
	default:
		return "mode", v
	}
}

// guiSyncAll reports whether the all tier (or the legacy "any value" form, which
// ran every sync GUI test) selects the extra sync tests.
func guiSyncAll() bool { return guiSyncSetting() == "all" }

// guiVisible decides a test window's visibility. wantVisible is the test's own
// choice (true only where the test measures presentation or needs a mapped,
// resizable, fullscreenable window). FRANKENMUX_GUI_VISIBLE=1 forces every window
// visible; =0 forces every window hidden, which is only for measuring what
// hiding changes (a stress test hidden is not a valid result).
func guiVisible(wantVisible bool) bool {
	switch os.Getenv(guiVisibleEnv) {
	case "1":
		return true
	case "0":
		return false
	}
	return wantVisible
}

// guiMedia memoizes generated media for the whole test process. Every GUI test
// takes its fixtures from here, so one process generates each fixture once,
// however many subtests use it. The directory is removed when the process ends.
var guiMedia = struct {
	sync.Mutex
	dir   string
	paths map[string]string
}{paths: map[string]string{}}

// guiMediaDir returns the process-wide fixture directory, created on first use.
func guiMediaDir(t testing.TB) string {
	t.Helper()
	guiMedia.Lock()
	defer guiMedia.Unlock()
	if guiMedia.dir == "" {
		dir, err := os.MkdirTemp("", "frankenmux-gui-media-")
		if err != nil {
			t.Fatal(err)
		}
		guiMedia.dir = dir
	}
	return guiMedia.dir
}

// guiFixture returns the path built by build, running it at most once per key.
// build receives the shared directory and must name its output after key so that
// distinct fixtures never collide.
func guiFixture(t testing.TB, key string, build func(dir string) (string, error)) string {
	t.Helper()
	dir := guiMediaDir(t)
	guiMedia.Lock()
	if p, ok := guiMedia.paths[key]; ok {
		guiMedia.Unlock()
		return p
	}
	guiMedia.Unlock()
	p, err := build(dir)
	if err != nil {
		t.Fatal(fmt.Errorf("fixture %s: %w", key, err))
	}
	guiMedia.Lock()
	guiMedia.paths[key] = p
	guiMedia.Unlock()
	return p
}

// guiMediaCleanup runs once from TestMain.
func guiMediaCleanup() {
	guiMedia.Lock()
	defer guiMedia.Unlock()
	if guiMedia.dir != "" && strings.Contains(guiMedia.dir, "frankenmux-gui-media-") {
		_ = os.RemoveAll(guiMedia.dir)
	}
	guiMedia.dir = ""
}
