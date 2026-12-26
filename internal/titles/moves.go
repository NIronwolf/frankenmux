// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"
	"errors"
	"slices"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// Moves into the main library run in the background, one after the other. A move can be a
// copy of many gigabytes, and the person goes on meanwhile.

// Moving is what the moves are doing now.
type Moving struct {
	File    File // The one that is being moved; without a path if none is.
	Percent int  // Of the reading: a copy is read twice, to write and to compare it.
	Waiting int  // How many come after it.
	Ended   int  // How many have ended in this run, one way or the other.
}

// Move is one that has ended.
type Move struct {
	From File
	cleanup.Moved
	Err error // context.Canceled if the person stopped it.
}

// moves is guarded by the library's lock.
type moves struct {
	now     File
	percent int
	cancel  context.CancelFunc
	waiting []File
	ended   []Move
	closed  bool
}

func (m *moves) has(path string) bool {
	return m.now.Path == path || slices.ContainsFunc(m.waiting, func(f File) bool { return f.Path == path })
}

// Move has a version moved into the main library, after those asked for before.
func (l *Library) Move(f File) {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := &l.moves
	if m.closed || f.Path == "" || m.has(f.Path) || l.held[f.Path] > 0 {
		return
	}
	m.waiting = append(m.waiting, f)
	if m.now.Path == "" && len(m.waiting) == 1 {
		l.nextLocked()
	}
}

// nextLocked begins the next move, if there is one.
func (l *Library) nextLocked() {
	m := &l.moves
	m.now, m.percent, m.cancel = File{}, 0, nil
	if len(m.waiting) == 0 || m.closed {
		m.waiting = nil
		return
	}
	f := m.waiting[0]
	m.waiting = slices.Clone(m.waiting[1:])
	ctx, cancel := context.WithCancel(l.ctx)
	m.now, m.cancel = f, cancel
	l.jobs.Go(func() {
		defer cancel()
		progress := func(p cleanup.Progress) {
			done := p.Done
			if p.Comparing {
				done += p.Size
			}
			l.mu.Lock()
			l.moves.percent = int(100 * done / max(1, 2*p.Size))
			l.mu.Unlock()
		}
		moved, err := l.move(ctx, f, progress)
		for range 30 { // On Windows, until what was reading the file has ended.
			if !errors.Is(err, cleanup.ErrInUse) || moved.File.Path != "" || ctx.Err() != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
			moved, err = l.move(ctx, f, progress)
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		m.ended = append(m.ended, Move{f, moved, err})
		l.nextLocked()
	})
}

// Moving says what the moves are doing.
func (l *Library) Moving() Moving {
	l.mu.Lock()
	defer l.mu.Unlock()
	m := &l.moves
	return Moving{m.now, m.percent, len(m.waiting), len(m.ended)}
}

// Moves is the moves that have ended, without the first since of them.
func (l *Library) Moves(since int) []Move {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.moves.ended[min(since, len(l.moves.ended)):])
}

// StopMove ends the move that is running; its file stays where it was. With all set those
// that wait are forgotten too.
func (l *Library) StopMove(all bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if all {
		l.moves.waiting = nil
	}
	if l.moves.cancel != nil {
		l.moves.cancel()
	}
}

// busy is why a file cannot be renamed now, or nil.
func (l *Library) busy(path string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.moves.has(path):
		return errMoving
	case l.held[path] > 0:
		return errBuilding
	}
	return nil
}
