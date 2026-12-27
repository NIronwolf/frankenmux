// SPDX-License-Identifier: GPL-3.0-or-later
package render

import "testing"

func TestTrackSaid(t *testing.T) {
	rows := []panelRow{{number: 1}, {number: 2}}
	sound, subtitles := newSoundBoard(), newSubtitleBoard()
	track := soundTrack{id: trackID{1, 0}, name: "English"}
	track.format.short, track.format.channels = "TrueHD", "7.1"
	sound.add([]soundTrack{track})
	sound.now = track.id
	if got, want := trackSaid(rows, 0, 0, &sound, &subtitles, false), "You hear English of version 2, TrueHD 7.1. The picture is that of version 1, the picked one."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := trackSaid(rows, 0, -1, &sound, &subtitles, false), "You hear English of version 2, TrueHD 7.1. The picture is that of version 1."; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got := trackSaid(rows, 0, 0, &sound, &subtitles, true); got != "" {
		t.Errorf("no subtitles are shown, and it says %q", got)
	}
}
