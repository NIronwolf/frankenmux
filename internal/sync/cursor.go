// SPDX-License-Identifier: GPL-3.0-or-later
package sync

// Cursor follows presentation-order packet timestamps from a verified paused
// origin. Serial counts only new rendered frames, excluding redraws/repeats.
// With independent frame dropping disabled, VO timeout drops account for frames
// discarded without rendering. Rebase after every seek.
type Cursor struct {
	PTS           float64
	Serial, Drops int
	Valid         bool
}

// Landing records all three counters from the same settled paused picture.
// Late startup drop notifications must be drained before capturing this baseline.
func Landing(pts float64, serial, drops int) Cursor {
	return Cursor{PTS: pts, Serial: serial, Drops: drops, Valid: Finite(pts)}
}

func (c Cursor) At(t Timeline, serial, drops int) (float64, bool) {
	if !c.Valid {
		return 0, false
	}
	n, ok := t.At(c.PTS)
	if !ok {
		return 0, false
	}
	n += serial - c.Serial + max(0, drops-c.Drops)
	if n < 0 || n >= len(t) {
		return 0, false
	}
	return t[n].Start, true
}

// AtSource counts presentation identities before and after optional packet
// metadata arrives. Its anchor is an actual completed landing, never a seek
// request. Audio time-pos between frames must not drive frame identity.
func (c Cursor) AtSource(s Source, serial, drops int) (float64, bool) {
	if len(s.Frames) > 0 {
		c.PTS = s.ObservedStart(c.PTS)
		return c.At(s.Frames, serial, drops)
	}
	if !c.Valid || s.FPS <= 0 || !Finite(s.FPS) {
		return 0, false
	}
	return s.ObservedStart(c.PTS) + float64(serial-c.Serial+max(0, drops-c.Drops))/s.FPS, true
}
