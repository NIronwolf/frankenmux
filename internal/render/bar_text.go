// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && !imgui

package render

// Without the imgui tag there are no buttons: manual sync mode works by its keys, with
// a line of text over the picture.
const barBuilt = false

func showBar(barState) {}
