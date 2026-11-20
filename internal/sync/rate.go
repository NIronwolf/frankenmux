// SPDX-License-Identifier: GPL-3.0-or-later
package sync

import "math"

// StandardRates are the picture rates a packet grid is matched against, with the
// NTSC-family rates exact (24000/1001, not 23.976). Order is the order the app
// offers them for a manual rate override.
var StandardRates = []float64{24000. / 1001, 24, 25, 30000. / 1001, 30, 50, 60000. / 1001, 60}

// gridTolerance is the largest deviation of a packet start from a constant-rate
// grid that still counts as that rate: millisecond mux quantization, as in
// FrameAlignment.Validate.
const gridTolerance = .0011

// gridDeviation is the largest distance between a packet start and the grid
// origin + n/fps over the whole timeline.
func gridDeviation(t Timeline, fps float64) float64 {
	origin := t[0].Start
	worst := 0.
	for n, f := range t {
		worst = math.Max(worst, math.Abs(f.Start-origin-float64(n)/fps))
	}
	return worst
}

// DetectRate reads a source's picture rate from its packet timeline. A standard
// rate wins when every packet start sits on its grid; otherwise the mean rate is
// reported, and constant is true only when that mean also fits the whole grid.
// A variable-rate or edited timeline returns constant=false: it cannot be
// anchored by a single declared cadence. A single picture has no rate (0, false).
func DetectRate(t Timeline) (fps float64, constant bool) {
	if len(t) < 2 {
		return 0, false
	}
	best, bestDeviation := 0., math.Inf(1)
	for _, r := range StandardRates {
		if d := gridDeviation(t, r); d < bestDeviation {
			best, bestDeviation = r, d
		}
	}
	if bestDeviation <= gridTolerance {
		return best, true
	}
	span := t[len(t)-1].Start - t[0].Start
	if span <= 0 {
		return 0, false
	}
	mean := float64(len(t)-1) / span
	return mean, gridDeviation(t, mean) <= gridTolerance
}

// SnapRate maps a measured rate (for example mpv's container-fps) onto a standard
// rate within 0.02%, and returns it unchanged otherwise. The tolerance is far
// below the 0.1% between 24 and 23.976, so those two never merge.
func SnapRate(fps float64) float64 {
	for _, r := range StandardRates {
		if math.Abs(fps-r)/r < 2e-4 {
			return r
		}
	}
	return fps
}

// NextRate is the manual rate override after cur: unset (0, meaning "from the
// packet index") then each standard rate in turn, then back to unset. A custom
// rate, such as one given on the command line, steps back to unset.
func NextRate(cur float64) float64 {
	if cur == 0 {
		return StandardRates[0]
	}
	for i, r := range StandardRates {
		if math.Abs(cur-r)/r < 1e-9 {
			if i+1 < len(StandardRates) {
				return StandardRates[i+1]
			}
			return 0
		}
	}
	return 0
}
