// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#include "native.h"
*/
import "C"
import (
	"fmt"
	"image"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// init runs on the startup thread. Main must be called by the executable's main
// (or TestMain), leaving that thread exclusively available for GLFW dispatch.
func init() { runtime.LockOSThread(); C.bind_startup_thread() }

// mainTasks holds one task so that it is already queued when wake_main's message
// is handled. topTasks are the few that must not run inside a Windows drag.
var (
	mainTasks = make(chan func(), 1)
	topTasks  = make(chan func())
	// pumping is true while Main may be inside pump_events. Main sets it before a
	// last look at mainTasks, and onMain queues before reading it, so a task is
	// always either seen by Main or announced with a message.
	pumping atomic.Bool
)

// frankenmuxMainTask runs a waiting task while Windows' move/size loop keeps Main
// inside pump_events. Every task queued meanwhile posts its own message, so one
// each is enough.
//
//export frankenmuxMainTask
func frankenmuxMainTask() {
	select {
	case f := <-mainTasks:
		f()
	default: // Main took it already
	}
}

func Main(f func() error) error {
	if C.on_startup_thread() == 0 {
		return fmt.Errorf("render.Main must run on the pinned process startup thread")
	}
	done := make(chan error, 1)
	go func() { done <- f() }()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return err
		case f := <-mainTasks:
			f()
		case f := <-topTasks:
			f()
		case <-ticker.C:
			if mainWindow {
				pumping.Store(true)
				frankenmuxMainTask()
				C.pump_events()
				pumping.Store(false)
			}
		}
	}
}

var mainWindow bool // main owner only

// onMain runs f on the window thread and waits for it, also while a window is
// being dragged. f must not dispatch window events on Windows.
func onMain(f func()) {
	done := make(chan struct{})
	mainTasks <- func() { f(); close(done) }
	if pumping.Load() {
		C.wake_main()
	}
	<-done
}

// onMainTop is onMain for tasks that destroy or replace the window: they wait
// until a drag is over.
func onMainTop(f func()) {
	done := make(chan struct{})
	topTasks <- func() { f(); close(done) }
	<-done
}
func mainInt(f func() C.int) (v C.int)       { onMain(func() { v = f() }); return }
func mainString(f func() *C.char) (v string) { onMain(func() { v = C.GoString(f()) }); return }

type renderOwner struct {
	tasks           chan func()
	done            chan struct{}
	panels          [2]*C.panel
	active          [2]bool
	serial, renders [2]int
	ids             [2]int
	images          [2]*image.RGBA
	err             error
	measure         bool
	published       bool
	readbackPeriod  int          // measurement only; <=1 reads after every draw
	readbackTick    [2]int       // draws since the period was set, per panel
	brightReport    brightGuard  // The figures, once measuring has ended.
	bright          *brightOwner // nil: brightness measurement is off
	withheld        int          // presents withheld: newer serial without a cursor-resolved PTS
}

func startRenderer(measure bool) *renderOwner {
	r := &renderOwner{tasks: make(chan func()), done: make(chan struct{}), measure: measure}
	for i := range r.panels {
		r.panels[i] = new(C.panel)
	}
	currentRenderer = r
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(r.done)
		C.context_attach()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case f, ok := <-r.tasks:
				if !ok {
					C.graphics_close()
					C.context_detach()
					return
				}
				f()
			case <-ticker.C:
				r.bright.poll()
				for i := range r.panels {
					if !r.active[i] {
						continue
					}
					p := r.panels[i]
					n := C.panel_draw(p)
					if n < 0 {
						if r.err == nil {
							r.err = result(n)
						}
						continue
					}
					if n == 0 {
						continue
					}
					r.renders[i]++
					if p.new_frame != 0 {
						r.serial[i]++
						r.bright.draw(i, p, r.serial[i])
					}
					r.readbackTick[i]++
					if r.measure && (r.readbackPeriod <= 1 || r.readbackTick[i]%r.readbackPeriod == 0) {
						if r.images[i] == nil {
							r.images[i] = image.NewRGBA(image.Rect(0, 0, int(p.w), int(p.h)))
						}
						img := r.images[i]
						C.panel_read(p, (*C.uchar)(unsafe.Pointer(&img.Pix[0])))
						id, err := testmedia.DecodeFrameIndex(img)
						if err != nil {
							id = -1
						}
						r.ids[i] = id
					}
				}
				if holdDeferral {
					printDeferProbe()
				}
				if r.published {
					C.composite(r.panels[0], r.panels[1])
				}
			}
		}
	}()
	return r
}

