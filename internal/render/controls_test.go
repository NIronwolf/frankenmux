// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"math"
	"slices"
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
	if got := displayRate(25, false, 1, false); got != " 25.000 FPS PLAYING ?" {
		t.Fatalf("unknown rate hidden: %q", got)
	}
	if got := displayRate(math.NaN(), false, math.NaN(), true); got != " ? FPS PLAYING ?" {
		t.Fatalf("unknown rate hidden: %q", got)
	}
	if got := displayRate(0, false, 1, true); got != " ? FPS PLAYING 1.000x" {
		t.Fatalf("unknown native rate guessed: %q", got)
	}
	if got := displayRate(24000.0/1001, false, 1, true); got != " 23.976 FPS PLAYING 1.000x (= 23.976)" {
		t.Fatalf("A readout: %q", got)
	}
	if got := displayRate(25, false, (24000.0/1001)/25, true); got != " 25.000 FPS PLAYING 0.959x (= 23.976)" {
		t.Fatalf("B readout: %q", got)
	}
	// Packets not at one constant rate: the figure is an average and says so.
	if got := displayRate(24.7, true, 1, true); got != " 24.700 MEAN FPS PLAYING 1.000x (= 24.700)" {
		t.Fatalf("mean readout: %q", got)
	}
	if got := displayRate(0, true, 1, true); got != " ? FPS PLAYING 1.000x" {
		t.Fatalf("unknown mean labelled: %q", got)
	}
	// The issue's example form, in the window title.
	if got := titleRate("B", 25, false, (24000.0/1001)/25, true); got != "B 25.000 fps · playing 0.959x (= 23.976)" {
		t.Fatalf("title readout: %q", got)
	}
	if got := titleRate("B", 24.7, true, 1, true); got != "B 24.700 mean fps · playing 1.000x (= 24.700)" {
		t.Fatalf("title mean readout: %q", got)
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
		32: "space", 44: "comma", 46: "period", 81: "Q", 256: "Escape",
		262: "right", 263: "left", 266: "PgUp", 267: "PgDn",
		keySetAnchor: "Enter", keyManualSync: "Y", keyMute: "M", keyLater: "H", keyFullscreen: "F11", keyTakeBack: "Ctrl+Z", keyDoAgain: "Ctrl+Y", keyPickBest: "P",
	}
	for k := 48; k <= 57; k++ {
		bound[k] = "digit"
	}
	for _, k := range []int{keyHelp} {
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
	if key, side := decodeInput(keyHelp | 0x10000); !isHelpKey(key) || side != 1 {
		t.Fatalf("shifted slash decoded to key=%d side=%d", key, side)
	}
}

func TestHelpText(t *testing.T) {
	for first, text := range map[string]string{
		"Picture panel": helpText(false, false, false), "Sound panel": helpText(false, true, false), "Subtitles panel": helpText(false, false, true), "Manual sync": helpText(true, false, false),
	} {
		if !strings.Contains(text, glossaryPath) {
			t.Fatal("help does not point to the glossary")
		}
		for _, want := range []string{"Space", "PgUp / PgDn", "  ? ", "Q ", "  F11 ", "Alt+1 / Alt+2 / Alt+3", "Alt+4", "Enter", "  M ", "  L ", "  Y ", "Shift+Y", "  Tab ", "  F / H ", "Shift+G", "  T ", "Ctrl+Z", "Ctrl+Y", "Ctrl+B", "  P "} {
			if !strings.Contains(text, want) {
				t.Fatalf("help is missing %q", want)
			}
		}
		if lines := strings.Split(text, "\n"); lines[1] != first {
			t.Errorf("the keys begin with %q, want those in use: %q", lines[1], first)
		}
		for _, s := range []string{"Picture panel\n", "Sound panel\n", "Manual sync\n", "Everywhere\n"} {
			if strings.Count(text, s) != 1 {
				t.Errorf("%q is there %d times", s, strings.Count(text, s))
			}
		}
	}
}

