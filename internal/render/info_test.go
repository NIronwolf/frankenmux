// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"path/filepath"
	"testing"
)

func TestInfoText(t *testing.T) {
	folder, err := filepath.Abs("films")
	if err != nil {
		t.Fatal(err)
	}
	b := newSoundBoard()
	b.add([]soundTrack{{id: trackID{2, 0}, name: "French", facts: "AC-3, 5.1"}})
	if got := soundInfo(b, false); got != "No sound track" {
		t.Errorf("nothing selected: %q", got)
	}
	b.choose(trackID{2, 0})
	left := newReleaseInfo(0, filepath.Join("films", "one.mkv"), panelRow{title: "A Film", facts: "640x360\nSDR"})
	left.sound = soundInfo(b, false)
	right := newReleaseInfo(1, filepath.Join("films", "two.mkv"), panelRow{})
	want := "Left: Release 1\n  A Film\n  one.mkv\n  " + folder + "\n  640x360\n  SDR\n  Sound: French, AC-3, 5.1, from release 3\n"
	if got := infoText([2]releaseInfo{left}); got != want {
		t.Errorf("one side: %q, want %q", got, want)
	}
	want += "Right: Release 2\n  two.mkv\n  " + folder + "\n  Reading...\n"
	if got := infoText([2]releaseInfo{left, right}); got != want {
		t.Errorf("both: %q, want %q", got, want)
	}
	if got := soundInfo(b, true); got != "Sound (not heard): French, AC-3, 5.1, from release 3" {
		t.Errorf("silent: %q", got)
	}
	b.muted = true
	if got := soundInfo(b, true); got != "Sound (off): French, AC-3, 5.1, from release 3" {
		t.Errorf("muted: %q", got)
	}
}