// setReadbackPeriod samples decoder and composed readbacks every n draws or
// presents. Identities between samples are stale and must not be scored.
func (r *renderOwner) setReadbackPeriod(n int) {
	r.call(func() {
		r.readbackPeriod = n
		r.readbackTick = [2]int{}
		C.set_readback_period(C.int(n))
	})
}

// readbackSequence counts composed readbacks. Render owner state.
func (r *renderOwner) readbackSequence() (n uint64) {
	r.call(func() { n = uint64(C.readback_sequence()) })
	return
}
func (r *renderOwner) call(f func()) {
	done := make(chan struct{})
	r.tasks <- func() { f(); close(done) }
	<-done
}
func (r *renderOwner) open(c *core, w, h int) (err error) {
	r.call(func() {
		i := c.coreIndex
		r.panels[i].mpv = c.p.mpv
		err = result(C.panel_open(r.panels[i], C.int(w), C.int(h)))
		r.active[i] = err == nil
		*c.p = *r.panels[i]
	})
	return
}
func (r *renderOwner) snapshot(c *core) error {
	var err error
	r.call(func() {
		r.refresh(c)
		if b := r.bright; b != nil {
			c.brightRaw = append(c.brightRaw, b.queue[c.coreIndex]...)
			b.queue[c.coreIndex] = b.queue[c.coreIndex][:0]
			c.brightStop = b.guard.reason
		}
		err = r.err
	})
	return err
}

// refresh copies the owner's current panel state into c. Render owner only.
func (r *renderOwner) refresh(c *core) {
	i := c.coreIndex
	front := c.p.front_revision
	unpaced, deferPaced := c.p.unpaced, c.p.defer_paced
	*c.p = *r.panels[i]
	c.p.front_revision = front
	c.p.unpaced, c.p.defer_paced = unpaced, deferPaced
	r.panels[i].unpaced, r.panels[i].defer_paced = unpaced, deferPaced
	if c.serial != r.serial[i] {
		c.presentedPTS = c.currentPTS
	}
	c.serial = r.serial[i]
	c.renders = r.renders[i]
	c.id = r.ids[i]
}
func (r *renderOwner) close() {
	r.closeBrightness()
	// Both render contexts are gone before either client is terminated.
	r.call(func() {
		r.published = false // A later ticker must never composite deleted panel textures.
		for i := range r.panels {
			C.panel_close(r.panels[i])
			r.active[i] = false
		}
	})
	close(r.tasks)
	<-r.done
}
func (r *renderOwner) present(cs *[2]core, f func()) bool {
	ok := false
	r.call(func() {
		// Validate both candidates before touching either. A newer decoder texture
		// must never be published using the previous snapshot's identity or PTS.
		var refresh [2]bool
		for i := range cs {
			var allowed bool
			// The cursor lookup is only needed when the serial actually advanced.
			stale := cs[i].serial != r.serial[i]
			refresh[i], allowed = presentRefresh(cs[i].serial, r.serial[i], stale && cs[i].labelsSerial(r.serial[i]), refreshStalePresent)
			if !allowed {
				if refreshStalePresent && stale {
					r.withheld++
				}
				return
			}
		}
		// Each snapshot and this call are separate owner tasks, so the ticker
		// can render between them. On Windows a strict reject starved
		// presentation (and left a stale final pause pair). Re-snapshot here
		// instead: texture, serial and identity are consistent because no draw
		// can run during this task, and the PTS comes from the cursor for that
		// exact serial (presentRefresh withheld the present otherwise).
		for i := range cs {
			if refresh[i] {
				r.refresh(&cs[i])
			}
		}
		for i := range cs {
			cs[i].p.revision = r.panels[i].revision
		}
		f()
		for i := range cs {
			r.panels[i].front_revision = cs[i].p.front_revision
		}
		ok = true
		r.published = true
	})
	return ok
}

