// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

/*
#cgo pkg-config: mpv glfw3 opengl
#include <stdlib.h>
#include "gl.h"
*/
import "C"

import (
	"fmt"
	"image"
	"strings"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Core is one libmpv instance with its own render context and FBO, all
// living in the single shared GL context.
type Core struct {
	name       string
	h          *C.mpv_handle
	r          *C.mpv_render_context
	t          C.fm_target
	restarts   int
	loaded     bool
	renders    int
	lastAct    time.Time
	buf        []byte
	img        *image.RGBA
	ids        []int // decoded identity per stacked panel (1 panel, or 2 for lavfi stacks)
	panels     int
	decode     bool
	renderNs   []int64 // CPU wall time of mpv_render_context_render
	gpuNs      []int64
	timeGPU    bool
	logEvents  bool
	lastRender time.Time
}

func NewCore(name string, w, h, panels int, opts [][2]string) (*Core, error) {
	c := &Core{name: name, h: C.mpv_create(), panels: panels, decode: true}
	if c.h == nil {
		return nil, fmt.Errorf("mpv_create failed")
	}
	base := [][2]string{{"vo", "libmpv"}, {"hwdec", "no"}, {"keep-open", "always"}, {"pause", "yes"},
		{"audio", "no"}, {"sub", "no"}, {"osd-level", "0"}, {"hr-seek", "yes"}, {"terminal", "no"}}
	for _, o := range append(base, opts...) {
		if err := c.SetOpt(o[0], o[1]); err != nil {
			return nil, fmt.Errorf("%s option %s=%s: %w", name, o[0], o[1], err)
		}
	}
	if e := C.mpv_initialize(c.h); e < 0 {
		return nil, fmt.Errorf("mpv_initialize: %s", C.GoString(C.mpv_error_string(e)))
	}
	var e C.int
	c.r = C.fm_mpv_render_create(c.h, &e)
	if e < 0 {
		return nil, fmt.Errorf("render context: %s", C.GoString(C.mpv_error_string(e)))
	}
	if C.fm_target_new(&c.t, C.int(w), C.int(h), 0) != 0 {
		return nil, fmt.Errorf("fbo")
	}
	c.buf = make([]byte, w*h*4)
	c.img = &image.RGBA{Pix: c.buf, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	c.ids = make([]int, panels)
	for i := range c.ids {
		c.ids[i] = -1
	}
	return c, nil
}

func (c *Core) SetOpt(k, v string) error {
	ck, cv := C.CString(k), C.CString(v)
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cv))
	if e := C.mpv_set_option_string(c.h, ck, cv); e < 0 {
		return fmt.Errorf("%s", C.GoString(C.mpv_error_string(e)))
	}
	return nil
}

func (c *Core) SetProp(k, v string) error {
	ck, cv := C.CString(k), C.CString(v)
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cv))
	if e := C.mpv_set_property_string(c.h, ck, cv); e < 0 {
		return fmt.Errorf("set %s=%s: %s", k, v, C.GoString(C.mpv_error_string(e)))
	}
	return nil
}

// Cmd runs a command from an argument array (no string parsing).
func (c *Core) Cmd(args ...string) error {
	argv := make([]*C.char, len(args)+1)
	for i, a := range args {
		argv[i] = C.CString(a)
	}
	defer func() {
		for _, p := range argv[:len(args)] {
			C.free(unsafe.Pointer(p))
		}
	}()
	if e := C.mpv_command(c.h, (**C.char)(unsafe.Pointer(&argv[0]))); e < 0 {
		return fmt.Errorf("%s %v: %s", c.name, args, C.GoString(C.mpv_error_string(e)))
	}
	return nil
}

func (c *Core) Get(prop string) string {
	cp := C.CString(prop)
	defer C.free(unsafe.Pointer(cp))
	s := C.mpv_get_property_string(c.h, cp)
	if s == nil {
		return ""
	}
	defer C.mpv_free(unsafe.Pointer(s))
	return C.GoString(s)
}

