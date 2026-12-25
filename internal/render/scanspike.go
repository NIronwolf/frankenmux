// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && scanspike

package render

// S1 spike (#66): scan-by-playing readback. Everything in this file and its test is
// prototype code behind the scanspike tag; it is not product code and is not wired
// into Run. It re-creates just enough of run's startup (window, render owner, two
// cores, packet index) to drive the same cores, panel_draw and owner loop that the
// product uses, and adds the measurement path of design note sections 3.1 and 3.2.

/*
#include <stdlib.h>
#include "scanspike.h"
*/
import "C"
import (
	"context"
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

const (
	scanBlocks   = 16 * 9
	scanBytes    = scanBlocks * 4
	scanQueueCap = 256 // design note 3.1 item 5
)

// spikeSample is one drained signature with its tags (design note 3.1 item 7, 8).
type spikeSample struct {
	rgba                [scanBytes]byte
	gen                 uint64
	serial, side        int
	issuedAt, drainedAt float64
	gpuNS               float64
}

// spikeOwner is the render owner's scan state. It belongs to the owner goroutine
// and is only touched from its loop or from tasks run on it through call().
type spikeOwner struct {
	reduce      bool
	failed      atomic.Int32 // terminal scan_error from the C side; the control loop aborts on it
	k           int
	stride      int  // 1: every pixel (full); >1: sparse taps
	twopass     bool // two-pass full reduction instead of the single pass
	verify      bool
	verifyEvery int
	gen         uint64
	on          [2]bool
	queue       [2]chan spikeSample

	rendered, issued, handed, lostRing, lostQueue, lostGen, issueErr, pollErr [2]int
	serialBase                                                                [2]int
	ids                                                                       [2][]int
	refs                                                                      [2]map[int][scanBytes]byte
	idErr                                                                     [2]int

	// timing (seconds), owner goroutine only
	recording             bool
	tickAdded             float64
	tickIssued            int
	carry                 float64
	perPic, perTick, iter []float64
	issueToDrain, gpuMS   []float64
}

func (ss *spikeOwner) resetCounters() {
	for i := 0; i < 2; i++ {
		ss.rendered[i], ss.issued[i], ss.handed[i], ss.lostRing[i], ss.lostQueue[i], ss.lostGen[i], ss.issueErr[i], ss.pollErr[i] = 0, 0, 0, 0, 0, 0, 0, 0
		ss.ids[i], ss.idErr[i] = nil, 0
		ss.refs[i] = map[int][scanBytes]byte{}
	}
	ss.perPic, ss.perTick, ss.iter, ss.issueToDrain, ss.gpuMS = nil, nil, nil, nil, nil
	ss.carry, ss.tickAdded, ss.tickIssued = 0, 0, 0
}

// startSpikeRenderer is startRenderer's loop with the scan hooks added. It is a copy
// so that default builds keep the original untouched.
func startSpikeRenderer(ss *spikeOwner) *renderOwner {
	r := &renderOwner{tasks: make(chan func()), done: make(chan struct{})}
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
					C.scan_close()
					C.graphics_close()
					C.context_detach()
					return
				}
				f()
			case <-ticker.C:
				began := time.Now()
				ss.tickAdded, ss.tickIssued = 0, 0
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
					if n > 0 {
						r.renders[i]++
						if p.new_frame != 0 {
							r.serial[i]++
						}
						ss.onDraw(r, i, p)
					}
					if ss.on[i] && ss.reduce {
						ss.onPoll(i)
					}
				}
				if r.published {
					C.composite(r.panels[0], r.panels[1])
				}
				if ss.recording {
					ss.endTick(time.Since(began).Seconds())
				}
			}
		}
	}()
	return r
}

// onDraw runs after a render with a new picture: verification readbacks (not timed)
// and the reduction issue (timed).
func (ss *spikeOwner) onDraw(r *renderOwner, i int, p *C.panel) {
	if !ss.on[i] || p.new_frame == 0 {
		return
	}
	ss.rendered[i]++
	serial := r.serial[i]
	if ss.verify {
		if r.images[i] == nil {
			r.images[i] = image.NewRGBA(image.Rect(0, 0, int(p.w), int(p.h)))
		}
		img := r.images[i]
		C.panel_read(p, (*C.uchar)(unsafe.Pointer(&img.Pix[0])))
		id, err := testmedia.DecodeFrameIndex(img)
		if err != nil {
			id = -1
			ss.idErr[i]++
		}
		ss.ids[i] = append(ss.ids[i], id)
		if ss.verifyEvery > 0 && serial%ss.verifyEvery == 0 {
			full := make([]byte, int(p.w)*int(p.h)*4)
			C.scan_read_full(p, (*C.uchar)(unsafe.Pointer(&full[0])))
			ss.refs[i][serial] = cpuReduce(full, int(p.w), int(p.h), ss.stride)
		}
	}
	if !ss.reduce {
		return
	}
	t := time.Now()
	switch C.scan_issue(C.int(i), p, C.ulong(ss.gen), C.long(serial), C.int(ss.stride), C.int(b2i(ss.twopass))) {
	case 0:
		ss.lostRing[i]++
	case 1:
		ss.issued[i]++
		ss.tickIssued++
	default:
		// -1: the GL error was caught before the slot entered the ring; -2: refused
		// because an earlier failure made the readback terminal. Either way the picture
		// is flagged lost (issueErr is part of the loss accounting) and nothing is queued.
		ss.issueErr[i]++
		if e := C.scan_error(); e != 0 {
			ss.failed.CompareAndSwap(0, int32(e))
		}
	}
	ss.tickAdded += time.Since(t).Seconds()
}

