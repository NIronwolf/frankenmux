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
	b, rows := newSoundBoard(), []panelRow{{number: 1}, {number: 2}, {number: 3}}
	b.add([]soundTrack{{id: trackID{2, 0}, name: "French", format: soundFormat{soundKind: soundKinds["ac3"], channels: "5.1"}}})
	if got := soundInfo(b, rows, false); got != "No sound track" {
		t.Errorf("nothing selected: %q", got)
	}
	b.choose(trackID{2, 0})
	left := newReleaseInfo(filepath.Join("films", "one.mkv"), panelRow{number: 1, title: "A Film", facts: "640x360\nSDR"})
	left.sound = soundInfo(b, rows, false)
	right := newReleaseInfo(filepath.Join("films", "two.mkv"), panelRow{number: 2})
	want := "Left: Version 1\n  A Film\n  one.mkv\n  " + folder + "\n  640x360\n  SDR\n  Sound: French, AC-3, 5.1, from version 3\n"
	if got := infoText([2]releaseInfo{left}); got != want {
		t.Errorf("one side: %q, want %q", got, want)
	}
	want += "Right: Version 2\n  two.mkv\n  " + folder + "\n  Reading...\n"
	if got := infoText([2]releaseInfo{left, right}); got != want {
		t.Errorf("both: %q, want %q", got, want)
	}
	if got := soundInfo(b, rows, true); got != "Sound (not heard): French, AC-3, 5.1, from version 3" {
		t.Errorf("silent: %q", got)
	}
	b.muted = true
	if got := soundInfo(b, rows, true); got != "Sound (off): French, AC-3, 5.1, from version 3" {
		t.Errorf("muted: %q", got)
	}
}
