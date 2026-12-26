// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"math"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLengthClock(t *testing.T) {
	const film = 24000. / 1001
	for _, c := range []struct {
		pictures     int
		rate         float64
		time, frames string
	}{
		{24 * 60, 24, "0:01:00", ":00"},
		{24*60 + 23, 24, "0:01:00", ":23"},
		{24, film, "0:00:01", ":00"}, // The 24th lasts into the next second,
		{23, film, "0:00:00", ":23"}, // which begins after it here.
		{24000, film, "0:16:41", ":00"},
		{23999, film, "0:16:40", ":22"},
		{169148, film, "1:57:34", ":21"},
		{25*7055 + 12, 25, "1:57:35", ":12"},
	} {
		s, f := pictureLength{Seconds: float64(c.pictures) / c.rate, Rate: c.rate}.clock()
		if s != c.time || f != c.frames {
			t.Errorf("%d at %.3f: got %s%s, want %s%s", c.pictures, c.rate, s, f, c.time, c.frames)
		}
	}
	if s, f := (pictureLength{Seconds: 61.5}).clock(); s != "0:01:01" || f != "" {
		t.Errorf("a variable rate: %q, %q", s, f)
	}
}

// Times as a file has them, in whole milliseconds.
func TestLengthOf(t *testing.T) {
	const film = 24000. / 1001
	times := func(from, to int, rate float64) (out []float64) {
		for n := from; n < to; n++ {
			out = append(out, math.Round(1000*float64(n)/rate)/1000)
		}
		return
	}
	head, tail := times(0, 96, film), times(168900, 169148, film)
	for _, c := range []struct {
		name       string
		h          streamHeader
		head, tail []float64
		rate       float64
		pictures   int
	}{
		{"counted by the times", streamHeader{Advertised: film}, head, tail, film, 169148},
		{"a wrong label", streamHeader{Advertised: 23.81}, head, tail, film, 169148},
		{"two are missing", streamHeader{Advertised: film, Declared: 169146}, head, tail, film, 169146},
		{"another rate in the middle", streamHeader{Advertised: film, Declared: 180000}, head, tail, 0, 180000},
		{"another rate at the end", streamHeader{Advertised: film}, head, times(200000, 200200, 25), 0, 0},
	} {
		l, err := lengthOf(c.h, c.head, c.tail)
		if err != nil || l.Rate != c.rate || l.Pictures != c.pictures {
			t.Errorf("%s: %+v, %v", c.name, l, err)
		}
	}
	if _, err := lengthOf(streamHeader{}, head, nil); err == nil {
		t.Error("a file without pictures at its end has a length")
	}
}

func TestParsePTSWithCommas(t *testing.T) {
	if got := parsePTS([]byte("1.5,\n1.6,\r\n1.7\n"), 1.5); len(got) != 3 || got[0] != 0 {
		t.Errorf("got %v", got)
	}
}

// The sound is longer than the picture, and the second time nothing is read.
func TestReadLength(t *testing.T) {
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name, "is missing")
		}
	}
	store := &memStore{}
	for _, ext := range []string{"mkv", "mp4", "ts"} {
		file := filepath.Join(t.TempDir(), "long-sound-"+ext+"."+ext)
		if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=24000/1001", "-f", "lavfi", "-i", "sine=300:r=48000",
			"-frames:v", "1500", "-t", "64", "-c:v", "libx264", "-preset", "ultrafast", "-bf", "2", "-c:a", "aac", file).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		l, err := readLength(context.Background(), file, store, runFFprobe)
		if s, f := l.clock(); err != nil || l.Pictures != 1500 || s+f != "0:01:02:13" {
			t.Errorf("%s: %+v, %s%s, %v", ext, l, s, f, err)
		}
		again, err := readLength(context.Background(), file, store, func(context.Context, ...string) ([]byte, error) {
			t.Error("read again")
			return nil, context.Canceled
		})
		if err != nil || again != l {
			t.Errorf("%s from the cache: %+v, %v", ext, again, err)
		}
	}
}
