// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"cmp"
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

	// These are only on the card. The rest of what it says is in row.
	row                                     panelRow
	time, picture, shown, speed, sync, warn string
}

// infoRow is one line of the table on the card.
type infoRow struct {
	name, value string
	best        bool // Clearly better than on the other side.
}

func (r releaseInfo) table() []infoRow {
	is, b := r.row.is, r.row.best
	name, value, _ := strings.Cut(r.sound, ": ")
	heard := infoRow{name: "Heard", value: value}
	if name != "Sound" {
		heard.value = r.sound
	}
	_, shown, _ := strings.Cut(r.subtitles, ": ")
	return []infoRow{
		{name: "Source", value: r.row.said.Source}, {name: "Edition", value: r.row.said.Edition},
		{"Picture", is.size, b.size}, {"Range", is.hdr, b.hdr}, {name: "Codec", value: is.codec},
		{"Bit rate", is.bits, b.rate}, {name: "Frame rate", value: is.fps}, {name: "Size", value: is.disk},
		{"Sound", is.sound, b.lossless || b.channels}, heard, {name: "Subtitles", value: cmp.Or(shown, r.subtitles)},
		{name: "Time", value: r.time}, {name: "Picture no.", value: r.picture}, {name: "Shown at", value: r.shown},
		{name: "Speed", value: r.speed}, {name: "Sync", value: r.sync}, {name: "Note", value: r.warn},
	}
}

func newReleaseInfo(path string, r panelRow) releaseInfo {
	if p, err := filepath.Abs(path); err == nil {
		path = p
	}
	facts := r.facts
	if facts == "" {
		facts = "Reading..."
	}
	return releaseInfo{ticket: r.number, number: fmt.Sprintf("Version %d", r.number), title: r.title, file: filepath.Base(path), folder: filepath.Dir(path), facts: facts, row: r}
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
