// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"strings"
	"testing"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func TestJumpTarget(t *testing.T) {
	for _, duration := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if p, ok := jumpTarget(0, duration); !ok || p != 0 {
			t.Fatal("home requires no duration")
		}
		for digit := 1; digit <= 9; digit++ {
			if _, ok := jumpTarget(digit, duration); ok {
				t.Fatal("accepted unavailable duration")
			}
		}
	}
	for digit := 1; digit <= 9; digit++ {
		if p, ok := jumpTarget(digit, 100); !ok || p != float64(digit*10) {
			t.Fatal(digit, p, ok)
		}
	}
}

func TestRepairTargetsFromQuantizedObservation(t *testing.T) {
	const fps = 24000.0 / 1001
	for _, indexed := range []bool{false, true} {
		for _, trim := range []int{0, 12} {
			sources := [2]timeline.Source{{FPS: fps, End: 10}, {FPS: fps, End: 10}}
			if indexed {
				for i := range sources {
					starts := make([]float64, 200)
					for n := range starts {
						starts[n] = math.Round(float64(n)/fps*1000) / 1000
						if i == 1 {
							starts[n] += .001
						}
					}
					sources[i].Frames, _ = timeline.New(starts, 10)
				}
			}
			alignment := &timeline.FrameAlignment{FPS: fps, Anchors: [2]float64{float64(trim) / fps, .001}}
			if err := alignment.Validate(sources); err != nil {
				t.Fatal(err)
			}
			// These actual paused observations are below their CFR starts.
			// Previously the raw reference seek landed one picture early,
			// while the normalized aligned follower landed on the right ID.
			for _, observed := range []float64{.792, .834, 2.711} {
				targets := repairTargets(sources, alignment, observed)
				landed := [2]float64{}
				for i := range sources {
					// Exercise the strict absolute-seek mapping used by command.
					landed[i], _ = sources[i].Target(targets[i] + sources[i].Offset)
				}
				if matched, valid := alignment.Matches(sources, landed[0], landed[1]); !matched || !valid {
					t.Fatalf("indexed=%t trim=%d observed=%g targets=%v landed=%v", indexed, trim, observed, targets, landed)
				}
				wantOrdinal := int(math.Round(observed * fps))
				if got := int(math.Round(landed[0] * fps)); got != wantOrdinal {
					t.Fatalf("reference moved from picture %d to %d", wantOrdinal, got)
				}
			}
		}
	}
}

func TestRepairTargetsPreserveTimestampPolicy(t *testing.T) {
	sources := [2]timeline.Source{{FPS: 24, End: 10, Offset: .5}, {FPS: 25, End: 10, Offset: .25}}
	targets := repairTargets(sources, nil, .083)
	if math.Abs(targets[0]-2.0/24) > 1e-9 || math.Abs(targets[1]-.32) > 1e-9 {
		t.Fatalf("mixed-rate offset mapping: %v", targets)
	}
	// User requests remain strictly contained; only observed repair origins snap.
	if target, _ := sources[0].Target(.083 + sources[0].Offset); target != 1.0/24 {
		t.Fatalf("arbitrary seek was rounded: %g", target)
	}
}

func TestModifierDispatch(t *testing.T) {
	for _, key := range []int{44, 46, 262, 263, 32, 48, 70} {
		for shift := 0; shift < 2; shift++ {
			got, side := decodeInput(key | shift<<16)
			if got != key || side != shift {
				t.Fatalf("event %d shift %d: %d/%d", key, shift, got, side)
			}
		}
	}
	for _, raw := range []int{60, 62} {
		key, _ := decodeInput(raw)
		if key == 44 || key == 46 {
			t.Fatal("raw ASCII aliased GLFW key")
		}
	}
}

func TestRateStatus(t *testing.T) {
	if displayRate(1, false) != " RATE ?" || displayRate(math.NaN(), true) != " RATE ?" {
		t.Fatal("unknown rate hidden")
	}
	if displayRate(1, true) != " RATE 1.00000x" || displayRate((24000.0/1001)/25, true) != " RATE 0.95904x" {
		t.Fatal("rate precision")
	}
}

