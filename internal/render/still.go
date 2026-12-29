// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// still is one small picture out of a film, for the film frame. It is only ever in memory.
type still struct {
	wide, high int
	rgba       []byte
}

// A still is twice as large as its place in the film frame, for large scalings.
const stillWide, stillHigh = 2 * filmPictureWide, 2 * filmPictureHigh

// stillTime is how long reading one may take. A share that is asleep needs a while.
const stillTime = 30 * time.Second

// readStill reads one from about a third into the film.
func readStill(ctx context.Context, path string, s media.Source) (*still, error) {
	return readStillAt(ctx, path, s, .3, stillWide, stillHigh)
}

// readStillAt reads one from the picture with a keyframe before the part at of the film. It fills its
// place, wide x high: what is above and below a wide one, or beside it, is cut off. ffmpeg has the
// lowest priority, so that it takes nothing from playback or a build.
func readStillAt(ctx context.Context, path string, s media.Source, at float64, wide, high int) (*still, error) {
	if len(s.Video) == 0 {
		return nil, fmt.Errorf("no picture")
	}
	color := s.Video[0].Color
	if color.Class.Kind == media.KindDolbyVision && !color.Class.BaseLayerCompatible.Or(false) {
		return nil, fmt.Errorf("its colors need Dolby Vision")
	}
	ctx, cancel := context.WithTimeout(ctx, stillTime)
	defer cancel()
	linear, format, bytes := lightOf(color.Transfer.Value), "rgb24", 3
	if linear != nil {
		format, bytes = "rgb48le", 6
	}
	fit := fmt.Sprintf(`scale=w='max(%[1]d,%[2]d*dar)':h='max(%[2]d,%[1]d/dar)':flags=area,setsar=1,crop=%[1]d:%[2]d,format=%[3]s`, wide, high, format)
	cmd := tool.Command(ctx, "ffmpeg", "-v", "error", "-nostdin", "-threads", "2", "-noaccurate_seek", "-ss", strconv.FormatFloat(s.Container.Duration.Or(0)*at, 'f', 3, 64),
		"-i", "file:"+path, "-map", "0:v:0", "-vf", fit, "-frames:v", "1", "-f", "rawvideo", "-")
	from, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	job := newBackgroundJob(cmd.Process)
	_ = job.lowerPriority() // It works without.
	defer job.close()
	raw := make([]byte, wide*high*bytes)
	_, err = io.ReadFull(from, raw)
	cancel()
	cmd.Wait()
	if err != nil {
		return nil, err
	}
	out := &still{wide: wide, high: high, rgba: make([]byte, wide*high*4)}
	for i := range wide * high {
		to := out.rgba[i*4 : i*4+4]
		to[3] = 255
		if linear == nil {
			copy(to, raw[i*3:i*3+3])
			continue
		}
		var c [3]float64
		for k := range c {
			c[k] = linear[binary.LittleEndian.Uint16(raw[i*6+2*k:])>>4]
		}
		for k, v := range toneMapped(c) {
			to[k] = byte(math.Round(v * 255))
		}
	}
	return out, nil
}

// paperWhite is the brightness of a white page in an HDR film, in cd/m² (ITU-R BT.2408).
const paperWhite = 203

// lightOf is the light of each of 4096 steps of an HDR transfer, against paperWhite; nil for SDR.
func lightOf(transfer string) []float64 {
	var light func(v float64) float64
	switch transfer {
	case "smpte2084":
		light = func(v float64) float64 {
			const m1, m2, c1, c2, c3 = 2610. / 16384, 2523. / 32, 3424. / 4096, 2413. / 128, 2392. / 128
			p := math.Pow(v, 1/m2)
			return 10000 * math.Pow(max(0, p-c1)/(c2-c3*p), 1/m1)
		}
	case "arib-std-b67":
		light = func(v float64) float64 {
			const a, b, c = .17883277, .28466892, .55991073
			if v <= .5 {
				v = v * v / 3
			} else {
				v = (math.Exp((v-c)/a) + b) / 12
			}
			return 1000 * math.Pow(v, 1.2)
		}
	default:
		return nil
	}
	out := make([]float64, 4096)
	for i := range out {
		out[i] = light(float64(i)/4095) / paperWhite
	}
	return out
}

// toneMapped turns light with the BT.2020 primaries into a color for the screen. It is for a small
// picture that says which film this is, not for judging one.
func toneMapped(c [3]float64) (out [3]float64) {
	c = [3]float64{
		1.6605*c[0] - .5876*c[1] - .0728*c[2],
		-.1246*c[0] + 1.1329*c[1] - .0083*c[2],
		-.0182*c[0] - .1006*c[1] + 1.1187*c[2],
	}
	const knee = .6 // As it is up to here, and bent above.
	part, high := 1., max(c[0], c[1], c[2])
	if high > knee {
		part = (knee + (1-knee)*(high-knee)/(high-knee+1-knee)) / high
	}
	for i := range out {
		out[i] = math.Pow(min(1, max(0, c[i]*part)), 1/2.2)
	}
	return out
}
