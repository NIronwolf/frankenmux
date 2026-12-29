// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && !imgui

package render

import (
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Without the imgui tag there are no buttons: manual sync mode works by its keys, with
// a line of text over the picture.
const barBuilt = false

func showBar(barState) {}

func showPosition(at, long float64) {}

func pointerActive() bool { return false }

// Nor is there a panel: the keys choose the releases, and a line over the picture says
// which one it is.
func showPanel(panelState) {}

func cancelDrag() bool { return false }

// forgetTitle drops what was shown of a title that is closed. There is nothing here.
func forgetTitle() {}

// The list of titles needs the drawing.
func showTitles(browseState) {}

func clickedOn() string { return "" }

func titlesInPage() int { return 1 }

func searchText() string { return "" }

func drawnMarks() []titles.Marked { return nil }

func enteredForm() titles.Folder { return titles.Folder{} }

func enteredGroup() titles.Group { return titles.Group{} }

func enteredConnect() radarr.Config { return radarr.Config{} }
func enteredLook() settingsLook     { return settingsLook{} }

// Nor is there a form for the final file.
func showBuildForm(buildForm) {}

func showBuilds(buildList) {}

func showReel(stills) {}

func enteredBuild() (name, folder string) { return "", "" }
