// SPDX-License-Identifier: GPL-3.0-or-later

package sync

// PlaybackHealth latches a warning after two consecutive unhealthy observation
// windows. The caller supplies windows of at least two seconds and resets on
// pause/seek. Low presentation throughput matters even with frame dropping off.
type PlaybackHealth struct {
	bad     int
	Warning bool
}

func (h *PlaybackHealth) Observe(presentedA, presentedB int, expected float64, drops int) bool {
	if expected <= 0 {
		return h.Warning
	}
	if drops >= 2 || float64(presentedA) < expected*.8 || float64(presentedB) < expected*.8 {
		h.bad++
	} else {
		h.bad = 0
	}
	if h.bad >= 2 {
		h.Warning = true
	}
	return h.Warning
}
