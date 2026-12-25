// SPDX-License-Identifier: GPL-3.0-or-later
package render

// deferPaced reports whether one core's next picture may stay pending until its
// target time is near (Windows only, see panel_draw in native.c) instead of
// parking the render owner in mpv's target-time wait. It is decided per core:
//
//   - A core that plays has its pictures paced by its clock, so it defers. That
//     includes A playing while B is held on a picture (no matching frame, or outside
//     an alignment's Range), and the side a forward hold plays. Deferring neither
//     core in those states parked the owner for a whole picture interval per
//     picture, and every control waited behind it (#82).
//   - A core that is paused never defers: a picture still queued then must render
//     promptly, or it surfaces after the control that paused it has settled.
//
// While a control runs nothing defers, for the same reason. holding is a forward
// hold in progress; the pair itself is paused or aligning then.
func deferPaced(playing, controlling, paused, aligning, holding bool) bool {
	return playing && !controlling && (holding || !paused && !aligning)
}