// onPoll drains at most 2 signalled slots (design note 3.1 item 3) and hands them to
// the consumer with a nonblocking send (item 5). A slot from an older generation is
// counted lost (item 7).
func (ss *spikeOwner) onPoll(i int) {
	t := time.Now()
	var buf [2]C.scan_sample
	n := int(C.scan_poll(C.int(i), 2, &buf[0]))
	if e := C.scan_error(); e != 0 {
		ss.pollErr[i]++
		ss.failed.CompareAndSwap(0, int32(e))
	}
	for k := 0; k < n; k++ {
		s := &buf[k]
		if s.valid == 0 {
			ss.issueErr[i]++ // the buffer contents were lost at unmap: flagged lost, never delivered
			continue
		}
		if uint64(s.tag.gen) != ss.gen {
			ss.lostGen[i]++
			continue
		}
		var sm spikeSample
		sm.rgba = *(*[scanBytes]byte)(unsafe.Pointer(&s.rgba[0]))
		sm.gen, sm.serial, sm.side = uint64(s.tag.gen), int(s.tag.serial), int(s.tag.side)
		sm.issuedAt, sm.drainedAt, sm.gpuNS = float64(s.tag.issued_at), float64(s.drained_at), float64(s.gpu_ns)
		select {
		case ss.queue[i] <- sm:
			ss.handed[i]++
		default:
			ss.lostQueue[i]++
		}
		if ss.recording {
			ss.issueToDrain = append(ss.issueToDrain, (sm.drainedAt-sm.issuedAt)*1000)
			ss.gpuMS = append(ss.gpuMS, sm.gpuNS/1e6)
		}
	}
	ss.tickAdded += time.Since(t).Seconds()
}

// endTick attributes the tick's added time to the pictures measured in it. A tick
// that measured none (polling only) carries its time to the next tick that does.
func (ss *spikeOwner) endTick(iter float64) {
	ss.iter = append(ss.iter, iter)
	if ss.tickAdded == 0 && ss.tickIssued == 0 {
		return
	}
	ss.perTick = append(ss.perTick, ss.tickAdded)
	if ss.tickIssued == 0 {
		ss.carry += ss.tickAdded
		return
	}
	cost := (ss.carry + ss.tickAdded) / float64(ss.tickIssued)
	for j := 0; j < ss.tickIssued; j++ {
		ss.perPic = append(ss.perPic, cost)
	}
	ss.carry = 0
}

// cpuReduce is the independent reference for the GL pass: the mean of each block's
// pixels, rows numbered from the top of the picture (GL row h-1-y), luma of the
// mean in the fourth channel. stride mirrors the shader's taps.
func cpuReduce(pix []byte, w, h, stride int) (out [scanBytes]byte) {
	if stride < 1 {
		stride = 1
	}
	for by := 0; by < 9; by++ {
		for bx := 0; bx < 16; bx++ {
			x0, x1, y0, y1 := bx*w/16, (bx+1)*w/16, by*h/9, (by+1)*h/9
			var sum [3]float64
			n := 0.0
			for y := y0; y < y1; y += stride {
				row := (h - 1 - y) * w
				for x := x0; x < x1; x += stride {
					o := (row + x) * 4
					sum[0] += float64(pix[o])
					sum[1] += float64(pix[o+1])
					sum[2] += float64(pix[o+2])
					n++
				}
			}
			m := [3]float64{sum[0] / n, sum[1] / n, sum[2] / n}
			o := (by*16 + bx) * 4
			out[o], out[o+1], out[o+2] = byte(math.Round(m[0])), byte(math.Round(m[1])), byte(math.Round(m[2]))
			out[o+3] = byte(math.Round(.2126*m[0] + .7152*m[1] + .0722*m[2]))
		}
	}
	return
}

// spikeRec is what the consumer made of one drained sample.
type spikeRec struct {
	serial      int
	pts         float64
	ok          bool
	dropsAt     int
	drainedAt   float64
	rgba        *[scanBytes]byte // kept only for verification samples
	resolvedAt  time.Time
	truthID     int
	finalPTS    float64
	finalOK     bool
	idxResolved int
}

// spikeConsumer is the detector goroutine's stand-in: it resolves PTS from the
// immutable stamp (the landing cursor) and the packet index, as design note 3.1
// item 8 describes, and keeps what the analysis needs.
type spikeConsumer struct {
	src    timeline.Source
	cursor timeline.Cursor
	drops  *atomic.Int64
	ch     chan spikeSample
	done   chan struct{}
	keep   func(serial int) bool
	recs   []spikeRec
	// policyS: a sample resolved while the drop count differs from the landing
	// baseline is unresolved (flagged lost), as design note 3.1 item 8 says. delay
	// holds each sample that long after it is received before resolving it.
	policyS bool
	delay   time.Duration
}

