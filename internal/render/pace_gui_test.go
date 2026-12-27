// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The pace of the film with a UHD file beside one of 1920x1080, with the mouse at rest and while it
// moves over the film and the controls. It logs how many pictures were late. Visible window, about
// a minute and a half.
//
//	FRANKENMUX_GUI_SYNC=all go test -tags 'mpvgl imgui' ./internal/render -run TestPaceWithMouse -v -count=1
func TestPaceWithMouse(t *testing.T) {
	if !guiSyncAll() {
		t.Skip("requires FRANKENMUX_GUI_SYNC=all on a desktop GUI")
	}
	clip := func(size string) string {
		return guiFixture(t, "pace-"+size, func(dir string) (string, error) {
			out := filepath.Join(dir, "pace-"+size+".mkv")
			b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=size="+size+":rate=24", "-t", "60", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "48", out).CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("%w: %s", err, b)
			}
			return out, nil
		})
	}
	holdInject = true
	r := &panelRun{t: t, done: make(chan error, 1)}
	statusHook = r.status.add
	defer func() { holdInject, statusHook, ownerTick = false, nil, nil }()
	go func() {
		r.done <- Run(Options{Paths: [2]string{clip("3840x2160"), clip("1920x1080")}, Duration: 200, HWDec: "auto", VSync: guiVSync()})
	}()
	r.until("the picture", func() bool { return r.status.last() != "" })
	onMain(maximizeMain)
	time.Sleep(3 * time.Second)
	var at []time.Time
	last := currentRenderer.panels[0].front_revision
	currentRenderer.call(func() {
		ownerTick = func() {
			if now := currentRenderer.panels[0].front_revision; now != last {
				last, at = now, append(at, time.Now())
			}
		}
	})
	for round := range 4 {
		moving := round%2 == 1
		injectKey(48, 1, 0)
		time.Sleep(1500 * time.Millisecond)
		currentRenderer.call(func() { at = nil })
		w, h, _, _ := windowState()
		for i, end := 0, time.Now().Add(12*time.Second); time.Now().Before(end); i++ {
			if moving {
				sin, cos := math.Sincos(float64(i) * .02)
				injectMove(float64(w)/2*(1+.9*cos), float64(h)/2*(1+.95*sin))
			}
			time.Sleep(4 * time.Millisecond)
		}
		var gaps []float64
		currentRenderer.call(func() {
			for i := 1; i < len(at); i++ {
				gaps = append(gaps, at[i].Sub(at[i-1]).Seconds()*1000)
			}
		})
		if len(gaps) < 200 {
			t.Fatalf("round %d: only %d pictures", round, len(gaps))
		}
		late := 0
		for _, g := range gaps {
			if g > 1.5*1000/24 {
				late++
			}
		}
		slices.Sort(gaps)
		t.Logf("window %dx%d, mouse moving %-5t pictures=%d of 288, gaps ms p50=%.1f p99=%.1f max=%.1f, late=%d", w, h, moving, len(gaps)+1, gaps[len(gaps)/2], gaps[len(gaps)*99/100], gaps[len(gaps)-1], late)
	}
	r.quit()
}
