// SPDX-License-Identifier: GPL-3.0-or-later

package radarr

import (
	"errors"
	"time"
)

// Radarr is told of files that this program has placed, renamed or deleted, so that it does not
// judge the film by the old file until its own daily rescan (issue 182). That rescan is also
// what catches everything that fails here, so nothing is tried twice.

const (
	usualQuiet = 5 * time.Second // After the last change, so that several become one request.
	quitWait   = 2 * time.Second // For what is still waiting when the program ends.
)

// change is a file that is not as Radarr knows it, with the names of the other versions.
type change struct {
	file   string
	others []string
}

// Changed says that a file was placed, renamed or deleted. It returns at once; a little after
// the last change Radarr is asked to rescan the films. others are the files of the other
// versions, which can have the ID of the film in their names.
func (r *Radarr) Changed(file string, others []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.config.On || r.closed {
		return
	}
	r.waiting = append(r.waiting, change{file, otherNames(file, others)})
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(r.quiet, r.rescan)
}

// Failure is why Radarr could not be told of a change, for the person, or "". It says it once.
func (r *Radarr) Failure() (text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	text, r.failure = r.failure, ""
	return text
}

// rescan sends what is waiting.
func (r *Radarr) rescan() {
	r.sending.Lock()
	defer r.sending.Unlock()
	r.mu.Lock()
	changes, k, on := r.waiting, r.connection, r.config.On
	r.waiting = nil
	r.mu.Unlock()
	if !on || len(changes) == 0 {
		return
	}
	if err := k.rescan(changes); err != nil && k.ctx.Err() == nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.failure = err.Error() + " Radarr will find the changed files at its daily rescan."
	}
}

// rescan asks for each film once. A film that Radarr does not know is no error.
func (k *connection) rescan(changes []change) (failed error) {
	k.one.Lock()
	defer k.one.Unlock()
	asked := map[int]bool{}
	for _, c := range changes {
		f, err := k.find(c.file, c.others)
		if err == nil && !asked[f.ID] {
			asked[f.ID] = true
			err = k.client.rescan(k.ctx, f.ID)
		}
		if _, ok := errors.AsType[unknownFilm](err); ok || err == nil {
			continue
		}
		failed = err
		if _, ok := errors.AsType[unreachable](err); ok {
			break // It would be the same for the others.
		}
	}
	return failed
}

// Close sends what is still waiting if that is quick, and ends everything else.
func (r *Radarr) Close() {
	r.mu.Lock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
	}
	r.mu.Unlock()
	sent := make(chan struct{})
	go func() { defer close(sent); r.rescan() }() // Also waits for one that is under way.
	select {
	case <-sent:
	case <-time.After(quitWait):
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancel()
}
