// SPDX-License-Identifier: GPL-3.0-or-later

package merge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Where a track came from is in these tags of it in the new file.
const (
	fileTag  = "FROM_FILE"
	groupTag = "FROM_GROUP"
)

// Progress is how far a build is.
type Progress struct {
	Checking bool    // The file is written, and is being compared with the originals.
	Done     float64 // Of this one of the two, up to 1.
}

// Built is a file that was built and has passed the check. It is still in the staging folder.
type Built struct {
	File cleanup.File
	Plan *Plan
}

// Discard deletes it from the staging folder, for when it is not wanted after all.
func (b *Built) Discard() error { return os.Remove(b.File.Path) }

// Place moves the file into dir under a name, by copy and compare if that is another disk. It
// is never put over an existing file. From then on it counts as a version of the title like
// any other, and what was kept of Plan.Versions can be let go.
func (b *Built) Place(ctx context.Context, c *cleanup.Cleaner, dir, name string, progress func(cleanup.Progress)) (cleanup.File, error) {
	if err := CheckName(name); err != nil {
		return cleanup.File{}, err
	}
	return c.Place(ctx, b.File, dir, name, progress)
}

// StagingDir is the folder that the settings have for this. The default one is made when it is
// missing. One that the person chose is not: its disk may not be connected.
func StagingDir(s *settings.Settings) (string, error) {
	for _, p := range s.Validate() { // Links and mounts can have changed since they were read.
		if strings.HasPrefix(p.Key, "storage.") {
			return "", p
		}
	}
	dir, err := s.StagingDir()
	if err == nil && s.Storage.StagingDir == "" {
		err = os.MkdirAll(dir, 0o700)
	}
	return dir, err
}

// Tests replace this.
var freeSpace = freeBytes

// Build writes the file into the staging folder and checks it. If that fails, or ctx ends,
// nothing is left there. progress can be nil.
func (p *Plan) Build(ctx context.Context, staging string, progress func(Progress)) (b *Built, err error) {
	if progress == nil {
		progress = func(Progress) {}
	}
	if err := errors.Join(p.Err(), p.unchanged()); err != nil {
		return nil, err
	}
	if s, err := os.Stat(staging); err != nil || !s.IsDir() || !filepath.IsAbs(staging) {
		return nil, fmt.Errorf("The staging folder %s is not there. Is its disk connected?", staging)
	}
	free, err := freeSpace(staging)
	if err != nil {
		return nil, fmt.Errorf("It cannot be read how much space the staging folder has: %w", err)
	}
	if need := p.Size + p.Size/50 + 32<<20; free < need {
		return nil, fmt.Errorf("The staging folder has %s free, and the file needs about %s", gigabytes(free), gigabytes(need))
	}
	// With a dot in front and this end no list takes it for a video.
	path := filepath.Join(staging, fmt.Sprintf(".frankenmux-%d-%d.part", os.Getpid(), time.Now().UnixNano()))
	defer func() {
		if err != nil {
			os.Remove(path)
			if ctx.Err() != nil {
				err = ctx.Err()
			}
		}
	}()
	to, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o666)
	if err != nil {
		return nil, fmt.Errorf("The staging folder cannot be written to: %w", err)
	}
	to.Close()
	if err := p.write(ctx, path, progress); err != nil {
		return nil, err
	}
	if err := cleanup.Settle(path); err != nil {
		return nil, fmt.Errorf("The new file could not be written: %w", err)
	}
	if err := p.check(ctx, path, func(done float64) { progress(Progress{true, done}) }); err != nil {
		if errors.As(err, new(damaged)) {
			return nil, err
		}
		return nil, fmt.Errorf("The new file did not pass the check. %w", err)
	}
	if err := p.unchanged(); err != nil {
		return nil, err
	}
	s, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	return &Built{cleanup.File{Path: path, Size: s.Size(), Time: s.ModTime().UnixNano()}, p}, nil
}

func gigabytes(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) }

// attachment is a font or a cover that comes along.
type attachment struct {
	file *file
	stream
}