func TestPresentRefreshPolicy(t *testing.T) {
	for _, c := range []struct {
		name                      string
		snap, owner               int
		labelled, allowed         bool
		wantRefresh, wantProceeds bool
	}{
		{"same serial, labelled", 5, 5, true, true, false, true},
		{"same serial, unlabelled", 5, 5, false, true, false, true},
		{"same serial, Linux", 5, 5, true, false, false, true},
		{"newer serial, labelled, Windows", 5, 6, true, true, true, true},
		{"newer serial, unlabelled, Windows", 5, 6, false, true, false, false},
		{"newer serial, labelled, Linux strict skip", 5, 6, true, false, false, false},
		{"newer serial, unlabelled, Linux strict skip", 5, 6, false, false, false, false},
	} {
		r, ok := presentRefresh(c.snap, c.owner, c.labelled, c.allowed)
		if r != c.wantRefresh || ok != c.wantProceeds {
			t.Errorf("%s: got refresh=%t ok=%t, want %t %t", c.name, r, ok, c.wantRefresh, c.wantProceeds)
		}
	}
}

// The blocking interleaving: the control side snapshots serial N, the render
// ticker draws N+1, then present runs. The label must come from the cursor for
// N+1; when the cursor cannot resolve it, nothing newer may be published.
func TestPresentRefreshInterleaving(t *testing.T) {
	starts := make([]float64, 24)
	for i := range starts {
		starts[i] = float64(i) / 24
	}
	frames, err := timeline.New(starts, 1)
	if err != nil {
		t.Fatal(err)
	}
	src := timeline.Source{Frames: frames, FPS: 24, End: 1}
	labelled := func(c timeline.Cursor, serial, drops int) bool {
		_, ok := c.AtSource(src, serial, drops)
		return ok
	}
	anchor := timeline.Landing(0, 10, 0) // paused landing on frame 0 at serial 10
	const snapshot, drawn = 12, 13       // pump saw serial 12; the ticker then drew 13

	// Valid anchor: the refresh is allowed and the PTS is that of serial 13.
	if refresh, ok := presentRefresh(snapshot, drawn, labelled(anchor, drawn, 0), true); !refresh || !ok {
		t.Fatal("valid cursor must allow the re-snapshot")
	}
	if got, _ := anchor.AtSource(src, drawn, 0); got != starts[3] {
		t.Fatalf("serial %d labelled %v, want frame 3 at %v", drawn, got, starts[3])
	}
	// Dropped frames shift the label but keep it resolvable.
	if got, _ := anchor.AtSource(src, drawn, 2); got != starts[5] {
		t.Fatalf("drops not counted: %v", got)
	}

	// Fallback cases: the cursor cannot resolve serial 13, so the present is withheld
	// instead of labelling serial 13 with the PTS of an earlier time-pos event.
	for name, c := range map[string]struct {
		cursor timeline.Cursor
		serial int
	}{
		"invalid anchor":            {timeline.Landing(math.NaN(), 10, 0), drawn},
		"anchor outside timeline":   {timeline.Landing(5, 10, 0), drawn},
		"serial beyond the last":    {anchor, 10 + 24},
		"serial before the anchor":  {timeline.Landing(0, 10, 0), 9},
		"zero cursor (no landing)":  {timeline.Cursor{}, drawn},
		"anchor beyond packet data": {timeline.Landing(1.5, 10, 0), drawn},
	} {
		if refresh, ok := presentRefresh(snapshot, c.serial, labelled(c.cursor, c.serial, 0), true); refresh || ok {
			t.Errorf("%s: refresh=%t ok=%t, want withheld", name, refresh, ok)
		}
	}
}

func TestInputBacklogKeepsOrder(t *testing.T) {
	var b inputBacklog
	live := []int{99, 98}
	read := func() int {
		v := live[0]
		live = live[1:]
		return v
	}
	if b.next(read) != 99 {
		t.Fatal("empty backlog must read live input")
	}
	b.push(32)
	b.push(46 | 0x10000)
	b.push(keyQuit)
	for _, want := range []int{32, 46 | 0x10000, keyQuit} {
		if got := b.next(read); got != want {
			t.Fatalf("backlog order: got %d want %d", got, want)
		}
	}
	if len(live) != 1 {
		t.Fatal("backlog consumed live input")
	}
	if got := b.next(read); got != 98 {
		t.Fatal("live input after backlog drained")
	}
	if key, side := decodeInput(46 | 0x10000); key != 46 || side != 1 {
		t.Fatal("decode")
	}
}

