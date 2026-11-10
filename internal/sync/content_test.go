// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import (
	"math"
	"testing"
)

func TestMixedContentGrids(t *testing.T) {
	for _, a := range []float64{24000.0 / 1001, 24, 25} {
		for _, b := range []float64{24000.0 / 1001, 24, 25} {
			for _, offset := range []float64{0, .5, -.5} {
				var starts []float64
				for i := 0; i < 300; i++ {
					starts = append(starts, float64(i)/b)
				}
				frames, err := New(starts, 300/b)
				if err != nil {
					t.Fatal(err)
				}
				for _, indexed := range []bool{false, true} {
					s := Source{Offset: offset, End: 300 / b, FPS: b}
					if indexed {
						s.Frames = frames
					}
					var repair Repair
					for i := 0; i < 200; i++ {
						content := float64(i) / a
						target, covered := s.Target(content)
						matched, valid := s.Matches(content, target)
						if valid != covered || (covered && !matched) {
							t.Fatalf("a=%g b=%g offset=%g content=%g target=%g", a, b, offset, content, target)
						}
						if got := repair.UpdateMatch(content, matched, valid, false, false, false); got != RepairNone {
							t.Fatalf("healthy mixed grid repaired: %v", got)
						}
						if covered {
							if match, _ := s.Matches(content, target+1/b); match {
								t.Fatal("next frame accepted")
							}
							if match, _ := s.Matches(content, target-1/b); match {
								t.Fatal("previous frame accepted")
							}
						}
					}
				}
			}
		}
	}
}
func TestCoverageAndClamp(t *testing.T) {
	frames, _ := New([]float64{1, 1.04, 1.10}, 1.14)
	s := Source{Frames: frames, Offset: .5}
	for _, tc := range []struct {
		content, want float64
		ok            bool
	}{{0, 1, false}, {1.5, 1, true}, {1.61, 1.10, true}, {1.64, 1.10, false}, {99, 1.10, false}, {math.NaN(), 1, false}, {math.Inf(1), 1, false}} {
		got, ok := s.Target(tc.content)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("%+v got %g %v", tc, got, ok)
		}
	}
	for _, p := range []float64{math.NaN(), math.Inf(1)} {
		if _, valid := s.Matches(p, 1); valid {
			t.Fatal("nonfinite valid")
		}
	}
}
func TestRepairRetryBackoff(t *testing.T) {
	var r Repair
	holds := 0
	for i := 0; i < 1000; i++ {
		now := float64(i) / 100
		action := r.UpdateMatch(now, false, true, false, true, false)
		if action == RepairHold {
			holds++
			if holds == 2 && now < 2 {
				t.Fatal("no backoff")
			}
		}
	}
	if holds != 2 {
		t.Fatalf("attempts=%d", holds)
	}
}

func TestCFRBoundsWithoutIndex(t *testing.T) {
	s := Source{Start: 1, End: 2, FPS: 25, Offset: .5}
	for _, tc := range []struct {
		p, want float64
		ok      bool
	}{{0, 1, false}, {1.5, 1, true}, {2.5, 1.96, false}, {9, 1.96, false}, {math.NaN(), 1, false}} {
		got, ok := s.Target(tc.p)
		if math.Abs(got-tc.want) > 1e-8 || ok != tc.ok {
			t.Fatalf("%+v: %g %v", tc, got, ok)
		}
	}
	s.Start = 0
	if _, ok := s.Target(math.NaN()); ok {
		t.Fatal("NaN covered")
	}
}

// Millisecond container timestamps alternate around the nominal CFR grid.
// Normalize observed frame identities, while arbitrary seek/content requests
// retain strict half-open interval semantics.
func TestQuantizedCFRObservation(t *testing.T) {
	s := Source{FPS: 24000.0 / 1001, End: 30}
	for n := 0; n < 700; n++ {
		nominal := float64(n) / s.FPS
		observed := math.Round(nominal*1000) / 1000
		content := s.ObservedStart(observed)
		matched, valid := s.Matches(content, observed)
		if !matched || !valid {
			t.Fatalf("frame %d: %f -> %f", n, observed, content)
		}
		for _, adjacent := range []float64{observed - 1/s.FPS, observed + 1/s.FPS} {
			if matched, _ := s.Matches(content, adjacent); matched {
				t.Fatalf("adjacent frame accepted at %d", n)
			}
		}
	}
	target, _ := s.Target(.125)
	if target >= .125 {
		t.Fatal("arbitrary content request was rounded across a boundary")
	}
}
