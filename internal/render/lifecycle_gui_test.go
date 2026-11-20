// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Hidden window (Visible is unset, so a Measure run is hidden): this exercises
// initialization failure cleanup and repeated startup, not presentation.
func TestOwnerLifecycle(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_LIFECYCLE") != "1" {
		t.Skip("requires desktop")
	}
	path, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 320, Height: 180, FPSNum: 24, FPSDen: 1, Frames: 48, VisualSync: true}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Paths: [2]string{path, path}, Measure: true, Width: 640, Height: 360, CanvasWidth: 320, CanvasHeight: 180}
	for _, stage := range []string{"initialized-0", "initialized-1", "render-0", "render-1", "load-requested"} {
		ownerFailure = stage
		e := run(o, true)
		ownerFailure = ""
		if e == nil || !strings.Contains(e.Error(), "injected "+stage) {
			t.Fatalf("%s: %v", stage, e)
		}
	}
	partial := o
	partial.CanvasWidth = 0
	if e := run(partial, true); e == nil {
		t.Fatal("incomplete framebuffer accepted")
	}
	bad := o
	bad.Paths[1] = filepath.Join(t.TempDir(), "missing.mkv")
	if e := run(bad, true); e == nil {
		t.Fatal("missing input accepted")
	}
	// Healthy repeated initialization after partial failure exercises both cleanup
	// and context detachment; the identity assertions are unchanged.
	for n := 0; n < 3; n++ {
		if e := run(o, true); e != nil {
			t.Fatal(e)
		}
	}
}