// Only controls that never touch a core's picture may jump the backlog during a
// pause transaction; every frame-affecting key must keep its order.
func TestUIKeysOnlyCommuteWithPause(t *testing.T) {
	for _, key := range []int{keyInfo, keyFullscreen, keyHelp, keyMute, keyQuieter, keyLouder, keySizeHalf, keySizeFull, keySizeDouble, keySizeFit, keyPanel, keyPullPanel, keyPutPanel} {
		if !isUIKey(key) {
			t.Errorf("key %d should run immediately", key)
		}
	}
	for _, key := range []int{0, 32, 44, 46, 48, 57, 262, 263, 266, 267, keyQuit, keyEscape, keyNextRelease, keyPrevRelease, keySwapSides, keyKeep, keyPutRelease, keyTab, keyEarlier, keyLater, keyFlip, keyManualSync, keyPutTrack} {
		if isUIKey(key) {
			t.Errorf("key %d is frame-affecting or quit and must not jump the backlog", key)
		}
	}
}

// The sync keys must not share a code with each other or with any other bound key,
// and none may be a UI key (they change what the pair shows, so they must wait in
// the backlog behind a pause transaction).
func TestSyncKeys(t *testing.T) {
	taken := map[int]string{
		32: "space", 44: "comma", 46: "period", 47: "slash", 81: "Q", 256: "Escape",
		262: "right", 263: "left", 266: "PgUp", 267: "PgDn",
		65: "A", 68: "D", 74: "J", 76: "L", 83: "S", 75: "K",
	}
	for k := 48; k <= 57; k++ {
		taken[k] = "digit"
	}
	for k, name := range map[int]string{keySetAnchor: "Enter", keyManualSync: "Y", keySyncMode: "old modes", keyRateChoice: "old rates", keyUndo: "Backspace", keyNextRelease: "Down", keyPrevRelease: "Up", keySwapSides: "X", keyKeep: "G", keyPanel: "C", keyTab: "Tab", keyEarlier: "F", keyLater: "H", keyFlip: "T", keyMute: "M", keyInfo: "I", keyQuieter: "-", keyLouder: "=", keyFullscreen: "F11", keyEarlierFine: "Alt+F", keyLaterFine: "Alt+H", keyMark: "Del"} {
		if other, clash := taken[k]; clash {
			t.Fatalf("sync key %s (%d) collides with %s", name, k, other)
		}
		if isSyncKey(k) != slices.Contains([]int{keySetAnchor, keyManualSync, keySyncMode, keyRateChoice}, k) || isUIKey(k) != (k == keyPanel || k == keyInfo || k == keyFullscreen || isSoundLevelKey(k)) || isHelpKey(k) {
			t.Fatalf("sync key %s misclassified", name)
		}
		taken[k] = name
	}
	if key, side := decodeInput(keyRateChoice | 0x10000); key != keyRateChoice || side != 1 {
		t.Fatalf("Shift+R decoded to key=%d side=%d", key, side)
	}
	for k := range taken {
		if isSyncKey(k) && k != keySetAnchor && k != keyManualSync && k != keySyncMode && k != keyRateChoice {
			t.Fatalf("key %d is not a sync key", k)
		}
	}
}