// attachments are those of the picture's file, and the fonts for styled subtitles from others.
func (p *Plan) attachments() (fonts, covers []attachment) {
	for i, f := range p.files {
		styled := slices.ContainsFunc(p.Tracks, func(t Planned) bool { return t.file == f && t.stream.Codec == "ass" })
		for _, s := range f.raw.Streams {
			switch {
			case i == 0 && s.cover():
				covers = append(covers, attachment{f, s})
			case s.Type == "attachment" && (i == 0 || styled) &&
				!slices.ContainsFunc(fonts, func(a attachment) bool { return a.Content == s.Content }):
				fonts = append(fonts, attachment{f, s})
			}
		}
	}
	return
}

// write has ffmpeg copy the streams.
func (p *Plan) write(ctx context.Context, path string, progress func(Progress)) error {
	fonts, covers := p.attachments()
	// ffmpeg would make a picture track of a cover, so it gets them as files.
	var coverFiles []string
	defer func() {
		for _, c := range coverFiles {
			os.Remove(c)
		}
	}()
	for i, c := range covers {
		name := fmt.Sprintf("%s.cover%d", path, i)
		coverFiles = append(coverFiles, name)
		if err := run(tool.Command(ctx, ffmpegCommand, "-hide_banner", "-nostdin", "-v", "error", "-y", "-i", "file:"+c.file.Path,
			"-map", "0:"+strconv.Itoa(c.Index), "-c", "copy", "-f", "image2pipe", "file:"+name)); err != nil {
			return fmt.Errorf("The cover could not be copied: %w", err)
		}
	}
	chapters := ""
	if p.pace != 1 && len(p.files[0].raw.Chapters) > 0 {
		chapters = path + ".chapters"
		defer os.Remove(chapters)
		if err := os.WriteFile(chapters, []byte(p.chapters()), 0o600); err != nil {
			return fmt.Errorf("The chapters could not be written: %w", err)
		}
	}
	args := append(p.arguments(fonts, covers, coverFiles, chapters), "-y", "file:"+path)
	var in io.Reader
	filled := make(chan error, 1)
	if len(p.filled()) > 0 {
		r, w := io.Pipe()
		in = r
		ctx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			err := p.fill(ctx, w)
			filled <- err
			w.CloseWithError(err)
		}()
		defer func() {
			stop()
			r.Close()
			<-done
		}()
	}
	err := lines(ctx, args, in, nil, func(line string) error {
		if us, ok := strings.CutPrefix(line, "out_time_us="); ok && p.length > 0 {
			if n, err := strconv.ParseFloat(us, 64); err == nil {
				progress(Progress{false, min(1, max(0, n/1e6/p.length))})
			}
		}
		return nil
	})
	if err != nil {
		select {
		case cause := <-filled:
			err = cmp.Or(cause, err) // Without its input the other ffmpeg only says that it had none.
		default:
		}
	}
	if err != nil && strings.Contains(err.Error(), "No space left") {
		return errors.New("The disk of the staging folder is full")
	}
	if err != nil {
		return fmt.Errorf("The file could not be built: %w", err)
	}
	return nil
}

// inputs is the files that something is read from: a version is none if only the subtitles beside
// it are used.
func (p *Plan) inputs() (out []*file) {
	for _, f := range p.files {
		if slices.ContainsFunc(p.Tracks, func(t Planned) bool { return t.file == f }) {
			out = append(out, f)
		}
	}
	return out
}

// offset is what ffmpeg adds to the times of a file, before it multiplies them by its pace.
func (p *Plan) offset(f *file) float64 { return f.lead/p.paceOf(f) - f.start }

// input has ffmpeg read a file with its times where they belong, as near as one number can do that.
func (p *Plan) input(f *file) []string {
	args := []string{"-itsoffset", strconv.FormatFloat(p.offset(f), 'f', 6, 64)}
	if k := p.paceOf(f); k != 1 {
		args = append(args, "-itsscale", strconv.FormatFloat(k, 'g', -1, 64))
	}
	return append(args, "-i", "file:"+f.Path)
}

