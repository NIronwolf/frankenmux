// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui

package render

import (
	"testing"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestOverlayFrameDeltaWithCoarseClock(t *testing.T) {
	ticks := []float64{1, 1, 1.015625, 1.015625, 1, 1.015625}
	for i := 1; i < len(ticks); i++ {
		got := overlayFrameDelta(ticks[i], ticks[i-1])
		if got <= 0 {
			t.Fatalf("frame %d: delta %g must be positive", i, got)
		}
		if ticks[i] > ticks[i-1] && got != 0.015625 {
			t.Fatalf("frame %d: delta %g, want 0.015625", i, got)
		}
	}
}

func TestReleaseOverlayKeysOnViewportRetirement(t *testing.T) {
	imgui.CreateContext()
	defer imgui.DestroyContext()
	io := imgui.CurrentIO()

	platform.keyOwners = map[imgui.Key]uintptr{
		imgui.KeyF4: 2, imgui.KeyLeftAlt: 2, imgui.KeyRightCtrl: 1,
	}
	defer func() { platform.keyOwners = nil }()
	for key := range platform.keyOwners {
		io.AddKeyEvent(key, true)
	}
	io.AddKeyEvent(imgui.ModAlt, true)
	io.AddKeyEvent(imgui.ModCtrl, true)
	imgui.InternalUpdateInputEvents(false)

	if !imgui.IsKeyDown(imgui.KeyF4) || !imgui.IsKeyDown(imgui.ModAlt) || !imgui.IsKeyDown(imgui.ModCtrl) {
		t.Fatal("expected held keys and modifiers before retirement")
	}
	releaseOverlayKeys(io, 2)
	imgui.InternalUpdateInputEvents(false)

	if imgui.IsKeyDown(imgui.KeyF4) || imgui.IsKeyDown(imgui.KeyLeftAlt) || imgui.IsKeyDown(imgui.ModAlt) {
		t.Fatal("retired viewport left a key or modifier held")
	}
	if !imgui.IsKeyDown(imgui.KeyRightCtrl) || !imgui.IsKeyDown(imgui.ModCtrl) {
		t.Fatal("retiring a viewport released a key owned by another window")
	}
}
