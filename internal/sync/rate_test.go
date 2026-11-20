// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

// grid returns n packet starts at fps, rounded to milliseconds as a Matroska mux does.
func grid(n int, fps, origin float64) Timeline {
	starts := make([]float64, n)
	for i := range starts {
		starts[i] = math.Round((origin+float64(i)/fps)*1000) / 1000
	}
	t, err := New(starts, starts[n-1]+1/fps)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDetectRateStandard(t *testing.T) {
	for _, r := range StandardRates {
		// Short clips are the hard case: 2 s is 48 pictures, where 24 and 24000/1001
		// are still 4 ms apart.
		for _, n := range []int{48, 720, 20000} {
			got, constant := DetectRate(grid(n, r, 1.5))
			if !constant || got != r {
				t.Errorf("rate %.6f n=%d: got %.6f constant=%t", r, n, got, constant)
			}
		}
	}
}

func TestDetectRateNonstandardConstant(t *testing.T) {
	got, constant := DetectRate(grid(900, 15, 0))
	if !constant || math.Abs(got-15) > 1e-3 {
		t.Fatalf("15 fps: got %.6f constant=%t", got, constant)
	}
}

func TestDetectRateRejectsVariableGrid(t *testing.T) {
	// A 24 fps timeline with a hole of two pictures in the middle (an edit).
	starts := make([]float64, 0, 200)
	for i := 0; i < 200; i++ {
		p := float64(i) / 24
		if i >= 100 {
			p += 2.0 / 24
		}
		starts = append(starts, p)
	}
	tl, err := New(starts, starts[len(starts)-1]+1.0/24)
	if err != nil {
		t.Fatal(err)
	}
	got, constant := DetectRate(tl)
	if constant {
		t.Fatalf("edited grid reported constant at %.6f", got)
	}
	if got < 23 || got > 24 {
		t.Fatalf("mean rate should still be near 24 for the message, got %.6f", got)
	}
}

func TestDetectRateTooShort(t *testing.T) {
	if got, constant := DetectRate(nil); got != 0 || constant {
		t.Fatal("empty timeline has a rate")
	}
	one, _ := New([]float64{0}, 1)
	if got, constant := DetectRate(one); got != 0 || constant {
		t.Fatal("single picture has a rate")
	}
}

func TestSnapRate(t *testing.T) {
	for _, c := range []struct{ in, want float64 }{
		{23.976, 24000. / 1001}, {23.976023976, 24000. / 1001}, {24, 24}, {25, 25},
		{29.97, 30000. / 1001}, {59.94, 60000. / 1001}, {23.5, 23.5}, {0, 0},
	} {
		if got := SnapRate(c.in); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("SnapRate(%v) = %v, want %v", c.in, got, c.want)
		}
	}
	// The two cinema rates must stay apart.
	if SnapRate(24) == SnapRate(24000./1001) {
		t.Fatal("24 and 23.976 merged")
	}
}

func TestNextRateCycles(t *testing.T) {
	seen := map[float64]bool{}
	cur := 0.0
	for i := 0; i <= len(StandardRates); i++ {
		cur = NextRate(cur)
		if i < len(StandardRates) {
			if cur != StandardRates[i] || seen[cur] {
				t.Fatalf("step %d: got %v", i, cur)
			}
			seen[cur] = true
		}
	}
	if cur != 0 {
		t.Fatalf("cycle did not return to the index rate: %v", cur)
	}
	if NextRate(23.5) != 0 {
		t.Fatal("custom rate should step back to the index rate")
	}
}
