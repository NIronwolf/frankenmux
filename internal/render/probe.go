// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"encoding/json"
	"fmt"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// vsyncMode maps the --vsync value to native.c's mode: 0 off, 1 on, 2 adaptive,
// 3 auto. Empty means the default, auto.
func vsyncMode(s string) (int, error) {
	switch s {
	case "", "auto":
		return 3, nil
	case "off":
		return 0, nil
	case "on":
		return 1, nil
	case "adaptive":
		return 2, nil
	}
	return 0, fmt.Errorf("--vsync must be auto, on, off or adaptive, not %q", s)
}

// vsyncSourceCode maps Options.VSyncSource to native.c's source: 0 default,
// 1 setting, 2 flag. Empty means default.
func vsyncSourceCode(s string) (int, error) {
	switch s {
	case "", "default":
		return 0, nil
	case "setting":
		return 1, nil
	case "flag":
		return 2, nil
	}
	return 0, fmt.Errorf("vsync source must be default, setting or flag, not %q", s)
}

// ValidateVSync reports whether v is an accepted --vsync value.
func ValidateVSync(v string) error { _, err := vsyncMode(v); return err }

type source struct {
	Timeline         timeline.Timeline
	HDR              bool
	IncompleteTiming bool
}

func probe(ctx context.Context, path string) (source, error) {
	path, e := filepath.Abs(path)
	if e != nil {
		return source{}, e
	}
	b, e := tool.Command(ctx, "ffprobe", fullScanArgs(path)...).Output()
	if e != nil {
		return source{}, e
	}
	return packetSource(b)
}

// fullScanArgs reads every video packet's timestamps.
func fullScanArgs(path string) []string {
	return []string{"-v", "error", "-select_streams", "v:0", "-show_packets", "-show_streams", "-show_entries", "packet=pts_time,duration_time:stream=color_transfer:format=start_time", "-of", "json", path}
}

func packetSource(b []byte) (source, error) {
	var data struct {
		Format struct {
			Start string `json:"start_time"`
		} `json:"format"`
		Packets []struct {
			PTS      string `json:"pts_time"`
			Duration string `json:"duration_time"`
		}
		Streams []struct {
			Transfer string `json:"color_transfer"`
		}
	}
	if e := json.Unmarshal(b, &data); e != nil {
		return source{}, e
	}
	origin, _ := strconv.ParseFloat(data.Format.Start, 64)
	if !timeline.Finite(origin) {
		origin = 0
	}
	var pts []float64
	var end float64
	incomplete := false
	for _, f := range data.Packets {
		p, e := strconv.ParseFloat(f.PTS, 64)
		if e != nil || math.IsNaN(p) || math.IsInf(p, 0) {
			incomplete = true
			continue // Timestamp-less packets cannot contribute presentation intervals.
		}
		p -= origin // mpv defaults to rebase-start-time=yes.
		d, _ := strconv.ParseFloat(f.Duration, 64)
		pts = append(pts, p)
		end = max(end, p+d)
	}
	sort.Float64s(pts)
	count := len(pts)
	pts = slices.Compact(pts)
	incomplete = incomplete || len(pts) != count
	if len(pts) > 1 && end <= pts[len(pts)-1] {
		end = pts[len(pts)-1] + pts[len(pts)-1] - pts[len(pts)-2]
	}
	t, e := timeline.New(pts, end)
	s := source{Timeline: t, IncompleteTiming: incomplete}
	for _, v := range data.Streams {
		s.HDR = s.HDR || v.Transfer == "smpte2084" || v.Transfer == "arib-std-b67"
	}
	return s, e
}

