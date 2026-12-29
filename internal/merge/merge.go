// SPDX-License-Identifier: GPL-3.0-or-later

// Package merge makes the final file of a title: the picture of one version with the sound,
// commentary and subtitles that were kept of any of them (issue 150).
//
// Make plans it and proposes a name, Plan.Build copies the streams into a file in the
// staging folder and checks it against the originals, and Built.Place moves it to where it
// belongs. Nothing is ever encoded, and the originals are only read. docs/merge.md has how
// the check works. Errors and refusals are sentences for the person.
package merge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/subfiles"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

// Kind is what a track is in the new file.
type Kind int

const (
	Picture Kind = iota
	Sound
	Commentary
	Subtitles
)

func (k Kind) String() string {
	return [...]string{"picture", "sound", "commentary", "subtitles"}[k]
}

// Track is one kept track.
type Track struct {
	File     string // The version.
	Separate string // The file with subtitles beside it that the track is in; "" for the version itself.
	Index    int    // Which of the sound tracks or subtitles of that, from 0.
	// Sync is the version's time for each moment of the picture, as the search and the hand
	// sync have it. Without segments the two run alike, as tracks of the picture's own file do.
	Sync    timeline.TimeMap
	Nudge   int // Milliseconds that it was moved by hand; more is later.
	Default bool
}

// in is the file that has the track.
func (t Track) in() string { return cmp.Or(t.Separate, t.File) }

// Job is what the person has chosen. The tracks get into the file in this order.
type Job struct {
	Picture    string
	Sound      []Track
	Commentary []Track
	Subtitles  []Track
}

// Planned is a track with what was found out about it.
type Planned struct {
	Track
	Kind    Kind
	Format  string // Such as DTS 5.1.
	Group   string // Who made it, "" if that is not known.
	Refused string // Why it cannot be done without encoding, "" if it can.

	version *file
	file    *file // The same, or the separate one.
	stream  stream
	shifts  shifts
	holes   []silence
	// What the name of a separate file says about it, since the file cannot.
	said subfiles.Track
}

// Plan is what will be built.
type Plan struct {
	Name     string // Proposed; Built.Place takes the one that the person wants.
	Size     int64  // About how many bytes it will have.
	Warnings []string
	Tracks   []Planned // The picture first.

	files  []*file // The picture's first. A version is also in it if only a file beside it is used.
	length float64 // Of the picture at its new speed, 0 if unknown.
	pace   float64 // How many times as long the picture takes as in its file.
}

// file is one of the originals.
type file struct {
	cleanup.File
	media  media.Source
	raw    rawProbe
	start  float64 // The first time stamp in it. All times here count from it.
	lead   float64 // What ffmpeg adds to its times when it reads it, besides taking off start and changing the speed.
	groups []string

	separate bool // It has subtitles for the version it lies beside.
}

// Err is why the plan cannot be built, or nil.
func (p *Plan) Err() error {
	for _, t := range p.Tracks {
		if t.Refused != "" {
			return fmt.Errorf("The %s from %s cannot be used. %s", t.Kind, filepath.Base(t.in()), t.Refused)
		}
	}
	return nil
}

// Versions is every version that something is taken from, as it was planned. Once the new file is
// in its place nothing of them is needed any more.
func (p *Plan) Versions() (out []cleanup.File) {
	for _, t := range p.Tracks {
		if !slices.Contains(out, t.version.File) {
			out = append(out, t.version.File)
		}
	}
	return out
}

// Make plans the file. It reads the headers of the originals, and short stretches where sound
// is cut. An error means that there is no plan; a track that cannot be used is in the plan
// with the reason.
func Make(ctx context.Context, job Job) (*Plan, error) {
	p := &Plan{}
	if err := p.picture(ctx, job); err != nil {
		return nil, err
	}
	p.length = p.files[0].media.Container.Duration.Or(0)
	p.settle(job)
	if err := p.tracks(ctx, job, p.track); err != nil {
		return nil, err
	}
	p.leads()
	p.Name = p.name()
	if err := CheckName(p.Name); err != nil {
		p.warn("%s", err)
	}
	p.Size = p.size(ctx)
	return p, ctx.Err()
}

// Name is what Plan.Name will be. It needs no Sync, so it is there before the versions are lined
// up: only the headers of the originals are read.
func Name(ctx context.Context, job Job) (string, error) {
	p := &Plan{}
	if err := errors.Join(p.picture(ctx, job), ctx.Err()); err != nil {
		return "", err
	}
	if err := p.tracks(ctx, job, p.found); err != nil {
		return "", err
	}
	return p.name(), ctx.Err()
}

