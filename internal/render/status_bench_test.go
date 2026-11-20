// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"testing"
)

var benchmarkStatus string

func BenchmarkDisplayStatus(b *testing.B) {
	s := timeline.Source{FPS: 24, Start: 0, End: 60}
	b.ReportAllocs()
	for b.Loop() {
		benchmarkStatus = displayStatus("A", s, 12.5, 24, false, 1, true)
	}
}