type Options struct {
	FrameAlignment                                  *timeline.FrameAlignment // Explicit content correspondence; nil preserves timestamp mapping.
	IdentityCorrespondence                          bool                     // Measurement oracle: equal encoded content IDs, independent of PTS mapping.
	HWDec                                           string                   // Empty/no: software baseline; auto: opt-in with mpv fallback.
	Paths                                           [2]string
	More                                            []string        // Other releases of the film. The list has Paths first, which are the ones on the left and right at the start.
	Titles                                          *titles.Library // The list of titles that the window starts with when there are no paths, and that B goes back to; nil for none.
	Settings                                        *settings.Store // Where the staging folder for final files is named; nil for no building.
	Radarr                                          *radarr.Radarr  // It is asked about the files; nil for no such thing, also in the settings.
	PanelFile                                       string          // Where it is kept whether the panel has its own window, and how large, and how the loupe was set; "" for nowhere.
	ContentOffsets                                  [2]float64
	OffsetsGiven                                    bool // They are the sync that is wanted, also if both are zero.
	IdentityOrigins                                 [2]int
	Measure, Diag, Debug                            bool
	Duration                                        float64
	IndexDelay                                      float64     // Diagnostic delay before installing optional packet metadata.
	NoFullScan                                      bool        // Skip the background full packet scan: rates stay sampled, and exact stepping, the oracle and dropped-picture positions are unavailable.
	Timings                                         TimingStore // Where compact timing records are kept between runs; nil disables the cache.
	Width, Height                                   int         // Window content; 0: sized for the picture at 100%, or what fits.
	CanvasWidth, CanvasHeight                       int
	Visible, Fullscreen, ResizeStress, RepairStress bool
	Profile, FullscreenStress, StartPaused          bool
	VSync                                           string // "auto" (default), "on", "off" or "adaptive": window swap interval.
	VSyncSource                                     string // Where VSync came from, for the startup line: "default" (empty), "setting" or "flag".
	AutoSync                                        bool   // Find how the files line up when the pair opens and follow it (autosync.go). The plain arrow and step keys then move both files.
	AutoSyncOthers                                  bool   // The same for the pairs that follow when a side is changed. FrameAlignment and ContentOffsets are for the first pair alone.
	ReadbackEvery                                   int    // Measurement: sample readbacks every N presents during timed playback (<=1: every present).
	RequireBudgetEvidence                           bool   // Measurement: a mixed-rate budget run with too few dated samples fails instead of reporting insufficient evidence.
}

// testPlayer gives options for a player besides profile, such as where its sound goes.
// GUI tests set it so that they are not heard; nil in the executable.
var testPlayer func(player int) [][2]string

// soundInTest has a measurement run read the sound tracks, which it otherwise leaves
// out. For GUI tests, like testPlayer.
var soundInTest bool

// displaySize is the size a file is shown at, with square pixels, and its title if it has one. It reads only
// stream headers; it does not wait for the packet index.
func displaySize(ctx context.Context, path string) (int, int, string) {
	b, err := tool.Command(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height,sample_aspect_ratio:format_tags=title", "-of", "json", path).Output()
	if err != nil {
		return 0, 0, ""
	}
	var data struct {
		Format struct {
			Tags map[string]string // Matroska writes TITLE, others title.
		}
		Streams []struct {
			Width, Height int
			SAR           string `json:"sample_aspect_ratio"`
		}
	}
	if json.Unmarshal(b, &data) != nil || len(data.Streams) == 0 {
		return 0, 0, ""
	}
	title := ""
	for k, v := range data.Format.Tags {
		if strings.EqualFold(k, "title") {
			title = strings.TrimSpace(v)
		}
	}
	v := data.Streams[0]
	w := float64(v.Width)
	parts := strings.Split(v.SAR, ":")
	if len(parts) == 2 {
		a, _ := strconv.ParseFloat(parts[0], 64)
		b, _ := strconv.ParseFloat(parts[1], 64)
		if a > 0 && b > 0 {
			w *= a / b
		}
	}
	return int(math.Round(w)), v.Height, title
}

// canvasSize limits the comparison canvas to 3840x2160.
func canvasSize(w, h int) (int, int) {
	scale := math.Min(1, math.Min(3840/float64(w), 2160/float64(h)))
	return int(math.Round(float64(w) * scale)), int(math.Round(float64(h) * scale))
}
