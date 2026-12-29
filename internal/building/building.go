// SPDX-License-Identifier: GPL-3.0-or-later

// Package building has the final files built in the background, one after another, while the
// person goes on with other titles (issue 150). Package merge builds and checks a file; this
// one keeps its versions from being renamed meanwhile, puts it into its folder, and lets go of
// what was kept for it.
package building

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/merge"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// Job is a file to be built.
type Job struct {
	Title    string // For the person.
	Plan     *merge.Plan
	Staging  string
	Folder   string // Where it goes, with this Name.
	Proposed bool   // Folder is that of Library.Folder, and is made if it is not there yet.
	Name     string
	// Kept is what was kept of each version when this was asked for. Those of which it is
	// still the same once the file is in its place are let go.
	Kept map[string]titles.Keep
	// About is what the one who asks wants to have with the build. It is passed on in Build.
	About any
}

// State is what is being done.
type State int

const (
	Waiting State = iota
	Building
	Checking
	Placing // Moved to its folder, which is a copy if that is on another disk.
	Done
	Failed
	Cancelled
)

// Ended reports whether nothing more comes.
func (s State) Ended() bool { return s >= Done }

// Build is one of this session, as it is now. It can be compared.
type Build struct {
	ID      int
	Title   string
	Name    string
	Folder  string
	Picture string // The version whose picture it has.
	State   State
	Percent int           // Of all of it, 99 until it has ended.
	Done    float64       // The same in thousandths, up to 1.
	Written float64       // How much of the new file is written, up to 1.
	Left    time.Duration // About how long it still takes, 0 while that is not known.
	Size    int64         // About how large it gets.
	About   any           // Job.About.
	Why     string        // It failed.
	Changed bool          // Of some version something else is kept by now, so that stays.
}

// Path is where the file is once it is done.
func (b Build) Path() string { return filepath.Join(b.Folder, b.Name) }

type build struct {
	Build
	job     Job
	ctx     context.Context
	cancel  context.CancelFunc
	release func()
	begun   bool
}

// Queue is the builds of a session.
type Queue struct {
	lib  *titles.Library
	jobs sync.WaitGroup

	mu      sync.Mutex
	builds  []*build
	ended   []*build // In the order in which they ended.
	running bool
	closed  bool
}

// New needs the library whose titles the files belong to.
func New(lib *titles.Library) *Queue { return &Queue{lib: lib} }

// Add has a file built after those asked for before. id is Build.ID.
func (q *Queue) Add(j Job) (id int, err error) {
	if err := errors.Join(j.Plan.Err(), merge.CheckName(j.Name)); err != nil {
		return 0, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return 0, errors.New("The program is ending")
	}
	for _, b := range q.builds {
		if !b.State.Ended() && strings.EqualFold(b.Path(), filepath.Join(j.Folder, j.Name)) {
			return 0, errors.New("A file with this name is being built already")
		}
	}
	var held []string
	for _, v := range j.Plan.Versions() {
		held = append(held, v.Path)
	}
	release, err := q.lib.Hold(held)
	if err != nil {
		return 0, err
	}
	b := &build{job: j, release: release}
	b.Build = Build{ID: len(q.builds) + 1, Title: j.Title, Name: j.Name, Folder: j.Folder, Picture: j.Plan.Tracks[0].File, Size: j.Plan.Size, About: j.About}
	b.ctx, b.cancel = context.WithCancel(context.Background())
	q.builds = append(q.builds, b)
	if !q.running {
		q.running = true
		q.jobs.Go(q.run)
	}
	return b.ID, nil
}

// run does what is waiting, and ends when nothing is.
func (q *Queue) run() {
	for {
		q.mu.Lock()
		i := slices.IndexFunc(q.builds, func(b *build) bool { return !b.State.Ended() })
		if i < 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		b := q.builds[i]
		b.begun = true
		q.mu.Unlock()
		folder, err := q.build(b)
		b.release()
		q.mu.Lock()
		b.Percent, b.Left = 0, 0
		switch {
		case err == nil:
			b.State, b.Folder, b.Done, b.Written = Done, folder, 1, 1
		case b.ctx.Err() != nil:
			b.State = Cancelled
		default:
			b.State, b.Why = Failed, err.Error()
		}
		b.cancel()
		b.job.Plan = nil
		q.ended = append(q.ended, b)
		q.mu.Unlock()
	}
}

// existing is dir, or what of its path is there already.
func existing(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || dir == filepath.Dir(dir) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}

func (q *Queue) lockPath() string { return filepath.Join(q.lib.Cleaner().Dir, "building.lock") }

