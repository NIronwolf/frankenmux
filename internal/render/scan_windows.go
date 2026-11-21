// SPDX-License-Identifier: GPL-3.0-or-later

//go:build windows

package render

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// backgroundJob adjusts a child process's scheduling: idle priority class, and
// NtSuspendProcess / NtResumeProcess to pause it. The handle is owned by the
// caller, which closes it only after every stop and resume has returned.
type backgroundJob struct {
	h       windows.Handle
	openErr error
}

var (
	ntdll       = windows.NewLazySystemDLL("ntdll.dll")
	ntSuspend   = ntdll.NewProc("NtSuspendProcess")
	ntResumeJob = ntdll.NewProc("NtResumeProcess")
)

func newBackgroundJob(p *os.Process) *backgroundJob {
	h, err := windows.OpenProcess(windows.PROCESS_SET_INFORMATION|windows.PROCESS_SUSPEND_RESUME, false, uint32(p.Pid))
	if err != nil {
		return &backgroundJob{openErr: err}
	}
	return &backgroundJob{h: h}
}

func (j *backgroundJob) lowerPriority() error {
	if j.h == 0 {
		return j.openErr
	}
	return windows.SetPriorityClass(j.h, windows.IDLE_PRIORITY_CLASS)
}

// ntCall runs an ntdll process call; a nonzero NTSTATUS is a failure.
func (j *backgroundJob) ntCall(p interface {
	Call(...uintptr) (uintptr, uintptr, error)
}, what string) error {
	if j.h == 0 {
		return j.openErr
	}
	if st, _, _ := p.Call(uintptr(j.h)); st != 0 {
		return fmt.Errorf("%s failed: NTSTATUS %#x", what, st)
	}
	return nil
}

func (j *backgroundJob) stop() error   { return j.ntCall(ntSuspend, "NtSuspendProcess") }
func (j *backgroundJob) resume() error { return j.ntCall(ntResumeJob, "NtResumeProcess") }
func (j *backgroundJob) close() {
	if j.h != 0 {
		_ = windows.CloseHandle(j.h)
	}
}