// refreshStalePresent re-snapshots a core whose owner serial advanced after its
// last snapshot instead of skipping the present. Linux keeps the strict skip.
const refreshStalePresent = runtime.GOOS == "windows"

// pauseQuiesce makes pause(true) wait for a play->pause transition's last
// queued picture (see quiesce in run). Linux keeps returning after settle.
var pauseQuiesce = runtime.GOOS == "windows" // A variable so a test can exercise the Windows wait on Linux.

// quiesceRuns counts quiesce waits, for the test that a released hold still gets one.
var quiesceRuns int

const pauseQuiesceWindow = 100 * time.Millisecond

// holdDeferral: Windows steady playback may hold a frame until its target time
// is near (native.c panel_draw). pause(true) disarms that before it touches mpv.
const holdDeferral = runtime.GOOS == "windows"

// disarmDeferral publishes "no deferred paced waits" to the render owner
// immediately. Without it the owner keeps holding a future frame until the first
// pump snapshot after the pause calls publishes the flag.
func (r *renderOwner) disarmDeferral(cs *[2]core) {
	r.call(func() {
		for i := range cs {
			cs[i].p.defer_paced = 0
			r.panels[i].defer_paced = 0
		}
	})
}

// holdPathStartup is the one-time startup line for the Windows steady-playback
// hold (1 ms hold path). It states what is configured and assumed; whether the
// libmpv clock unit really matches is reported by the first target samples in
// steady playback (hold_path lines), not by startup.
func holdPathStartup() string {
	if !holdDeferral {
		return "hold_path configured=false reason=windows-only"
	}
	return fmt.Sprintf("hold_path configured=true clock=mpv_get_time_ns window_ms=%d..%d status=assumed (first target samples are reported once steady playback starts)", int64(C.defer_min_ns)/1e6, int64(C.defer_max_ns)/1e6)
}

// printDeferProbe reports the Windows hold path's one-shot diagnostics. Render
// owner only. It distinguishes the assumed clock unit from a verified one: the
// first eligible sample only exists once steady playback has started.
func printDeferProbe() {
	var rep C.defer_probe_report
	ev := int(C.defer_probe_take(&rep))
	if ev == 0 {
		return
	}
	ahead := float64(rep.first_ahead_ns) / 1e6
	switch ev {
	case C.defer_probe_first:
		fmt.Printf("hold_path first_target_sample ahead_ms=%.3f (hold needs 1..250 ms; verified once a sample lands in it)\n", ahead)
	case C.defer_probe_active:
		fmt.Printf("hold_path verified=active first_ahead_ms=%.3f samples=%d hold=%d late=%d far=%d skew=%d\n", ahead, rep.total, rep.hold, rep.late, rep.beyond, rep.skew)
	case C.defer_probe_stuck:
		fmt.Printf("hold_path WARNING no_in_window_target_after_samples=%d first_ahead_ms=%.3f late=%d far=%d skew=%d: owner stalls are not being avoided; check the libmpv target_time clock unit\n", rep.total, ahead, rep.late, rep.beyond, rep.skew)
	}
}

var currentRenderer *renderOwner

func composedIdentity(i C.int) (id C.int) {
	currentRenderer.call(func() { id = C.composed_identity(i) })
	return
}

// Internal GUI regression seam: inputs still pass through the real native callback
// and production dispatch. Nil in the executable.
var controlExercise func(*[2]core, func(int, int) error, func() error, func()) error

// measureReportHook receives each measurement phase's counters as report prints
// them. Internal GUI regression seam; nil in the executable.
var measureReportHook func(phase string, c measureCounts)

// reentryStall, when it returns true, makes the follower's re-entry seek look
// unfinished to the service loop, as a stalled decoder would. Internal GUI
// regression seam; nil in the executable.
var reentryStall func() bool

// statusHook receives the status-strip text each time it changes, from the thread
// that draws it. Internal GUI regression seam; nil in the executable.
var statusHook func(status string)

func injectKey(k, a, m int) { onMain(func() { C.measurement_key(C.int(k), C.int(a), C.int(m)) }) }
func injectFocus(f int)     { onMain(func() { C.measurement_focus(C.int(f)) }) }
func takeKey() (int, int)   { return decodeInput(int(mainInt(func() C.int { return C.input() }))) }

var holdInject bool

var ownerFailure string
