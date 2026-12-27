// SPDX-License-Identifier: GPL-3.0-or-later

package testmedia

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// CadenceVariant preserves the input's burned-in picture codes. Retimed changes
// only presentation cadence (one output per input); resampled keeps wall time
// and duplicates/drops pictures. It writes only to the supplied fixture dir,
// naming the output after the input plus -retimed25 or -resampled25.
func CadenceVariant(ctx context.Context, input, dir string, retimed bool) (string, error) {
	filter := "fps=25:round=up"
	suffix := "-resampled25.mkv"
	if retimed {
		filter = "settb=1/25000,setpts=N*1000,fps=25"
		suffix = "-retimed25.mkv"
	}
	output := filepath.Join(dir, strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))+suffix)
	args := []string{"-v", "error", "-y", "-i", input, "-vf", filter, "-fps_mode", "passthrough", "-enc_time_base", "1:25", "-c:v", "ffv1", "-threads", "1", output}
	if retimed {
		args = append(args[:len(args)-1], "-af", "atempo=1.0427083333333333", "-c:a", "pcm_s16le", output)
	}
	if out, err := tool.Command(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("cadence fixture: %w: %s", err, out)
	}
	return output, nil
}