// Pump drains pending events without blocking.
func (c *Core) Pump() {
	for {
		ev := C.mpv_wait_event(c.h, 0)
		switch ev.event_id {
		case C.MPV_EVENT_NONE:
			return
		case C.MPV_EVENT_PLAYBACK_RESTART:
			c.restarts++
			c.lastAct = time.Now()
		case C.MPV_EVENT_FILE_LOADED:
			c.loaded = true
			c.lastAct = time.Now()
		case C.MPV_EVENT_END_FILE:
			c.lastAct = time.Now()
		case C.MPV_EVENT_LOG_MESSAGE:
			m := (*C.mpv_event_log_message)(ev.data)
			fmt.Printf("[%s %s] %s", c.name, C.GoString(m.prefix), C.GoString(m.text))
		}
	}
}

// Update renders a new frame into the core's FBO if mpv has one and, when
// decoding is on, reads back the code rows and decodes each panel.
func (c *Core) Update() bool {
	if C.mpv_render_context_update(c.r)&C.MPV_RENDER_UPDATE_FRAME == 0 {
		return false
	}
	c.RenderNow()
	return true
}

func (c *Core) RenderNow() {
	t0 := time.Now()
	if c.timeGPU {
		C.fm_gpu_begin()
	}
	C.fm_mpv_render(c.r, &c.t)
	if c.timeGPU {
		c.gpuNs = append(c.gpuNs, int64(C.fm_gpu_end()))
	}
	c.renderNs = append(c.renderNs, time.Since(t0).Nanoseconds())
	c.renders++
	c.lastAct = time.Now()
	c.lastRender = c.lastAct
	if c.decode {
		c.decodeNow()
	}
}

func (c *Core) decodeNow() {
	rows := int(c.t.h) / 4
	C.fm_read(&c.t, 0, C.int(rows), (*C.uint8_t)(unsafe.Pointer(&c.buf[0])))
	pw := int(c.t.w) / c.panels
	for p := 0; p < c.panels; p++ {
		sub := c.img.SubImage(image.Rect(p*pw, 0, (p+1)*pw, int(c.t.h)))
		id, err := testmedia.DecodeFrameIndex(sub)
		if err != nil {
			id = -1
		}
		c.ids[p] = id
	}
}

// ReadAll returns the full rendered frame (RGBA, top-down).
func (c *Core) ReadAll() *image.RGBA {
	C.fm_read(&c.t, 0, c.t.h, (*C.uint8_t)(unsafe.Pointer(&c.buf[0])))
	out := image.NewRGBA(c.img.Rect)
	copy(out.Pix, c.buf)
	return out
}

func (c *Core) Close() {
	C.mpv_render_context_free(c.r)
	C.fm_target_free(&c.t)
	C.mpv_terminate_destroy(c.h)
}

// Pump all cores and render whatever is new.
func pumpAll(cs ...*Core) {
	for _, c := range cs {
		c.Pump()
		c.Update()
	}
}

// settle waits until no core has rendered or emitted an event for quiet.
// It returns the time from start to the last activity.
func settle(start time.Time, quiet time.Duration, cs ...*Core) time.Duration {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		pumpAll(cs...)
		last := start
		for _, c := range cs {
			if c.lastAct.After(last) {
				last = c.lastAct
			}
		}
		if time.Since(last) > quiet {
			return last.Sub(start)
		}
		time.Sleep(300 * time.Microsecond)
	}
	return -1
}

func load(path string, cs ...*Core) error {
	for _, c := range cs {
		if err := c.Cmd("loadfile", path); err != nil {
			return err
		}
	}
	return nil
}

func waitLoaded(cs ...*Core) error {
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		pumpAll(cs...)
		ok := true
		for _, c := range cs {
			ok = ok && c.loaded && c.renders > 0
		}
		if ok {
			settle(time.Now(), 150*time.Millisecond, cs...)
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	names := []string{}
	for _, c := range cs {
		names = append(names, fmt.Sprintf("%s(loaded=%v renders=%d)", c.name, c.loaded, c.renders))
	}
	return fmt.Errorf("timeout loading: %s", strings.Join(names, " "))
}