// picture puts the picture into the plan.
func (p *Plan) picture(ctx context.Context, job Job) error {
	pic, err := p.open(ctx, job.Picture, false)
	if err != nil {
		return err
	}
	if len(pic.media.Video) == 0 {
		return fmt.Errorf("There is no picture in %s", filepath.Base(job.Picture))
	}
	video := Planned{Track: Track{File: job.Picture, Default: true}, Kind: Picture, version: pic, file: pic}
	video.stream, _ = pic.raw.nth("video", 0)
	video.Group = strings.Join(video.groups(), "+")
	video.Format = codecWord(video.stream.Codec)
	p.Tracks = append(p.Tracks, video)
	return nil
}

// tracks puts all others into it, as plan makes them.
func (p *Plan) tracks(ctx context.Context, job Job, plan func(context.Context, Kind, Track) (Planned, error)) error {
	for _, part := range []struct {
		kind   Kind
		tracks []Track
	}{{Sound, job.Sound}, {Commentary, job.Commentary}, {Subtitles, job.Subtitles}} {
		for _, t := range part.tracks {
			planned, err := plan(ctx, part.kind, t)
			if err != nil {
				return err
			}
			p.Tracks = append(p.Tracks, planned)
		}
	}
	return nil
}

func (p *Plan) warn(format string, a ...any) {
	p.Warnings = append(p.Warnings, fmt.Sprintf(format, a...))
}

// open reads the headers of a file, once.
func (p *Plan) open(ctx context.Context, path string, separate bool) (*file, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(p.files, func(f *file) bool { return f.Path == path }); i >= 0 {
		return p.files[i], nil
	}
	s, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read: %w", filepath.Base(path), err)
	}
	f := &file{File: cleanup.File{Path: path, Size: s.Size(), Time: s.ModTime().UnixNano()}, groups: groupsOf(path), separate: separate}
	if f.media, err = media.Probe(ctx, path); err == nil {
		f.raw, err = probe(ctx, path)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s cannot be read: %w", filepath.Base(path), err)
	}
	if !separate { // Those are counted from 0: what ffmpeg gives as their start is the first line.
		f.start = f.media.Container.Start.Or(0)
	}
	p.files = append(p.files, f)
	return f, nil
}

// found is a track with what its file says of it.
func (p *Plan) found(ctx context.Context, kind Kind, t Track) (Planned, error) {
	out := Planned{Track: t, Kind: kind}
	f, err := p.open(ctx, t.File, false)
	if err != nil {
		return out, err
	}
	out.version = f
	if t.Separate != "" {
		if f, err = p.open(ctx, t.Separate, true); err != nil {
			return out, err
		}
		if said := subfiles.Read(t.Separate, t.File); t.Index < len(said) {
			out.said = said[t.Index]
			out.said.Language, _ = settings.LanguageCode(out.said.Language) // Matroska has three letters.
		}
	}
	out.file = f
	what := "audio"
	if kind == Subtitles {
		what = "subtitle"
	}
	s, ok := f.raw.nth(what, t.Index)
	if !ok {
		return out, fmt.Errorf("%s does not have %s track %d", filepath.Base(t.in()), kind, t.Index+1)
	}
	out.stream = s
	out.Group = strings.Join(out.groups(), "+")
	if kind == Subtitles {
		out.Format = strings.ToUpper(cmp.Or(map[string]string{"subrip": "srt", "hdmv_pgs_subtitle": "pgs", "dvd_subtitle": "vobsub"}[s.Codec], s.Codec))
	} else {
		out.Format = soundWords(f.media.Audio[t.Index])
	}
	return out, nil
}

// track is that with what has to be done to it.
func (p *Plan) track(ctx context.Context, kind Kind, t Track) (Planned, error) {
	out, err := p.found(ctx, kind, t)
	if err != nil {
		return out, err
	}
	f, s := out.file, out.stream
	if out.Refused = holds(kind, s.Codec); out.Refused == "" && t.Separate != "" {
		out.Refused = readable(f)
	}
	if out.Refused != "" {
		return out, nil
	}

	m, err := t.sync(p.length / p.pace)
	if err != nil {
		return out, fmt.Errorf("The sync of %s cannot be used: %w", filepath.Base(t.File), err)
	}
	m = stretched(m, p.pace)
	m = m.Shifted(-m.Scale * float64(t.Nudge) / 1000)
	if kind == Subtitles {
		out.shifts = subtitleShifts(m, p.length, holdsUntilNext[s.Codec])
		return out, nil
	}
	if m.Scale != 1 {
		out.Refused = "This sound runs at another speed than the default sound, and that cannot be changed without encoding it again."
		return out, nil
	}
	out.shifts, out.holes, out.Refused, err = soundShifts(ctx, f, s, m, p.length)
	if err == nil && out.Refused == "" {
		p.reach(&out)
	}
	return out, err
}