// build builds one and puts it into its folder. If that fails nothing is left of it.
func (q *Queue) build(b *build) (folder string, err error) {
	pace := newPace(onOtherDisks(b.job.Staging, existing(b.job.Folder)))
	now := func(s State, part float64) {
		q.mu.Lock()
		defer q.mu.Unlock()
		done, left := pace.step(s, part, time.Now())
		b.State, b.Percent = s, min(99, int(100*done))
		b.Done, b.Left = math.Floor(done*1000)/1000, left
		b.Written = 1
		if s == Building {
			b.Written = math.Floor(min(1, max(0, part))*1000) / 1000
		}
	}
	if err := os.MkdirAll(q.lib.Cleaner().Dir, 0o700); err != nil {
		return "", err
	}
	// Other windows wait for each other too, and Sweep relies on it.
	lock, err := filelock.Acquire(b.ctx, q.lockPath())
	if err != nil {
		return "", err
	}
	defer lock.Release()
	now(Building, 0)
	built, err := b.job.Plan.Build(b.ctx, b.job.Staging, func(p merge.Progress) {
		if p.Checking {
			now(Checking, p.Done)
		} else {
			now(Building, p.Done)
		}
	})
	if err != nil {
		return "", err
	}
	defer q.lib.Placing()()
	folder, made := b.job.Folder, false
	// The groups may have changed since it was proposed.
	if _, err := os.Stat(folder); b.job.Proposed && (errors.Is(err, os.ErrNotExist) || q.lib.OfAnother(b.Picture, folder)) {
		if folder, made, err = q.lib.Folder(b.Picture, true); err != nil {
			built.Discard()
			return "", err
		}
	}
	now(Placing, 0)
	file, err := built.Place(b.ctx, q.lib.Cleaner(), folder, b.job.Name, func(p cleanup.Progress) {
		done := p.Done
		if p.Comparing {
			done += p.Size
		}
		now(Placing, float64(done)/float64(max(1, 2*p.Size)))
	})
	if err != nil {
		built.Discard()
		if made {
			os.Remove(folder) // Which only works on an empty one.
		}
		return "", err
	}
	q.lib.Placed(file.Path)
	changed := q.lib.LetGo(b.job.Kept)
	q.mu.Lock()
	b.Changed = changed
	q.mu.Unlock()
	return folder, nil
}

// Builds is all of this session, in the order they were asked for.
func (q *Queue) Builds() []Build {
	q.mu.Lock()
	defer q.mu.Unlock()
	return snapshots(q.builds)
}

// Ended is those that have ended, one way or the other, without the first since of them.
func (q *Queue) Ended(since int) []Build {
	q.mu.Lock()
	defer q.mu.Unlock()
	return snapshots(q.ended[min(since, len(q.ended)):])
}

func snapshots(builds []*build) []Build {
	out := make([]Build, len(builds))
	for i, b := range builds {
		out[i] = b.Build
	}
	return out
}

// Kept is Job.Kept of a build.
func (q *Queue) Kept(id int) map[string]titles.Keep {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id < 1 || id > len(q.builds) {
		return nil
	}
	return q.builds[id-1].job.Kept
}

// Cancel ends a build, or takes one that waits out. Nothing is left of it.
func (q *Queue) Cancel(id int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id < 1 || id > len(q.builds) {
		return
	}
	b := q.builds[id-1]
	b.cancel()
	if !b.begun && !b.State.Ended() {
		b.State, b.job.Plan = Cancelled, nil
		b.release()
		q.ended = append(q.ended, b)
	}
}

// Close cancels everything and waits until it has ended.
func (q *Queue) Close() {
	q.mu.Lock()
	q.closed = true
	for _, b := range q.builds {
		b.cancel()
	}
	q.mu.Unlock()
	q.jobs.Wait()
}

// leftOver is the names that package merge gives its files while it builds.
var leftOver = regexp.MustCompile(`^\.frankenmux-[0-9]+-[0-9]+\.part(?:\.cover[0-9]+)?$`)

// Sweep deletes what a run that was killed has left in the staging folder. It does nothing
// while another window builds.
func (q *Queue) Sweep(staging string) {
	if os.MkdirAll(q.lib.Cleaner().Dir, 0o700) != nil {
		return
	}
	wait, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	lock, err := filelock.Acquire(wait, q.lockPath())
	if err != nil {
		return
	}
	defer lock.Release()
	entries, _ := os.ReadDir(staging)
	for _, e := range entries {
		if e.Type().IsRegular() && leftOver.MatchString(e.Name()) {
			os.Remove(filepath.Join(staging, e.Name()))
		}
	}
}
