// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"bytes"
	"errors"
	"os/exec"
	"testing"
)

// TestGenerateTracks checks that each stream layout comes out with the streams
// it was asked for. Metadata details are asserted where they are consumed, in
// internal/media.
func TestGenerateTracks(t *testing.T) {
	ctx := mediaContext(t)
	for name, spec := range TracksVariants() {
		t.Run(name, func(t *testing.T) {
			p, err := GenerateTracks(ctx, name, spec, t.TempDir())
			if errors.Is(err, ErrUnsupported) {
				t.Skip(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries", "stream=codec_type", "-of", "csv=p=0", p).Output()
			if err != nil {
				t.Fatal(err)
			}
			for kind, want := range map[string]int{"video": 1, "audio": len(spec.Audio), "subtitle": len(spec.Subtitles)} {
				if got := bytes.Count(out, []byte(kind)); got != want {
					t.Errorf("%s streams: got %d, want %d", kind, got, want)
				}
			}
		})
	}
	if _, err := GenerateTracks(ctx, "bad", TracksSpec{Width: 7}, t.TempDir()); err == nil {
		t.Error("an invalid spec must be rejected")
	}
}