func TestChapterTarget(t *testing.T) {
	starts := []float64{120, 0, 60, math.NaN()}
	for _, c := range []struct {
		pos  float64
		next bool
		want float64
		ok   bool
	}{
		{0, true, 60, true},
		{30, true, 60, true},
		{59.9, true, 120, true}, // landed one picture early on chapter 2
		{60, true, 120, true},
		{130, true, 0, false},   // no chapter after the last
		{90, false, 60, true},   // more than 5 s in: back to this chapter's start
		{62, false, 0, true},    // within 5 s: previous chapter
		{59.95, false, 0, true}, // early landing counts as chapter 2
		{3, false, 0, true},
		{124, false, 60, true},
		{math.NaN(), true, 0, false},
	} {
		got, ok := chapterTarget(starts, c.pos, c.next)
		if got != c.want || ok != c.ok {
			t.Errorf("pos=%g next=%t: got %g,%t want %g,%t", c.pos, c.next, got, ok, c.want, c.ok)
		}
	}
	if _, ok := chapterTarget(nil, 10, true); ok {
		t.Error("accepted missing chapters")
	}
	if got, ok := chapterTarget([]float64{10, 20}, 5, false); !ok || got != 0 {
		t.Errorf("before first chapter: got %g,%t", got, ok)
	}
}

func TestBurstLength(t *testing.T) {
	for _, c := range []struct{ want, frames, index, got int }{
		{48, 1680, 300, 48},
		{48, 72, 30, 41}, // 3 s fixture after the post-index seeks
		{48, 72, 71, 0},  // parked on the last picture
		{48, 36, 71, 0},  // index past a shorter follower
	} {
		if got := burstLength(c.want, c.frames, c.index); got != c.got {
			t.Errorf("%+v: got %d", c, got)
		}
	}
}

func TestStepLanding(t *testing.T) {
	for _, c := range []struct{ id, delta, origin, frames, want int }{
		{48, 1, 0, 1680, 49},
		{48, -1, 0, 1680, 47},
		{35, 1, 0, 36, 35}, // short follower parked on its last picture
		{12, -1, 12, 100, 12},
		{40, 1, 12, 100, 41},
	} {
		if got := stepLanding(c.id, c.delta, c.origin, c.frames); got != c.want {
			t.Errorf("%+v: got %d", c, got)
		}
	}
}

func TestHelpKeys(t *testing.T) {
	// Keys already handled by dispatchControl or the native callback.
	bound := map[int]string{
		32: "space", 44: "comma", 46: "period", 68: "D", 70: "F", 81: "Q", 256: "Escape",
		262: "right", 263: "left", 266: "PgUp", 267: "PgDn",
	}
	for k := 48; k <= 57; k++ {
		bound[k] = "digit"
	}
	for _, k := range []int{keyHelpH, keyHelpSlash} {
		if name, taken := bound[k]; taken {
			t.Fatalf("help key %d collides with %s", k, name)
		}
		if !isHelpKey(k) {
			t.Fatalf("key %d is not a help key", k)
		}
	}
	for k := range bound {
		if isHelpKey(k) {
			t.Fatalf("key %d must not show help", k)
		}
	}
	// Shift rides in the queue bit; the decoded key is still the base key.
	if key, side := decodeInput(keyHelpSlash | 0x10000); !isHelpKey(key) || side != 1 {
		t.Fatalf("shifted slash decoded to key=%d side=%d", key, side)
	}
}

func TestHelpText(t *testing.T) {
	text := helpText()
	if !strings.Contains(text, glossaryPath) {
		t.Fatal("help does not point to the glossary")
	}
	for _, want := range []string{"Space", "PgUp / PgDn", "H or ?", "Q or Esc", "fullscreen", "mpv options"} {
		if !strings.Contains(text, want) {
			t.Fatalf("help is missing %q", want)
		}
	}
}
