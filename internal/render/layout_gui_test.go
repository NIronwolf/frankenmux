// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

// beside and under are what the window is wider and higher than the film's room.
func beside() int { w, _ := besideFilm(); return w }
func under() int  { _, h := besideFilm(); return h }