// arguments is everything for ffmpeg but the name of the new file. Tracks with silence in them come
// from the pipe, and chapters at another speed from a file.
func (p *Plan) arguments(fonts, covers []attachment, coverFiles []string, chapters string) []string {
	args := []string{"-nostats", "-progress", "pipe:1", "-stats_period", "0.5", "-copyts"}
	inputs := p.inputs()
	for _, f := range inputs {
		args = append(args, p.input(f)...)
	}
	extra, chaptersFrom := len(inputs), 0
	if chapters != "" {
		args = append(args, "-f", "ffmetadata", "-i", "file:"+chapters)
		chaptersFrom, extra = extra, extra+1
	}
	ready := 0
	if len(p.filled()) > 0 {
		args = append(args, "-f", "matroska", "-i", "pipe:0")
	}
	pick := func(f *file, s stream) {
		args = append(args, "-map", fmt.Sprintf("%d:%d", slices.Index(inputs, f), s.Index))
	}
	for _, t := range p.Tracks {
		if len(t.holes) > 0 {
			args = append(args, "-map", fmt.Sprintf("%d:%d", extra, ready))
			ready++
			continue
		}
		pick(t.file, t.stream)
	}
	for _, a := range fonts {
		pick(a.file, a.stream)
	}
	args = append(args, "-c", "copy", "-copyinkf", "-copypriorss", "1", "-map_chapters", strconv.Itoa(chaptersFrom), "-map_metadata", "0",
		"-metadata", "major_brand=", "-metadata", "minor_version=", "-metadata", "compatible_brands=")
	if r := p.rate(); p.pace != 1 && r > 0 {
		args = append(args, "-r:0", strconv.FormatFloat(r/p.pace, 'f', -1, 64))
	}
	for i, t := range p.Tracks {
		n := strconv.Itoa(i)
		if t.Kind != Picture && len(t.holes) == 0 {
			args = append(args, "-bsf:"+n, t.shifts.filter(t.file.lead, p.paceOf(t.file)))
		}
		for _, tag := range t.tags() {
			args = append(args, "-metadata:s:"+n, tag[0]+"="+tag[1])
		}
		args = append(args, "-disposition:"+n, t.flags())
	}
	for i, c := range covers {
		n := strconv.Itoa(len(p.Tracks) + len(fonts) + i)
		name, mime := c.Tags["filename"], c.Tags["mimetype"]
		if mime == "" {
			mime = map[string]string{"png": "image/png", "webp": "image/webp", "gif": "image/gif", "bmp": "image/bmp"}[c.Codec]
		}
		if mime == "" {
			mime = "image/jpeg"
		}
		if name == "" {
			name = "cover." + strings.Replace(strings.TrimPrefix(mime, "image/"), "jpeg", "jpg", 1)
		}
		args = append(args, "-attach", coverFiles[i], "-metadata:s:"+n, "mimetype="+mime, "-metadata:s:"+n, "filename="+name)
	}
	// Dolby Vision's description of itself counts as unofficial, and nothing is flagged as a
	// default that was not chosen.
	return append(args, "-strict", "unofficial", "-default_mode", "passthrough", "-avoid_negative_ts", "disabled", "-f", "matroska")
}

// tags are those that the track does not bring along itself. One that was in a merged file
// before keeps where it came from first.
func (t Planned) tags() (out [][2]string) {
	if t.stream.Tags[fileTag] == "" {
		out = append(out, [2]string{fileTag, filepath.Base(cleanup.Original(t.in()))}, [2]string{groupTag, t.Group})
	}
	if t.said.Language != "" {
		out = append(out, [2]string{"language", t.said.Language})
	}
	if t.said.Title != "" {
		out = append(out, [2]string{"title", t.said.Title})
	}
	return out
}

// flags is the track's own, with what was chosen.
func (t Planned) flags() string {
	out := "-default"
	if t.Default {
		out = "+default"
	}
	for _, f := range []struct {
		name string
		set  bool
	}{{"comment", t.Kind == Commentary}, {"forced", t.said.Forced}, {"hearing_impaired", t.said.SDH}} {
		if f.set {
			out += "+" + f.name
		}
	}
	return out
}

// seconds is a time as ffmpeg takes it.
func seconds(t float64) string { return strconv.FormatFloat(math.Max(0, t), 'f', 3, 64) }
