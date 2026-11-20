// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// ComparatorName is the program `pair open` launches (with ".exe" on Windows).
const ComparatorName = "frankenmux-wipe"

// ErrComparatorNotFound is returned when the comparator is neither next to the
// running executable nor on PATH.
var ErrComparatorNotFound = errors.New("comparator not found")

// Env is where LocateComparator looks. The zero value uses the running
// executable and PATH; tests replace the functions.
type Env struct {
	Executable func() (string, error)
	LookPath   func(string) (string, error)
	GOOS       string
}

// LocateComparator finds the comparator. A non-empty override is the user's
// explicit choice (a path, or a name looked up on PATH) and is not second-guessed.
// Otherwise it looks in the directory of the running executable (and of that
// executable with symlinks resolved), then on PATH.
func (e Env) LocateComparator(override string) (string, error) {
	lookPath := e.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if override != "" {
		p, err := lookPath(override)
		if err != nil {
			return "", fmt.Errorf("%w: --comparator %q: %v", ErrComparatorNotFound, override, err)
		}
		return abs(p), nil
	}
	goos := e.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	name := ComparatorName
	if goos == "windows" {
		name += ".exe"
	}
	exe := e.Executable
	if exe == nil {
		exe = os.Executable
	}
	var searched []string
	if self, err := exe(); err == nil {
		dirs := []string{filepath.Dir(self)}
		if real, err := filepath.EvalSymlinks(self); err == nil && filepath.Dir(real) != dirs[0] {
			dirs = append(dirs, filepath.Dir(real))
		}
		for _, d := range dirs {
			cand := filepath.Join(d, name)
			if usable(cand, goos) {
				return cand, nil
			}
			searched = append(searched, d)
		}
	}
	if p, err := lookPath(ComparatorName); err == nil {
		return abs(p), nil
	}
	where := "PATH"
	if len(searched) > 0 {
		where = fmt.Sprintf("%q or on PATH", searched[0])
	}
	return "", fmt.Errorf("%w: %s is not next to frankenmux (looked in %s); build it with `make wipe` and put it there or on PATH", ErrComparatorNotFound, name, where)
}

func abs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// usable reports whether path is a regular file that can be executed.
func usable(path, goos string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return goos == "windows" || fi.Mode()&0o111 != 0
}

// Process is a started comparator.
type Process struct {
	cmd      *exec.Cmd
	done     chan error // buffered: the reaper never blocks if nobody waits
	detached bool
}

// Start starts the comparator with the two paths as arguments and returns as
// soon as it has started. There is no shell: path is the program and args are
// its arguments, passed as given.
//
// With wait false the comparator is detached (its own session or process group,
// no standard streams) and keeps running after frankenmux exits; it does not
// depend on any context of the caller. With wait true its stdout and stderr go
// to the given writers and Wait reports when it exits. Either way the child is
// reaped by this process.
func Start(path string, args []string, wait bool, stdout, stderr io.Writer) (*Process, error) {
	cmd := exec.Command(path, args...)
	if wait {
		cmd.Stdout, cmd.Stderr = stdout, stderr
		// A grandchild that keeps the pipes open must not hold Wait forever
		// after the comparator itself is gone.
		cmd.WaitDelay = 2 * time.Second
	} else {
		detach(cmd)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, done: make(chan error, 1), detached: !wait}
	go func() { p.done <- cmd.Wait() }()
	return p, nil
}

// StopGrace is how long Wait gives the comparator to exit after it was asked to
// before it is killed.
const StopGrace = 3 * time.Second

// Wait waits for an attached comparator to exit and returns its exit error. If
// ctx is cancelled first it asks the comparator to stop (an interrupt; Windows
// cannot send one to a process that is not on our console, so there it kills at
// once), kills it after grace, always reaps it, and returns ctx's error. For a
// detached comparator it returns nil at once.
func (p *Process) Wait(ctx context.Context, grace time.Duration) error {
	if p.detached {
		return nil
	}
	select {
	case err := <-p.done:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	case <-ctx.Done():
	}
	if err := p.cmd.Process.Signal(os.Interrupt); err != nil {
		_ = p.cmd.Process.Kill()
	} else {
		select {
		case <-p.done:
			return ctx.Err()
		case <-time.After(grace):
			_ = p.cmd.Process.Kill()
		}
	}
	<-p.done
	return ctx.Err()
}
