// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	"path/filepath"
	"strings"
)

// What I shows over the film (issue 128): which files these are. imgui_info.go has the
// drawing.

const keyInfo = 73 // I

// releaseInfo is what is shown about one side. What is not known is empty.
type releaseInfo struct {
	ticket       int    // The version's number,
	number       string // and in words.
	title        string // The film's, as the file has it.
	file, folder string
	facts        string // releaseFacts.
	sound        string // The track that is heard, on the left side only,
	subtitles    string // and the one that is shown, in the panel of the subtitles.

	place string // Where it is and how it is synced, for the lower corner. Not in lines.
}

func newReleaseInfo(path string, r panelRow) releaseInfo {
	if p, err := filepath.Abs(path); err == nil {
		path = p
	}
	facts := r.facts
	if facts == "" {
		facts = "Reading..."
	}
	return releaseInfo{ticket: r.number, number: fmt.Sprintf("Version %d", r.number), title: r.title, file: filepath.Base(path), folder: filepath.Dir(path), facts: facts}
}

// soundInfo names the selected sound track. silent is that the player has it off.
func soundInfo(b soundBoard, rows []panelRow, silent bool) string {
	i := b.at(b.now)
	if i < 0 {
		return "No sound track"
	}
	t := b.tracks[i]
	state := ""
	switch {
	case b.muted:
		state = " (off)"
	case silent:
		state = " (not heard)"
	}
	s := fmt.Sprintf("Sound%s: %s", state, t.name)
	if facts := t.format.facts(); facts != "" {
		s += ", " + facts
	}
	return fmt.Sprintf("%s, from version %d", s, rows[t.id.release].number)
}

// lines are those that are not empty.
func (r releaseInfo) lines() []string {
	var out []string
	for _, s := range []string{r.number, r.title, r.file, r.folder, r.facts, r.sound, r.subtitles} {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

// infoText is for a build without the drawing.
func infoText(info [2]releaseInfo) string {
	var b strings.Builder
	for i, r := range info {
		if l := r.lines(); len(l) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", [2]string{"Left", "Right"}[i], strings.ReplaceAll(strings.Join(l, "\n"), "\n", "\n  "))
		}
	}
	return b.String()
}