func TestWindowSize(t *testing.T) {
	const strip = 76
	// A window with a strip and controls below the film and a panel beside it, of at most a third.
	space := func(strip, row, panel int) roomFor {
		return func(w, h int, over bool) (int, int) {
			if !over {
				h -= row
			}
			return w - min(panel, w/3), h - strip
		}
	}
	hd := [2]int{1920, 1080}
	for _, c := range []struct {
		name    string
		natural [2]int
		scale   float64
		room    [2]int
		panel   int
		want    [2]int
	}{
		{"100%", hd, 1, [2]int{3840, 2000}, 0, [2]int{1920, 1080 + strip}},
		{"50%", hd, .5, [2]int{3840, 2000}, 0, [2]int{960, 540 + strip}},
		{"exactly fits", hd, 1, [2]int{1920, 1080 + strip}, 0, [2]int{1920, 1080 + strip}},
		{"200% limited by height", hd, 2, [2]int{3840, 1156}, 0, [2]int{1920, 1080 + strip}},
		{"UHD on a full HD display", [2]int{3840, 2160}, 1, [2]int{1920, 1016}, 0, [2]int{1671, 940 + strip}},
		{"wide film limited by width", [2]int{3840, 1600}, 1, [2]int{1920, 1016}, 0, [2]int{1920, 800 + strip}},
		{"largest that fits enlarges", [2]int{640, 360}, 0, [2]int{1920, 1156}, 0, [2]int{1920, 1080 + strip}},
		{"the panel beside it", hd, 1, [2]int{3840, 2000}, 300, [2]int{2220, 1080 + strip}},
		{"a small picture keeps two thirds", [2]int{427, 240}, 1, [2]int{3840, 2000}, 300, [2]int{640, 240 + strip}},
		{"what the panel leaves", hd, 1, [2]int{1920, 2000}, 300, [2]int{1920, 911 + strip}},
	} {
		if got, over := windowSize(c.natural, c.scale, c.room, space(strip, 0, c.panel)); got != c.want || over {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
	const row, panel = 30, 300
	uhd, room := [2]int{3840, 2160}, [2]int{7680, 2160}
	for _, c := range []struct {
		name    string
		natural [2]int
		scale   float64
		room    [2]int
		want    [2]int
		over    bool
	}{
		{"as high as the display", uhd, 1, room, [2]int{4140, 2160}, true},
		{"as large as fits", uhd, 0, room, [2]int{4140, 2160}, true},
		{"room for the row", uhd, .5, room, [2]int{2220, 1110}, false},
		{"too large with and without it", uhd, 1, [2]int{7680, 1080}, [2]int{2220, 1080}, true},
		{"limited by the width", hd, 0, [2]int{1920, 2000}, [2]int{1920, 911 + row}, false},
	} {
		if got, over := windowSize(c.natural, c.scale, c.room, space(0, row, panel)); got != c.want || over != c.over {
			t.Errorf("%s: got %v, over %t, want %v, %t", c.name, got, over, c.want, c.over)
		}
	}
}

func TestSharedCanvas(t *testing.T) {
	for _, c := range []struct {
		name       string
		a, b, want [2]int
	}{
		{"the same shape", [2]int{1920, 1080}, [2]int{3840, 2160}, [2]int{3840, 2160}},
		{"without its bars beside the one with them", [2]int{1920, 800}, [2]int{1920, 1080}, [2]int{1920, 1080}},
		{"a larger file without the bars", [2]int{3840, 1600}, [2]int{1920, 1080}, [2]int{3840, 2160}},
		{"4:3 beside 16:9", [2]int{1440, 1080}, [2]int{1920, 1080}, [2]int{1920, 1080}},
		{"4:3 beside scope", [2]int{1440, 1080}, [2]int{1920, 800}, [2]int{1920, 1440}},
		{"one unknown", [2]int{}, [2]int{1280, 720}, [2]int{1280, 720}},
	} {
		if got, back := sharedCanvas([2][2]int{c.a, c.b}), sharedCanvas([2][2]int{c.b, c.a}); got != c.want || back != c.want {
			t.Errorf("%s: got %v and %v, want %v", c.name, got, back, c.want)
		}
	}
}

func TestNaturalSize(t *testing.T) {
	for _, c := range []struct{ a, canvas, want [2]int }{
		{[2]int{1920, 1080}, [2]int{1920, 1080}, [2]int{1920, 1080}},
		{[2]int{1920, 1080}, [2]int{3840, 2160}, [2]int{1920, 1080}}, // B is larger: it is scaled to A.
		{[2]int{1920, 800}, [2]int{3840, 2160}, [2]int{1920, 1080}},  // A lies in B's taller frame.
		{[2]int{1024, 576}, [2]int{1920, 800}, [2]int{1382, 576}},
		{[2]int{4096, 2160}, [2]int{3840, 2025}, [2]int{4096, 2160}}, // The canvas is limited, 100% is not.
		{[2]int{0, 0}, [2]int{1280, 720}, [2]int{1280, 720}},         // Unknown.
	} {
		if got := naturalSize(c.a, c.canvas); got != c.want {
			t.Errorf("A %v in %v: got %v, want %v", c.a, c.canvas, got, c.want)
		}
	}
}
