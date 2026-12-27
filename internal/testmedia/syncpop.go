// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// PopRates are the picture rates sync pops are made at, as fractions.
var PopRates = [][2]int{{24000, 1001}, {24, 1}, {25, 1}, {30000, 1001}, {30, 1}, {50, 1}, {60000, 1001}, {60, 1}}

const popSampleRate = 48000

// SyncPop makes a clip for measuring picture against sound with instruments. Black,
// but for one white picture every second, and silent, but for a 1 kHz tone that starts
// on the first sample of that picture and lasts as long as it. The tone starts at its
// peak (half of full scale), so its start is as sharp as the sample rate allows.
//
// At the 1000/1001 rates "a second" is 24, 30 or 60 pictures, 1.001 s: every pop then
// starts exactly on a picture, on a whole sample and on a whole millisecond, which is
// what Matroska stores. The first pop is at one second.
func SyncPop(ctx context.Context, rate [2]int, seconds int, dir string) (string, error) {
	num, den := rate[0], rate[1]
	every := (num + den/2) / den
	name := fmt.Sprintf("sync-pop-%.5gfps", float64(num)/float64(den))
	sound, output := filepath.Join(dir, name+".pcm"), filepath.Join(dir, name+".mkv")
	defer os.Remove(sound)
	if err := writePops(sound, num, den, every, seconds); err != nil {
		return "", fmt.Errorf("sync pop: %w", err)
	}
	out, err := tool.Command(ctx, "ffmpeg", "-v", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("color=black:s=1920x1080:r=%d/%d", num, den),
		"-f", "s16le", "-ar", fmt.Sprint(popSampleRate), "-ac", "2", "-i", sound,
		"-vf", fmt.Sprintf(`drawbox=c=white:t=fill:enable='gt(n\,0)*not(mod(n\,%d))',format=yuv420p`, every),
		"-frames:v", fmt.Sprint(seconds*every), "-c:v", "libx264", "-preset", "veryfast", "-crf", "12", "-g", fmt.Sprint(every),
		"-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709", "-color_range", "tv",
		"-c:a", "pcm_s16le", output).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("sync pop: %w: %s", err, out)
	}
	return output, nil
}

func writePops(path string, num, den, every, seconds int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	second := popSampleRate * den * every / num // Whole at every one of PopRates.
	length := int(math.Round(float64(popSampleRate*den) / float64(num)))
	for n := range seconds * second {
		v := int16(0)
		if at := n % second; n >= second && at < length {
			v = int16(math.MaxInt16 / 2 * math.Cos(2*math.Pi*1000*float64(at)/popSampleRate))
		}
		if err := binary.Write(w, binary.LittleEndian, [2]int16{v, v}); err != nil {
			return err
		}
	}
	if err := w.Flush(); err != nil {
		return err
	}
	return f.Close()
}
