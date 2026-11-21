// SPDX-License-Identifier: GPL-3.0-or-later

//go:build !windows

package render

import (
	"errors"
	"os"
	"syscall"
)

// backgroundJob adjusts a child process's scheduling: nice 19, and SIGSTOP and
// SIGCONT to pause it.
type backgroundJob struct{ p *os.Process }

func newBackgroundJob(p *os.Process) *backgroundJob { return &backgroundJob{p} }

func (j *backgroundJob) lowerPriority() error {
	return syscall.Setpriority(syscall.PRIO_PROCESS, j.p.Pid, 19)
}

// A process that already exited is not a failure of throttling.
func signalJob(p *os.Process, sig os.Signal) error {
	if err := p.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func (j *backgroundJob) stop() error   { return signalJob(j.p, syscall.SIGSTOP) }
func (j *backgroundJob) resume() error { return signalJob(j.p, syscall.SIGCONT) }
func (j *backgroundJob) close()        {}
