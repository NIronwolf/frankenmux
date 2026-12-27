// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && (!imgui || imguispike)

package render

// Without the buttons there is no panel, and no window for it (imgui_popout.go).

func popoutShow(bool) {}

func popoutPump() {}

func popoutClose() {}

func popoutPlace(p panelPlace) panelPlace { return p }

func popoutRemember(panelPlace) {}

func panelMoved(string) {}

func rememberLight(int) {}

func popoutFrame() {}
