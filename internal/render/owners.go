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
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// init runs on the startup thread. Main must be called by the executable's main
// (or TestMain), leaving that thread exclusively available for GLFW dispatch.
func init() { runtime.LockOSThread(); C.bind_startup_thread() }

var mainTasks = make(chan func())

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
		case <-ticker.C:
			if mainWindow {
				C.poll_events()
			}
		}
	}
}

var mainWindow bool                          // main owner only
func onMain(f func())                        { done := make(chan struct{}); mainTasks <- func() { f(); close(done) }; <-done }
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
	readbackPeriod  int    // measurement only; <=1 reads after every draw
	readbackTick    [2]int // draws since the period was set, per panel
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
	r.call(func() { r.refresh(c); err = r.err })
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
		// Validate both candidates before either copy. A newer decoder texture must
		// never be published using the previous snapshot's identity or PTS.
		for i := range cs {
			if cs[i].serial == r.serial[i] {
				continue
			}
			if !refreshStalePresent {
				return
			}
			// Each snapshot and this call are separate owner tasks, so the ticker
			// can render between them. On Windows a strict reject starved
			// presentation (and left a stale final pause pair). Re-snapshot here
			// instead: texture, serial, identity and the serial-derived PTS stay
			// consistent because no draw can run during this task.
			r.refresh(&cs[i])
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
const pauseQuiesce = runtime.GOOS == "windows"
const pauseQuiesceWindow = 100 * time.Millisecond

var currentRenderer *renderOwner

func composedIdentity(i C.int) (id C.int) {
	currentRenderer.call(func() { id = C.composed_identity(i) })
	return
}

// Internal GUI regression seam: inputs still pass through the real native callback
// and production dispatch. Nil in the executable.
var controlExercise func(*[2]core, func(int, int) error, func() error, func()) error

func injectKey(k, a, m int) { onMain(func() { C.measurement_key(C.int(k), C.int(a), C.int(m)) }) }
func injectFocus(f int)     { onMain(func() { C.measurement_focus(C.int(f)) }) }
func takeKey() (int, int)   { return decodeInput(int(mainInt(func() C.int { return C.input() }))) }

var holdInject bool

var ownerFailure string
