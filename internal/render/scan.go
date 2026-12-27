// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	gosync "sync"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// The full scan (probe in probe.go) reads every packet. It is optional once the
// sampled check has run, so it is run as a background job that gets out of the
// way of playback: at low CPU priority, and, while the pair is playing, stopped
// for most of every second so the link and the disk serve the player first.
// While paused it runs flat out.
const (
	scanRunWhilePlaying  = 250 * time.Millisecond // Running part of each cycle during playback.
	scanStopWhilePlaying = 750 * time.Millisecond // Stopped part: a quarter duty.
)

// throttleStatus records whether the background scan's throttling took effect.
// A failure (cannot lower priority, cannot suspend) means the scan runs flat out
// and does not yield to playback; the window and the console say so. Safe for
// concurrent use: the scan goroutine writes, the render loop reads.
type throttleStatus struct {
	mu     gosync.Mutex
	priErr error
	susErr error
}

func (t *throttleStatus) setPriority(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.priErr == nil {
		t.priErr = err
	}
}

func (t *throttleStatus) setSuspend(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.susErr == nil {
		t.susErr = err
	}
}

// Problem is "" when throttling works, else why it does not. Failing to suspend
// is the one that matters for yielding to playback; low priority alone does not
// give the link back.
func (t *throttleStatus) Problem() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var parts []string
	if t.susErr != nil {
		parts = append(parts, "cannot pause the scan during playback: "+t.susErr.Error())
	}
	if t.priErr != nil {
		parts = append(parts, "cannot lower its priority: "+t.priErr.Error())
	}
	return strings.Join(parts, "; ")
}

// Yielding reports whether the scan can still be paused during playback.
func (t *throttleStatus) Yielding() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.susErr == nil
}

// errors returns the first failure of each kind, nil if none.
func (t *throttleStatus) errors() (priority, suspend error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.priErr, t.susErr
}

// throttleReporter turns the shared throttleStatus into console lines and the
// window's flag. The state (yielding or not) is read afresh on every poll; the
// lines are reported once per failure kind, so a priority warning never hides a
// suspension failure that comes later, whichever side's scan it came from.
type throttleReporter struct {
	priorityReported, suspendReported bool
	yielded                           bool // The last poll saw yielding broken.
}

// poll returns the console lines for failures not reported before, whether the
// scan is currently unable to yield to playback, and whether that just became true.
func (r *throttleReporter) poll(s *throttleStatus) (lines []string, unthrottled, became bool) {
	pri, sus := s.errors()
	if pri != nil && !r.priorityReported {
		r.priorityReported = true
		lines = append(lines, "full-scan warning: could not lower the scan's priority: "+pri.Error(), "full_scan_throttle=priority_inactive")
	}
	if sus != nil && !r.suspendReported {
		r.suspendReported = true
		lines = append(lines, "full-scan warning: could not pause the scan during playback: "+sus.Error(), "full_scan_throttle=yielding_inactive")
	}
	unthrottled = sus != nil
	became = unthrottled && !r.yielded
	r.yielded = unthrottled
	return
}

// reported says whether any failure has been reported.
func (r *throttleReporter) reported() bool { return r.priorityReported || r.suspendReported }

// duty drives a stoppable job: while active() reports playback, it is stopped
// for stop out of every run+stop; otherwise it runs. It returns when done is
// closed or ctx ends, and always leaves the job resumed. If stop or resume
// fails it gives up pausing (the job is left running) and reports the error
// once through fail.
func duty(ctx context.Context, done <-chan struct{}, active func() bool, stop, resume func() error, fail func(error), run, off time.Duration) {
	const poll = 20 * time.Millisecond
	stopped, broken := false, false
	set := func(s bool) {
		if s == stopped || broken {
			return
		}
		f := resume
		if s {
			f = stop
		}
		if err := f(); err != nil {
			broken = true
			fail(err)
			if stopped { // Try once more to leave it running.
				_ = resume()
				stopped = false
			}
			return
		}
		stopped = s
	}
	defer func() {
		if stopped {
			_ = resume()
		}
	}()
	wait := func(d time.Duration) bool {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-done:
			return false
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		}
	}
	for !broken {
		if !active() {
			set(false)
			if !wait(poll) {
				return
			}
			continue
		}
		set(false)
		for end := time.Now().Add(run); time.Now().Before(end) && active() && !broken; {
			if !wait(poll) {
				return
			}
		}
		if !active() || broken {
			continue
		}
		set(true)
		for end := time.Now().Add(off); time.Now().Before(end) && active() && !broken; {
			if !wait(poll) {
				return
			}
		}
	}
	<-orDone(ctx, done)
}

// orDone is closed when either ctx ends or done closes: a duty loop that gave up
// still waits for its caller before returning, so the caller's join is uniform.
func orDone(ctx context.Context, done <-chan struct{}) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-done:
		}
		close(out)
	}()
	return out
}

// probeBackground is probe, run as a low-priority job that yields to playback
// while playing() is true. playing may be nil (never yields). status, if not
// nil, records throttling failures.
func probeBackground(ctx context.Context, path string, playing func() bool, status *throttleStatus) (source, error) {
	if status == nil {
		status = &throttleStatus{}
	}
	path, e := filepath.Abs(path)
	if e != nil {
		return source{}, e
	}
	cmd := tool.Command(ctx, "ffprobe", fullScanArgs(path)...)
	out, e := cmd.StdoutPipe()
	if e != nil {
		return source{}, e
	}
	if e := cmd.Start(); e != nil {
		return source{}, e
	}
	job := newBackgroundJob(cmd.Process)
	// The job handle is closed last, after the duty goroutine has exited and
	// resumed the process: a closed Windows handle can be reused at once.
	defer job.close()
	if err := job.lowerPriority(); err != nil {
		status.setPriority(err)
	}
	done := make(chan struct{})
	dutyExited := make(chan struct{})
	if playing != nil {
		go func() {
			defer close(dutyExited)
			duty(ctx, done, playing, job.stop, job.resume, status.setSuspend, scanRunWhilePlaying, scanStopWhilePlaying)
		}()
	} else {
		close(dutyExited)
	}
	b, rerr := io.ReadAll(out)
	close(done)
	<-dutyExited
	if werr := cmd.Wait(); werr != nil || rerr != nil {
		if ctx.Err() != nil {
			return source{}, ctx.Err()
		}
		if werr != nil {
			return source{}, werr
		}
		return source{}, rerr
	}
	return packetSource(b)
}
