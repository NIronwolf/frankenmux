// SPDX-License-Identifier: GPL-3.0-or-later

package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	cmd := exec.CommandContext(ctx, ffprobeCommand,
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
	src.Path = path
	src.Warnings = warnings(stderr.String())
	return src, nil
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
