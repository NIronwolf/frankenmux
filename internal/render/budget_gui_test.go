// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"os"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Opt in on a desktop with FRANKENMUX_GUI_BUDGET=24-25|23976-25|23976-24|24-24
// (one pair per run). Plays a pair of unedited fixtures that share a timeline
// at the two rates, in timestamp mode, and scores timed playback against the
// content-time sync budget (internal/sync/budget.go): a sample is an error only
// when no content instant shows that reference and follower picture together.
// 24-24 is the same-rate control and keeps the strict identity rule. Seek,
// step, pause and EOF controls keep the strict rule for every pair. The "play"
// phase lines (budget_*, strict_*) are the result. Not a display or color test.
//
// Visible window (always, even without FRANKENMUX_GUI_VISIBLE): the budget scores
// when each picture reaches the swap chain against content time, so the
// presentation path must be the real, mapped one.
//
//	FRANKENMUX_GUI_BUDGET=24-25 go test -tags mpvgl ./internal/render -run TestMixedRateBudget -v -count=1
func TestMixedRateBudget(t *testing.T) {
	name := os.Getenv("FRANKENMUX_GUI_BUDGET")
	if name == "" {
		t.Skip("requires opt-in desktop GUI")
	}
	rates := map[string][2][2]int{
		"24-25":    {{24, 1}, {25, 1}},
		"23976-25": {{24000, 1001}, {25, 1}},
		"23976-24": {{24000, 1001}, {24, 1}},
		"24-24":    {{24, 1}, {24, 1}},
	}
	pair, ok := rates[name]
	if !ok {
		t.Fatalf("unknown pair %q", name)
	}
	const seconds = 20
	dir := t.TempDir()
	var paths [2]string
	for i, r := range pair {
		if i == 1 && pair[1] == pair[0] {
			paths[1] = paths[0]
			break
		}
		frames := (seconds*r[0] + r[1]/2) / r[1] // same duration at each rate
		spec := testmedia.Spec{Width: 640, Height: 360, FPSNum: r[0], FPSDen: r[1], Frames: frames, AudioTracks: 1, VisualSync: true}
		p, err := testmedia.Generate(context.Background(), spec, dir)
		if err != nil {
			t.Fatal(err)
		}
		paths[i] = p
	}
	o := Options{Paths: paths, Measure: true, Visible: true, Duration: 8, RequireBudgetEvidence: true, Width: 1280, Height: 720, CanvasWidth: 1280, CanvasHeight: 720}
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
}
