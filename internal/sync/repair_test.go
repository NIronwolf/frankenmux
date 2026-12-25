// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import "testing"

func TestRepairTransaction(t *testing.T) {
	var r Repair
	check := func(now float64, busy, settled bool, want RepairAction) {
		t.Helper()
		if got := r.Update(now, 1, .75, 1.0/24, busy, settled, false); got != want {
			t.Fatalf("at %g: %v want %v", now, got, want)
		}
	}
	check(0, false, false, RepairNone)
	check(.051, false, false, RepairHold)
	check(.0515, false, false, RepairNone)
	check(.06, false, false, RepairSeek)
	check(.11, true, false, RepairNone)
	check(.13, false, false, RepairNone) // command reply is not settlement
	check(.15, false, true, RepairRelease)
	for i := 16; i < 215; i++ {
		check(float64(i)/100, false, false, RepairNone)
	}
}

func TestRepairTimeoutAndNoOscillation(t *testing.T) {
	var r Repair
	r.Update(0, 1, .75, 1.0/24, false, false, false)
	r.Update(.06, 1, .75, 1.0/24, false, false, false)
	if r.Update(.11, 1, .75, 1.0/24, false, false, false) != RepairSeek {
		t.Fatal("seek")
	}
	if r.Update(3, 1, 1.25, 1.0/24, true, false, false) != RepairNone {
		t.Fatal("a slow seek was not waited for")
	}
	if r.Update(3.12, 1, 1.25, 1.0/24, true, false, false) != RepairRelease {
		t.Fatal("deadline")
	}
	for i := 313; i < 512; i++ {
		// Alternating lag and lead cannot cause repeated seeks in cooldown.
		if r.Update(float64(i)/100, 1, 1+float64(1-2*(i%2))*.25, 1.0/24, false, false, false) != RepairNone {
			t.Fatal("oscillation")
		}
	}
}

func TestRepairUserSeekAndTransient(t *testing.T) {
	var r Repair
	r.Update(0, 1, .75, 1.0/24, false, false, false)
	if r.Update(.02, 1, 1, 1.0/24, false, false, false) != RepairNone {
		t.Fatal("transient")
	}
	for i := 0; i < 100; i++ {
		if r.Update(float64(i), 1, .75, 1.0/24, false, false, true) != RepairNone {
			t.Fatal("fought user")
		}
	}
	r.Update(100, 1, .75, 1.0/24, false, false, false)
	r.Update(100.06, 1, .75, 1.0/24, false, false, false)
	if r.Update(100.07, 1, .75, 1.0/24, false, false, true) != RepairNone {
		t.Fatal("cancel")
	}
	if r.Update(100.08, 1, 1, 1.0/24, false, true, false) != RepairNone {
		t.Fatal("stale completion")
	}
}

func TestRepairCapsUnresolvedEpisode(t *testing.T) {
	var r Repair
	seeks := 0
	for i := 0; i < 1000; i++ {
		if r.Update(float64(i)/100, 1, .75, 1.0/24, false, true, false) == RepairSeek {
			seeks++
		}
	}
	if seeks != 2 {
		t.Fatalf("unresolved episode issued %d seeks", seeks)
	}
	r.Update(11, 1, 1, 1.0/24, false, false, false)
	r.Update(11.6, 1, 1, 1.0/24, false, false, false)
	r.Update(12, 1, .75, 1.0/24, false, false, false)
	if r.Update(12.06, 1, .75, 1.0/24, false, false, false) != RepairHold {
		t.Fatal("new episode not enabled after stable match")
	}
}

// A pair that is held back would stay frozen: it is tried again for as long as it takes.
func TestRepairGoesOnWhileHidden(t *testing.T) {
	r := Repair{Hidden: true}
	seeks := 0
	for i := 0; i < 3000; i++ {
		if r.Update(float64(i)/100, 1, .75, 1.0/24, false, true, false) == RepairSeek {
			seeks++
		}
	}
	if seeks < 12 || seeks > 15 {
		t.Fatalf("%d seeks in 30 seconds", seeks)
	}
}

func TestRepairBusyAndUnknownSamples(t *testing.T) {
	var r Repair
	for i := 0; i < 100; i++ {
		if r.Update(float64(i), 1, .75, 1.0/24, true, false, false) != RepairNone {
			t.Fatal("fought seek")
		}
	}
	if r.Update(101, 1, .75, 0, false, false, false) != RepairNone {
		t.Fatal("unknown rate")
	}
	if r.Update(102, 1, .75, 1.0/24, false, false, false) != RepairNone {
		t.Fatal("did not filter fresh mismatch")
	}
}
