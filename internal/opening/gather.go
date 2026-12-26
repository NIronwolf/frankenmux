// SPDX-License-Identifier: GPL-3.0-or-later
package opening

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
)

// Quiet is how long no other file must have come before a window opens.
const Quiet = time.Second

// Gather brings together the files of processes started at about the same time: Windows
// starts one for each file when several are opened. Each leaves a note with its files in
// dir, which is the user's own. The one that gets the lock waits until no note has come
// for quiet, at most five times that, and takes them all; the others are done when their
// note is gone (mine is false). The system drops the lock of a process that ends, and
// old notes do not count, so nothing left behind can stop a later start.
//
// With an error the caller opens the files it has.
func Gather(dir string, paths []string, quiet time.Duration) (all []string, mine bool, err error) {
	own := make([]string, len(paths))
	for i, p := range paths {
		if own[i], err = filepath.Abs(p); err != nil {
			return paths, true, err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return paths, true, err
	}
	b, err := json.Marshal(own)
	if err != nil {
		return paths, true, err
	}
	note := filepath.Join(dir, fmt.Sprintf("%d-%d.json", time.Now().UnixNano(), os.Getpid()))
	// Under its name only once it is complete.
	if err := errors.Join(os.WriteFile(note+".part", b, 0o600), os.Rename(note+".part", note)); err != nil {
		os.Remove(note + ".part")
		return paths, true, err
	}
	var lock *filelock.Lock
	for end := time.Now().Add(10 * quiet); ; {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		lock, err = filelock.Acquire(ctx, filepath.Join(dir, "lock"))
		cancel()
		if _, gone := os.Stat(note); errors.Is(gone, os.ErrNotExist) {
			lock.Release()
			return nil, false, nil
		}
		if err == nil {
			break
		}
		if !errors.Is(err, context.DeadlineExceeded) || time.Now().After(end) {
			if os.Remove(note) != nil { // Taken just now.
				return nil, false, nil
			}
			return paths, true, err
		}
	}
	defer lock.Release()

	notes := func() (out []string) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".json") {
				out = append(out, filepath.Join(dir, e.Name()))
			}
		}
		return
	}
	start := time.Now()
	for seen, last := len(notes()), start; time.Since(last) < quiet && time.Since(start) < 5*quiet; time.Sleep(20 * time.Millisecond) {
		if n := len(notes()); n != seen {
			seen, last = n, time.Now()
		}
	}
	for _, n := range notes() {
		var files []string
		s, e := os.Stat(n)
		b, readErr := os.ReadFile(n)
		if os.Remove(n) != nil || e != nil || readErr != nil || start.Sub(s.ModTime()) > 10*quiet || json.Unmarshal(b, &files) != nil {
			continue
		}
		all = append(all, files...)
	}
	// The order in which the processes got going means nothing.
	slices.Sort(all)
	all = slices.Compact(all)
	if len(all) == 0 {
		return paths, true, nil
	}
	return all, true, nil
}
