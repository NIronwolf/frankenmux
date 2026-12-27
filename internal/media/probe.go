// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// ffprobeCommand is the executable Probe runs. Tests replace it.
var ffprobeCommand = "ffprobe"

// ErrNotRegular is returned for a path that is not a regular file (a directory,
// a pipe, a device). Probing such a path could block or have side effects.
var ErrNotRegular = errors.New("not a regular file")

// maxWarnings bounds the warnings kept from ffprobe's stderr.
const maxWarnings = 20

// Probe reads path with one ffprobe run and returns the typed model.
//
// The input is only read: Probe stats it, then ffprobe opens it for reading.
// The command line is an argument array, never a shell string. The path is made
// absolute and given the "file:" prefix, so a name that starts with "-" is not
// an option and one that looks like a protocol or a concat or pipe expression
// ("http:x.mkv", "pipe:0") is still just a file. Nothing is inferred from the
// name.
func Probe(ctx context.Context, path string) (Source, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Source{}, err
	}
	if !st.Mode().IsRegular() {
		return Source{}, fmt.Errorf("%s: %w", sanitize(path), ErrNotRegular)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Source{}, err
	}
	cmd := tool.Command(ctx, ffprobeCommand,
		"-v", "error", "-hide_banner",
		"-print_format", "json",
		"-show_program_version", "-show_format", "-show_streams", "-show_chapters",
		"-i", "file:"+abs)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return Source{}, fmt.Errorf("ffprobe: %w", ctx.Err())
		}
		if errors.Is(err, exec.ErrNotFound) {
			return Source{}, fmt.Errorf("ffprobe not found: %w", err)
		}
		msg := sanitize(stderr.String())
		if r := []rune(msg); len(r) > 400 {
			msg = string(r[:400]) + "…"
		}
		if msg == "" {
			return Source{}, fmt.Errorf("ffprobe: %w", err)
		}
		return Source{}, fmt.Errorf("ffprobe: %w: %s", err, msg)
	}
	src, err := Parse(stdout.Bytes())
	if err != nil {
		return Source{}, err
	}
	warn := warnings(stderr.String())
	if len(src.Video) > 0 {
		frames, ferr := probeFrames(ctx, abs)
		if ctx.Err() != nil {
			return Source{}, fmt.Errorf("ffprobe: %w", ctx.Err())
		}
		if ferr != nil {
			warn = append(warn, "first frames not read, so HDR10+ is unknown: "+sanitize(ferr.Error()))
		} else if src, err = ParseWithFrames(stdout.Bytes(), frames); err != nil {
			return Source{}, err
		}
	}
	src.Path = path
	src.Warnings = append(warn, src.Warnings...)
	return src, nil
}

// maxFrameOutput bounds what the frame read may print, so a hostile file cannot
// grow memory through side data.
const maxFrameOutput = 16 << 20

type cappedBuffer struct {
	bytes.Buffer
	over bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.Len()+len(p) > maxFrameOutput {
		c.over = true
		return len(p), nil
	}
	return c.Buffer.Write(p)
}

// frameArgs reads the side data of the first HDR10PlusFrames packets of the
// video streams: bounded by -read_intervals, so the file is never decoded
// beyond them. HDR10+ dynamic metadata and bitstream-level HDR static metadata
// are frame side data, absent from -show_streams.
func frameArgs(abs string) []string {
	return []string{
		"-v", "error", "-hide_banner", "-print_format", "json",
		"-select_streams", "v",
		"-read_intervals", "%+#" + strconv.Itoa(HDR10PlusFrames),
		"-show_frames", "-show_entries", "frame=stream_index:frame_side_data_list",
		"-i", "file:" + abs,
	}
}

func probeFrames(ctx context.Context, abs string) ([]byte, error) {
	cmd := tool.Command(ctx, ffprobeCommand, frameArgs(abs)...)
	var stdout cappedBuffer
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := sanitize(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	if stdout.over {
		return nil, errors.New("frame output exceeds the size limit")
	}
	return stdout.Bytes(), nil
}

func warnings(stderr string) []string {
	out := []string{}
	for _, line := range strings.Split(stderr, "\n") {
		if line = sanitize(line); line != "" {
			if len(out) == maxWarnings {
				break
			}
			out = append(out, line)
		}
	}
	return out
}

// FFprobeVersion returns the version string of the ffprobe that Probe would
// run, in the same form as Source.FFprobeVersion. It reads no media.
func FFprobeVersion(ctx context.Context) (string, error) {
	cmd := tool.Command(ctx, ffprobeCommand,
		"-v", "error", "-hide_banner", "-print_format", "json", "-show_program_version")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("ffprobe: %w", ctx.Err())
		}
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("ffprobe not found: %w", err)
		}
		return "", fmt.Errorf("ffprobe: %w", err)
	}
	var raw struct {
		ProgramVersion struct {
			Version scalar `json:"version"`
		} `json:"program_version"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &raw); err != nil {
		return "", fmt.Errorf("parse ffprobe version: %w", err)
	}
	v, ok := raw.ProgramVersion.Version.text()
	if !ok {
		return "", errors.New("ffprobe did not report its version")
	}
	return v, nil
}