func (c *spikeConsumer) run() {
	defer close(c.done)
	for sm := range c.ch {
		if c.delay > 0 {
			time.Sleep(c.delay)
		}
		d := int(c.drops.Load())
		pts, ok := c.cursor.AtSource(c.src, sm.serial, d)
		if c.policyS && d != c.cursor.Drops {
			pts, ok = 0, false
		}
		rec := spikeRec{serial: sm.serial, pts: pts, ok: ok, dropsAt: d, drainedAt: sm.drainedAt, resolvedAt: time.Now(), truthID: -2}
		if c.keep != nil && c.keep(sm.serial) {
			cp := sm.rgba
			rec.rgba = &cp
		}
		c.recs = append(c.recs, rec)
	}
}

// ---- core setup and control (a reduced version of run's) -------------------------

type spike struct {
	cs                   [2]core
	r                    *renderOwner
	ss                   *spikeOwner
	path                 string
	w, h                 int
	dur                  float64
	drops                [2]atomic.Int64
	gen                  uint64
	cleanups             []func()
	cancelAt             atomic.Int64  // unix nanoseconds of the latest cancel request
	cancelGen            atomic.Uint64 // the window generation the request belongs to
	videoSync, framedrop string
}

type spikeSetup struct {
	path         string
	w, h         int
	visible      bool
	k            int
	timerQueries bool
}

