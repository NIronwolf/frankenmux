// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"context"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"os/exec"
	"testing"
)

func TestProbePacketPresentationTimes(t *testing.T) {
	if _, e := exec.LookPath("ffmpeg"); e != nil {
		t.Skip("ffmpeg unavailable")
	}
	if _, e := exec.LookPath("ffprobe"); e != nil {
		t.Skip("ffprobe unavailable")
	}
	p, e := testmedia.Generate(context.Background(), testmedia.Spec{Width: 160, Height: 90, FPSNum: 24000, FPSDen: 1001, Frames: 8}, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	s, e := probe(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	if len(s.Timeline) != 8 {
		t.Fatalf("got %d frames", len(s.Timeline))
	}
	for i, f := range s.Timeline {
		j, ok := s.Timeline.At(f.Start)
		if !ok || i != j {
			t.Fatalf("frame-start roundtrip %d -> %d %v", i, j, ok)
		}
	}
	if _, e = probe(context.Background(), p+".missing"); e == nil {
		t.Fatal("unavailable input accepted")
	}
}

func TestIncompletePackets(t *testing.T) {
	s, e := packetSource([]byte(`{"packets":[{"pts_time":"0","duration_time":"0.04"},{"duration_time":"0.04"},{"pts_time":"0.04"},{"pts_time":"0.08"}]}`))
	if e != nil {
		t.Fatal(e)
	}
	if len(s.Timeline) != 3 || s.Timeline[2].End != .12 {
		t.Fatalf("%+v", s.Timeline)
	}
}

func TestPacketStartTimeRebase(t *testing.T) {
	s, e := packetSource([]byte(`{"format":{"start_time":"2"},"packets":[{"pts_time":"2","duration_time":"0.04"},{"pts_time":"2.04","duration_time":"0.04"}]}`))
	if e != nil || len(s.Timeline) != 2 || s.Timeline[0].Start != 0 {
		t.Fatalf("%+v %v", s, e)
	}
}

func TestAlignmentRejectsDiscardedPacketTimestamps(t *testing.T) {
	for name, packets := range map[string]string{
		"complete":      `[{"pts_time":"0","duration_time":"0.04"},{"pts_time":"0.04","duration_time":"0.04"}]`,
		"missing-first": `[{"duration_time":"0.04"},{"pts_time":"0","duration_time":"0.04"},{"pts_time":"0.04","duration_time":"0.04"}]`,
		"missing-last":  `[{"pts_time":"0","duration_time":"0.04"},{"pts_time":"0.04","duration_time":"0.04"},{"duration_time":"0.04"}]`,
		"duplicate":     `[{"pts_time":"0","duration_time":"0.04"},{"pts_time":"0","duration_time":"0.04"},{"pts_time":"0.04","duration_time":"0.04"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			s, err := packetSource([]byte(`{"packets":` + packets + `}`))
			if err != nil {
				t.Fatal(err)
			}
			// Every filtered grid looks uniform; raw completeness must survive probing.
			a := timeline.FrameAlignment{FPS: 25}
			err = a.Validate([2]timeline.Source{{Frames: s.Timeline, IncompleteTiming: s.IncompleteTiming}, {Frames: s.Timeline}})
			if (err == nil) != (name == "complete") {
				t.Fatalf("alignment validation: %v; incomplete=%v", err, s.IncompleteTiming)
			}
		})
	}
}
