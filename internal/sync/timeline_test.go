// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import "testing"

func TestPresentationIntervals(t *testing.T) {
	a, e := New([]float64{1, 1.04, 1.13}, 1.2)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		p  float64
		i  int
		ok bool
	}{{0, -1, false}, {1, 0, true}, {1.039, 0, true}, {1.04, 1, true}, {1.15, 2, true}, {1.2, 2, false}} {
		i, ok := a.At(c.p)
		if i != c.i || ok != c.ok {
			t.Fatalf("%v: %d %v", c, i, ok)
		}
	}
	if _, e = New([]float64{0, 0}, 1); e == nil {
		t.Fatal("duplicate PTS accepted")
	}
	if Gap(Frame{0, 1}, Frame{2, 3}) != 1 {
		t.Fatal("gap")
	}
}