func newSpike(s spikeSetup) (*spike, error) {
	sp := &spike{path: s.path, w: s.w, h: s.h, ss: &spikeOwner{reduce: true, k: s.k, stride: 1, verifyEvery: 8}}
	if v, err := strconv.Atoi(os.Getenv("FRANKENMUX_SCANSPIKE_VERIFY_EVERY")); err == nil {
		sp.ss.verifyEvery = v // 0: burned-in IDs only, no full-frame reference readbacks
	}
	visible := 0
	if s.visible {
		visible = 1
	}
	onMain(func() { C.set_vsync(3, 0) })
	onMain(func() { C.set_measurement(0) })
	if e := mainInt(func() C.int { return C.window_open(1280, 720, C.int(visible)) }); e != 0 {
		return nil, fmt.Errorf("GLFW/GL initialization: %d", e)
	}
	onMain(func() { mainWindow = true; C.context_detach(); C.enable_refresh() })
	sp.cleanups = append(sp.cleanups, func() { onMainTop(func() { mainWindow = false; C.window_close() }) })
	sp.r = startSpikeRenderer(sp.ss)
	sp.cleanups = append(sp.cleanups, func() {
		sp.r.close()
		for i := range sp.cs {
			if sp.cs[i].p != nil && sp.cs[i].p.mpv != nil {
				C.mpv_terminate_destroy(sp.cs[i].p.mpv)
			}
		}
	})
	q := 0
	if s.timerQueries {
		q = 1
	}
	var initErr C.int
	sp.r.call(func() { initErr = C.scan_init(C.int(s.k), C.int(q)) })
	if initErr != 0 {
		sp.close()
		return nil, fmt.Errorf("scan_init: %d", initErr)
	}
	for i := range sp.cs {
		c := &sp.cs[i]
		c.coreIndex, c.hwRequested, c.owner = i, "no", sp.r
		c.p = new(C.panel)
		c.decoder = [4]string{"unavailable", "unavailable", "unavailable", "unavailable"}
		c.currentPTS = math.NaN()
		c.p.mpv = C.mpv_create()
		if c.p.mpv == nil {
			sp.close()
			return nil, fmt.Errorf("mpv_create")
		}
		for _, p := range profile {
			if e := c.set(p[0], p[1], true); e != nil {
				sp.close()
				return nil, fmt.Errorf("%s: %w", p[0], e)
			}
		}
		for _, p := range [][2]string{{"hwdec", "no"}, {"framedrop", "no"}} {
			if e := c.set(p[0], p[1], true); e != nil {
				sp.close()
				return nil, e
			}
		}
		if runtime.GOOS == "linux" {
			if e := c.set("video-timing-offset", "0", true); e != nil {
				sp.close()
				return nil, e
			}
		}
		if e := result(C.mpv_initialize(c.p.mpv)); e != nil {
			sp.close()
			return nil, e
		}
		if e := c.observe(); e != nil {
			sp.close()
			return nil, e
		}
	}
	for i := range sp.cs {
		if e := sp.r.open(&sp.cs[i], s.w, s.h); e != nil {
			sp.close()
			return nil, e
		}
	}
	for i := range sp.cs {
		if e := sp.cs[i].cmd("loadfile", s.path); e != nil {
			sp.close()
			return nil, e
		}
	}
	src, err := probe(context.Background(), s.path)
	if err != nil {
		sp.close()
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	for !(sp.cs[0].loaded && sp.cs[1].loaded && sp.cs[0].renders > 0 && sp.cs[1].renders > 0 && sp.cs[0].fps > 0 && sp.cs[1].fps > 0) {
		if time.Now().After(deadline) {
			sp.close()
			return nil, fmt.Errorf("load timeout")
		}
		if e := sp.pump(); e != nil {
			sp.close()
			return nil, e
		}
		time.Sleep(time.Millisecond)
	}
	for i := range sp.cs {
		c := &sp.cs[i]
		c.src, c.selectionFrames = src, src.Timeline
		c.duration, _ = strconv.ParseFloat(c.get("duration"), 64)
		c.startPTS = c.pts()
		c.rebase(c.pts())
	}
	sp.dur = sp.cs[0].duration
	return sp, nil
}

func (sp *spike) close() {
	for i := len(sp.cleanups) - 1; i >= 0; i-- {
		sp.cleanups[i]()
	}
	sp.cleanups = nil
}

func (sp *spike) pump() error {
	for i := range sp.cs {
		if e := sp.cs[i].pump(false, true); e != nil {
			return e
		}
		sp.drops[i].Store(int64(sp.cs[i].dropCount))
	}
	return nil
}

func (sp *spike) settle() error {
	deadline := time.Now().Add(20 * time.Second)
	for {
		if e := sp.pump(); e != nil {
			return e
		}
		ready := true
		for i := range sp.cs {
			c := &sp.cs[i]
			ready = ready && !c.completionPending && !c.commandPending && !c.seeking && c.p.deferred == 0
		}
		if ready {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("settle timeout")
		}
		time.Sleep(time.Millisecond)
	}
}

// land seeks each core exactly to its target and waits for the verified landing
// (command reply, restart and a new picture), which also rebases the cursor.
func (sp *spike) land(pts [2]float64) error {
	for i := range sp.cs {
		if e := sp.cs[i].cmd("seek", strconv.FormatFloat(pts[i], 'f', 9, 64), "absolute+exact"); e != nil {
			return e
		}
	}
	return sp.settle()
}

// readID reads the burned-in identity of the picture last rendered in panel i with a
// synchronous readback. Verification only.
func (sp *spike) readID(i int) int {
	id := -1
	sp.r.call(func() {
		if sp.r.images[i] == nil {
			sp.r.images[i] = image.NewRGBA(image.Rect(0, 0, int(sp.r.panels[i].w), int(sp.r.panels[i].h)))
		}
		img := sp.r.images[i]
		C.panel_read(sp.r.panels[i], (*C.uchar)(unsafe.Pointer(&img.Pix[0])))
		if v, err := testmedia.DecodeFrameIndex(img); err == nil {
			id = v
		}
	})
	return id
}

func (sp *spike) setPause(i int, yes bool) error {
	v := "no"
	if yes {
		v = "yes"
	}
	return sp.cs[i].set("pause", v, false)
}

// ---- windows --------------------------------------------------------------------

type winCfg struct {
	start      [2]float64
	length     float64 // media seconds
	speed      float64
	reduce     bool
	stride     int
	twopass    bool
	verify     bool
	toEOF      bool
	cancelAt   time.Duration // wall time after play starts; 0: none
	errorAt    time.Duration
	probe      bool
	policyS    bool
	delay      time.Duration
	paced      bool   // keep unpaced=0 and defer_paced=1 (the Windows hold) instead of the scan contract's unpaced=1, defer_paced=0
	framedrop  string // "" keeps the profile's no
	videoSync  string // "" keeps the default
	skipVerify bool   // skip the post-exit exactness checks (cells that only time)
}

type sideResult struct {
	rendered, issued, handed, lostRing, lostQueue, lostGen, issueErr, pollErr int
	resolved, unresolved                                                      int
	unflagged                                                                 int
	pending                                                                   int // slots still in the ring when the window ended
	achieved                                                                  float64
	pictures                                                                  int // media pictures advanced
	idMismatch, idFail, idGaps, idGapPictures, idDup                          int
	idFirstOff                                                                int
	dropsDelta                                                                int
	changedByLate                                                             int // resolved PTS that differ when re-resolved with the final drop count
	wrongAtResolve, wrongFinal                                                int // against the burned-in ID
	refCompared, refMaxDiff, refOver2                                         int
	resolvedBeforeDrop                                                        int
	lastPTS                                                                   float64
	expected, residual                                                        int // source pictures after the landing up to mpv's final time-pos; that minus rendered minus drops
}

type restoreCheck struct {
	ok             bool
	reasons        []string
	cancelToPaused time.Duration
	seekMS         [2]float64
	audioSettleMS  float64
	landingRetries int
	afterAck       int // pictures rendered after the pause read-back confirmed
}

type winResult struct {
	side                [2]sideResult
	wall                time.Duration
	playWall            [2]time.Duration
	perPic, perTick     []float64
	iter                []float64
	issueToDrain, gpuMS []float64
	callLat             []float64
	starved             int
	restore             restoreCheck
	err                 error
	enterSeek           time.Duration
	cancelled, injected bool
	timeouts            int
}

type savedState struct {
	pts                          float64
	idx                          int
	id                           int
	speed, aid, framedrop, vsync string
	unpaced, deferPaced          C.int
	paused                       string
}

func (sp *spike) save() (s [2]savedState) {
	for i := range sp.cs {
		c := &sp.cs[i]
		p := c.cursor.PTS
		idx, _ := c.src.Timeline.At(p)
		s[i] = savedState{pts: p, idx: idx, id: sp.readID(i), speed: c.get("speed"), aid: c.get("aid"), framedrop: c.get("framedrop"), vsync: c.get("video-sync"),
			unpaced: c.p.unpaced, deferPaced: c.p.defer_paced, paused: c.get("pause")}
	}
	return
}

var spikeDebug = os.Getenv("FRANKENMUX_SCANSPIKE_DEBUG") != ""

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func pct(v []float64, q float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	c := append([]float64(nil), v...)
	sort.Float64s(c)
	i := int(math.Ceil(q*float64(len(c)))) - 1
	if i < 0 {
		i = 0
	}
	return c[i]
}

// windowRaw is what a window leaves for analysis after its exit path has run.
type windowRaw struct {
	cons       [2]*spikeConsumer
	baseSerial [2]int
	landed     [2]float64
	baseDrops  [2]int
	finalDrops [2]int
	finalPTS   [2]float64 // mpv's own time-pos after the drain, independent of the render serial
	ids        [2][]int
	refs       [2]map[int][scanBytes]byte
	counts     [2]sideResult
	lastPTS    [2]float64
	finished   [2]bool
	entered    bool
}

// scanWindow runs one window on both cores per design note 3.2: entry, measure,
// exit, and then analyses what the consumers resolved.
func (sp *spike) scanWindow(cfg winCfg) winResult {
	raw := &windowRaw{}
	res := sp.scanInner(cfg, raw)
	sp.analyse(cfg, raw, &res)
	return res
}

func (sp *spike) scanInner(cfg winCfg, raw *windowRaw) (res winResult) {
	began := time.Now()
	saved := sp.save()
	sp.ss.reduce, sp.ss.stride, sp.ss.verify, sp.ss.twopass = cfg.reduce, cfg.stride, cfg.verify, cfg.twopass
	if sp.ss.stride < 1 {
		sp.ss.stride = 1
	}
	var cancelStarted time.Time
	probeStop := make(chan struct{})
	probeDone := make(chan struct{})
	probing := false
	stopProbe := func() {
		if probing {
			close(probeStop)
			<-probeDone
			probing = false
		}
	}
	finishOwner := func() {
		sp.r.call(func() {
			ss := sp.ss
			for i := 0; i < 2; i++ {
				ss.on[i] = false
				pend := int(C.scan_reset(C.int(i)))
				ss.lostGen[i] += pend
				raw.counts[i] = sideResult{rendered: ss.rendered[i], issued: ss.issued[i], handed: ss.handed[i], lostRing: ss.lostRing[i], lostQueue: ss.lostQueue[i], lostGen: ss.lostGen[i], issueErr: ss.issueErr[i], pollErr: ss.pollErr[i], pending: pend, idFail: ss.idErr[i]}
				raw.ids[i], raw.refs[i] = ss.ids[i], ss.refs[i]
			}
			ss.recording = false
			res.perPic, res.perTick, res.iter, res.issueToDrain, res.gpuMS = ss.perPic, ss.perTick, ss.iter, ss.issueToDrain, ss.gpuMS
		})
	}
	// Exit: one path for every way out.
	exit := func() {
		stopProbe()
		if spikeDebug {
			for i := range sp.cs {
				c := &sp.cs[i]
				fmt.Printf("scanspike debug pre-exit core=%d start=%.6f pts=%.6f framePTS=%.6f cursor=%.6f pause=%s serial=%d\n", i, cfg.start[i], c.pts(), c.framePTS(), c.cursor.PTS, c.get("pause"), c.serial)
			}
		}
		// 1. pause both and confirm it from mpv's side
		for i := range sp.cs {
			if e := sp.setPause(i, true); e != nil && res.err == nil {
				res.err = e
			}
		}
		for i := range sp.cs {
			if v := sp.cs[i].get("pause"); v != "yes" && res.err == nil {
				res.err = fmt.Errorf("core %d pause unconfirmed: %q", i, v)
			}
		}
		if !cancelStarted.IsZero() {
			res.restore.cancelToPaused = time.Since(cancelStarted)
		}
		ackRendered := 0
		if raw.entered {
			sp.r.call(func() { ackRendered = sp.ss.rendered[0] + sp.ss.rendered[1] })
		}
		if raw.entered {
			// 2. let the ring and queue drain (bounded) with the pumps still running
			until := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(until) {
				_ = sp.pump()
				var pend int
				sp.r.call(func() { pend = int(C.scan_pending(0) + C.scan_pending(1)) })
				if pend == 0 && len(raw.cons[0].ch) == 0 && len(raw.cons[1].ch) == 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}
			// a late drop notice may still be in the event queue
			for k := 0; k < 100; k++ {
				_ = sp.pump()
				time.Sleep(time.Millisecond)
			}
			for i := range sp.cs {
				raw.finalDrops[i] = sp.cs[i].dropCount
				raw.finalPTS[i] = sp.cs[i].pts()
			}
			finishOwner()
			res.restore.afterAck = raw.counts[0].rendered + raw.counts[1].rendered - ackRendered
			for i := range raw.cons {
				close(raw.cons[i].ch)
				<-raw.cons[i].done
			}
		}
		// 3. restore state and the saved landings through the normal control path
		restoreSettings := func(only string) {
			for i := range sp.cs {
				c := &sp.cs[i]
				if only == "all" || only == "" || only == "aid" {
					_ = c.set("aid", saved[i].aid, false)
				}
				if only == "all" || only == "" || only == "speed" {
					_ = c.set("speed", saved[i].speed, false)
				}
				if only == "all" || only == "" || only == "framedrop" {
					_ = c.set("framedrop", saved[i].framedrop, false)
				}
				if only == "all" || only == "" || only == "vsync" {
					_ = c.set("video-sync", saved[i].vsync, false)
				}
				c.p.unpaced, c.p.defer_paced = saved[i].unpaced, saved[i].deferPaced
			}
		}
		mode := os.Getenv("FRANKENMUX_SCANSPIKE_RESTORE")
		switch mode {
		case "b":
		case "aid", "speed", "framedrop", "vsync":
			restoreSettings(mode)
		case "a":
			restoreSettings("all") // the design note's order: settings, then the landing seek at once
		case "r": // as "a", but the landing is verified and redone up to 3 times
			restoreSettings("all")
		case "w0", "w10", "w25", "w50", "w100", "w200", "w300":
			restoreSettings("all")
			n, _ := strconv.Atoi(mode[1:])
			until := time.Now().Add(time.Duration(n) * time.Millisecond)
			for time.Now().Before(until) {
				_ = sp.pump()
				time.Sleep(time.Millisecond)
			}
		default:
			// Re-enabling the audio track makes mpv re-seek internally; a landing seek
			// issued right behind it lands wrong (see the results). So: restore the
			// audio selection first, wait for mpv's own restart to finish and go quiet,
			// then restore the rest and issue the landing seek, and verify the landing.
			var before [2]int
			for i := range sp.cs {
				before[i] = sp.cs[i].restarts
			}
			restoreSettings("aid")
			waitStart := time.Now()
			quietSince := time.Now()
			last := [2]int{sp.cs[0].serial, sp.cs[1].serial}
			for time.Since(waitStart) < time.Second {
				_ = sp.pump()
				now := [2]int{sp.cs[0].serial, sp.cs[1].serial}
				restarted := sp.cs[0].restarts > before[0] && sp.cs[1].restarts > before[1]
				if now != last || !restarted || sp.cs[0].seeking || sp.cs[1].seeking {
					last, quietSince = now, time.Now()
				}
				if restarted && time.Since(quietSince) >= 50*time.Millisecond {
					break
				}
				time.Sleep(time.Millisecond)
			}
			res.restore.audioSettleMS = time.Since(waitStart).Seconds() * 1000
			restoreSettings("speed")
			restoreSettings("framedrop")
			restoreSettings("vsync")
		}
		if mode == "c" {
			until := time.Now().Add(300 * time.Millisecond)
			for time.Now().Before(until) {
				_ = sp.pump()
				time.Sleep(time.Millisecond)
			}
		}
		t := time.Now()
		var want [2]float64
		for i := range saved {
			want[i] = saved[i].pts
		}
		if e := sp.land(want); e != nil && res.err == nil {
			res.err = fmt.Errorf("restore landing: %w", e)
		}
		if mode != "a" && mode != "b" && mode != "c" && mode != "aid" && !strings.HasPrefix(mode, "w") {
			// verify the landing, and redo it if a core is not on its saved picture
			for try := 0; try < 3; try++ {
				bad := false
				for i := range sp.cs {
					c := &sp.cs[i]
					if idx, ok := c.src.Timeline.At(c.pts()); !ok || idx != saved[i].idx || c.cursor.PTS != saved[i].pts {
						bad = true
					}
				}
				if !bad {
					break
				}
				res.restore.landingRetries++
				if e := sp.land(want); e != nil && res.err == nil {
					res.err = fmt.Errorf("restore landing retry: %w", e)
				}
			}
		}
		if mode == "b" {
			restoreSettings("all")
		}
		res.restore.seekMS = [2]float64{time.Since(t).Seconds() * 1000, 0}
		if spikeDebug {
			for i := range sp.cs {
				c := &sp.cs[i]
				fmt.Printf("scanspike debug exit core=%d want=%.6f pts=%.6f cursor=%.6f restarts=%d seeking=%t eof=%t pause=%s serial=%d err=%v\n", i, want[i], c.pts(), c.cursor.PTS, c.restarts, c.seeking, c.eof, c.get("pause"), c.serial, res.err)
			}
		}
		if !cfg.skipVerify {
			sp.checkRestored(saved, &res.restore)
		}
		res.wall = time.Since(began)
	}
	defer exit()

	// ---- entry ----
	for i := range sp.cs {
		c := &sp.cs[i]
		if e := c.set("aid", "no", false); e != nil {
			res.err = e
			return
		}
		if e := c.set("speed", strconv.FormatFloat(cfg.speed, 'f', 6, 64), false); e != nil {
			res.err = e
			return
		}
		if cfg.framedrop != "" {
			if e := c.set("framedrop", cfg.framedrop, false); e != nil {
				res.err = e
				return
			}
		}
		if cfg.videoSync != "" {
			if e := c.set("video-sync", cfg.videoSync, false); e != nil {
				res.err = e
				return
			}
		}
		c.p.unpaced, c.p.defer_paced = 1, 0
		if cfg.paced {
			c.p.unpaced, c.p.defer_paced = 0, 1
		}
	}
	t := time.Now()
	if e := sp.land(cfg.start); e != nil {
		res.err = e
		return
	}
	res.enterSeek = time.Since(t)
	// both cores are settled and rebased here; publish the stamp and open the window
	sp.gen++
	for i := range raw.cons {
		c := &sp.cs[i]
		raw.landed[i] = c.cursor.PTS
		raw.baseDrops[i] = c.dropCount
		cn := &spikeConsumer{src: c.mapping(), cursor: c.cursor, drops: &sp.drops[i], ch: make(chan spikeSample, scanQueueCap), done: make(chan struct{}), policyS: cfg.policyS, delay: cfg.delay}
		if cfg.verify {
			cn.keep = func(s int) bool { return sp.ss.verifyEvery > 0 && s%sp.ss.verifyEvery == 0 }
		}
		raw.cons[i] = cn
		go cn.run()
	}
	sp.r.call(func() {
		ss := sp.ss
		ss.resetCounters()
		ss.gen = sp.gen
		ss.recording = true
		for i := 0; i < 2; i++ {
			ss.queue[i] = raw.cons[i].ch
			ss.serialBase[i] = sp.r.serial[i]
			raw.baseSerial[i] = sp.r.serial[i]
			C.scan_reset(C.int(i))
			ss.on[i] = true
		}
	})
	raw.entered = true
	// A cancel request belongs to this window's generation and its timer is stopped on
	// every way out, so a callback from a finished window can never cancel a later one.
	myGen := sp.gen
	if cfg.cancelAt > 0 {
		timer := time.AfterFunc(cfg.cancelAt, func() {
			sp.cancelAt.Store(time.Now().UnixNano())
			sp.cancelGen.Store(myGen)
		})
		defer timer.Stop()
	}
	if cfg.probe {
		probing = true
		go func() {
			defer close(probeDone)
			for {
				select {
				case <-probeStop:
					return
				default:
				}
				t := time.Now()
				sp.r.call(func() {})
				d := time.Since(t)
				res.callLat = append(res.callLat, d.Seconds()*1000)
				if d > 250*time.Millisecond {
					res.starved++
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	// ---- measure ----
	playStart := time.Now()
	for i := range sp.cs {
		if e := sp.setPause(i, false); e != nil {
			res.err = e
			return
		}
	}
	var end [2]float64
	for i := range end {
		end[i] = cfg.start[i] + cfg.length
		if cfg.toEOF {
			end[i] = math.MaxFloat64
		}
	}
	limit := time.Duration((cfg.length/cfg.speed)*float64(time.Second))*4 + 10*time.Second
	if cfg.toEOF {
		limit = 60 * time.Second
	}
	for {
		if e := sp.pump(); e != nil {
			res.err = e
			return
		}
		if f := sp.ss.failed.Load(); f != 0 {
			res.err = fmt.Errorf("scan readback failed (terminal, code %d)", f)
			return
		}
		if sp.cancelGen.Load() == myGen {
			cancelStarted = time.Unix(0, sp.cancelAt.Load())
			res.cancelled = true
			return
		}
		if cfg.errorAt > 0 && time.Since(playStart) >= cfg.errorAt {
			res.injected = true
			res.err = fmt.Errorf("injected scan error")
			return
		}
		all := true
		for i := range sp.cs {
			c := &sp.cs[i]
			if raw.finished[i] {
				continue
			}
			if c.eof || c.framePTS() >= end[i] {
				raw.finished[i] = true
				res.playWall[i] = time.Since(playStart)
				raw.lastPTS[i] = c.framePTS()
				_ = sp.setPause(i, true)
				continue
			}
			all = false
		}
		if all {
			return
		}
		if time.Since(playStart) > limit {
			res.timeouts++
			res.err = fmt.Errorf("scan window timeout")
			return
		}
		time.Sleep(time.Millisecond)
	}
}

// analyse folds the owner's counters, the consumers' records and the verification
// readbacks into the per-side results.
func (sp *spike) analyse(cfg winCfg, raw *windowRaw, res *winResult) {
	if !raw.entered {
		return
	}
	for i := 0; i < 2; i++ {
		sr := raw.counts[i]
		cn := raw.cons[i]
		src := cn.src
		land, _ := src.Frames.At(raw.landed[i])
		ids := raw.ids[i]
		for _, rec := range cn.recs {
			if rec.ok {
				sr.resolved++
			} else {
				sr.unresolved++
			}
			truth := -2
			if cfg.verify {
				if k := rec.serial - raw.baseSerial[i] - 1; k >= 0 && k < len(ids) {
					truth = ids[k]
				}
			}
			var idx int
			if rec.ok {
				idx, _ = src.Frames.At(rec.pts)
			}
			if rec.ok && truth >= 0 && idx != truth {
				sr.wrongAtResolve++
				if rec.dropsAt == raw.baseDrops[i] {
					sr.resolvedBeforeDrop++
				}
			}
			fpts, fok := cn.cursor.AtSource(src, rec.serial, raw.finalDrops[i])
			if fok != rec.ok || (fok && fpts != rec.pts) {
				sr.changedByLate++
			}
			if fok && truth >= 0 {
				if fidx, _ := src.Frames.At(fpts); fidx != truth {
					sr.wrongFinal++
				}
			}
			if rec.rgba != nil {
				if ref, ok := raw.refs[i][rec.serial]; ok {
					sr.refCompared++
					worst := 0
					for b := 0; b < scanBytes; b++ {
						d := int(rec.rgba[b]) - int(ref[b])
						if d < 0 {
							d = -d
						}
						worst = max(worst, d)
					}
					sr.refMaxDiff = max(sr.refMaxDiff, worst)
					if worst > 2 {
						sr.refOver2++
					}
				}
			}
		}
		sr.unflagged = sr.rendered - (sr.resolved + sr.unresolved + sr.lostRing + sr.lostQueue + sr.lostGen + sr.issueErr)
		sr.dropsDelta = raw.finalDrops[i] - raw.baseDrops[i]
		// Source coverage: the pictures of the packet index after the landing up to the
		// picture mpv itself reports as current at the end (its time-pos, not the render
		// serial) must equal the pictures the owner rendered plus the drops mpv counted.
		if fidx, ok := src.Frames.At(src.ObservedStart(raw.finalPTS[i])); ok {
			sr.expected = fidx - land
			sr.residual = sr.expected - sr.rendered - sr.dropsDelta
		} else {
			sr.residual = math.MinInt32 // time-pos unreadable: not reconciled
		}
		if cfg.verify && len(ids) > 0 {
			sr.idFirstOff = ids[0] - (land + 1)
			for k := 1; k < len(ids); k++ {
				switch d := ids[k] - ids[k-1]; {
				case d == 1:
				case d > 1:
					sr.idGaps++
					sr.idGapPictures += d - 1
				default:
					sr.idDup++
				}
			}
		}
		if raw.finished[i] && res.playWall[i] > 0 {
			last, _ := src.Frames.At(raw.lastPTS[i])
			sr.pictures = last - land
			sr.achieved = (raw.lastPTS[i] - raw.landed[i]) / res.playWall[i].Seconds()
		}
		res.side[i] = sr
	}
}

// checkRestored verifies exact restoration of each core to its saved landing and
// settings, then that no new picture arrives for 200 ms.
func (sp *spike) checkRestored(saved [2]savedState, rc *restoreCheck) {
	fail := func(i int, f string, a ...any) {
		rc.reasons = append(rc.reasons, fmt.Sprintf("core %d: "+f, append([]any{i}, a...)...))
	}
	serials := [2]int{sp.cs[0].serial, sp.cs[1].serial}
	until := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(until) {
		_ = sp.pump()
		time.Sleep(time.Millisecond)
	}
	for i := range sp.cs {
		c := &sp.cs[i]
		want := saved[i]
		if got := c.get("pause"); got != "yes" {
			fail(i, "pause %q", got)
		}
		if got := c.get("speed"); got != want.speed {
			fail(i, "speed %q want %q", got, want.speed)
		}
		if got := c.get("aid"); got != want.aid {
			fail(i, "aid %q want %q", got, want.aid)
		}
		if got := c.get("framedrop"); got != want.framedrop {
			fail(i, "framedrop %q want %q", got, want.framedrop)
		}
		if c.p.unpaced != want.unpaced || c.p.defer_paced != want.deferPaced {
			fail(i, "unpaced/defer_paced %d/%d want %d/%d", c.p.unpaced, c.p.defer_paced, want.unpaced, want.deferPaced)
		}
		if !c.cursor.Valid || c.cursor.PTS != want.pts {
			fail(i, "cursor %.9f want %.9f", c.cursor.PTS, want.pts)
		}
		if idx, ok := c.src.Timeline.At(c.pts()); !ok || idx != want.idx {
			fail(i, "time-pos index %d want %d", idx, want.idx)
		}
		if id := sp.readID(i); id != want.id {
			fail(i, "burned-in ID %d want %d", id, want.id)
		}
		if c.serial != serials[i] {
			fail(i, "new picture after restore (serial %d -> %d)", serials[i], c.serial)
		}
		if c.playing {
			fail(i, "core marked playing")
		}
	}
	rc.ok = len(rc.reasons) == 0
}