// reach warns of a sound track that does not go on for as long as the picture.
func (p *Plan) reach(t *Planned) {
	const much = 5.
	long, ok := t.file.media.Container.Duration.Get()
	if !ok || p.length == 0 || len(t.shifts) == 0 {
		return
	}
	first, last := t.shifts[0], t.shifts[len(t.shifts)-1]
	begins := first.at(max(first.lo, t.stream.start-t.file.start))
	if begins > much {
		p.warn("The %s from %s begins %.0f seconds after the picture", t.Kind, filepath.Base(t.File), begins)
	}
	missing := p.length - last.at(min(long, last.hi))
	if missing > much {
		p.warn("The %s from %s ends %.0f seconds before the picture", t.Kind, filepath.Base(t.File), missing)
	}
	quiet := max(0, begins) + max(0, missing)
	for _, s := range t.holes {
		long := s.end() - s.at
		quiet += long
		if long < 1 {
			p.warn("No sound for %.1f seconds at %s%s (%s from %s)", long, clock(s.at), tenth(s.at), t.Kind, filepath.Base(t.File))
		} else {
			p.warn("No sound from %s to %s (%s from %s)", clock(s.at+.5), clock(s.end()+.5), t.Kind, filepath.Base(t.File))
		}
	}
	if part := quiet / p.length; part > .05 {
		p.warn("The %s from %s would be silent for %.0f%% of the film", t.Kind, filepath.Base(t.File), part*100)
	}
}

// leads has ffmpeg read each file about where its tracks belong. It writes what it has read
// at about the same time together, so without this a track with a large offset would be
// far from its pictures in the file.
func (p *Plan) leads() {
	for _, f := range p.files[1:] {
		for _, t := range p.Tracks {
			if t.file == f && len(t.shifts) > 0 {
				f.lead = math.Round(-t.shifts[0].shift/t.shifts[0].scale*1e3) / 1e3
				break
			}
		}
	}
}

// matroska is what ffmpeg can copy into the new file as it is.
var matroska = map[Kind][]string{
	Sound: {"ac3", "eac3", "dts", "truehd", "mlp", "aac", "flac", "alac", "mp3", "mp2", "opus", "vorbis",
		"pcm_s16le", "pcm_s24le", "pcm_s32le", "pcm_f32le", "pcm_s16be", "pcm_s24be", "pcm_s32be"},
	Subtitles: {"subrip", "ass", "webvtt", "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle"},
}

// holdsUntilNext is the subtitles that stay on the screen until the next packet takes them away.
var holdsUntilNext = map[string]bool{"hdmv_pgs_subtitle": true, "dvb_subtitle": true}

func holds(kind Kind, codec string) string {
	if kind == Commentary {
		kind = Sound
	}
	if slices.Contains(matroska[kind], codec) {
		return ""
	}
	if codec == "mov_text" {
		return "These subtitles are of the kind that only MP4 files can have. An MKV file cannot take them as they are."
	}
	return fmt.Sprintf("An MKV file cannot take its format (%s) as it is.", codec)
}

// readable refuses a text file in an old encoding: which one it is could only be guessed.
func readable(f *file) string {
	if f.Size > 32<<20 || !slices.Contains([]string{".srt", ".ass", ".ssa", ".vtt"}, strings.ToLower(filepath.Ext(f.Path))) {
		return ""
	}
	b, err := os.ReadFile(f.Path)
	if err != nil || utf8.Valid(b) || strings.HasPrefix(string(b), "\xff\xfe") || strings.HasPrefix(string(b), "\xfe\xff") {
		return "" // ffmpeg reads UTF-16 with its mark, and says so if it cannot read the file.
	}
	return "This text file is not saved as UTF-8, so its accented letters would be lost. Save it as UTF-8 first."
}

// size is an estimate: the picture's file without its other tracks, and those that come in.
func (p *Plan) size(ctx context.Context) int64 {
	bytes := func(f *file, s stream) float64 {
		rate := s.rate(f.media)
		if rate == 0 {
			rate = sampledRate(ctx, f, s)
		}
		return rate / 8 * f.media.Container.Duration.Or(p.length)
	}
	pic := p.files[0]
	total := float64(pic.Size)
	for _, s := range pic.raw.Streams {
		if s.Type == "audio" && !slices.ContainsFunc(p.Tracks, func(t Planned) bool { return t.file == pic && t.stream.Index == s.Index }) {
			total -= bytes(pic, s)
		}
	}
	for _, t := range p.Tracks {
		if t.file != pic && t.Kind != Subtitles { // Those are too small to matter.
			total += bytes(t.file, t.stream)
		}
	}
	return int64(max(total, float64(pic.Size)/10))
}

// unchanged makes sure that the originals are those that were planned with.
func (p *Plan) unchanged() error {
	for _, f := range p.files {
		s, err := os.Stat(f.Path)
		if err != nil || s.Size() != f.Size || s.ModTime().UnixNano() != f.Time {
			return errors.New(filepath.Base(f.Path) + " has changed since this was planned")
		}
	}
	return nil
}
