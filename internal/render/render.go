// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

/*
#cgo linux pkg-config: mpv glfw3 opengl
#cgo linux LDFLAGS: -ldl
#cgo windows pkg-config: mpv glfw3
#cgo windows LDFLAGS: -lopengl32 -ldwmapi
#include <stdlib.h>
#include "native.h"
*/
import "C"
import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/building"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/subfiles"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	gosync "sync"
	"sync/atomic"
	"time"
	"unsafe"
)

var propertyCalls int
var propertyWall time.Duration
var profiling bool
var commandBuildWall time.Duration
var commandBuilds int

// Keep SDR peak automatic: a numeric peak is not a harmless display label.
// On mpv 0.41, 100 inserts a brightness/tone transform even for SDR inputs.
// See docs/issue6-color-followup.md for the controlled ramp evidence.
var profile = [][2]string{{"config", "no"}, {"vo", "libmpv"}, {"hwdec", "no"}, {"pause", "yes"}, {"keep-open", "always"}, {"terminal", "no"}, {"osd-level", "0"}, {"sub", "no"}, {"sub-auto", "no"}, {"hr-seek", "yes"}, {"target-prim", "bt.709"}, {"target-trc", "bt.1886"}, {"target-peak", "auto"}, {"hdr-compute-peak", "no"}, {"tone-mapping", "clip"}, {"scale", "bilinear"}, {"cscale", "bilinear"}, {"dscale", "bilinear"}, {"interpolation", "no"}, {"deband", "no"}, {"dither-depth", "no"}, {"audio-display", "no"}, {"mute", "yes"}, {"audio-pitch-correction", "yes"},
	// Look for the sound a little before the place jumped to: a file read for its sound
	// alone otherwise starts up to 50 ms into it.
	{"hr-seek-demuxer-offset", "0.25"}}

type core struct {
	p                                   *C.panel
	src                                 source
	selectionFrames                     timeline.Timeline // Available packet bounds, even while playback index installation is deferred.
	grid                                timeline.Grid     // Measured timing (sampled, then full); valid when hasGrid.
	hasGrid                             bool
	variable                            bool // Its timing was read and is not at one constant rate.
	gridOnly                            bool // The packet list is on the grid but not one picture per grid step (gaps, late start): anchored modes map by the grid, not by packet index.
	loaded                              bool
	loadedAt                            int // restarts when the file had loaded; its first picture is up at the next one.
	seeking                             bool
	renders                             int
	id                                  int
	owner                               *renderOwner
	presentedPTS                        float64
	serial                              int
	cursor                              timeline.Cursor
	currentPTS, fps                     float64
	dropCount                           int
	isHDR                               bool
	area                                area // Where its video is in the canvas.
	size                                videoSize
	coreIndex                           int
	decoder                             [4]string
	hwRequested                         string
	decoderPoll                         time.Time
	commandPending                      bool
	restarts                            int
	completionPending                   bool
	completionRestart, completionSerial int
	completionNeedsRestart              bool
	offset, duration                    float64
	noMatch                             bool
	eof                                 bool
	startPTS                            float64
	alignedFPS                          float64
	speed                               float64
	speedKnown                          bool
	playing                             bool // last pause request was "no" (or a forward hold)
	sound                               coreSound
	subs                                coreSubs
	soundRequests                       uint64 // For opening files, of subtitles too.
}

func result(e C.int) error {
	if e < 0 {
		return fmt.Errorf("libmpv: %s", C.GoString(C.mpv_error_string(e)))
	}
	return nil
}
func (c *core) set(k, v string, option bool) error {
	a, b := C.CString(k), C.CString(v)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	if option {
		return result(C.mpv_set_option_string(c.p.mpv, a, b))
	}
	if k == "pause" {
		c.playing = v == "no"
	}
	return result(C.mpv_set_property_string(c.p.mpv, a, b))
}
func (c *core) get(k string) string {
	if profiling {
		t := time.Now()
		defer func() { propertyCalls++; propertyWall += time.Since(t) }()
	}
	a := C.CString(k)
	defer C.free(unsafe.Pointer(a))
	b := C.mpv_get_property_string(c.p.mpv, a)
	if b == nil {
		return "unavailable"
	}
	defer C.mpv_free(unsafe.Pointer(b))
	return C.GoString(b)
}
func (c *core) drops() int { return c.dropCount }
func (c *core) rebase(p float64) {
	c.cursor = timeline.Landing(p, c.serial, c.drops())
}
func (c *core) mapping() timeline.Source {
	fps := c.fps
	if c.hasGrid && c.grid.Constant && c.grid.Rate > 0 {
		fps = c.grid.Rate // The measured rate, not the container's label.
	}
	if c.alignedFPS > 0 {
		fps = c.alignedFPS
	}
	start := c.startPTS
	if c.hasGrid && c.grid.Constant && math.Abs(c.grid.Origin-start) > .002 {
		start = c.grid.Origin // The grid starts off the first picture (a late first picture).
	}
	frames := c.src.Timeline
	if c.gridOnly && c.alignedFPS > 0 {
		frames = nil
	}
	return timeline.Source{Frames: frames, IncompleteTiming: c.src.IncompleteTiming, Variable: c.variable, Offset: c.offset, Start: start, End: c.duration, FPS: fps}
}
func (c *core) framePTS() float64 {
	if p, ok := c.cursor.AtSource(c.mapping(), c.serial, c.drops()); ok {
		return p
	}
	return c.presentedPTS
}

// labelsSerial reports whether the cursor can resolve the PTS of render serial
// serial, i.e. pixels at that serial can be labelled by a frame-associated
// timestamp rather than by the last drained time-pos (presentedPTS fallback).
func (c *core) labelsSerial(serial int) bool {
	_, ok := c.cursor.AtSource(c.mapping(), serial, c.drops())
	return ok
}

// Observations keep status and sync off mpv's synchronous command queue.
func (c *core) observe() error {
	for _, p := range []struct {
		id     uint64
		name   string
		format C.mpv_format
	}{
		{10, "speed", C.MPV_FORMAT_DOUBLE},
		{5, "eof-reached", C.MPV_FORMAT_FLAG},
		{6, "hwdec-current", C.MPV_FORMAT_STRING}, {7, "video-codec", C.MPV_FORMAT_STRING},
		{8, "video-params/pixelformat", C.MPV_FORMAT_STRING},
		{9, "current-tracks/video/decoder-desc", C.MPV_FORMAT_STRING},
		{1, "time-pos", C.MPV_FORMAT_DOUBLE}, {2, "frame-drop-count", C.MPV_FORMAT_INT64},
		{11, "osd-dimensions", C.MPV_FORMAT_STRING},
		{12, "dwidth", C.MPV_FORMAT_INT64}, {13, "dheight", C.MPV_FORMAT_INT64}, {14, "video-out-params/rotate", C.MPV_FORMAT_INT64},
		{3, "container-fps", C.MPV_FORMAT_DOUBLE}, {4, "video-params/gamma", C.MPV_FORMAT_STRING},
	} {
		key := C.CString(p.name)
		e := C.mpv_observe_property(c.p.mpv, C.uint64_t(p.id), key, p.format)
		C.free(unsafe.Pointer(key))
		if e < 0 {
			return result(e)
		}
	}
	return nil
}
func (c *core) property(e *C.mpv_event) {
	p := (*C.mpv_event_property)(e.data)
	if uint64(e.reply_userdata) == 10 {
		c.speedKnown = false
		if p.data != nil && p.format == C.MPV_FORMAT_DOUBLE {
			c.speed = float64(*(*C.double)(p.data))
			c.speedKnown = timeline.Finite(c.speed) && c.speed > 0
		}
		return
	}
	if id := uint64(e.reply_userdata); id >= 6 && id <= 9 {
		value := "unavailable"
		if p.data != nil && p.format == C.MPV_FORMAT_STRING {
			value = C.GoString(*(**C.char)(p.data))
		}
		if c.decoder[id-6] != value {
			c.decoder[id-6] = value
			fmt.Printf("decoder core=%d requested=%s hwdec-current=%q video-codec=%q pixelformat=%q decoder=%q\n", c.coreIndex, c.hwRequested, c.decoder[0], c.decoder[1], c.decoder[2], c.decoder[3])
		}
		return
	}
	if p.data == nil {
		switch uint64(e.reply_userdata) {
		case 1:
			c.currentPTS = math.NaN()
		case 2:
			c.dropCount = 0
		case 3:
			c.fps = 0
		case 4:
			c.isHDR = false
		case 11:
			c.area = area{}
		case 12, 13, 14:
			c.size[e.reply_userdata-12] = 0
		}
		return
	}
	switch uint64(e.reply_userdata) {
	case 5:
		c.eof = *(*C.int)(p.data) != 0
	case 1:
		if p.format == C.MPV_FORMAT_DOUBLE {
			c.currentPTS = float64(*(*C.double)(p.data))
		}
	case 2:
		if p.format == C.MPV_FORMAT_INT64 {
			c.dropCount = int(*(*C.int64_t)(p.data))
		}
	case 3:
		if p.format == C.MPV_FORMAT_DOUBLE {
			c.fps = float64(*(*C.double)(p.data))
		}
	case 4:
		if p.format == C.MPV_FORMAT_STRING {
			switch C.GoString(*(**C.char)(p.data)) {
			case "pq", "st2084", "smpte2084", "hlg", "arib-std-b67":
				c.isHDR = true
			default:
				c.isHDR = false
			}
		}
	case 11:
		if p.format == C.MPV_FORMAT_STRING {
			// Where the loupe has its own picture it is about the same area, for a moment.
			if a, w := videoArea(C.GoString(*(**C.char)(p.data))); w == int(c.p.w) || !a.near(c.area) {
				c.area = a
			}
		}
	case 12, 13, 14:
		if p.format == C.MPV_FORMAT_INT64 {
			c.size[e.reply_userdata-12] = int(*(*C.int64_t)(p.data))
		}
	}
}
func (c *core) pts() float64 {
	if profiling {
		t := time.Now()
		defer func() { propertyCalls++; propertyWall += time.Since(t) }()
	}
	key := C.CString("time-pos")
	defer C.free(unsafe.Pointer(key))
	var p C.double
	if C.mpv_get_property(c.p.mpv, key, C.MPV_FORMAT_DOUBLE, unsafe.Pointer(&p)) < 0 {
		return math.NaN()
	}
	return float64(p)
}
func (c *core) cmd(args ...string) error     { return c.command(false, args...) }
func (c *core) request(args ...string) error { return c.command(true, args...) }
func (c *core) command(async bool, args ...string) error {
	// mpv backstep uses playback time as a strict upper bound. After an exact
	// seek, time-pos can retain the requested rational time just ABOVE the
	// displayed packet's millisecond PTS. At EOF mpv then skips that last
	// picture and restores it, reporting a new frame/restart without moving.
	// Select a normalized presentation predecessor, clamped to video coverage. This
	// also works before the optional packet index arrives (CFR estimate).
	// At the end boundary use a bounded forward seek: frame-step can hang at
	// video EOF while paused audio keeps eof-reached false. Seeking beyond
	// video coverage lands on its actual last image and still requires a fresh
	// render and restart. Never count a redraw or a timeout as completion.
	s := c.mapping()
	if len(c.selectionFrames) > 0 {
		s.Frames = c.selectionFrames
	}
	normalized := false
	if len(args) > 0 && args[0] == "seek-picture" {
		args[0] = "seek"
		normalized = true
	}
	last, _ := s.Target(math.MaxFloat64)
	nearEnd := s.FPS > 0 && c.framePTS() >= last-1.1/s.FPS
	if len(args) == 1 && (args[0] == "frame-back-step" || args[0] == "frame-step" && nearEnd) {
		shown := math.Min(last, s.ObservedStart(c.pts()))
		target, ok := adjacentPicture(s, shown, args[0] == "frame-back-step")
		if !ok {
			return fmt.Errorf("step: displayed adjacent picture unavailable")
		}
		args = []string{"seek", strconv.FormatFloat(target, 'f', 9, 64), "absolute+exact"}
		normalized = true
	}
	if len(args) > 0 && (args[0] == "seek" || args[0] == "frame-step" || args[0] == "frame-back-step") {
		// Snapshot before command acceptance; restart alone does not prove pixels changed.
		c.completionPending = true
		c.completionNeedsRestart = args[0] != "frame-step"
		c.completionRestart, c.completionSerial = c.restarts, c.serial
	}
	if len(args) > 2 && args[0] == "seek" && strings.Contains(args[2], "absolute") {
		target, e := strconv.ParseFloat(args[1], 64)
		if e == nil {
			if !normalized {
				s = c.mapping()
				target, _ = s.Target(target + c.offset)
			}
			if strings.Contains(args[2], "exact") {
				target = earlyAim(s, target)
			}
			args[1] = strconv.FormatFloat(target, 'f', 9, 64)
		}
	}
	buildStart := time.Now()
	a := make([]*C.char, len(args)+1)
	for i, v := range args {
		a[i] = C.CString(v)
		defer C.free(unsafe.Pointer(a[i]))
	}
	if profiling {
		commandBuildWall += time.Since(buildStart)
		commandBuilds++
	}
	if async {
		e := C.mpv_command_async(c.p.mpv, 1, (**C.char)(unsafe.Pointer(&a[0])))
		if e >= 0 {
			c.commandPending = true
		} else {
			c.completionPending = false
		}
		return result(e)
	}
	e := C.mpv_command(c.p.mpv, (**C.char)(unsafe.Pointer(&a[0])))
	if e < 0 {
		c.completionPending = false
	}
	return result(e)
}
func (c *core) pump(measure, draw bool) error {
	// Observations can coalesce or omit changes for some mpv properties. Refresh
	// decoder status asynchronously as well; never query synchronously here.
	if c.loaded && time.Since(c.decoderPoll) >= time.Second {
		c.decoderPoll = time.Now()
		for i, name := range []string{"hwdec-current", "video-codec", "video-params/pixelformat", "current-tracks/video/decoder-desc"} {
			key := C.CString(name)
			e := C.mpv_get_property_async(c.p.mpv, C.uint64_t(6+i), key, C.MPV_FORMAT_STRING)
			C.free(unsafe.Pointer(key))
			if e < 0 {
				return result(e)
			}
		}
	}

	for {
		e := C.mpv_wait_event(c.p.mpv, 0)
		if e.event_id == C.MPV_EVENT_NONE {
			break
		}
		if e.event_id == C.MPV_EVENT_SET_PROPERTY_REPLY && e.error < 0 {
			return result(e.error)
		}
		if e.event_id == C.MPV_EVENT_COMMAND_REPLY && e.reply_userdata >= subReply {
			c.subsAdded(uint64(e.reply_userdata)-subReply, result(e.error))
			continue
		}
		if e.event_id == C.MPV_EVENT_COMMAND_REPLY && e.reply_userdata >= soundReply {
			c.soundAdded(uint64(e.reply_userdata)-soundReply, result(e.error))
			continue
		}
		if e.event_id == C.MPV_EVENT_COMMAND_REPLY {
			c.commandPending = false
			if e.error < 0 {
				c.seeking, c.completionPending = false, false
				return result(e.error)
			}
		}
		if e.event_id == C.MPV_EVENT_PROPERTY_CHANGE || e.event_id == C.MPV_EVENT_GET_PROPERTY_REPLY {
			c.property(e)
		}
		if e.event_id == C.MPV_EVENT_SEEK {
			c.seeking = true
		}
		if e.event_id == C.MPV_EVENT_PLAYBACK_RESTART {
			c.seeking = false
			c.restarts++
		}
		if e.event_id == C.MPV_EVENT_FILE_LOADED {
			c.loaded, c.loadedAt = true, c.restarts
		}
		if e.event_id == C.MPV_EVENT_END_FILE {
			v := (*C.mpv_event_end_file)(e.data)
			if v.error < 0 {
				return result(v.error)
			}
		}
	}
	if !draw {
		return nil
	}
	if err := c.owner.snapshot(c); err != nil {
		return err
	}
	c.complete()
	return nil
}

// complete is also serviced for asynchronous repair/coverage commands; those
// do not enter the synchronous control settlement loop.
func (c *core) complete() {
	if c.completionPending && !c.commandPending && !c.seeking && (!c.completionNeedsRestart || c.restarts > c.completionRestart) && c.serial > c.completionSerial {
		c.completionPending = false
		c.rebase(c.pts())
	}
}
func (c *core) landingDiagnostic() string {
	return fmt.Sprintf("{pts=%.9f observed=%.9f presented=%.9f mapped=%.9f start=%.9f fps=%.9f id=%d renders=%d serial=%d newframe=%d restart=%d seeking=%t command=%t completion=%t anchor=%.9f/%d drops=%d anchorDrops=%d}", c.pts(), c.currentPTS, c.presentedPTS, c.framePTS(), c.startPTS, c.fps, c.id, c.renders, c.serial, int(c.p.new_frame), c.restarts, c.seeking, c.commandPending, c.completionPending, c.cursor.PTS, c.cursor.Serial, c.dropCount, c.cursor.Drops)
}
func Run(o Options) error { return run(o, false) }

// startupOnly exercises initialization repeatedly without playback/control phases.
func run(o Options, startupOnly bool) error {
	if o.HWDec == "" {
		o.HWDec = "no"
	}
	if o.HWDec != "no" && o.HWDec != "auto" {
		return fmt.Errorf("hwdec must be no or auto")
	}

	profiling = o.Profile
	startup := time.Now()
	stamp := func(phase string) {
		fmt.Printf("startup phase=%s elapsed_ms=%.3f\n", phase, time.Since(startup).Seconds()*1000)
	}
	if o.Diag {
		v := uint64(C.mpv_client_api_version())
		fmt.Printf("libmpv API %d.%d path=%s\n", v>>16, v&65535, C.GoString(C.library_path()))
		p, e := exec.LookPath(tool.Find("ffmpeg"))
		if e != nil {
			return e
		}
		b, e := tool.Command(context.Background(), p, "-version").Output()
		if e != nil {
			return e
		}
		fmt.Printf("ffmpeg path=%s %s\n", p, strings.SplitN(string(b), "\n", 2)[0])
		if o.Paths[0] == "" {
			return nil
		}
	}
	var releases []string // Every release in the list; o.Paths is the pair shown.
	for _, p := range slices.Concat(o.Paths[:], o.More) {
		if p == "" { // There is none, or only one.
			continue
		}
		p, err := filepath.Abs(p)
		if err != nil {
			return err
		}
		releases = append(releases, p)
	}
	if o.Measure && len(releases) < 2 {
		return fmt.Errorf("measurement needs two files")
	}
	visible := 1
	if o.Measure && !o.Visible {
		visible = 0
	}
	vsync, e := vsyncMode(o.VSync)
	if e != nil {
		return e
	}
	vsyncSource, e := vsyncSourceCode(o.VSyncSource)
	if e != nil {
		return e
	}
	onMain(func() { C.set_vsync(C.int(vsync), C.int(vsyncSource)) })
	onMain(func() { C.set_measurement(0) })
	if o.Measure {
		onMain(func() { C.set_measurement(1) })
	}
	onMain(func() {
		if holdInject {
			C.set_test_input(1)
		}
	})
	defer onMain(func() { C.set_measurement(0); C.set_test_input(0) })
	if e := mainInt(func() C.int { return C.window_open(C.int(o.Width), C.int(o.Height), C.int(visible)) }); e != 0 {
		return fmt.Errorf("GLFW/GL initialization: %d", e)
	}
	onMain(func() { mainWindow = true; C.context_detach(); C.enable_refresh() })
	defer onMainTop(func() { mainWindow = false; C.window_close() })
	s := session{renderer: startRenderer(o.Measure), releases: releases, startup: startup, volume: 100, shown: o.Width != 0}
	defer s.renderer.close()
	defer s.rememberPanel(o)()
	stamp("window-open")
	fmt.Println("platform:", mainString(func() *C.char { return C.platform() }))
	fmt.Println(holdPathStartup())
	var list *browser
	if o.Titles != nil && barBuilt && !o.Measure {
		list = newBrowser(o.Titles)
		s.list, s.lib = true, o.Titles
		s.history = list.history
	} else {
		s.history = newHistory()
	}
	if s.lib != nil {
		s.radarr = o.Radarr
	}
	defer s.startBuilds(o)()
	for {
		listed := s.next != nil
		s.releases, s.next = append(s.releases, s.next...), nil
		if len(s.releases) == 0 {
			var e error
			if list != nil {
				listed = true
				e = s.browse(&o, list)
			} else {
				e = s.waitForFiles(o)
			}
			if e != nil || len(s.releases) == 0 {
				return e
			}
			s.startup = time.Now()
		}
		s.back = false
		e := showTitle(o, &s, startupOnly)
		s.history.closed(func(path string) bool {
			return s.lib != nil && slices.ContainsFunc(s.lib.Places([]string{path, path + cleanup.Suffix}), func(p titles.Place) bool { return p.File.Path != "" })
		})
		if e != nil && listed {
			// One title that does not open is no reason to end.
			fmt.Println("title warning:", e)
			list.say(time.Now(), "This title could not be opened. Are the files there, and are they videos?")
		} else if e != nil || !s.back {
			return e
		}
		s.releases = nil
		// What the command line said was for the first title.
		o.Fullscreen, o.FrameAlignment, o.ContentOffsets, o.OffsetsGiven, o.AutoSync = false, nil, [2]float64{}, false, o.AutoSyncOthers
	}
}

// sizeWindowFor gives the window the size for a picture of size natural at scale, or for the
// largest that fits. It runs on the window thread.
func sizeWindowFor(natural [2]int, scale float64, center C.int) {
	var w, h C.int
	C.window_room(&w, &h)
	s, over := windowSize(natural, scale, [2]int{int(w), int(h)}, func(w, h int, over bool) (int, int) {
		var fw, fh C.int
		C.film_room(C.int(w), C.int(h), map[bool]C.int{true: 1}[over], &fw, &fh)
		return int(fw), int(fh)
	})
	if over {
		C.row_over_at(C.int(s[1]))
	} else {
		C.row_over_at(0)
	}
	C.size_window(C.int(s[0]), C.int(s[1]), center)
}

// showTitle shows the versions of one title until the person quits or goes back to the list
// (s.back). It leaves no player, picture or process behind.
func showTitle(o Options, s *session, startupOnly bool) error {
	releases, renderer, startup := s.releases, s.renderer, s.startup // Every release in the list; o.Paths is the pair shown.
	stamp := func(phase string) {
		fmt.Printf("startup phase=%s elapsed_ms=%.3f\n", phase, time.Since(startup).Seconds()*1000)
	}
	sides, picked := [2]int{0, 1}, -1 // The releases on the left and right, and the picked one.
	resume := s.resume                // It was left for a moment, and goes on where it was.
	if s.resume = nil; resume != nil {
		sides = resume.sides
	}
	s.history.wanted = nil
	// alone is that there is one release only. It is on both sides then, so that everything
	// goes on as with a pair, and the left picture is shown.
	alone := false
	open := func() {
		if alone = len(releases) == 1; alone {
			sides = [2]int{0, 0}
		}
		o.Paths = [2]string{releases[sides[0]], releases[sides[1]]}
	}
	open()
	var cs [2]core
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The background work on the pair shown. A side that changes ends it and starts it
	// for the new pair with channels of its own (startJobs), so an answer about another
	// pair has nowhere to arrive.
	var jobs gosync.WaitGroup
	endAuto, endTiming := func() {}, func() {}
	endSearch := func() {} // The search for the release of a sound or subtitle track.
	clips := newSubClips(ctx, &jobs)
	defer func() {
		cancel()
		endAuto()
		endTiming()
		endSearch()
		jobs.Wait()
		clips.remove()
	}() // Leave no ffmpeg running.
	var index chan indexed
	var sampledCh chan sampledMsg
	var autoCh chan autoFound
	var autoPercent, indexSide *atomic.Int32
	var stored *pairSync
	var autoDone chan struct{} // Closed when the automatic sync no longer reads the files; nil without one.
	var scanned gosync.Map
	autoWanted, autoRunning := false, false // An automatic sync may still be applied; is still being found.
	autoFailed := time.Time{}               // When it last found nothing.
	autoApplied := false                    // Its first answer is in force.
	autoAgain := false                      // It was asked for again: Backspace goes back to what is in force now.
	var autoNext *autoFound
	var playingFlag atomic.Bool     // True while the pair plays; the full scan yields to it.
	var scanThrottle throttleStatus // Whether the background scan's priority and pausing took effect.
	var throttle throttleReporter
	var timing timingState // What the sampled check and the full scan found; render goroutine only.
	// What the status strip says about the index while it builds and after: the
	// control notice on screen, the file being probed (read from the render
	// goroutine, written by the indexer) and when probing began.
	var notices noticeBoard
	onPicture := s.notice  // The automatic sync's result, shown over the picture.
	var onSide noticeBoard // Which release came to a side, while the panel does not show it.
	buildIndex := func(ctx context.Context, paths [2]string, side *atomic.Int32, index chan<- indexed) {
		t := time.Now()
		var r indexed
		for i := range r.sources {
			if i == 1 && paths[0] == paths[1] {
				r.sources[1] = r.sources[0]
				break
			}
			side.Store(int32(i))
			r.sources[i], r.err = probe(ctx, paths[i])
			if r.err != nil {
				break
			}
		}
		r.elapsed = time.Since(t)
		index <- r
	}

	natural := [2]int{o.CanvasWidth, o.CanvasHeight}
	sizes := make([][2]int, len(releases)) // Shown sizes; zero until read.
	takeDrops, arrivals := dropReader(ctx, &jobs)
	// fitCanvas sets the comparison canvas, and its size at 100%, for the pair shown.
	fitCanvas := func() {
		var shown [2][2]int
		for i, r := range sides {
			if sizes[r] == [2]int{} {
				sizeCtx, done := context.WithTimeout(ctx, 5*time.Second)
				sizes[r][0], sizes[r][1], _ = displaySize(sizeCtx, releases[r])
				done()
			}
			shown[i] = sizes[r]
		}
		if c := sharedCanvas(shown); c[0] > 0 && c[1] > 0 {
			o.CanvasWidth, o.CanvasHeight = canvasSize(c[0], c[1])
		}
		natural = naturalSize(sizes[sides[0]], [2]int{o.CanvasWidth, o.CanvasHeight})
	}
	if !o.Measure {
		fitCanvas()
	}
	panelOn := barBuilt && !o.Measure && !s.noPanel
	// sizeWindow runs on the window thread.
	sizeWindow := func(scale float64, center C.int) {
		sizeWindowFor(natural, scale, center)
	}
	// dress gives the window what belongs to a film, and the film's size. In the window
	// thread.
	dress := func(center C.int) {
		C.set_natural_size(C.int(natural[0]), C.int(natural[1]))
		if !o.Measure { // The strip's height counts from the first picture on.
			if n := stripLines(); n > 0 {
				lines := C.CString(strings.Repeat("\n", n-1))
				C.status_readout(lines)
				C.free(unsafe.Pointer(lines))
			}
			if barBuilt {
				C.show_row()
			}
			if panelOn && !s.panelOut {
				C.show_panel(1)
			}
		}
		if o.Width == 0 && !s.sized {
			sizeWindow(1, center)
		}
	}
	onMain(func() {
		C.split_start()
		if s.shown {
			dress(0)
			return
		}
		dress(1)
		C.show_window()
	})
	s.shown = true
	popoutShow(panelOn && s.panelOut)
	defer func() {
		cancel()
		onMain(func() { C.forward_detach() })
		renderer.clear()
		for i := range cs {
			if cs[i].p != nil && cs[i].p.mpv != nil {
				C.mpv_terminate_destroy(cs[i].p.mpv)
			}
		}
	}()
	on := C.int(0)
	if alone {
		on = 1
	}
	renderer.call(func() { C.show_single(on); showBar(barState{}) })
	for i := range cs {
		c := &cs[i]
		c.coreIndex, c.hwRequested = i, o.HWDec
		c.owner = renderer
		c.p = new(C.panel)
		c.decoder = [4]string{"unavailable", "unavailable", "unavailable", "unavailable"}
		fmt.Printf("decoder core=%d requested=%s hwdec-current=unavailable video-codec=unavailable pixelformat=unavailable decoder=unavailable\n", i, o.HWDec)
		c.currentPTS = math.NaN()
		c.offset = o.ContentOffsets[i]

		c.p.mpv = C.mpv_create()
		if c.p.mpv == nil {
			return fmt.Errorf("mpv_create")
		}

		for _, p := range profile {
			if e := c.set(p[0], p[1], true); e != nil {
				return fmt.Errorf("%s: %w", p[0], e)
			}
		}
		if testPlayer != nil {
			for _, p := range testPlayer(i) {
				if e := c.set(p[0], p[1], true); e != nil {
					return fmt.Errorf("%s: %w", p[0], e)
				}
			}
		}
		if e := c.set("hwdec", o.HWDec, true); e != nil {
			return e
		}
		// Preserve the validated Linux target-time policy after owner separation.
		// Queue frames at their target time rather than spending render headroom in
		// libmpv's presentation wait. Keep blocking presentation enabled: this
		// changes scheduling, not the frame's presentation deadline. See
		// docs/issue6-resize-followup.md for the latency/headroom tradeoff.
		if runtime.GOOS == "linux" {
			if e := c.set("video-timing-offset", "0", true); e != nil {
				return e
			}
		}
		// Independent dropping can break the pair on every platform.
		if e := c.set("framedrop", "no", true); e != nil {
			return e
		}
		if e := result(C.mpv_initialize(c.p.mpv)); e != nil {
			return e
		}
		if ownerFailure == fmt.Sprintf("initialized-%d", i) {
			return fmt.Errorf("injected %s", ownerFailure)
		}
		if e := c.observe(); e != nil {
			return e
		}
	}
	// Configure/initialize BOTH cores before either render context exists.
	for i := range cs {
		if e := renderer.open(&cs[i], o.CanvasWidth, o.CanvasHeight); e != nil {
			return e
		}
		if ownerFailure == fmt.Sprintf("render-%d", i) {
			return fmt.Errorf("injected %s", ownerFailure)
		}
	}
	for i := range cs {
		if e := cs[i].cmd("loadfile", o.Paths[i]); e != nil {
			return e
		}
		stamp(fmt.Sprintf("core-%d-init-load-request", i))
	}
	controlling := false
	paused := true
	aligning := false
	// solo is the panel of the sound or the subtitles: the left picture alone, with B paused
	// where it was. So no wait for a pair and no repair of one ever touches the sound there.
	solo := false
	subbing := false // It is that of the subtitles.
	home := sides    // The sides to go back to from it.
	followerHeld := false
	var reentry followerReentry // Release of a held follower, once its seek has landed.
	var holdGeneration C.ulong
	holdSide := -1
	holdSeen := false
	// stopped records that a core was just paused out of playing by something
	// other than pause(true) (a released or superseded forward hold). Its last
	// queued picture can still land, and cs[i].playing is already false by then,
	// so the next pause(true) must still treat it as a play->pause transition
	// (settle, and on Windows quiesce) before anything reads the pair.
	stopped := false
	// A forward tap dispatched during playback steps the selected side, then
	// resumes once every press is released without becoming a hold.
	tapResume := false
	// With the automatic sync the plain keys move both files, so holding the
	// forward key plays the pair until it is released.
	pairHold := false
	// loose is set while the position bar is dragged: each side then shows a keyframe near
	// looseAt, and the two need not match. The pair is paused; looseResume is whether it plays
	// again afterwards. Only landDrag ends it, with an exact seek.
	loose, looseAt, looseResume := false, 0., false
	var hand manualSync // Manual sync mode.
	var pause func(bool) error
	var backlog inputBacklog
	var uiControl func(key int) // set further down; see isUIKey
	var holdService func() error
	holdService = func() error {
		var intent C.forward_state
		var intentError C.int
		onMain(func() { intent = C.forward_read(); intentError = C.forward_take_error() })
		if intentError < 0 {
			return result(intentError)
		}
		if holdSide >= 0 && (intent.down == 0 || intent.generation != holdGeneration || cs[holdSide].eof) {
			side := holdSide
			if cs[side].eof && intent.generation == holdGeneration {
				onMain(func() { C.forward_detach() })
			}
			holdSide = -1
			stopped = true
			start := time.Now()
			if e := cs[side].set("pause", "yes", false); e != nil {
				return e
			}
			if cs[side].get("pause") != "yes" {
				return fmt.Errorf("hold release pause unconfirmed")
			}
			if intent.down == 0 {
				latency := float64(intent.release_age)*1000 + time.Since(start).Seconds()*1000
				fmt.Printf("hold_pause readbacks=%t control_to_ack_ms=%.3f release_to_ack_ms=%.3f press_elapsed_ms=%.3f\n", o.Measure, time.Since(start).Seconds()*1000, latency, float64(intent.elapsed)*1000)
			} else {
				fmt.Printf("hold_cancel readbacks=%t eof=%t superseded=%t control_to_ack_ms=%.3f\n", o.Measure, cs[side].eof, intent.generation != holdGeneration, time.Since(start).Seconds()*1000)
			}
		}
		if intent.generation != holdGeneration {
			holdGeneration = intent.generation
			holdSeen = false
		}
		if hand.on {
			holdSeen = true // The forward key does nothing in manual sync mode.
		}
		side := int(intent.side)
		if pairHold && !controlling && (intent.down == 0 || !holdSeen) {
			pairHold = false
			if !paused {
				paused = true
				if e := pause(true); e != nil {
					return e
				}
			}
		}
		if !controlling && !holdSeen && intent.down != 0 && intent.dispatched == intent.generation && intent.elapsed >= .180 && !cs[side].completionPending && !cs[side].seeking {
			holdSeen = true
			if o.AutoSync && side == 0 || solo || alone {
				pairHold, tapResume, paused = true, false, false
				return pause(false)
			}
			// Never resume the other side: manual alignment remains deliberately open.
			var accepted C.int
			onMain(func() { accepted = C.forward_play(cs[side].p.mpv, intent.generation) })
			if accepted < 0 {
				return result(accepted)
			}
			if accepted == 0 {
				holdSide = side
				cs[side].playing = true
				tapResume = false
			}
		}
		if tapResume && !controlling && holdSide < 0 && intent.down == 0 && intent.dispatched == intent.generation {
			// Resume adopts the stepped pair as the new alignment, as Space does.
			tapResume = false
			paused = false
			if e := pause(false); e != nil {
				// Same treatment as a failed Space resume: warn, do not quit.
				fmt.Printf("control warning: %v\n", e)
				notices.post(time.Now(), controlNotice(e))
			}
		}
		return nil
	}
	defer func() {
		if holdSide >= 0 {
			_ = cs[holdSide].set("pause", "yes", false)
		}
	}()
	if ownerFailure == "load-requested" {
		return fmt.Errorf("injected %s", ownerFailure)
	}
	pump := func() error {
		if e := holdService(); e != nil {
			return e
		}
		draw := true
		// Published with each snapshot; only Windows' native draw reads it.
		for i := range cs {
			cs[i].p.defer_paced = 0
			if deferPaced(cs[i].playing, controlling, paused, aligning, holdSide >= 0) {
				cs[i].p.defer_paced = 1
			}
			if e := cs[i].pump(o.Measure, draw); e != nil {
				return e
			}
		}
		return nil
	}
	settle := func() (err error) {
		defer func() {
			if err != nil {
				// Abandon this completion requirement, not the underlying mpv
				// command/seek state. The error must never certify alignment.
				for i := range cs {
					cs[i].completionPending = false
				}
			}
		}()
		timeout := time.Now().Add(20 * time.Second)
		for {
			if mainInt(func() C.int { return C.poll_events() }) != 0 {
				return fmt.Errorf("control interrupted by quit")
			}
			if e := pump(); e != nil {
				return e
			}
			ready := true
			for i := range cs {
				c := &cs[i]
				c.complete()
				// A frame deferred during playback (Windows only) must land before
				// a control proceeds; settle's pump has already cleared defer_paced.
				ready = ready && !c.completionPending && !c.commandPending && !c.seeking && c.p.deferred == 0
			}
			if ready {
				return nil
			}
			if time.Now().After(timeout) {
				return fmt.Errorf("control completion timeout: frame/restart unconfirmed")
			}
			time.Sleep(time.Millisecond)
		}
	}

	// quiesce (Windows only): after pausing a playing core, mpv can still hand
	// the separate render owner one already-queued picture, which then lands
	// after settle. Wait until neither serial has changed for a short window so
	// a control never anchors or measures before that picture. Bounded at 1 s.
	//
	// Input stays serviced while it waits: input() polls window events and keeps
	// the split following the mouse, quit is honoured at once, and the pure
	// window/print controls (isUIKey: help, fullscreen, info) run
	// immediately. Other dequeued key events go to the backlog and are dispatched
	// in order by the main loop. A frame-affecting control pressed in the window
	// still waits for the remainder of it: it must not count the late picture as
	// its own, so it cannot be dispatched earlier without being wrong.
	// keepInput is one step of that.
	keepInput := func() error {
		event := int(mainInt(func() C.int { return C.input() }))
		if event == 0 {
			return nil
		}
		key, _ := decodeInput(event)
		if key != keyQuit && isUIKey(key) && !(hand.on && key == keyLoupe) {
			uiControl(key) // runs now: it cannot reorder against a frame control
			return nil
		}
		backlog.push(event)
		if key == keyQuit {
			return fmt.Errorf("control interrupted by quit")
		}
		return nil
	}
	quiesce := func() error {
		quiesceRuns++
		start, last := time.Now(), time.Now()
		serials := [2]int{cs[0].serial, cs[1].serial}
		for {
			if e := keepInput(); e != nil {
				return e
			}
			if e := pump(); e != nil {
				return e
			}
			if now := [2]int{cs[0].serial, cs[1].serial}; now != serials {
				serials, last = now, time.Now()
			}
			if time.Since(last) >= pauseQuiesceWindow || time.Since(start) >= time.Second {
				return nil
			}
			time.Sleep(time.Millisecond)
		}
	}

	deadline := time.Now().Add(20 * time.Second)
	var loggedLoad, loggedFrame [2]bool
	for !cs[0].loaded || !cs[1].loaded || cs[0].renders == 0 || cs[1].renders == 0 {
		if time.Now().After(deadline) {
			return fmt.Errorf("load timeout")
		}
		if mainInt(func() C.int { return C.poll_events() }) != 0 {
			return nil // The window was closed meanwhile.
		}
		if e := pump(); e != nil {
			return e
		}
		for i := range cs {
			if cs[i].loaded && !loggedLoad[i] {
				stamp(fmt.Sprintf("core-%d-file-loaded", i))
				loggedLoad[i] = true
			}
			if cs[i].renders > 0 && !loggedFrame[i] {
				stamp(fmt.Sprintf("core-%d-first-frame", i))
				loggedFrame[i] = true
			}
		}
		time.Sleep(time.Millisecond)
	}
	for i := range cs {
		cs[i].duration, _ = strconv.ParseFloat(cs[i].get("duration"), 64)
		cs[i].startPTS = cs[i].pts()
	}
	for i := range cs {
		cs[i].rebase(cs[i].pts())
	}
	// startAuto readies the automatic sync of the pair shown, and starts it if find is set.
	// again finds it anew, whatever is stored.
	startAuto := func(find, again bool) {
		endAuto()
		var autoCtx context.Context
		autoCtx, endAuto = context.WithCancel(ctx)
		autoCh, autoPercent = make(chan autoFound, 2), new(atomic.Int32)
		autoPercent.Store(-1) // Nothing compared: not started, or the answer was stored.
		stored = &pairSync{store: o.Timings, paths: o.Paths, again: again}
		autoWanted, autoRunning, autoNext, autoDone = find, find, nil, nil
		autoApplied, autoAgain = false, again
		if find {
			autoDone = make(chan struct{})
			pair, percent, out, done := stored, autoPercent, autoCh, autoDone
			jobs.Go(func() { autoSync(autoCtx, pair, percent, out, done) })
		}
	}
	// startTiming starts reading the timing of the pair shown.
	startTiming := func() {
		endTiming()
		var pairCtx context.Context
		pairCtx, endTiming = context.WithCancel(ctx)
		index, sampledCh, indexSide = make(chan indexed, 1), make(chan sampledMsg, 2), new(atomic.Int32)
		timing = timingState{phaseStart: time.Now()}
		if o.Measure {
			// A measurement scores against the full packet list, so it reads it first
			// and in the foreground, as always.
			timing.fullPhase = fullOff
			paths, side, out := o.Paths, indexSide, index
			jobs.Go(func() { buildIndex(pairCtx, paths, side, out) })
			return
		}
		if o.NoFullScan {
			timing.fullPhase = fullOff
		}
		job := &timingJob{after: autoDone, paths: o.Paths, store: o.Timings, probe: runFFprobe, playing: playingFlag.Load, noFull: o.NoFullScan, side: indexSide, throttle: &scanThrottle, samples: sampledCh, full: index, scanned: &scanned}
		jobs.Go(func() { job.run(pairCtx) })
	}
	startAuto(o.AutoSync && !alone, false)
	startTiming()
	// The list in the panel. What it says about each file is read in the background.
	type releaseRead struct {
		at int
		readRelease
	}
	reads := make(chan releaseRead, len(releases))
	// Players, sides, picks and sound tracks go by the index of a release, which it keeps.
	// Its number in the list, which is what is shown, is rows[i].number.
	rows := make([]panelRow, len(releases))
	unread := 0 // Of those that were there at the start.
	readAgain := func(i int) {
		path := releases[i]
		jobs.Go(func() {
			r, _ := readFile(ctx, path)
			reads <- releaseRead{i, r}
		})
	}
	// The running time to the picture comes after that, for two files at once.
	type releaseLength struct {
		at int
		pictureLength
	}
	lengths, lengthRoom := make(chan releaseLength), make(chan struct{}, 2)
	measureLength := func(i int) {
		path := releases[i]
		jobs.Go(func() {
			select {
			case lengthRoom <- struct{}{}:
			case <-ctx.Done():
				return
			}
			l, err := readLength(ctx, path, o.Timings, runFFprobe)
			<-lengthRoom
			if err != nil {
				return // The card keeps what the file says.
			}
			select {
			case lengths <- releaseLength{i, l}:
			case <-ctx.Done():
			}
		})
	}
	nameRows(rows, releases)
	for i := range releases {
		rows[i].number, rows[i].marked = i+1, cleanup.IsMarked(releases[i])
		if o.Measure && !soundInTest {
			continue
		}
		unread++
		readAgain(i)
	}
	board := newSoundBoard()
	board.volume, board.muted = s.volume, s.muted
	subs := newSubtitleBoard()
	var unsettled []int // See takePick.
	kept := func(i int) titles.Keep { return keepWith(i, picked, unsettled, &board, &subs) }
	var trackLines func() []trackRow // Set below.
	var listed []trackRow            // As the panel has them.
	var known, heard *libraryState   // What the list of titles says, and that as it came from there.
	// offer is the button that opens the form for the final file.
	offer := func() buildOffer {
		b := buildOffer{shown: s.queue != nil}
		switch {
		case picked < 0:
			b.off = "Pick a picture first"
		case known != nil && known.places[releases[picked]].Held:
			b.off = "Its final file is being built"
		}
		return b
	}
	verdict := radarrView{}
	// The still of the picked picture for the film frame, and the black bars in the files for Info. Both
	// are read once for each file, when they are first wanted.
	type stillRead struct {
		at int
		*still
	}
	type barsRead struct {
		at int
		blackBars
	}
	stills, stillReads := map[int]*still{}, make(chan stillRead, 4)
	bars, barReads := map[int]blackBars{}, make(chan barsRead, 4)
	films := map[int]media.Source{}
	wantStill := func() {
		i := picked
		film, known := films[i]
		if _, asked := stills[i]; i < 0 || asked || !known || !barBuilt || o.Measure {
			return
		}
		stills[i] = nil
		path := releases[i]
		jobs.Go(func() {
			if s, err := readStill(ctx, path, film); err == nil {
				select {
				case stillReads <- stillRead{i, s}:
				case <-ctx.Done():
				}
			}
		})
	}
	barsOf := func(i int) blackBars { return bars[i] }
	listReleases := func() {
		tellApart(rows)
		markBest(rows, sides, &board)
		wantStill()
		p := panelState{title: heading(releases, known), rows: slices.Clone(rows), sides: sides, picked: picked, alone: alone, sound: solo && !subbing, subtitles: solo && subbing, volume: board.volume, muted: board.muted}
		for i := range p.rows {
			p.rows[i].kept = kept(i).Reason()
		}
		p.build = offer()
		p.film, p.about = filmOf(rows, picked, stills[picked], &board, &subs), aboutSize(rows, picked, &board)
		p.radarr = verdict
		if known != nil {
			p.marks = known.marks
		}
		p.pair = sides
		if solo {
			p.pair = home // What is on the left and right in the other panel.
			listed = trackLines()
			p.tracks, p.noSubtitles = listed, subs.now == noTrack
			p.heard = trackSaid(rows, sides[0], picked, &board, &subs, subbing)
		}
		renderer.call(func() { showPanel(p) })
	}
	// What the list of titles says about the files, for the panel.
	watch := libraryWatch{wake: make(chan struct{}, 1)}
	type keptOnce struct {
		titles.Keep
		files []subfiles.Track // The separate files among it.
	}
	keptBefore := make(chan []keptOnce) // What was kept of the releases, from the last time.
	watchFiles := func() {
		if s.lib == nil {
			return
		}
		paths, lib := slices.Clone(releases), s.lib
		watch.open(paths)
		go func() { // Not waited for at the end: a share that is away can take its time.
			lib.Check(paths)
			watch.look()
			before := make([]keptOnce, len(paths))
			for i, k := range lib.Kept(paths) {
				k = followFiles(paths[i], k)
				before[i] = keptOnce{k, keptFiles(paths[i], k)}
			}
			select {
			case keptBefore <- before:
			case <-ctx.Done():
			}
		}()
	}
	if watchFiles(); s.lib != nil {
		jobs.Go(func() { watch.run(ctx, s.lib) })
	}
	listReleases()
	// takeIn puts what was read about a file into the list.
	takeIn := func(i int, r readRelease) {
		films[i] = r.media
		rows[i].facts, rows[i].title, rows[i].weight, rows[i].is = r.facts, r.title, weightOf(r.media), measure(r.media)
		board.add(soundTracks(i, r.media))
		subs.add(append(subtitleTracks(i, r.media), subs.separate(i, r.separate)...))
		if r.size != [2]int{} {
			sizes[i] = r.size
		}
		if len(r.media.Video) > 0 && !o.Measure {
			measureLength(i)
		}
	}
	// arrange numbers those that were there at the start, once all of them are read, and
	// never again: what is added later has the next numbers. The sound tracks follow.
	first, numbered := len(releases), false
	arrange := func() {
		if unread > 0 {
			return
		}
		if !numbered {
			numbered = true
			numberRows(rows[:first])
		}
		rememberNumbers(releases, rows)
		board.arrange(rows)
		subs.arrange(rows)
	}
	var help peek
	infoOn, loupeOn := s.info, s.loupe
	wantBars := func() {
		if !infoOn || solo || !barBuilt || o.Measure {
			return
		}
		for _, i := range sides {
			film, known := films[i]
			if _, asked := bars[i]; asked || !known {
				continue
			}
			bars[i] = blackBars{}
			path, size, long := releases[i], sizes[i], film.Container.Duration.Or(0)
			jobs.Go(func() {
				if b, err := findBars(ctx, path, size, long); err == nil {
					select {
					case barReads <- barsRead{i, b}:
					case <-ctx.Done():
					}
				}
			})
		}
	}
	defer func() {
		s.volume, s.muted, s.info, s.loupe, s.noPanel = board.volume, board.muted, infoOn, loupeOn, !panelOn
	}()
	// info is what I shows: of the one picture in the sound panel, or of both.
	info := func() (out [2]releaseInfo) {
		for i, r := range sides {
			if i == 0 || !solo && !alone {
				out[i] = newReleaseInfo(releases[r], rows[r])
			}
		}
		out[0].sound = soundInfo(board, rows, cs[0].sound.silent)
		if solo && subbing {
			out[0].subtitles = subtitleInfo(subs, rows)
		}
		return
	}
	asked := -1. // The scale of the last size key while another version opens, else -1.
	uiControl = func(key int) {
		tapResume = false // as for any key other than a forward tap
		if scale, ok := sizeKey(key); ok {
			asked = scale
			onMain(func() { sizeWindow(scale, 0) })
			return
		}
		switch key {
		case keyPanel:
			if barBuilt && !o.Measure {
				panelOn = !panelOn
				placePanel(panelOn, s.panelOut)
			}
		case keyPullPanel, keyPutPanel:
			s.panelOut = key == keyPullPanel
			placePanel(panelOn, s.panelOut)
		case keyPanelBelow, keyPanelRight, keyPanelLeft, keyPanelTop:
			s.panelOut = false
			panelMoved(panelNames[key-keyPanelBelow+1])
			placePanel(panelOn, false)
		case keyInfo:
			if infoOn = !infoOn; !barBuilt || o.Measure {
				fmt.Print(infoText(info()))
			}
		case keyLoupe:
			loupeOn = !loupeOn && barBuilt && !o.Measure
		case keyFullscreen:
			onMainTop(func() { C.fullscreen() })
		case keyMute:
			board.muted = !board.muted
			onPicture.post(time.Now(), map[bool]string{true: "SOUND OFF", false: "SOUND ON"}[board.muted])
			listReleases()
		case keyQuieter, keyLouder:
			board.volume = max(0, min(100, board.volume+map[int]int{keyQuieter: -5, keyLouder: 5}[key]))
			onPicture.post(time.Now(), fmt.Sprintf("VOLUME %d%%", board.volume))
			listReleases()
		case keyHelpUp:
			help.release(time.Now())
		default:
			if help.press(time.Now()); !barBuilt || o.Measure {
				fmt.Print(helpText(hand.on, solo && !subbing, solo && subbing))
			}
		}
	}
	if o.Debug {
		for i := range cs {
			C.dump_options(cs[i].p.mpv, C.int(i))
			fmt.Printf("core=%d audio-pitch-correction=%s speed=%s\n", i, cs[i].get("options/audio-pitch-correction"), cs[i].get("speed"))
		}
	}
	stamp("interactive")
	if o.Fullscreen {
		onMainTop(func() { C.fullscreen() })
	}
	sources := func() [2]timeline.Source {
		a, b := cs[0].mapping(), cs[1].mapping()
		return [2]timeline.Source{a, b.Following(a)}
	}
	// mapRange is the stretch of A around the current picture that has one mapping.
	// alignedSources carries that mapping's shift for the content-time budget, which
	// reads the shift from the sources' offsets.
	mapRange := func() timeline.Range {
		if o.FrameAlignment != nil {
			return o.FrameAlignment.RangeAt(cs[0].framePTS())
		}
		return timeline.Range{}
	}
	alignedSources := func() [2]timeline.Source {
		if o.FrameAlignment != nil {
			return o.FrameAlignment.Mapped(sources(), cs[0].framePTS())
		}
		return sources()
	}
	// timestampMapped: B follows A by timestamp (the plain policy, or an
	// automatic sync at one speed), so a mixed-rate pair is
	// gated by the content-time budget.
	timestampMapped := func() bool {
		return o.FrameAlignment == nil || o.FrameAlignment.ByTime()
	}
	// mapShift is B's local time minus A's at ref for the timestamp relations.
	mapShift := func(ref float64) float64 {
		if o.FrameAlignment != nil {
			if shift, ok := o.FrameAlignment.ShiftAt(ref); ok {
				return shift
			}
		}
		return cs[0].offset - cs[1].offset
	}
	pairTarget := func(ref float64) (float64, bool) {
		if o.FrameAlignment != nil {
			return o.FrameAlignment.Target(sources(), ref)
		}
		return sources()[1].Target(ref + cs[0].offset)
	}
	pairMatches := func(ref, shown float64) (bool, bool) {
		if o.FrameAlignment != nil {
			return o.FrameAlignment.Matches(sources(), ref, shown)
		}
		return sources()[1].Matches(ref+cs[0].offset, shown)
	}
	// The sync relation. A nil FrameAlignment is the timestamp policy with B's
	// content offset. Mode, overrides and index rates belong to this goroutine,
	// like the rest of the control state, and change only through setSync.
	mode := alignmentMode(o.FrameAlignment)
	var override [2]float64 // Declared cadences (flags or the rate key); zero means "from the packet index".
	var native [2]float64   // Picture rates read from the installed packet index.
	var nativeConstant [2]bool
	rateOfB := false // See syncRelation.

	// See syncRelation.set.
	offsetSet := o.OffsetsGiven || o.ContentOffsets[0] != o.ContentOffsets[1]
	var undo *syncRelation // The relation before the automatic or locked sync, until sync is changed otherwise.
	// leftIsNew is set while the pair shown came about by changing the left side: an
	// automatic sync then moves the left picture to the right one, not the other way round.
	leftIsNew := false
	// nativeFPS is what the status shows as each source's own rate: the index
	// rate once installed, mpv's container rate before. mean is true when the
	// packets are not at one constant rate, so the figure is an average.
	nativeFPS := func(i int) (fps float64, mean bool) {
		if native[i] > 0 {
			return native[i], !nativeConstant[i]
		}
		return timeline.SnapRate(cs[i].fps), false
	}
	// rateOf adapts nativeFPS for the readout helpers.
	rateOf := func(i int) (float64, bool, float64, bool) {
		fps, mean := nativeFPS(i)
		return fps, mean, cs[i].speed, cs[i].speedKnown
	}
	// budgetGate reports whether steady playback is gated by the content-time
	// budget. A pair at two different picture rates (timestamp mode, packet
	// intervals known) is: the follower is committed whenever a picture a correct
	// display could show with the reference picture is ready, so it changes at its
	// own instants instead of waiting for the next reference change
	// (timeline.BudgetGate). Every other pair, and every paused or controlled
	// landing, keeps the strict rule of pairMatches. See internal/sync/budget.go.
	budgetGate := func() bool {
		return timestampMapped() && len(cs[0].src.Timeline) > 0 && len(cs[1].src.Timeline) > 0 && timeline.MixedRates(native[0], native[1])
	}
	if o.FrameAlignment != nil {
		if e := o.FrameAlignment.Validate(sources()); e != nil {
			return e
		}
		for i := range cs {
			cs[i].alignedFPS = o.FrameAlignment.LocalFPS(i)
			override[i] = cs[i].alignedFPS
		}
		if e := cs[1].set("speed", fmt.Sprint(o.FrameAlignment.Speed()), false); e != nil {
			return e
		}
		fmt.Println("explicit anchored ordered-picture alignment enabled; content correspondence asserted by caller")
	}
	// Optional packet metadata never gates ordinary controls.
	indexReceived := false
	indexInstalled := false
	var alignmentError error
	// fallbackReason is set when the full scan shows that the anchored relation in
	// force does not hold; the main loop then returns to timestamp mode.
	fallbackReason := ""
	statusNote := ""
	var progress noticeBoard // What the program did by itself. Only for the status text.
	var truth [2]source
	var pendingIndex *indexed
	// anchoredReady: anchored modes are available once both files' rates are
	// measured (the sampled check, seconds), without waiting for the full scan.
	anchoredReady := func() bool { return indexInstalled || timing.sampledBoth() }
	// gridFits reports whether declared rate r fits side i's measured grid over
	// the whole film: the drift it would build up stays under a quarter picture.
	gridFits := func(i int, r float64) bool {
		g, ok := timing.grid(i)
		return !ok || g.Fits(r)
	}
	installIndex := func() {
		if pendingIndex == nil || time.Since(startup).Seconds() < o.IndexDelay {
			return
		}
		for i := range cs {
			before := cs[i].framePTS()
			cs[i].src = pendingIndex.sources[i]
			if o.Measure {
				fmt.Printf("index_transition core=%d ID=%d serial=%d anchorPTS=%.9f anchorSerial=%d before=%.9f after=%.9f\n", i, cs[i].id, cs[i].serial, cs[i].cursor.PTS, cs[i].cursor.Serial, before, cs[i].framePTS())
			}
			native[i], nativeConstant[i] = timeline.DetectRate(cs[i].src.Timeline)
			if !o.Measure {
				g := pendingIndex.grids[i]
				// Interactive rates come from the gap-aware grid: DetectRate numbers
				// packets one after another, so a dropped picture or a long first
				// interval would make a regular file look variable and refuse M and R.
				native[i], nativeConstant[i] = nativeRate(g, native[i], nativeConstant[i])
				cs[i].grid, cs[i].hasGrid = g, g.Rate > 0
				cs[i].gridOnly = g.Constant && (g.Dropped > 0 || g.LateStart > 0)
				timing.full[i] = &g
			}
			cs[i].variable = !nativeConstant[i]
		}
		wasSampled := timing.sampledBoth()
		timing.fullPhase = fullDone
		if o.FrameAlignment != nil {
			err := o.FrameAlignment.Validate(sources())
			switch {
			case err == nil:
			case o.Measure:
				alignmentError = err
			default:
				fallbackReason = err.Error()
			}
			if err == nil && !o.Measure && o.FrameAlignment.Kind == timeline.OrdinalCadence {
				for i := range cs {
					if !gridFits(i, o.FrameAlignment.LocalFPS(i)) {
						fallbackReason = fmt.Sprintf("%c declared rate %.5f does not fit the measured %.5f", "AB"[i], o.FrameAlignment.LocalFPS(i), timing.full[i].Rate)
					}
				}
			}
		}
		pendingIndex = nil
		indexInstalled = true
		fmt.Println("packet-index installed")
		if !o.Measure && !throttle.reported() {
			fmt.Println("full_scan_throttle=active")
		}
		if !o.Measure {
			for i := range cs {
				for _, f := range timing.full[i].Findings(timing.advertised(i)) {
					fmt.Printf("full-scan %s: %s\n", string("AB"[i]), f.Text)
				}
			}
		}
		if o.AutoSync {
			// Its result is what matters, and must not be replaced on screen.
		} else if wasSampled {
			progress.post(time.Now(), "FULL SCAN DONE")
		} else {
			progress.post(time.Now(), "PACKET INDEX READY")
		}
	}
	indexPhaseNow := func() indexPhase {
		switch {
		case anchoredReady():
			return indexReady
		case indexReceived && pendingIndex == nil:
			return indexFailed
		}
		return indexBuilding
	}
	consumeSampled := func(m sampledMsg) {
		side := string("AB"[m.side&1])
		if m.err != nil {
			timing.sampledFailed[m.side] = true
			fmt.Printf("timing-check warning: %s: %v\n", side, m.err)
		} else {
			g := m.s.Grid
			timing.sampled[m.side] = m.s
			if !indexInstalled {
				native[m.side], nativeConstant[m.side] = g.Rate, g.Constant
				cs[m.side].grid, cs[m.side].hasGrid, cs[m.side].variable = g, true, !g.Constant
				cs[m.side].src.HDR = cs[m.side].src.HDR || m.s.HDR
			}
			how := "sampled"
			if m.s.Cached {
				how = "cached"
			}
			fmt.Printf("timing-check %s side=%s rate=%.6f advertised=%.6f constant=%t origin=%.6f drift_ms=%.3f windows=%d elapsed_ms=%.0f\n", how, side, g.Rate, m.s.Advertised, g.Constant, g.Origin, g.Drift*1000, g.Windows, m.s.Elapsed.Seconds()*1000)
			for _, f := range g.Findings(m.s.Advertised) {
				fmt.Printf("timing-check %s: %s\n", side, f.Text)
			}
			if o.FrameAlignment != nil && o.FrameAlignment.Kind == timeline.OrdinalCadence && !gridFits(m.side, o.FrameAlignment.LocalFPS(m.side)) {
				fmt.Printf("timing-check warning: %s declared rate %.5f does not fit the measured %.5f\n", side, o.FrameAlignment.LocalFPS(m.side), g.Rate)
				notices.post(time.Now(), fitNotice(fmt.Sprintf("%s DECLARED RATE %.3f DOES NOT FIT MEASURED %.3f", side, o.FrameAlignment.LocalFPS(m.side), g.Rate), noticeMax))
			}
		}
		if !timing.samplingDone() {
			return
		}
		if timing.fullPhase == fullPending {
			timing.fullPhase = fullRunning
			timing.phaseStart = time.Now()
		}
		if timing.sampledBoth() && !indexInstalled {
			progress.post(time.Now(), "RATES MEASURED")
		}
	}
	consumeIndex := func(r indexed) {
		indexReceived = true
		if r.err != nil {
			timing.fullPhase = fullFailed
			fmt.Printf("packet-index warning: %v\n", r.err)
			if o.FrameAlignment != nil && o.FrameAlignment.LocalFPS(0) != o.FrameAlignment.LocalFPS(1) {
				// Keep playing on the declared-cadence mapping rather than ending a
				// comparison already in progress, but say so on screen.
				statusNote = " PACKET INDEX FAILED: DECLARED CADENCE UNVERIFIED"
				fmt.Printf("packet-index warning: unequal cadence now unvalidated, keeping declared-cadence mapping\n")
			}
			return
		}
		truth = r.sources
		for i := range cs {
			cs[i].selectionFrames = r.sources[i].Timeline
		}
		pendingIndex = &r
		installIndex()
		fmt.Printf("packet-index work_ms=%.3f\n", r.elapsed.Seconds()*1000)
	}
	select {
	case r := <-index:
		consumeIndex(r)
	default:
	}
	for i := range cs {
		fmt.Printf("core=%d video-sync=%s display-fps=%s interpolation=%s hwdec-current=%s framedrop=%s video-timing-offset=%s\n", i, cs[i].get("options/video-sync"), cs[i].get("display-fps"), cs[i].get("options/interpolation"), cs[i].get("hwdec-current"), cs[i].get("options/framedrop"), cs[i].get("options/video-timing-offset"))
	}
	if alignmentError != nil {
		return alignmentError
	}
	var repair timeline.Repair
	// pairHealth is the repair controller's health input for a mixed-rate pair:
	// presented-time lag, not interval overlap, so a persistently late follower
	// is repaired even though the permissive gate keeps showing it.
	var pairHealth timeline.PairHealth
	// Recent health observations of a mixed-rate pair, dumped around each repair
	// so the owner can tell whether it was needed.
	var healthTrace timeline.HealthTrace
	holdMark := 0
	traceRepair := func(label string, rows []timeline.TraceRow) {
		for _, r := range rows {
			fmt.Println(timeline.TraceLine(label, r.Now, r.Sample, r.Candidate, r.Committed))
		}
	}
	followerTarget := math.NaN()
	follow := func() error {
		ref := cs[0].pts()
		cs[0].rebase(ref)
		if solo {
			return nil // B follows when it is shown again.
		}
		reference := cs[0].mapping().ObservedStart(ref)
		target, covered := pairTarget(reference)
		followerTarget = target
		cs[1].noMatch = !covered
		if e := cs[1].cmd("seek", strconv.FormatFloat(target, 'f', 9, 64), "absolute+exact"); e != nil {
			fmt.Printf("follower seek warning: %v\n", e)
			return nil
		}
		if e := settle(); e != nil {
			return e
		}
		// A is paused throughout follow. Late startup drop-count/restart events
		// describe no new decoded picture; anchor its unchanged serial to the
		// exact landing after draining those events, including the drop baseline.
		cs[0].rebase(cs[0].pts())
		actual := cs[1].pts()
		matched, valid := pairMatches(reference, actual)
		cs[1].noMatch = !valid
		if valid && !matched {
			fmt.Printf("follower landing warning: target %.9f actual %.9f\n", target, actual)
		}
		cs[1].rebase(actual)
		return nil
	}
	// adoptPair declares the pictures A and B show now to be the corresponding
	// pair: the anchors in an anchored mode, B's content offset in timestamp
	// mode. A pair the declared cadences cannot support is refused and leaves the
	// previous relation (and the manual-alignment state) as it was.
	adoptPair := func() error {
		actual := [2]float64{cs[0].framePTS(), cs[1].framePTS()}
		autoWanted = false
		if o.FrameAlignment != nil && o.FrameAlignment.Kind == timeline.WholeFilm {
			// A correction by hand moves the whole automatic sync by as much.
			corrected := o.FrameAlignment.Through(sources(), actual)
			o.FrameAlignment = &corrected
		} else if o.FrameAlignment != nil {
			previous := *o.FrameAlignment
			o.FrameAlignment.Anchors = actual
			if e := o.FrameAlignment.Validate(sources()); e != nil {
				*o.FrameAlignment = previous
				return e
			}
		} else {
			cs[1].offset, offsetSet = cs[0].offset+actual[0]-actual[1], true
		}
		aligning = false
		undo = nil
		return nil
	}
	if o.Measure {
		fmt.Printf("initial_before A=%s B=%s\n", cs[0].landingDiagnostic(), cs[1].landingDiagnostic())
	}
	if e := follow(); e != nil {
		return e
	}
	if o.Measure {
		fmt.Printf("initial_after target=%.9f A=%s B=%s\n", followerTarget, cs[0].landingDiagnostic(), cs[1].landingDiagnostic())
	}
	if matched, valid := pairMatches(cs[0].framePTS(), cs[1].framePTS()); valid && !matched {
		return fmt.Errorf("initial matching frame landing unconfirmed: A=%s B=%s", cs[0].landingDiagnostic(), cs[1].landingDiagnostic())
	}
	renderer.call(func() {
		for i := range cs {
			C.panel_commit(cs[i].p)
		}
		C.composite(cs[0].p, cs[1].p)
	})
	stamp("first-frames-presented")
	if startupOnly {
		if o.Measure && (cs[0].id != 0 || cs[1].id != 0 || int(composedIdentity(0)) != 0 || int(composedIdentity(1)) != 0) {
			return fmt.Errorf("initial content mismatch A=%s B=%s composed=%d/%d", cs[0].landingDiagnostic(), cs[1].landingDiagnostic(), int(composedIdentity(0)), int(composedIdentity(1)))
		}
		return nil
	}
	// briefGap reports whether only A has the few pictures around a. B plays on over them:
	// stopping it would cost more than the repair that follows them.
	briefGap := func(a float64) bool {
		return o.FrameAlignment != nil && o.FrameAlignment.Kind == timeline.WholeFilm && o.FrameAlignment.Map.Brief(a)
	}
	pause = func(v bool) error {
		wasControlling := controlling
		controlling = true
		defer func() { controlling = wasControlling }()
		repair = timeline.Repair{}
		pairHealth.Reset()
		reentry.reset()
		if holdDeferral && v {
			// Publish "no deferred waits" to the render owner before mpv is
			// paused, not with the first settle pump afterwards.
			renderer.disarmDeferral(&cs)
		}
		for i := range cs {
			cs[i].p.unpaced = 0
		}
		// Finish asynchronous back-step/seek and align before releasing clocks.
		if !v {
			if aligning {
				if e := adoptPair(); e != nil {
					return e
				}
			}
			if e := settle(); e != nil {
				return e
			}
			if e := follow(); e != nil {
				return e
			}
			if e := settle(); e != nil {
				return e
			}
			// follow has put B on its picture for this moment. If it has none it stays
			// paused on the one at the edge, and service lets it go once it has one.
			followerHeld = !solo && cs[1].noMatch && !briefGap(cs[0].framePTS())
		}
		s := "no"
		if v {
			s = "yes"
		}
		wasPlaying := stopped
		for i := range cs {
			wasPlaying = wasPlaying || cs[i].playing
			if (solo || followerHeld) && i == 1 && !v {
				continue // It is paused already.
			}
			if e := cs[i].set("pause", s, false); e != nil {
				return e
			}
		}
		if v {
			stopped = false
			if e := settle(); e != nil {
				return e
			}
			if e := settle(); e != nil {
				return e
			}
			if wasPlaying {
				if pauseQuiesce {
					if e := quiesce(); e != nil {
						return e
					}
				}
				// Each core stops on its own last picture: a late queued picture
				// (Windows) or a core that reached EOF first (mixed rates) can
				// leave a paused pair one picture apart. A is the reference, so
				// restore B the same way paused controls do.
				if matched, valid := pairMatches(cs[0].framePTS(), cs[1].framePTS()); !aligning && !loose && !solo && valid && !matched {
					if e := follow(); e != nil {
						return e
					}
					return settle()
				}
			}
		}
		return nil
	}
	seek := func(p float64) error {
		controlling = true
		defer func() { controlling = false }()
		started := time.Now()
		defer func() {
			if profiling {
				fmt.Printf("seek_control_ms=%.3f\n", time.Since(started).Seconds()*1000)
			}
		}()
		wasPaused := paused
		if aligning {
			if e := adoptPair(); e != nil {
				return e
			}
		}
		if e := pause(true); e != nil {
			return e
		}
		if e := cs[0].cmd("seek", fmt.Sprint(p), "absolute+exact"); e != nil {
			return e
		}
		if e := settle(); e != nil {
			return e
		}
		if e := follow(); e != nil {
			return e
		}
		if !wasPaused {
			return pause(false)
		}
		return nil
	}
	// dragTo shows a picture of each side near p of the left film, for a bar that is still
	// being dragged. A keyframe needs no other picture decoded before it, and neither side
	// waits for where the other one landed.
	dragTo := func(p float64) error {
		controlling = true
		defer func() { controlling = false }()
		if aligning {
			if e := adoptPair(); e != nil {
				return e
			}
		}
		if !loose {
			looseResume = !paused && !pairHold
			loose, pairHold, paused = true, false, true
			looseAt = p
			if e := pause(true); e != nil {
				return e
			}
		}
		looseAt = p
		if e := cs[0].cmd("seek", fmt.Sprint(p), "absolute+keyframes"); e != nil {
			return e
		}
		if !solo {
			at, _ := cs[0].mapping().Target(p + cs[0].offset)
			target, covered := pairTarget(at)
			cs[1].noMatch = !covered
			if e := cs[1].cmd("seek", strconv.FormatFloat(target, 'f', 9, 64), "absolute+keyframes"); e != nil {
				return e
			}
		}
		if e := settle(); e != nil {
			return e
		}
		for i := range cs {
			cs[i].rebase(cs[i].pts())
		}
		return nil
	}
	// landDrag ends a drag, if there is one, with the one exact seek to p.
	landDrag := func(p float64) error {
		if loose {
			loose, paused = false, !looseResume
		}
		return seek(p)
	}
	step := func(back bool) error {
		controlling = true
		defer func() { controlling = false }()
		if e := pause(true); e != nil {
			return e
		}
		p := cs[0].mapping().ObservedStart(cs[0].pts())
		last, _ := cs[0].mapping().Target(math.MaxFloat64)
		if (!back && timeline.Finite(p) && p >= last-1e-6) || (back && p <= 1e-6) {
			return follow()
		}
		cmd := "frame-step"
		if back {
			cmd = "frame-back-step"
		}
		if e := cs[0].cmd(cmd); e != nil {
			return e
		}
		if e := settle(); e != nil {
			return e
		}
		if e := follow(); e != nil {
			return e
		}
		return settle()
	}
	// Manual controls deliberately publish a pair outside the current relation.
	// move takes one side seconds back or forward, or by one picture for 0.
	move := func(side int, back bool, seconds float64) error {
		controlling = true
		defer func() { controlling = false }()
		aligning = true
		paused = true
		if e := pause(true); e != nil {
			return e
		}
		c := &cs[side]
		// Manual selection owns paused clocks. Render the requested picture as
		// soon as it is ready instead of waiting for a playback target time.
		c.p.unpaced = 1
		defer func() { c.p.unpaced = 0 }()
		selection := c.mapping()
		if len(c.selectionFrames) > 0 {
			selection.Frames = c.selectionFrames
		}
		p := selection.ObservedStart(c.pts())
		last, _ := selection.Target(math.MaxFloat64)
		p = math.Min(p, last)
		if seconds == 0 {
			if (!back && (c.eof || p >= last-1e-6)) || (back && p <= c.startPTS+1e-6) {
				c.rebase(p)
				return nil
			}
			command := "frame-step"
			if back {
				command = "frame-back-step"
			}
			if e := c.cmd(command); e != nil {
				return e
			}
		} else {
			delta := seconds
			if back {
				delta = -delta
			}
			if hand.on && selection.FPS > 0 {
				delta += .5 / selection.FPS // The nearest picture, so that there and back is where it was.
			}
			target, _ := selection.Target(math.Max(c.startPTS, p+delta) + c.offset)
			if e := c.cmd("seek-picture", fmt.Sprint(target), "absolute+exact"); e != nil {
				return e
			}
		}
		if e := settle(); e != nil {
			return e
		}
		c.rebase(math.Min(last, selection.ObservedStart(c.pts())))
		return nil
	}
	// Chapter keys move the reference to a chapter of A; B follows the current
	// mapping through the ordinary seek.
	chapter := func(next bool) error {
		n, err := strconv.Atoi(cs[0].get("chapters"))
		if err != nil || n <= 0 {
			fmt.Println("control warning: reference has no chapters")
			notices.post(time.Now(), "NO CHAPTERS IN REFERENCE")
			return nil
		}
		starts := make([]float64, 0, n)
		for i := 0; i < n; i++ {
			if v, err := strconv.ParseFloat(cs[0].get(fmt.Sprintf("chapter-list/%d/time", i)), 64); err == nil {
				starts = append(starts, v)
			}
		}
		target, ok := chapterTarget(starts, cs[0].pts(), next)
		if !ok {
			return nil
		}
		return seek(target)
	}
	currentRelation := func() syncRelation {
		r := syncRelation{mode: mode, override: override, offsetB: cs[1].offset, set: offsetSet, fps: [2]float64{cs[0].alignedFPS, cs[1].alignedFPS}, rateOfB: rateOfB}
		if o.FrameAlignment != nil {
			a := *o.FrameAlignment // adoptPair changes it in place.
			r.alignment = &a
		}
		return r
	}
	// commitRelation is the one way a relation comes into force. The caller has
	// paused the pair, and re-follows or re-seeks B afterwards.
	commitRelation := func(r syncRelation) error {
		speeds := r.speeds()
		if solo {
			speeds[0] = 1 // Alone, at its own speed.
		}
		for i, s := range speeds {
			if e := cs[i].set("speed", fmt.Sprint(s), false); e != nil {
				return e
			}
		}
		rateOfB = r.rateOfB
		o.FrameAlignment, mode, override = r.alignment, r.mode, r.override
		cs[1].offset, offsetSet = r.offsetB, r.set
		for i := range cs {
			cs[i].alignedFPS = r.fps[i]
		}
		return nil
	}
	// validateRelation checks an alignment against the mapping the cores would
	// have once it is committed.
	validateRelation := func(a *timeline.FrameAlignment) error {
		src := sources()
		for i := range src {
			src[i].Frames = cs[i].src.Timeline
			src[i].FPS = a.LocalFPS(i)
			if cs[i].gridOnly {
				src[i].Frames = nil // Mapped by the grid; the packet list is not one picture per step.
			}
			if len(src[i].Frames) == 0 && !gridFits(i, a.LocalFPS(i)) {
				g, _ := timing.grid(i)
				return fmt.Errorf("source %d rate %.5f does not fit its measured %.5f over the whole video", i, a.LocalFPS(i), g.Rate)
			}
		}
		return a.Validate(src)
	}
	// setSync tries each choice in order inside one pause and commits the first
	// that validates, then re-follows B under it, so the pair on screen is the
	// anchor pair of the new relation. It is a control like seek: it runs on the
	// control goroutine through pause/follow/settle and never holds the render
	// owner. A playing pair resumes afterwards; a pair paused (including at EOF)
	// stays paused. If no choice is usable the old relation is untouched.
	setSync := func(choices []syncChoice) error {
		controlling = true
		defer func() { controlling = false }()
		wasPaused := paused
		if e := pause(true); e != nil {
			return e
		}
		pair := [2]float64{cs[0].framePTS(), cs[1].framePTS()}
		var plan syncPlan
		var chosen syncChoice
		var skipped []string
		var skips []syncSkip
		found := false
		for _, c := range choices {
			var err error
			if c.mode != syncTimestamp && !anchoredReady() {
				err = refuse(refuseNeedsIndex, 0, "anchored modes need the rate check or the packet index (still running, or unavailable)")
			} else {
				plan, err = planSync(c.mode, c.override, native, nativeConstant, pair, validateRelation)
			}
			if err == nil {
				chosen, found = c, true
				break
			}
			skipped = append(skipped, fmt.Sprintf("%s (A %s, B %s): %v", c.mode, rateLabel(c.override[0]), rateLabel(c.override[1]), err))
			skips = append(skips, syncSkip{c.mode, err})
		}
		if !found {
			if !wasPaused {
				if e := pause(false); e != nil {
					return e
				}
			}
			// The notice goes up with the console warning the caller prints.
			return &syncUnchanged{
				text:   fmt.Sprintf("sync unchanged, nothing usable: %s", strings.Join(skipped, "; ")),
				notice: syncRefusedNotice(skips, indexPhaseNow() == indexFailed),
			}
		}
		for _, why := range skipped {
			fmt.Printf("sync note: skipped %s\n", why)
		}
		notices.post(time.Now(), syncChangedNotice(chosen.mode, skips, indexPhaseNow() == indexFailed))
		relation := syncRelation{mode: plan.mode, alignment: plan.alignment, override: chosen.override, offsetB: cs[1].offset, fps: plan.rates}
		if plan.alignment == nil {
			relation.offsetB, relation.set = cs[0].offset+pair[0]-pair[1], true
		}
		if e := commitRelation(relation); e != nil {
			return e
		}
		undo, autoWanted = nil, false
		if plan.mode != syncTimestamp {
			for i := range chosen.override {
				if note := overrideNote(i, chosen.override[i], native[i]); note != "" {
					fmt.Printf("sync note: %s rate set to %.6f, measured %.6f\n", string("AB"[i]), chosen.override[i], native[i])
					notices.post(time.Now(), note)
				}
			}
		}
		aligning = false
		if e := follow(); e != nil {
			return e
		}
		if e := settle(); e != nil {
			return e
		}
		fmt.Printf("sync_mode=%s A=%.9f B=%.9f speed=%.9f\n", mode, pair[0], pair[1], syncSpeed(plan.alignment))
		if !wasPaused {
			return pause(false)
		}
		return nil
	}
	// undoAuto restores the relation from before the automatic or locked sync. A
	// stays where it is.
	var setLineup func(a, b int, l lineup) // Set below.
	undoAuto := func() error {
		if undo == nil {
			return nil
		}
		controlling = true
		defer func() { controlling = false }()
		if e := pause(true); e != nil {
			return e
		}
		if e := commitRelation(*undo); e != nil {
			return e
		}
		undo, autoWanted = nil, false
		// Unless there is an older sync, which is in force again, the sound has no place
		// either. Finding the same one again for it would be against the user's word.
		setLineup(sides[0], sides[1], lineup{failed: undoneText})
		if e := stored.unlock(ctx); e != nil {
			fmt.Printf("sync warning: not stored: %v\n", e)
		}
		onPicture.post(time.Now(), "SYNC UNDONE - IT IS AS IT WAS BEFORE")
		aligning = false
		if e := follow(); e != nil {
			return e
		}
		if !paused {
			return pause(false)
		}
		return settle()
	}
	// landLeft moves A to the picture that belongs to B's at shown, which follow then
	// finds again. Without a map both are at the same time.
	landLeft := func(m *timeline.TimeMap, shown float64) error {
		if fps := cs[1].mapping().FPS; fps > 0 {
			shown += .5 / fps // The middle of the picture, so that rounding cannot tip it.
		}
		if m != nil {
			shown, _ = m.Inverse().At(shown)
		}
		if e := cs[0].cmd("seek", strconv.FormatFloat(math.Max(0, shown), 'f', 9, 64), "absolute+exact"); e != nil {
			return e
		}
		return settle()
	}
	// applyAuto puts an automatic sync in force. A stays where it is, unless it is the
	// side that was changed.
	applyAuto := func(m timeline.TimeMap, atB bool) error {
		if undo == nil || autoAgain {
			before := currentRelation()
			undo = &before
		}
		autoApplied, autoAgain = true, false
		relation := syncRelation{mode: syncAuto, alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}, offsetB: cs[1].offset, rateOfB: atB}
		if solo {
			return commitRelation(relation) // B comes into place when it is shown again.
		}
		controlling = true
		defer func() { controlling = false }()
		wasPaused := paused
		if e := pause(true); e != nil {
			return e
		}
		shown := cs[1].framePTS()
		if e := commitRelation(relation); e != nil {
			return e
		}
		if leftIsNew {
			if e := landLeft(&m, shown); e != nil {
				return e
			}
		}
		if e := follow(); e != nil {
			return e
		}
		if !wasPaused {
			return pause(false)
		}
		return settle()
	}
	// paceRates are the two picture rates if they differ, so that there is a pace to
	// choose.
	paceRates := func() (rates [2]float64, ok bool) {
		for i := range rates {
			var mean bool
			if rates[i], mean = nativeFPS(i); mean {
				return rates, false
			}
		}
		return rates, timeline.MixedRates(rates[0], rates[1])
	}
	// movedNow is how far, in seconds, B's shown picture is from the one hand.from names.
	movedNow := func(shown [2]float64) float64 {
		target, _ := timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &hand.from}.Target(sources(), cs[0].mapping().ObservedStart(shown[0]))
		return notBeforeFirst(sources()[1], shown[1]) - target
	}
	// startManual turns manual sync mode on. The correction so far is the pair on
	// screen against hand.before, the sync that cancelManual returns to.
	startManual := func() error {
		controlling = true
		defer func() { controlling = false }()
		hand = manualSync{on: true, playing: !paused, before: currentRelation(), undo: undo, auto: autoWanted}
		moved := aligning || cs[1].offset != o.ContentOffsets[1]
		pairHold, tapResume, paused = false, false, true
		e := pause(true)
		if e == nil && aligning { // Moved by hand before: start from that pair.
			e = adoptPair()
		}
		if e != nil {
			hand = manualSync{}
			return e
		}
		hand.at = cs[0].framePTS()
		hand.from = hand.before.timeMap(cs[0].offset)
		// With no sync yet, start from what the running times point to: both films from
		// their first picture on. A pair moved by hand before stays.
		if rates, ok := paceRates(); ok && mode == syncTimestamp && !moved && likelyPace([2]float64{cs[0].duration, cs[1].duration}, rates) != paceOwn {
			scale, atB := paceLeft.relation(rates)
			m := atScale(hand.from, scale)
			if e := commitRelation(syncRelation{mode: syncAuto, override: override, offsetB: cs[1].offset, rateOfB: atB, alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}}); e != nil {
				return e
			}
			hand.from = m
			return follow()
		}
		return nil
	}
	endManual := func() {
		hand = manualSync{}
	}
	// matchAt makes the pair on screen the match for the whole film: the relation in
	// force at this scale, moved as a whole.
	matchAt := func(scale float64, atB bool) error {
		pair := [2]float64{cs[0].framePTS(), notBeforeFirst(sources()[1], cs[1].framePTS())}
		m := atScale(currentRelation().timeMap(cs[0].offset), scale)
		if e := commitRelation(syncRelation{mode: syncAuto, override: override, offsetB: cs[1].offset, rateOfB: atB, alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: &m}}); e != nil {
			return e
		}
		moved := o.FrameAlignment.Through(sources(), pair)
		o.FrameAlignment = &moved
		aligning = false
		return nil
	}
	matchShown := func() error { return matchAt(syncSpeed(o.FrameAlignment), rateOfB) }
	// setPace is what S and K do: both films at this one's rate, or if they are, each at
	// its own speed again. The pair on screen stays the match.
	setPace := func(p pace) error {
		rates, ok := paceRates()
		if !ok {
			return nil
		}
		controlling = true
		defer func() { controlling = false }()
		if paceOf(syncSpeed(o.FrameAlignment), rateOfB, rates) == p {
			p = paceOwn
		}
		corrected := movedNow([2]float64{cs[0].framePTS(), cs[1].framePTS()})
		if e := matchAt(p.relation(rates)); e != nil {
			return e
		}
		hand.from = o.FrameAlignment.Map.Shifted(-corrected)
		return follow()
	}
	// lockManual keeps the pair on screen, stays paused, and stores the sync.
	lockManual := func() error {
		controlling = true
		defer func() { controlling = false }()
		if e := matchShown(); e != nil {
			return e
		}
		before := hand.before
		undo, autoWanted = &before, false
		fallbackReason = "" // It was about the sync this replaces.
		endManual()
		m := *o.FrameAlignment.Map
		setLineup(sides[0], sides[1], lineup{known: true, m: m})
		fmt.Printf("manual sync locked: %s A=%.6f B=%.6f\n", mapText(m), cs[0].framePTS(), cs[1].framePTS())
		onPicture.post(time.Now(), mapNotice("SYNC LOCKED", m))
		if e := stored.lock(ctx, m, rateOfB); e != nil {
			fmt.Printf("sync warning: not stored: %v\n", e)
			onPicture.post(time.Now(), "SYNC LOCKED - BUT NOT STORED FOR NEXT TIME")
		}
		if e := follow(); e != nil {
			return e
		}
		return settle()
	}
	// cancelManual is as if the mode had never been on.
	cancelManual := func() error {
		was := hand
		endManual()
		aligning = false
		if e := commitRelation(was.before); e != nil {
			return e
		}
		undo, autoWanted = was.undo, was.auto
		if e := seek(was.at); e != nil {
			return e
		}
		if was.playing {
			paused = false
			return pause(false)
		}
		return nil
	}
	// pollAuto acts on the automatic sync's answers. A sync set by hand meanwhile
	// wins, and a key being held is not interrupted.
	pollAuto := func() {
		select {
		case f := <-autoCh:
			autoNext, autoRunning = &f, !f.final
		default:
		}
		if autoNext == nil || hand.on {
			return
		}
		down := false
		onMain(func() { down = C.forward_read().down != 0 })
		if down || holdSide >= 0 || pairHold || tapResume {
			return
		}
		f := *autoNext
		autoNext = nil
		if stored.turned {
			f = f.swapped()
		}
		if f.err == nil && f.final && autoWanted && !aligning { // Else what was set or undone by hand counts.
			setLineup(sides[0], sides[1], lineup{known: true, m: f.m})
		}
		tell := func(stay bool, text string) {
			switch {
			case solo: // The list of tracks says what it means for the sound.
			case stay:
				onPicture.hold(text)
			default:
				onPicture.post(time.Now(), text)
			}
		}
		var e error
		switch {
		case !autoWanted || aligning:
			autoWanted = false
			if f.err == nil && f.final {
				fmt.Println("auto-sync: not applied, sync was set by hand")
			}
			return
		case f.err != nil:
			autoFailed = time.Now()
			if autoApplied { // The first answer did not hold up.
				e = undoAuto()
			}
			setLineup(sides[0], sides[1], lineup{failed: searchFailedText(f.err)})
			tell(true, notSyncedNotice(f.err))
		case mode == syncAuto && reflect.DeepEqual(*o.FrameAlignment.Map, f.m):
			tell(false, syncedNotice(f))
		default:
			if e = applyAuto(f.m, f.rateOfB); e == nil {
				if f.final { // Until then the progress is on the picture.
					tell(false, syncedNotice(f))
				}
				fmt.Printf("auto-sync applied elapsed_ms=%.0f final=%t cached=%t A=%.6f B=%.6f\n", time.Since(startup).Seconds()*1000, f.final, f.cached, cs[0].framePTS(), cs[1].framePTS())
			}
		}
		if e != nil {
			fmt.Printf("control warning: %v\n", e)
			notices.post(time.Now(), controlNotice(e))
		}
	}
	// pollTiming takes what the background timing work has produced: sampled
	// rates, then the full scan, and acts on it. It runs from the main loop and
	// from service, never inside a control (setSync is not re-entered).
	var pollSound func() error // Set below.
	pollTiming := func() error {
		if loose {
			return nil // Some of it goes by the pair on screen. It waits for the end of the drag.
		}
		for drained := false; !drained; {
			select {
			case m := <-sampledCh:
				consumeSampled(m)
			default:
				drained = true
			}
		}
		byRate := !indexInstalled
		select {
		case r := <-index:
			consumeIndex(r)
		default:
		}
		installIndex()
		if alignmentError != nil {
			return alignmentError
		}
		if byRate && indexInstalled && paused && !solo && !aligning && !hand.on {
			// By the measured rates alone B can have landed a picture off. Nothing else
			// corrects a paused pair, and one that does not match is not shown.
			if matched, valid := pairMatches(cs[0].framePTS(), cs[1].framePTS()); valid && !matched {
				controlling = true
				e := follow()
				controlling = false
				if e != nil {
					return e
				}
			}
		}
		if fallbackReason != "" && !hand.on && !solo {
			// The full scan shows the anchored relation in force does not hold:
			// say why and return to timestamp mode, which does not depend on a
			// constant rate. The pair on screen becomes its offset.
			reason := fallbackReason
			fallbackReason = ""
			fmt.Printf("full-scan warning: anchored sync does not fit the packets (%s); back to timestamp mode\n", reason)
			if e := setSync([]syncChoice{{mode: syncTimestamp}}); e != nil {
				fmt.Printf("control warning: %v\n", e)
			}
			notices.post(time.Now(), fitNotice("FULL SCAN: TIMING DOES NOT FIT - BACK TO TIMESTAMP SYNC", noticeMax))
		}
		for drained := false; !drained; {
			select {
			case r := <-reads:
				if r.path != releases[r.at] && len(r.media.Video) == 0 {
					readAgain(r.at) // It was renamed before it could be read.
					break
				}
				takeIn(r.at, r.readRelease)
				unread--
				arrange()
				listReleases()
			case r := <-stillReads:
				stills[r.at] = r.still
				listReleases()
			case r := <-barReads:
				bars[r.at] = r.blackBars
			case l := <-lengths:
				rows[l.at].is.lasts(l.pictureLength)
				listReleases()
			default:
				drained = true
			}
		}
		wantBars()
		pollAuto()
		if e := pollSound(); e != nil {
			fmt.Printf("sound warning: %v\n", e)
		}
		playingFlag.Store(!paused)
		// The yielding state is read on every poll; each failure kind is reported
		// once. A priority failure must not hide a later suspension failure.
		lines, unthrottled, became := throttle.poll(&scanThrottle)
		for _, l := range lines {
			fmt.Println(l)
		}
		timing.unthrottled = unthrottled
		if became {
			notices.post(time.Now(), "FULL SCAN NOT YIELDING TO PLAYBACK - COULD NOT PAUSE IT")
		}
		return nil
	}
	// How the releases lie to each other, by their numbers: read from the store or found.
	// The pair on screen goes by the sync in force instead.
	lineups := map[[2]int]lineup{}
	setLineup = func(a, b int, l lineup) {
		lineups[[2]int{a, b}] = l
		if !l.known {
			lineups[[2]int{b, a}] = l
		}
		if back := (pairRecord{Schema: pairSchema, Map: l.m}).swapped(); l.known && back.Schema != 0 {
			lineups[[2]int{b, a}] = lineup{known: true, m: back.Map}
		}
	}
	type lookedUp struct {
		pair [2]int
		l    lineup
	}
	lookups, lookingUp := make(chan lookedUp, 64), map[[2]int]bool{}
	lineupBetween := func(picture, release int) lineup {
		pair := [2]int{picture, release}
		if release < 0 || releases[release] == releases[picture] {
			return sameFile
		}
		if synced := currentRelation().synced(); synced && pair == sides {
			return lineup{known: true, m: currentRelation().timeMap(cs[0].offset)}
		} else if synced && pair == [2]int{sides[1], sides[0]} {
			if back := (pairRecord{Schema: pairSchema, Map: currentRelation().timeMap(cs[0].offset)}).swapped(); back.Schema != 0 {
				return lineup{known: true, m: back.Map}
			}
		}
		l, ok := lineups[pair]
		if !ok && !lookingUp[pair] {
			lookingUp[pair] = true
			paths := [2]string{releases[pair[0]], releases[pair[1]]}
			jobs.Go(func() {
				m, known := LoadPairSync(ctx, o.Timings, paths)
				select {
				case lookups <- lookedUp{pair, lineup{known: known, m: m}}:
				case <-ctx.Done():
				}
			})
		}
		return l
	}
	lineupOf := func(release int) lineup { return lineupBetween(sides[0], release) }
	// The search for the release of the selected track, where no sync is stored.
	var searchCh chan autoFound
	var searchPercent *atomic.Int32
	searching := [2]int{-1, -1}
	search := func(pair [2]int) {
		endSearch()
		var searchCtx context.Context
		searchCtx, endSearch = context.WithCancel(ctx)
		searching, searchCh, searchPercent = pair, make(chan autoFound, 2), new(atomic.Int32)
		job := &pairSync{store: o.Timings, paths: [2]string{releases[pair[0]], releases[pair[1]]}}
		out, percent := searchCh, searchPercent
		jobs.Go(func() { autoSync(searchCtx, job, percent, out, make(chan struct{})) })
	}
	// soundNow is the moment of the left file that the sound is placed for: the picture
	// that is up, or in playback the one that mpv has next.
	soundNow := func() float64 {
		at := cs[0].framePTS()
		if !paused && timeline.Finite(cs[0].currentPTS) {
			at = cs[0].currentPTS
		}
		if fps := cs[0].mapping().FPS; fps > 0 {
			at += .5 / fps // So that a rounded timestamp does not fall before a change of offset.
		}
		return at
	}
	// subNow is that for the subtitles, and clipFor the clip with a track for a moment of its
	// own file.
	subNow := func() float64 { return cs[0].framePTS() }
	clipFor := func(t soundTrack, at float64) (subClip, bool) {
		var how []string
		for _, u := range subs.tracks {
			if u.id.release == t.id.release && u.sub.file == "" { // They are in the order of the file.
				how = append(how, u.sub.clip)
			}
		}
		return clips.at(clipOf{t.id.release, t.sub.file}, releases[t.id.release], how, at)
	}
	subsReading := false // The clip for the selected track is not there yet.
	trackLines = func() []trackRow {
		at := soundNow()
		b := &board
		if subbing {
			b, at = &subs, subNow()
		}
		return b.soundRows(func(t soundTrack) string {
			percent := -1
			switch pair := [2]int{sides[0], t.id.release}; {
			case pair == searching:
				percent = int(searchPercent.Load())
			case pair == sides && autoRunning:
				percent = max(0, int(autoPercent.Load()))
			}
			l := lineupOf(t.id.release)
			_, heard := l.placing(at, 0)
			if subbing {
				return subtitleNote(t, l, percent, !heard, t.id == subs.now && subsReading)
			}
			return trackNote(t, l, percent, !heard)
		})
	}
	// landSound places a track (soundplay.go). Alone, the player can do that while it
	// plays. In a pair both stop for a moment, so that they go on together.
	landSound := func(aid int, delay float64) error {
		c := &cs[0]
		if e := errFirst(c.mute(true)); e != nil {
			return e
		}
		fmt.Printf("sound track=%d delay=%.6f at=%.6f\n", aid, delay, cs[0].framePTS())
		if solo && !paused {
			c.sound.landing = c.restarts + 1
			return errFirst(c.place(aid, delay), c.request("seek", "0", "relative+exact"))
		}
		was := controlling
		controlling = true
		defer func() { controlling = was }()
		if e := pause(true); e != nil {
			return e
		}
		here := c.mapping().ObservedStart(c.framePTS()) // Before the change, which moves mpv's clock.
		if e := c.place(aid, delay); e != nil {
			return e
		}
		if e := errFirst(c.cmd("seek", strconv.FormatFloat(here, 'f', 9, 64), "absolute+exact"), settle()); e != nil {
			return e
		}
		c.rebase(c.pts())
		if !aligning {
			if e := errFirst(follow(), settle()); e != nil {
				return e
			}
			followerHeld = false
			reentry.reset()
		}
		if e := c.mute(board.muted); e != nil {
			return e
		}
		if !paused {
			return pause(false)
		}
		return nil
	}
	var word message // The line of the panel about marking, moving and building.
	// The form for the final file wants every version that it takes something from lined up with
	// the picked one, and has the search for itself until then.
	desk := newBuildDesk(ctx, &jobs, s.lib, s.queue, o.Settings)
	defer desk.close()
	desking := false // There is something to line up for it.
	choice := func() buildChoice {
		return chosenParts(releases, rows, picked, &board, &subs, desk.out, func(release int) (lineup, int) {
			pair := [2]int{picked, release}
			back := [2]int{release, picked}
			if autoRunning && (pair == sides || back == sides) { // What is in force may be its first guess.
				return lineup{}, max(0, int(autoPercent.Load()))
			}
			if pair == searching || back == searching {
				return lineup{}, int(searchPercent.Load())
			}
			return lineupBetween(picked, release), -1
		})
	}
	folderPicks := folderChannel() // From the system's chooser; form is negative for the staging folder.
	closeChooser := func() {}
	defer func() { closeChooser() }()
	pollDesk := func() {
		select {
		case p := <-folderPicks:
			if id := max(p.form, -p.form); id == desk.form.id {
				desk.form.choosing = false
				switch {
				case p.err != nil:
					word.post(time.Now(), "Cannot browse: "+sentence(p.err))
				case len(p.paths) > 0:
					desk.giveFolder(p.paths[0], p.form < 0)
				}
				form := desk.form
				renderer.call(func() { showBuildForm(form) })
			}
		default:
		}
		if desking = false; !desk.isOpen() {
			return
		}
		if picked < 0 {
			desk.close()
			renderer.call(func() { showBuildForm(buildForm{}) })
			return
		}
		c := choice()
		if c.need >= 0 {
			desking = true
			pair, back := [2]int{picked, c.need}, [2]int{c.need, picked}
			if l, asked := lineups[pair]; asked && !l.known && l.failed == "" && pair != searching && back != searching && !(autoRunning && (pair == sides || back == sides)) {
				search(pair)
			}
		}
		if desk.update(c) {
			form := desk.form
			renderer.call(func() { showBuildForm(form) })
		}
	}
	var soundListed, soundChecked time.Time
	var pollSubs func() error
	// lineUp has the release of a track lined up with the picture, where that is not known.
	// It reports whether there is something to find.
	lineUp := func(b *soundBoard) bool {
		if b.at(b.now) < 0 {
			return false
		}
		pair, line := [2]int{sides[0], b.now.release}, lineupOf(b.now.release)
		if _, asked := lineups[pair]; !asked || line.known || line.failed != "" {
			return false
		}
		// The pair on screen finds its own; and in the picture panel it comes first.
		if autoRunning && (!solo || pair == sides) {
			return false
		}
		if pair != searching {
			search(pair)
		}
		return true
	}
	// pollSound keeps the selected tracks of the sound and the subtitles on the left picture:
	// it finds out how the two releases lie to each other, places the track, and places it
	// again where that changes.
	pollSound = func() error {
		for drained := false; !drained; {
			select {
			case r := <-lookups:
				delete(lookingUp, r.pair)
				if _, ok := lineups[r.pair]; !ok {
					setLineup(r.pair[0], r.pair[1], r.l)
				}
			default:
				drained = true
			}
		}
		select {
		case f := <-searchCh:
			if !f.final {
				break
			}
			l := lineup{known: true, m: f.m}
			if f.err != nil {
				l = lineup{failed: searchFailedText(f.err)}
			}
			setLineup(searching[0], searching[1], l)
			searching = [2]int{-1, -1}
		default:
		}
		if autoRunning && searching == sides { // The pair looks for its own.
			endSearch()
			searching, searchCh = [2]int{-1, -1}, nil
		}
		if hand.on && board.muted {
			return cs[0].mute(true)
		}
		if hand.on || holdSide >= 0 {
			return nil
		}
		if now := time.Now(); solo && now.Sub(soundListed) > 100*time.Millisecond {
			soundListed = now
			if !slices.Equal(trackLines(), listed) {
				listReleases()
			}
		}
		board.start(sides[0])
		// The panel in use comes first: there is one search at a time.
		if !desking && !(solo && subbing && lineUp(&subs)) {
			lineUp(&board)
		}
		c := &cs[0]
		if c.commandPending || c.seeking || c.completionPending {
			return nil
		}
		if e := pollSubs(); e != nil {
			fmt.Printf("subtitles warning: %v\n", e)
		}
		if c.sound.volume != board.volume+1 {
			c.sound.volume = board.volume + 1
			if e := c.set("volume", strconv.Itoa(board.volume), false); e != nil {
				return e
			}
		}
		i := board.at(board.now)
		if i < 0 {
			return c.mute(true)
		}
		t := &board.tracks[i]
		line := lineupOf(t.id.release)
		delay, heard := line.placing(soundNow(), board.nudge[t.id])
		if !heard || t.broken != "" {
			return c.mute(true)
		}
		path := releases[t.id.release]
		if c.sound.aid == 0 && path == releases[sides[0]] && delay == 0 {
			// The track that mpv has selected has been running with the picture all along.
			if own := c.audioTracks(0); t.id.n < len(own) && c.get("aid") == strconv.Itoa(own[t.id.n]) {
				c.sound.aid, c.sound.start = own[t.id.n], t.id
			}
		}
		if c.sound.aid > 0 && c.sound.start == t.id && delay == 0 {
			return c.mute(board.muted)
		}
		ids, failed := c.soundIDs(path)
		switch {
		case failed || ids != nil && t.id.n >= len(ids):
			t.broken = "Cannot be played: the player could not open it."
			return c.mute(true)
		case ids == nil:
			return c.mute(true) // Being opened: silence, not another track than the list says.
		case !c.placed(ids[t.id.n], delay):
			soundChecked, c.sound.start = time.Now(), noTrack
			return landSound(ids[t.id.n], delay)
		}
		if c.sound.landing > 0 && c.restarts >= c.sound.landing {
			c.sound.landing = 0
		}
		if since := time.Since(soundChecked); since > 500*time.Millisecond && since < time.Hour {
			soundChecked = time.Now().Add(-time.Hour) // Once for each placing.
			if c.lost() {
				t.broken = "Cannot be played: the player has no way to decode it, or there is no sound output."
				c.sound.aid = 0
			}
		}
		return c.mute(board.muted || c.sound.landing > 0)
	}
	// pollSubs shows the selected subtitles, in their panel only: nothing is over the pictures
	// where these are compared.
	var subsChecked time.Time
	subsShown := noTrack
	pollSubs = func() error {
		c := &cs[0]
		i := subs.at(subs.now)
		if subsReading = false; !solo || !subbing || i < 0 {
			return c.hideSubs()
		}
		t, at := &subs.tracks[i], subNow()
		line := lineupOf(t.id.release)
		delay, there := line.placing(at, subs.nudge[t.id])
		if !there || t.broken != "" {
			return c.hideSubs()
		}
		path, n := t.sub.file, t.sub.index
		if path == "" || t.sub.kind == subtitlePicture {
			clip, ok := clipFor(*t, at-delay)
			if clip.err != nil {
				fmt.Printf("subtitles warning: version %d: %v\n", rows[t.id.release].number, clip.err)
				t.broken = "Cannot be shown: the file could not be read."
				return c.hideSubs()
			}
			if subsReading = !ok; !ok || clip.path == "" {
				return c.hideSubs()
			}
			path = clip.path
			for _, u := range subs.tracks { // The clip has only those that can be shown.
				if t.sub.file == "" && u.id.release == t.id.release && u.sub.file == "" && u.sub.index < t.sub.index && u.sub.clip == "" {
					n--
				}
			}
		}
		ids, failed := c.subIDs(path)
		switch {
		case failed || ids != nil && n >= len(ids):
			t.broken = "Cannot be shown: the player could not open it."
			return c.hideSubs()
		case ids == nil:
			// Being opened. The clip before may stay for that moment, but no other track.
			if subsReading = subsShown != t.id; subsReading {
				return c.hideSubs()
			}
			return nil
		case c.subs.sid != ids[n] || math.Abs(c.subs.delay-delay) > 1e-6:
			subsChecked, subsShown = time.Now(), t.id
			fmt.Printf("subtitles track=%d delay=%.6f at=%.6f\n", ids[n], delay, at)
			if e := c.showSubs(ids[n], delay); e != nil {
				return e
			}
			for old := range maps.Clone(c.subs.files) {
				if !clips.used(old) {
					if e := c.closeSubs(old); e != nil {
						return e
					}
					os.Remove(old)
				}
			}
		}
		if since := time.Since(subsChecked); since > 500*time.Millisecond && since < time.Hour {
			subsChecked = time.Now().Add(-time.Hour) // Once for each time it was selected.
			if c.lostSubs() {
				t.broken = "Cannot be shown: the player has no way to decode it."
				c.subs.sid = 0
			}
		}
		return nil
	}
	// setAnchor is the one-key anchor: the pair shown now becomes the anchor of
	// the active mode. It refuses during playback or a hold rather than anchoring
	// whatever happened to be on screen. A hold released a moment ago is not at
	// rest yet (its last picture may still be in flight), so the pair is read only
	// after a settled pause that counts that release as a play->pause transition.
	setAnchor := func() error {
		// The main loop reads input before it services holds, so a release the
		// native side has already acted on may not have reached holdSide yet.
		if e := holdService(); e != nil {
			return e
		}
		if !paused || holdSide >= 0 {
			fmt.Println("control warning: set the anchor while paused, after stepping A and B to matching pictures")
			notices.post(time.Now(), "ANCHOR NEEDS PAUSE - STEP A AND B TO THE SAME PICTURE")
			return nil
		}
		controlling = true
		defer func() { controlling = false }()
		if e := pause(true); e != nil {
			return e
		}
		if e := adoptPair(); e != nil {
			return e
		}
		fmt.Printf("sync_anchor mode=%s A=%.9f B=%.9f\n", mode, cs[0].framePTS(), cs[1].framePTS())
		return nil
	}
	// rateKey cycles the declared rate of one side (both in same-cadence mode).
	// In an anchored mode, rates whose grid does not fit the packets are skipped
	// so the cycle cannot stall on them; in timestamp mode it only records the
	// choice for the next anchored mode.
	rateKey := func(side int) error {
		next := overrideAfterKey(mode, override, side)
		if mode == syncTimestamp || mode == syncAuto {
			override = next
			fmt.Printf("sync_rate_override A=%s B=%s (used when an anchored mode is chosen)\n", rateLabel(override[0]), rateLabel(override[1]))
			notices.post(time.Now(), fitNotice(fmt.Sprintf("%s RATE %s - USED WHEN AN ANCHORED MODE IS CHOSEN", string("AB"[side&1]), rateLabel(override[side&1])), noticeMax))
			return nil
		}
		choices := []syncChoice{{mode, next}}
		for range timeline.StandardRates {
			next = overrideAfterKey(mode, next, side)
			choices = append(choices, syncChoice{mode, next})
		}
		return setSync(choices)
	}
	wantRef := -1
	var samples, invalid, mismatch, positiveGap, missing int
	measurementFailures := 0
	var clock, gap, wall float64
	var phaseStart time.Time
	lastMismatch := 0.0
	var mismatchStart time.Time
	maxMismatchDuration := 0.0
	// Timed playback of a pair at two different picture rates is scored by
	// the content-time budget (internal/sync/budget.go), not by the strict
	// identity rule: a sample between the two grids' change instants can show
	// either follower picture. Every other phase, and same-rate playback,
	// keeps the strict rule; strictMismatch is reported next to the budget.
	budgetScoring := false
	var budget timeline.BudgetTally
	var strictMismatch int
	var lateDecoderAhead int           // Late samples where the follower was decoded but unpublished.
	var followerDecoderAhead bool      // Set by sampleComposed for the sample it scores.
	seenRef, seenAt := -2, time.Time{} // First sample's reference picture ID, and when it first appeared.
	repairs := 0
	episodeRepairs := 0
	var episodeDurations []float64
	sample := func() {
		samples++
		if cs[0].id < 0 || cs[1].id < 0 {
			invalid++
			return
		}
		refID := cs[0].id - o.IdentityOrigins[0]
		followerID := cs[1].id - o.IdentityOrigins[1]
		if refID < 0 || refID >= len(truth[0].Timeline) {
			invalid++
			return
		}
		n, ok := truth[1].Timeline.At(truth[0].Timeline[refID].Start + mapShift(truth[0].Timeline[refID].Start))
		if o.IdentityCorrespondence {
			// Encoded IDs survive transcode and trim; no timestamp rule participates.
			n = cs[0].id - o.IdentityOrigins[1]
			ok = n >= 0 && n < len(truth[1].Timeline)
		}
		strict := n // By the start of A's picture. B is judged by the app's rule, on the true times.
		if o.FrameAlignment == nil && !o.IdentityCorrespondence {
			b := sources()[1]
			b.Frames = truth[1].Timeline
			var at float64
			if at, ok = b.Target(truth[0].Timeline[refID].Start + cs[0].offset); ok {
				n, _ = b.Frames.At(at)
			}
		}
		if !ok {
			if wantRef >= 0 && cs[0].id != wantRef {
				mismatch++
			}
			missing++
			return
		}
		bad := followerID != n || (wantRef >= 0 && cs[0].id != wantRef)
		if followerID != strict {
			strictMismatch++
		}
		if !o.IdentityCorrespondence && timestampMapped() && followerID >= 0 && followerID < len(truth[1].Timeline) {
			// Reference interval in B's local time, as the strict rule maps it.
			r := truth[0].Timeline[refID]
			shift := mapShift(r.Start)
			// How long this reference picture has been on screen: dated from the
			// sample that first saw it, so the picture already showing when
			// playback began is undated.
			elapsed := -1.0
			if budgetScoring {
				if refID != seenRef {
					if seenRef != -2 {
						seenAt, elapsed = time.Now(), 0
					}
					seenRef = refID
				} else if !seenAt.IsZero() {
					elapsed = time.Since(seenAt).Seconds()
				}
			}
			lateBefore := budget.Late
			off, scored := budget.Add(truth[1].Timeline, timeline.Frame{Start: r.Start + shift, End: r.End + shift}, followerID, elapsed)
			if budget.Late > lateBefore {
				// Diagnostic only: a decoder ahead of the composite means the
				// follower was ready but not published.
				if followerDecoderAhead {
					lateDecoderAhead++
				}
			}
			if budgetScoring && scored {
				// A late follower is judged by its share at report time; only a pair
				// no content instant explains is a mismatch of its own.
				bad = off > 0 || (wantRef >= 0 && cs[0].id != wantRef)
			}
		}
		if bad {
			mismatch++
			if o.IdentityCorrespondence && mismatch <= 3 {
				fmt.Printf("identity_mismatch_detail A=%d B=%d want=%d refPTS=%g bPTS=%g\n", cs[0].id, cs[1].id, wantRef, cs[0].framePTS(), cs[1].framePTS())
			}
			if mismatchStart.IsZero() {
				mismatchStart = time.Now()
				episodeRepairs = repairs
			}
			if !phaseStart.IsZero() {
				lastMismatch = time.Since(phaseStart).Seconds()
			}
		} else if !mismatchStart.IsZero() {
			d := time.Since(mismatchStart).Seconds()
			maxMismatchDuration = math.Max(maxMismatchDuration, d)
			episodeDurations = append(episodeDurations, d)
			if !phaseStart.IsZero() {
				fmt.Printf("mismatch_episode_end_s=%.3f duration_s=%.3f repairs=%d\n", time.Since(phaseStart).Seconds(), d, repairs-episodeRepairs)
			}
			mismatchStart = time.Time{}
		}
		if d := math.Abs(cs[0].currentPTS - cs[1].currentPTS); timeline.Finite(d) {
			clock = math.Max(clock, d)
		}
		if refID < len(truth[0].Timeline) && followerID >= 0 && followerID < len(truth[1].Timeline) {
			g := timeline.Gap(timeline.Frame{Start: truth[0].Timeline[refID].Start + cs[0].offset, End: truth[0].Timeline[refID].End + cs[0].offset}, timeline.Frame{Start: truth[1].Timeline[followerID].Start + cs[1].offset, End: truth[1].Timeline[followerID].End + cs[1].offset})
			if g > 0 {
				positiveGap++
			}
			gap = math.Max(gap, g)
		}
	}
	report := func(phase string) {
		measurementFailures += invalid + mismatch
		if budgetScoring {
			measurementFailures += budget.ExcessLate()
			if budget.Verdict() == timeline.VerdictInsufficient && o.RequireBudgetEvidence {
				measurementFailures++
				fmt.Printf("phase=%s budget_insufficient_evidence=dated %d of the %d needed\n", phase, budget.Dated, timeline.MinDatedForLate)
			}
		}
		if !mismatchStart.IsZero() {
			maxMismatchDuration = math.Max(maxMismatchDuration, time.Since(mismatchStart).Seconds())
		}
		if len(episodeDurations) > 0 {
			sort.Float64s(episodeDurations)
			n := len(episodeDurations)
			median := episodeDurations[n/2]
			if n%2 == 0 {
				median = (episodeDurations[n/2-1] + median) / 2
			}
			fmt.Printf("phase=%s completed_episodes=%d median_episode_s=%.3f p95_episode_s=%.3f\n", phase, n, median, episodeDurations[int(math.Ceil(.95*float64(n)))-1])
		}
		episodeDurations = nil
		fmt.Printf("phase=%s max_mismatch_episode_s=%.3f mismatch_unresolved=%t\n", phase, maxMismatchDuration, !mismatchStart.IsZero())
		mismatchStart = time.Time{}
		maxMismatchDuration = 0
		fmt.Printf("phase=%s samples=%d invalid_ID=%d identity_mismatch=%d max_clock_offset_ms=%.3f max_interval_gap_ms=%.3f positive_gap_samples=%d last_mismatch_s=%.3f\n", phase, samples, invalid, mismatch, clock*1000, gap*1000, positiveGap, lastMismatch)
		fmt.Printf("phase=%s no_matching_frame_samples=%d\n", phase, missing)
		if budget.Samples > 0 {
			verdict := "n/a_strict_rule"
			if budgetScoring {
				verdict = strings.ReplaceAll(budget.Verdict(), " ", "_")
			}
			fmt.Printf("phase=%s budget_scored=%t budget_samples=%d budget_outside=%d budget_max_frames_off=%d budget_marginal=%d budget_min_overlap_ms=%.3f budget_dated=%d budget_late_over_%.0fms=%d budget_instant_error_ms_p50=%.3f_p95=%.3f_p99=%.3f_max=%.3f budget_held_undetermined=%d budget_held_follower_moved=%d budget_verdict=%s budget_violations=%d late_decoder_ahead=%d strict_exact=%d strict_mismatch=%d\n", phase, budgetScoring, budget.Samples, budget.Outside, budget.MaxFramesOff, budget.Marginal, budget.MinOverlap*1000, budget.Dated, timeline.InstantSlack*1000, budget.Late, budget.Percentile(.5)*1000, budget.Percentile(.95)*1000, budget.Percentile(.99)*1000, budget.MaxInstant*1000, budget.Held, budget.HeldMoved, verdict, budget.Violations(), lateDecoderAhead, budget.Exact, strictMismatch)
		}
		budget, strictMismatch, lateDecoderAhead = timeline.BudgetTally{}, 0, 0
		missing = 0
		positiveGap = 0
		lastMismatch = 0
		samples = 0
		invalid = 0
		mismatch = 0
		clock = 0
		gap = 0
	}
	if o.Measure {
		// Measurement identities use optional packet metadata; ordinary playback does not.
		if !indexReceived {
			consumeIndex(<-index)
		}
		if len(truth[0].Timeline) == 0 {
			return fmt.Errorf("measurement requires packet timestamps")
		}
		for _, p := range []float64{0, .125, 1.73, math.Min(4.01, cs[0].duration/2), math.Min(11.094416365, cs[0].duration/2), math.Min(12.387374663, cs[0].duration/2)} {
			wantRef = -1
			if e := seek(p); e != nil {
				return e
			}
			sample()
		}
		report("seek")
		for _, b := range []bool{false, false, true, true, false, true, false, true} {
			wantRef = cs[0].id + 1
			if b {
				wantRef = cs[0].id - 1
			}
			if e := step(b); e != nil {
				return e
			}
			sample()
		}
		report("step")
		wantRef = -1
		if e := pause(false); e != nil {
			return e
		}
		paused = false
		for _, p := range []float64{.5, 2.001} {
			if e := seek(p); e != nil {
				return e
			}
			if e := pause(true); e != nil {
				return e
			}
			sample()
			if e := pause(false); e != nil {
				return e
			}
		}
		if e := pause(true); e != nil {
			return e
		}
		paused = true
		report("playing-seek")
		wantRef = -1
		for _, p := range []float64{cs[0].duration, cs[0].duration + 5} {
			if e := seek(p); e != nil {
				return e
			}
			sample()
			if e := step(false); e != nil {
				return e
			}
			sample()
			if e := step(true); e != nil {
				return e
			}
			sample()
		}
		report("EOF-controls")
		if e := seek(0); e != nil {
			return e
		}
		wantRef = -1
		if e := pause(false); e != nil {
			return e
		}
		paused = false
	}
	if !o.Measure && o.Duration > 0 && !o.StartPaused {
		if e := pause(false); e != nil {
			return e
		}
		paused = false
	}
	cpuStart := float64(C.process_cpu())
	start := time.Now()
	phaseStart = start
	if o.Profile {
		propertyCalls = 0
		propertyWall = 0
		renderer.call(func() { C.profile_reset() })
	}
	var memStart runtime.MemStats
	if o.Profile {
		runtime.ReadMemStats(&memStart)
		commandBuildWall = 0
		commandBuilds = 0
	}
	var statusWall time.Duration
	loopCount, titleCount, fullscreenCount := 0, 0, 0
	healthStart := start
	var pairPresented [2]int
	frontSerial := [2]int{cs[0].serial, cs[1].serial}
	lastRenders := pairPresented
	var health timeline.PlaybackHealth
	dropCounts := func() [2]int {
		var d [2]int
		for i := range cs {
			d[i] = cs[i].drops()
		}
		return d
	}
	lastDrops := dropCounts()
	warned := false
	frontPTS := [2]float64{cs[0].framePTS(), cs[1].framePTS()}
	repairRestart, repairSerial := [2]int{-1, -1}, [2]int{-1, -1}
	pairOff := false // The last presentation held the pair back only because it does not match.
	service := func() error {
		if e := pump(); e != nil {
			return e
		}
		if !controlling {
			if e := pollTiming(); e != nil {
				return e
			}
		}
		if !paused && !controlling && cs[0].eof {
			if e := pause(true); e != nil {
				return e
			}
			paused = true
			fmt.Println("reference_EOF=held_and_aligned")
		}
		if !paused && !controlling && !solo {
			a, b := cs[0].framePTS(), cs[1].framePTS()
			now := time.Since(start).Seconds()
			busy := cs[0].seeking || cs[1].seeking || cs[0].commandPending || cs[1].commandPending
			settled := true
			for i := range cs {
				settled = settled && repairRestart[i] >= 0 && cs[i].restarts > repairRestart[i] && cs[i].serial > repairSerial[i]
			}
			var matched, valid bool
			if budgetGate() {
				// Mixed rates: the gate shows any pair inside the overlap budget, so
				// repair health must not be overlap alone. PairHealth adds the
				// smoothed distance between the follower picture on screen (the
				// committed one, which the gate may keep older than the candidate) and
				// the reference's presented time; the candidate pair still has to
				// overlap in content time.
				mapped := alignedSources()
				matched, valid = pairHealth.ObserveIn(mapRange(), now, mapped[0], mapped[1], [2]float64{a, b}, frontPTS)
				healthTrace.Add(timeline.TraceRow{Now: now, Sample: pairHealth.Last(), Candidate: [2]float64{a, b}, Committed: frontPTS})
			} else {
				pairHealth.Reset()
				matched, valid = pairMatches(a, b)
				if oldMatched, _ := pairMatches(a, frontPTS[1]); oldMatched {
					matched = true
				}
			}
			cs[1].noMatch = !valid
			// The hold is not taken while a repair runs: it already holds both clocks
			// and seeks B to this same target, and its release keeps the hold.
			if !valid && !briefGap(a) && timeline.Finite(a) && !followerHeld && !repair.Active() {
				target, _ := pairTarget(a)
				if e := cs[1].set("pause", "yes", false); e != nil {
					return e
				}
				if e := cs[1].request("seek", fmt.Sprint(target), "absolute+exact"); e != nil {
					return e
				}
				followerHeld = true
			} else if followerHeld {
				// B is released only after its seek to the mapped picture has landed,
				// and A is looked at again then: the seek is asynchronous, and A has
				// kept playing meanwhile (ADR 0004 point 6). If A is somewhere B
				// has no picture by then, B is not released; it is sent back to the
				// held picture instead.
				in := reentryInput{
					valid:  valid,
					repair: repair.Active(),
					busy:   cs[1].commandPending || cs[1].seeking || (reentryStall != nil && reentryStall()),
					frame:  cs[1].completionPending,
				}
				switch reentry.step(now, in) {
				case reentryStalled:
					fmt.Printf("follower warning: re-entry seek still outstanding after %.0f s; holding the follower\n", 2*reentryLimit)
					notices.post(time.Now(), "FOLLOWER SEEK STALLED - HOLDING B")
				case reentrySeek:
					target, _ := pairTarget(a)
					if e := cs[1].request("seek", fmt.Sprint(target), "absolute+exact"); e != nil {
						return e
					}
				case reentryRelease:
					if e := cs[1].set("pause", "no", false); e != nil {
						return e
					}
					followerHeld = false
				case reentryRehold:
					if timeline.Finite(a) {
						target, _ := pairTarget(a)
						if e := cs[1].request("seek", fmt.Sprint(target), "absolute+exact"); e != nil {
							return e
						}
					}
				}
			}
			// A held follower is held on purpose, so the pair is not a mismatch for the
			// repair to correct: the hold's re-entry owns it until it is released.
			repair.Hidden = pairOff
			switch repair.UpdateMatch(now, matched, valid && !followerHeld, busy, settled, false) {
			case timeline.RepairHold:
				for i := range cs {
					cs[i].p.unpaced = 1
					if e := cs[i].set("pause", "yes", false); e != nil {
						return e
					}
				}
				fmt.Printf("repair_hold_s=%.6f reference=%.6f follower=%.6f\n", now, a, b)
				if budgetGate() {
					reason := "candidate_outside_overlap"
					if pairHealth.Lag() > timeline.LagLimit {
						reason = "smoothed_distance_over_limit"
					}
					fmt.Printf("repair_trace reason=%s smoothed_ms=%.3f limit_ms=%.1f elapsed_ms=%.2f distance_ms=%.2f\n", reason, pairHealth.Lag()*1000, timeline.LagLimit*1000, pairHealth.Last().Elapsed*1000, pairHealth.Last().Distance*1000)
					traceRepair("before", healthTrace.Last(40))
					holdMark = healthTrace.Len()
				}
			case timeline.RepairSeek:
				// Both clocks have stopped and their last queued frames were pumped.
				targets := repairTargets(sources(), o.FrameAlignment, cs[0].pts())
				target := targets[0]
				for i := range cs {
					repairRestart[i], repairSerial[i] = cs[i].restarts, cs[i].serial
				}
				repairs++
				fmt.Printf("repair reference=%.6f follower=%.6f target=%.6f time_s=%.6f\n", a, b, target, now)
				// Reset both audio clocks to the same frame origin as well as pixels.
				for i := range cs {
					if e := cs[i].request("seek", strconv.FormatFloat(targets[i], 'f', 9, 64), "absolute+exact"); e != nil {
						return e
					}
				}
			case timeline.RepairRelease:
				pairHealth.Reset()
				// One owner for the follower's release: the repair gives the reference back
				// but leaves B paused if it is held for any reason (parked, re-entry
				// in flight, no mapping now). The re-entry releases it once landed.
				_, stillValid := pairMatches(cs[0].framePTS(), cs[1].framePTS())
				if budgetGate() {
					mapped := alignedSources()
					_, stillValid = timeline.BudgetMatchesIn(mapRange(), mapped[0], mapped[1], cs[0].framePTS(), cs[1].framePTS())
				}
				keepHeld := keepHoldAtRepairRelease(followerHeld, reentry.active, stillValid)
				if keepHeld {
					followerHeld = true
				}
				for i := range cs {
					cs[i].p.unpaced = 0
					if settled {
						cs[i].rebase(cs[i].pts())
					}
					if i == 1 && keepHeld {
						continue
					}
					if e := cs[i].set("pause", "no", false); e != nil {
						return e
					}
				}
				fmt.Printf("repair_release_s=%.6f settled=%t\n", now, settled)
				if budgetGate() {
					traceRepair("during", healthTrace.Since(holdMark))
				}
				if o.Measure {
					for i := range cs {
						fmt.Printf("repair_landing core=%d ID=%d serial=%d PTS=%.9f mapped=%.9f completion=%t\n", i, cs[i].id, cs[i].serial, cs[i].cursor.PTS, cs[i].framePTS(), cs[i].completionPending)
					}
				}
				repairRestart, repairSerial = [2]int{-1, -1}, [2]int{-1, -1}
			}
		}
		return nil
	}

	trackStatus := func() string {
		if subbing {
			i := subs.at(subs.now)
			if i < 0 {
				return "SUBTITLES OFF"
			}
			s := fmt.Sprintf("SUBTITLES %d OF %d FROM VERSION %d", i+1, len(subs.tracks), rows[subs.now.release].number)
			if cs[0].subs.sid != 0 {
				return s + fmt.Sprintf(" - DELAY %.3f S", cs[0].subs.delay)
			}
			return s + " - NOT SHOWN"
		}
		i := board.at(board.now)
		if i < 0 {
			return "NO SOUND TRACK"
		}
		s := fmt.Sprintf("SOUND %d OF %d FROM VERSION %d", i+1, len(board.tracks), rows[board.now.release].number)
		if !cs[0].sound.silent || board.muted {
			return s + fmt.Sprintf(" - DELAY %.3f S", cs[0].sound.delay)
		}
		return s + " - NOT HEARD"
	}
	// places adds where both sides are and how they are synced.
	places := func(info *[2]releaseInfo, aligning, valid bool) {
		shownAt := fmt.Sprintf("%d %%", int(math.Round(float64(C.picture_percent()))))
		for i := range info {
			if info[i].file == "" {
				continue
			}
			r := &info[i]
			native, mean, speed, known := rateOf(i)
			at, picture, _ := strings.Cut(placeText(cs[i].mapping(), frontPTS[i], cs[i].duration), ", ")
			r.time, r.picture, r.shown = at, strings.Replace(picture, "picture ", "", 1), shownAt
			r.speed = strings.TrimPrefix(speedText(native, mean, speed, known), "Played at ")
			for _, f := range timing.findings(i) {
				if f.Warn {
					r.warn = strings.TrimPrefix(r.warn+". "+strings.ToUpper(f.Text[:1])+f.Text[1:], ". ")
				}
			}
			switch {
			case i == 0:
			case aligning:
				r.sync = "Moved apart from the left one"
			case loose:
				r.sync = "Not matched while the bar is dragged"
			case !valid:
				r.sync = "It has no picture for this moment"
			default:
				r.sync = syncText(mode, o.FrameAlignment, cs[1].offset, frontPTS)
			}
		}
	}
	pairWaiting := false
	shown := false                        // The last step's picture is on screen.
	lastStatus, lastPicture := "", "\x00" // Something from before may still be there.
	lastPercent, percentUntil := 0, time.Time{}
	moving := ""                  // the line about a move,
	asking := false               // and the question whether to quit during one.
	moves, builds := false, false // Files are being moved; a final file is being built.
	wordBefore := ""              // What word said when the list of builds was opened.
	present := func() {
		renderer.present(&cs, func() {
			a, b := cs[0].framePTS(), cs[1].framePTS()
			var matched, valid, useFrontB, useFrontA bool
			switch {
			case solo:
				matched, valid, useFrontB = true, true, true
			case !paused && !controlling && !aligning && budgetGate():
				// useFrontA keeps the reference picture on screen, useFrontB the follower's.
				mapped := alignedSources()
				matched, valid, useFrontA, useFrontB = timeline.BudgetGateIn(mapRange(), mapped[0], mapped[1], [2]float64{a, b}, frontPTS)
			default:
				matched, valid = pairMatches(a, b)
				if !matched {
					useFrontB, _ = pairMatches(a, frontPTS[1])
				}
				matched = matched || useFrontB
			}
			busy := controlling || cs[0].completionPending || cs[1].completionPending || cs[0].seeking || cs[1].seeking || cs[0].commandPending || cs[1].commandPending
			// Missing coverage must progress with its explicit no-match status. A
			// covered but mismatched pair stays private while pumps/repair continue.
			apart := aligning || loose // Shown though they do not match.
			pairOff = !busy && !apart && valid && !matched
			pairWaiting = busy || pairOff
			if apart {
				useFrontB, useFrontA = false, false
			}
			shown = !pairWaiting
			if !busy && (apart || matched || !valid) {
				if !useFrontA {
					if cs[0].serial != frontSerial[0] {
						pairPresented[0]++
						frontSerial[0] = cs[0].serial
					}
					C.panel_commit(cs[0].p)
					frontPTS[0] = a
				}
				if !useFrontB {
					if cs[1].serial != frontSerial[1] {
						pairPresented[1]++
						frontSerial[1] = cs[1].serial
					}
					C.panel_commit(cs[1].p)
					frontPTS[1] = b
				}
			}
			statusStart := time.Now()
			af, am, as, ak := rateOf(0)
			bf, bm, bs, bk := rateOf(1)
			second := displayStatus("B", cs[1].mapping(), frontPTS[1], bf, bm, bs, bk)
			if solo {
				second = trackStatus()
			} else if alone {
				second = dropAnother
			}
			status := displayStatus("A", cs[0].mapping(), frontPTS[0], af, am, as, ak) + "\n" + second
			if aligning {
				status += " ALIGNING (UNVALIDATED)"
			} else if loose {
				status += " MOVING (NOT MATCHED)"
			} else if pairWaiting {
				status += " PAIR WAIT"
			} else if !valid {
				status += " NO MATCH"
			}
			readout := syncReadout(mode, o.FrameAlignment, cs[1].offset, override)
			if mode == syncAuto {
				_, shift := o.FrameAlignment.Map.Span(frontPTS[0])
				readout = "SYNCED " + shiftText(shift, o.FrameAlignment.Map.Scale, 3)
			}
			if tag := timing.verified(); mode != syncTimestamp && mode != syncAuto && tag != "" && !o.Measure {
				readout += " (" + tag + ")"
			}
			if solo || alone || loose {
				readout = ""
			}
			status += statusNote + "\n" + readout
			full := C.window_full() != 0
			bar := barState{manual: hand.on, sound: solo && !subbing, subtitles: solo && subbing, titles: s.list}
			if !hand.on {
				bar.offers = s.history.offers(releases)
			}
			if !o.Measure {
				bar.builds = builds
				bar.moving, bar.asking, bar.message = moving, asking, word.active(time.Now())
				bar.full, bar.help = full, help.on
				bar.over = C.row_over() != 0
				bar.row = !bar.over || help.on || pointerActive()
				bar.playing, bar.muted = !paused || pairHold || tapResume || loose && looseResume, board.muted
				if !solo { // The sound panel is not about the picture.
					if bar.areas[0], bar.bars[0] = cs[0].area, barsOf(sides[0]); !alone {
						bar.areas[1], bar.bars[1] = cs[1].area, barsOf(sides[1])
					}
				}
				bar.locked = mode == syncAuto && !aligning && !hand.on
				if loupeOn && !hand.on { // The same key steps a picture there.
					bar.loupe[0], bar.loupeFiles[0] = rows[sides[0]].number, loupeFile{cs[0].size.upright(), cs[0].area}
					if !solo && !alone {
						bar.loupe[1], bar.loupeFiles[1] = rows[sides[1]].number, loupeFile{cs[1].size.upright(), cs[1].area}
					}
				}
				if infoOn {
					bar.info = info()
					places(&bar.info, aligning, valid)
				}
			}
			if hand.on {
				fps, _ := nativeFPS(1)
				pair := frontPTS
				if loose { // As far as they will be apart again when the bar is let go.
					pair[1], _ = pairTarget(cs[0].mapping().ObservedStart(pair[0]))
				}
				bar.moved = movedText(movedNow(pair), fps)
				if rates, ok := paceRates(); ok {
					bar.rates, bar.pace = rates, paceOf(syncSpeed(o.FrameAlignment), rateOfB, rates)
				}
			}
			bar.fps, _ = nativeFPS(0)
			if !o.Measure {
				// A fourth line, always reserved so the picture never resizes when a
				// notice comes and goes. Measurement runs keep the fixed layout the
				// scoring was built on.
				now := time.Now()
				timing.fullSide = int(indexSide.Load())
				line := rotate(timing.lines(now), now)
				if percent := int(math.Round(float64(C.picture_percent()))); !full && percent != lastPercent {
					if lastPercent != 0 {
						percentUntil = now.Add(percentDuration)
					}
					lastPercent = percent
				}
				status += "\n" + strings.TrimRight(fmt.Sprintf("%d%% %s", lastPercent, noticeLine(notices.active(now), noticeLine(progress.active(now), line))), " ")
				picture := onPicture.active(now)
				switch {
				case picture != "":
				case hand.on && !barBuilt:
					picture = bar.textLine()
				case !solo && autoRunning && autoWanted && autoPercent.Load() >= 0:
					picture = fmt.Sprintf("SYNCING %d%%", autoPercent.Load())
				case !full && now.Before(percentUntil):
					picture = fmt.Sprintf("%d%%", lastPercent)
				case full || stripLines() == 0:
					picture = notices.active(now)
				}
				if picture == "" && alone && barBuilt && !panelOn {
					picture = dropAnother // The panel says it otherwise.
				}
				if side := onSide.active(now); side != "" && (full || !panelOn || !barBuilt) {
					picture = strings.TrimSuffix(side+" - "+picture, " - ")
				}
				if bar.picture = spoken(picture); picture != lastPicture {
					if !barBuilt {
						text := C.CString(picture)
						C.picture_readout(text)
						C.free(unsafe.Pointer(text))
					}
					lastPicture = picture
					if pictureHook != nil {
						pictureHook(picture)
					}
				}
			}
			showBar(bar)
			showPosition(frontPTS[0], cs[0].duration)
			if status != lastStatus {
				if o.Measure || stripLines() > 0 {
					text := C.CString(status)
					C.status_readout(text)
					C.free(unsafe.Pointer(text))
				}
				lastStatus = status
				if statusHook != nil {
					statusHook(status)
				}
			}
			if o.Profile {
				statusWall += time.Since(statusStart)
			}
			C.composite(cs[0].p, cs[1].p)
			// This goroutine is the only one that has mpv play, seek or step, and it waits here. So no
			// other picture comes meanwhile.
			still := paused && shown && !loose && !pairHold && !tapResume && holdSide < 0
			for i := range cs {
				still = still && !cs[i].playing
			}
			if still {
				renderer.rawPictures()
			}
		})
	}
	sampleComposed := func() {
		for i := range cs {
			want := currentRelation().speeds()[i]
			if !cs[i].speedKnown || math.Abs(cs[i].speed-want) > 1e-9 {
				measurementFailures++
				fmt.Printf("rate_observation_failure core=%d known=%t actual=%.9f want=%.9f\n", i, cs[i].speedKnown, cs[i].speed, want)
			}
		}
		latest := [2]int{cs[0].id, cs[1].id}
		cs[0].id, cs[1].id = int(composedIdentity(0)), int(composedIdentity(1))
		followerDecoderAhead = latest[1] != cs[1].id
		sample()
		followerDecoderAhead = false
		cs[0].id, cs[1].id = latest[0], latest[1]
	}
	// openSide loads a side's file into its player, paused on the first picture. Input
	// waits meanwhile, except for the split and what only concerns the window.
	openSide := func(side int) error {
		c := &cs[side]
		c.loaded, c.eof, c.seeking, c.completionPending = false, false, false, false
		serial := c.serial
		if e := errFirst(c.forgetSound(), c.forgetSubs()); e != nil {
			return e
		}
		if e := c.cmd("loadfile", o.Paths[side]); e != nil {
			return e
		}
		for end := time.Now().Add(20 * time.Second); !c.loaded || c.restarts == c.loadedAt || c.serial == serial || c.seeking; time.Sleep(time.Millisecond) {
			if e := keepInput(); e != nil {
				return e
			}
			if e := pump(); e != nil {
				return e
			}
			if time.Now().After(end) {
				return fmt.Errorf("load timeout")
			}
		}
		// Asked for, not only observed: a value like the old file's is not reported again.
		number := func(name string) float64 { v, _ := strconv.ParseFloat(c.get(name), 64); return v }
		c.duration, c.fps = number("duration"), number("container-fps")
		c.startPTS = c.pts()
		c.currentPTS, c.presentedPTS = c.startPTS, c.startPTS
		c.isHDR = slices.Contains([]string{"pq", "hlg"}, c.get("video-params/gamma"))
		c.eof = c.get("eof-reached") == "yes"
		return nil
	}
	// What the person does goes into the history as steps (history.go).
	noteStep := func(st deed) *deed {
		st.title, st.of = heading(releases, known), originals(releases)
		now := s.history.add(&st)
		if word.text == s.history.line {
			word.until = time.Time{}
		}
		return now
	}
	// chosen notes what do changes of what is picked and kept, with a default that comes of it.
	chosen := func(do func(), text func() string) *deed {
		was, order := openFacts(releases, picked, unsettled, &board, &subs), trackOrder(releases, &board, &subs)
		do()
		c := choiceBetween(was, order, openFacts(releases, picked, unsettled, &board, &subs), trackOrder(releases, &board, &subs))
		if len(c.slots) == 0 {
			return nil
		}
		return noteStep(deed{text: text(), choice: c})
	}
	// pairNow is the versions on the left and right, also while the sound panel shows one alone.
	pairNow := func() [2]string {
		pair := sides
		if solo {
			pair = home
		}
		return [2]string{cleanup.Original(releases[pair[0]]), cleanup.Original(releases[pair[1]])}
	}
	noteSides := func(was [2]string, text string, browse bool) {
		if now := pairNow(); now != was {
			noteStep(deed{text: text, sides: &[2][2]string{was, now}, browse: browse})
		}
	}
	sideText := func(verb string, i, side int) string {
		return fmt.Sprintf("%s version %d on the %s", verb, rows[i].number, [2]string{"left", "right"}[side])
	}
	// showSides puts these two releases on the left and right. The film stays where it
	// is, playing or paused: a side that keeps its release keeps its picture, and a new
	// one comes to the same time, or to the same picture if the pair's sync is stored.
	// Everything about the pair before ends here, unless the sides are only swapped: the
	// sync in force is then turned round, and one still being found goes on.
	showSides := func(want [2]int) error {
		if want == sides {
			return nil
		}
		swap := want == [2]int{sides[1], sides[0]}
		if swap && hand.on {
			if e := cancelManual(); e != nil {
				return e
			}
		}
		controlling = true
		defer func() {
			controlling = false
			// Del was pressed while another version was in sight than now.
			backlog.events = slices.DeleteFunc(backlog.events, func(event int) bool { k, _ := decodeInput(event); return k == keyMark })
		}()
		onMain(func() { C.forward_detach() })
		if e := holdService(); e != nil {
			return e
		}
		playing := !paused && !pairHold
		pairHold, tapResume, paused = false, false, true
		if hand.on {
			endManual()
		}
		if e := pause(true); e != nil {
			return e
		}
		endTiming()
		var turned syncRelation
		var turnedUndo *syncRelation
		if swap {
			if aligning { // The pair moved by hand is what counts.
				if e := matchShown(); e != nil {
					return e
				}
				autoWanted = false
			}
			turned = currentRelation().swapped(cs[0].offset)
			if undo != nil {
				u := undo.swapped(cs[0].offset)
				turnedUndo = &u
			}
		} else {
			endAuto()
		}
		side := 0 // The one that gets another file.
		if want[0] == sides[0] {
			side = 1
		}
		shown := cs[1].framePTS()
		onPicture, onSide = noticeBoard{}, noticeBoard{}
		name := []string{"LEFT", "RIGHT"}[side]
		before := sides
		set := func(s [2]int) {
			sides, o.Paths = s, [2]string{releases[s[0]], releases[s[1]]}
			listReleases()
		}
		set(want)
		asked = -1
		if swap {
			renderer.swap(&cs)
			if e := cs[1].quiet(); e != nil {
				return e
			}
			name = "SWAPPED - RIGHT"
			side = 1
		} else {
			if !o.Measure {
				lastPicture = fmt.Sprintf("%s: LOADING %d", name, rows[want[side]].number)
				text := C.CString(lastPicture)
				renderer.call(func() { C.picture_readout(text) })
				C.free(unsafe.Pointer(text))
			}
			if e := openSide(side); e != nil {
				if mainInt(func() C.int { return C.poll_events() }) != 0 {
					return e // Quitting.
				}
				fmt.Printf("control warning: version %d: %v\n", rows[want[side]].number, e)
				set(before)
				if e := openSide(side); e != nil {
					return e
				}
				onPicture.post(time.Now(), fmt.Sprintf("COULD NOT OPEN VERSION %d", rows[want[side]].number))
			}
		}
		onSide.post(time.Now(), fmt.Sprintf("%s: %d OF %d", name, rows[sides[side]].number, len(releases)))
		if !o.Measure {
			was := [2]int{o.CanvasWidth, o.CanvasHeight}
			fitCanvas()
			onMain(func() {
				C.set_natural_size(C.int(natural[0]), C.int(natural[1]))
				if asked >= 0 { // It went by the version that was there before.
					sizeWindow(asked, 0)
				}
			})
			if was != [2]int{o.CanvasWidth, o.CanvasHeight} {
				drawn := [2]int{cs[0].renders, cs[1].renders}
				renderer.resize(o.CanvasWidth, o.CanvasHeight)
				for end := time.Now().Add(5 * time.Second); cs[0].renders == drawn[0] || cs[1].renders == drawn[1]; time.Sleep(time.Millisecond) {
					if e := pump(); e != nil {
						return e
					}
					if time.Now().After(end) {
						return fmt.Errorf("no picture in the new size")
					}
				}
			}
		}
		// As for a pair just opened. What was set on the command line, or by hand, was
		// for the pair before.
		o.ContentOffsets, o.OffsetsGiven, cs[0].offset = [2]float64{}, false, 0
		o.AutoSync = o.AutoSync || o.AutoSyncOthers
		if e := commitRelation(turned); e != nil {
			return e
		}
		undo, aligning, leftIsNew = turnedUndo, false, side == 0
		followerHeld, repairRestart, repairSerial = false, [2]int{-1, -1}, [2]int{-1, -1}
		reentry.reset()
		native, nativeConstant = [2]float64{}, [2]bool{}
		indexReceived, indexInstalled, pendingIndex, truth = false, false, nil, [2]source{}
		alignmentError, fallbackReason, statusNote = nil, "", ""
		for i := range cs {
			c := &cs[i]
			c.src, c.selectionFrames, c.noMatch = source{}, nil, false
			c.grid, c.hasGrid, c.gridOnly, c.variable = timeline.Grid{}, false, false, false
			c.rebase(c.pts())
		}
		var known *timeline.TimeMap // The new pair's sync, if it was stored.
		if swap {
			stored.turned = !stored.turned
			if mode == syncAuto {
				onPicture.post(time.Now(), syncedNotice(autoFound{m: *o.FrameAlignment.Map}))
			}
		} else if o.AutoSync {
			if r, ok := loadPair(ctx, o.Timings, o.Paths); ok {
				setLineup(sides[0], sides[1], lineup{known: true, m: r.Map})
				unsynced := currentRelation()
				undo, known = &unsynced, &r.Map
				if e := commitRelation(syncRelation{mode: syncAuto, rateOfB: r.RateOfB, alignment: &timeline.FrameAlignment{Kind: timeline.WholeFilm, Map: known}}); e != nil {
					return e
				}
				if onPicture.text == "" {
					onPicture.post(time.Now(), syncedNotice(autoFound{m: r.Map}))
				}
			}
		}
		if !swap {
			startAuto(o.AutoSync && known == nil, false)
		}
		startTiming()
		if side == 0 {
			if e := landLeft(known, shown); e != nil {
				return e
			}
		}
		if e := follow(); e != nil {
			return e
		}
		renderer.publish(&cs)
		for i := range cs {
			frontPTS[i], frontSerial[i] = cs[i].framePTS(), cs[i].serial
		}
		fmt.Printf("sides: left %d, right %d, synced=%t, A=%.6f B=%.6f\n", rows[sides[0]].number, rows[sides[1]].number, mode == syncAuto, cs[0].framePTS(), cs[1].framePTS())
		if playing {
			paused = false
			return pause(false)
		}
		return nil
	}
	// addReleases puts files that were dropped on the window into the list, which
	// disturbs nothing. The second one goes on the right, and a single file to the side it
	// was dropped on.
	addReleases := func(a arrived) error {
		onPicture.dismiss()
		at, added := -1, 0
		for _, f := range a.files {
			if at = slices.Index(releases, f.path); at >= 0 {
				continue
			}
			at = len(releases)
			releases, sizes, rows = append(releases, f.path), append(sizes, [2]int{}), append(rows, panelRow{number: at + 1, marked: cleanup.IsMarked(f.path)})
			takeIn(at, f)
			added++
		}
		defer func() {
			if a.no == "" && added == 0 {
				a.no = "ALREADY IN THE LIST"
			}
			onPicture.post(time.Now(), a.no) // After the sides, which clear it.
		}()
		if len(a.files) == 0 {
			return nil
		}
		nameRows(rows, releases)
		arrange()
		watchFiles()
		onSide.post(time.Now(), fmt.Sprintf("%d ADDED - %d IN THE LIST", added, len(releases)))
		want := sides
		if solo {
			want = home
		}
		single := alone
		if alone = len(releases) == 1; single && !alone {
			want = [2]int{0, 1}
		}
		if a.side >= 0 && !alone {
			want = putRelease(want, at, a.side)
		}
		if !single && !alone && a.side >= 0 {
			was := pairNow()
			defer func() { noteSides(was, sideText("Put", at, a.side), false) }()
		}
		if solo { // They are shown when the picture panel is.
			home = want
			listReleases()
			return nil
		}
		if single && !alone {
			if aligning {
				if e := adoptPair(); e != nil {
					return e
				}
			}
			renderer.call(func() { C.show_single(0) })
		}
		listReleases()
		return showSides(want)
	}
	// Marking a version for deletion and moving it to the main library. The files change in
	// the background, and pollCleanup takes over what came of it.
	type markDone struct {
		at   int
		was  titles.File
		file titles.File
		err  error
		list bool   // It was asked for in the list of builds, which says what is wrong.
		by   *deed  // The one that it came of, nil if it is one itself.
		of   toMark // What it was in that list.
	}
	marks, marking := make(chan markDone, 1), false
	markingAt := -1 // The release, while marking is set.
	choices := choiceSaver{lib: s.lib}
	keptKnown := 0 // Of so many releases it is known what was kept before.
	saveChoices := func() {
		if s.lib == nil {
			return
		}
		now := map[string]titles.Keep{}
		for i, p := range releases[:keptKnown] {
			now[p] = kept(i)
		}
		if choices.set(now) {
			jobs.Go(choices.flush)
		}
	}
	// takeChoices shows what was kept the last time. What the person chose since goes first.
	takeChoices := func(before []keptOnce) {
		known := keptKnown
		for i := keptKnown; i < len(before); i++ {
			choices.known(releases[i], before[i].Keep)
			if u := before[i].Unsettled; u != (titles.Unsettled{}) {
				word.post(time.Now(), unsettledText)
			}
			picked, unsettled = takePick(i, before[i].Keep, picked, unsettled, known)
			board.restore(i, before[i].Keep)
			if gone := subs.restoreSubtitles(i, before[i].Keep, before[i].files); gone != "" {
				word.post(time.Now(), "The kept subtitle file \""+gone+"\" is gone, so it is not kept any more.")
			}
			keptKnown = i + 1
		}
		saveChoices()
		listReleases()
	}
	// letLive takes the mark for deletion from a release that something was just kept of.
	// pollCleanup does it, as the file may be about to get that mark, or not be known yet.
	type unmark struct {
		at int
		by *deed // What was kept: the two are undone together.
	}
	var toUnmark []unmark
	var freed []int // The versions whose marks a step on its way changes: nothing reads them until then.
	letLive := func(i int, by *deed) {
		if s.lib != nil && i >= 0 && (rows[i].marked || marking && (markingAt == i || slices.Contains(freed, i))) {
			toUnmark = append(toUnmark, unmark{i, by})
		}
	}
	endSearchOf := func(i int) {
		if slices.Contains(searching[:], i) {
			endSearch()
			searching, searchCh = [2]int{-1, -1}, nil
		}
	}
	// letGo ends what reads a file, which is about to get another name: it could not go on by
	// the old one, and on Windows would keep it from being renamed. readOn begins it again,
	// with the name that the file has now.
	letGo := func(i int) {
		endSearchOf(i)
		clips.letGo(i)
		if slices.Contains(sides[:], i) {
			endTiming()
			endAuto()
			index, sampledCh, autoCh = nil, nil, nil
		}
	}
	readOn := func(i int) {
		endSearchOf(i) // pollSound begins it anew.
		if !slices.Contains(sides[:], i) {
			return
		}
		// One that has just failed may have missed the file, whose name had changed.
		if autoRunning || time.Since(autoFailed) < 2*time.Second {
			wanted, applied := autoWanted, autoApplied
			startAuto(true, stored.again)
			autoWanted, autoApplied = wanted, applied
		} else {
			stored.renamed(o.Paths)
		}
		if !indexInstalled && !(timing.fullPhase == fullOff && timing.samplingDone()) {
			indexReceived, pendingIndex, statusNote = false, nil, ""
			startTiming()
		}
	}
	setCare := func() {
		changed := false
		for i, p := range releases {
			c := fileCare{}
			if place, ok := known.places[p]; ok {
				c = careOf(place, known.moving)
			}
			changed = changed || c != rows[i].care
			rows[i].care = c
		}
		if changed {
			listReleases()
		}
	}
	// fileRenamed gives a release its new path. The players go on with what they have open.
	fileRenamed := func(i int, f titles.File, main bool) {
		from := releases[i]
		releases[i] = f.Path
		rows[i].marked = cleanup.IsMarked(f.Path)
		nameRows(rows, releases)
		for i := range cs {
			cs[i].renamed(from, f.Path)
		}
		if v, ok := scanned.LoadAndDelete(from); ok {
			scanned.Store(f.Path, v)
		}
		o.Paths = [2]string{releases[sides[0]], releases[sides[1]]}
		if at := slices.Index(s.next, from); at >= 0 {
			s.next[at] = f.Path
		}
		// The list knows this already, and says so in a moment.
		now := *known
		now.places = maps.Clone(now.places)
		hasOne := now.places[from].HasOne
		delete(now.places, from)
		now.places[f.Path] = titles.Place{File: f, Folder: true, Main: main, HasOne: hasOne}
		known = &now
		watch.open(slices.Clone(releases))
		arrange()
		setCare()
		saveChoices()
		listReleases()
	}
	// startMark marks release i, or takes the mark away. With of it is for the list of builds.
	startMark := func(i int, file titles.File, of toMark, by *deed) {
		marking, markingAt = true, i
		letGo(i)
		on := !rows[i].marked
		jobs.Go(func() {
			choices.flush() // One that was just taken back is not to be in the way.
			if of.final != "" {
				now, err := markBeside(s.lib, of)
				marks <- markDone{i, file, now, err, true, nil, of}
				s.originals <- markedOriginal{path: file.Path, err: err}
				return
			}
			now, err := changeMark(s.lib, file, on)
			marks <- markDone{i, file, now, err, false, by, toMark{}}
		})
	}
	// markOriginal is for session.markNext.
	markOriginal := func(f toMark) bool {
		i := slices.Index(releases, f.Path)
		if i < 0 {
			return false
		}
		if why := cmp.Or(rows[i].care.off, kept(i).Reason()); why != "" {
			s.originals <- markedOriginal{path: f.Path, err: errors.New(why)}
			return true
		}
		startMark(i, f.File, f, nil)
		return true
	}
	markFile := func(i int, by *deed) {
		if known == nil || marking || i >= len(rows) || !rows[i].care.shown {
			return
		}
		if off := rows[i].care.off; off != "" {
			word.post(time.Now(), off+".")
			return
		}
		if why := kept(i).Reason(); why != "" && !rows[i].marked {
			word.post(time.Now(), why+".")
			return
		}
		startMark(i, known.places[releases[i]].File, toMark{}, by)
	}
	moveFile := func(i int) {
		if known == nil || marking || i >= len(rows) || rows[i].marked || !rows[i].care.move || rows[i].care.off != "" {
			return
		}
		if readersBlock { // Elsewhere they go on: it can become a copy that takes an hour.
			letGo(i)
		}
		moves = true
		s.guard(true)
		s.lib.Move(known.places[releases[i]].File)
		watch.look()
	}
	var leave func() // Set once the person wants to leave this title, which waits for unfinished.
	leaveAt := time.Time{}
	markEnded := func(m markDone) error {
		marking = false
		if m.err != nil {
			if !m.list {
				word.post(time.Now(), sentence(m.err))
			}
			readOn(m.at)
			return nil
		}
		want, before := sides, pairNow()
		if solo {
			want = home
		}
		// The next one in the list takes its place on the right.
		if rows[m.at].marked = cleanup.IsMarked(m.file.Path); rows[m.at].marked {
			if want[1] == m.at && leave == nil {
				want[1] = nextRelease(rows, m.at, 1, want[0])
			}
		}
		fileRenamed(m.at, m.file, known.places[releases[m.at]].Main)
		if change := (markChange{m.was, m.file, m.of.final}); m.by != nil {
			m.by.marks = append(m.by.marks, change)
		} else {
			st := noteStep(deed{text: markText(rows[m.at].number, rows[m.at].marked), marks: []markChange{change}, group: m.of.group})
			if st.sides != nil { // It is from the same click as the one before.
				before = st.sides[0]
			}
			defer func() {
				if now := pairNow(); now != before {
					st.sides = &[2][2]string{before, now}
				}
			}()
		}
		if solo {
			home = want
		}
		if solo || want == sides {
			readOn(m.at)
		} else if e := showSides(want); e != nil {
			return e
		}
		text := "NOT MARKED ANY MORE"
		if rows[m.at].marked {
			text = "MARKED FOR DELETION"
		} else if kept(m.at).Reason() != "" {
			text = "KEPT - NOT MARKED ANY MORE"
		}
		if !solo {
			text += fmt.Sprintf(" - RIGHT: %d OF %d", rows[sides[1]].number, len(releases))
		}
		onSide.post(time.Now(), text)
		return nil
	}
	// pollCleanup takes over what the marking and moving of files came to. For the main loop.
	pollCleanup := func() error {
		if s.lib == nil {
			return nil
		}
		select {
		case m := <-marks:
			return markEnded(m)
		case before := <-keptBefore:
			takeChoices(before)
		default:
		}
		if known != nil && !marking && len(toUnmark) > 0 {
			i, by := toUnmark[0].at, toUnmark[0].by
			toUnmark = toUnmark[1:]
			if rows[i].marked && kept(i).Reason() != "" {
				markFile(i, by)
			}
		}
		now := watch.now.Load()
		if now == nil || now == heard {
			return nil
		}
		for _, p := range releases {
			if _, ok := now.places[p]; !ok {
				return nil // It is about the names before.
			}
		}
		marked := known == nil || known.marks != now.marks
		heard, known = now, now
		moves = now.moving.File.Path != ""
		moving = movingText(now.moving)
		setCare()
		if marked {
			listReleases()
		}
		for _, m := range s.ended(now.moving) {
			if i := slices.Index(releases, m.From.Path); i >= 0 {
				if f := m.From; m.File.Path != "" {
					f.Path, f.Size, f.Time = m.File.Path, m.File.Size, m.File.Time
					fileRenamed(i, f, true)
				}
				if m.File.Path != "" || readersBlock {
					readOn(i)
				}
			}
			word.post(time.Now(), moveEnded(m))
		}
		return nil
	}
	// putSides puts the versions on the left and right as they were in a step. It reports false if they
	// are not as it left them.
	putSides := func(t *travel) (bool, error) {
		from, to := t.sides[0], t.sides[1]
		if t.back {
			from, to = to, from
		}
		at, open := [2]int{}, originals(releases)
		for i := range at {
			if at[i] = slices.Index(open, to[i]); at[i] < 0 {
				return false, nil
			}
		}
		if pairNow() != from {
			return false, nil
		}
		if solo {
			home = at
			return true, nil
		}
		return true, showSides(at)
	}
	// endTravel shows what came of a step that was taken back or done again.
	endTravel := func(t *travel) (e error) {
		if t.err == nil && len(t.slots) > 0 && !t.adopt(t.back, releases, &picked, &unsettled, &board, &subs) {
			choices.last = nil // The person has chosen something else meanwhile, and that counts.
		}
		for i, now := range t.now {
			from, _ := t.marks[i].ends(t.back)
			if at := slices.Index(releases, from.Path); at >= 0 {
				fileRenamed(at, now, known.places[from.Path].Main)
			}
		}
		if len(t.marks) > 0 {
			marking = false
		}
		for _, i := range freed {
			readOn(i)
		}
		freed = nil
		if t.sides != nil && t.err == nil {
			var ok bool
			if ok, e = putSides(t); !ok && len(t.marks) == 0 {
				t.err = errSince
			}
		}
		s.history.finish(t)
		saveChoices()
		listReleases()
		s.history.line = t.said(false)
		word.post(time.Now(), s.history.line)
		return e
	}
	// pollTravel takes the steps back, or does them again, that keys and clicks asked for: one after the
	// other, and after what the person did just before. For the main loop.
	pollTravel := func() error {
		h := s.history
		select {
		case t := <-h.ended:
			return endTravel(t)
		default:
		}
		if len(h.wanted) == 0 || h.busy != nil || marking || s.marking.busy() || len(toUnmark) > 0 || s.lib != nil && (known == nil || keptKnown < first) {
			return nil
		}
		w := h.wanted[0]
		back := w.back
		h.wanted = h.wanted[1:]
		st := h.find(w, releases)
		if st == nil {
			word.post(time.Now(), map[bool]string{true: "There is nothing to undo.", false: "There is nothing to redo."}[back])
			return nil
		}
		t := h.begin(st, back)
		if w.final == "" && !st.open(releases) { // On its page it is about versions that are there to see, open or not.
			t.err = errNotOpen
		} else if !st.fits(back, releases, picked, unsettled, &board, &subs) {
			t.err = errSince
		}
		for _, m := range st.marks {
			from, _ := m.ends(back)
			if i := slices.Index(releases, from.Path); i >= 0 {
				freed = append(freed, i)
			} else if slices.Contains(originals(releases), cleanup.Original(from.Path)) {
				t.err = errSince
			}
		}
		if t.err != nil || st.sides != nil && len(st.marks) == 0 {
			freed = nil
			return endTravel(t)
		}
		marking, markingAt = len(st.marks) > 0, -1
		for _, i := range freed {
			letGo(i)
		}
		jobs.Go(func() {
			choices.flush()
			t.run(s.lib, true)
			h.ended <- t
		})
		return nil
	}
	// unfinished reports whether a mark or a step is on its way, or waits: it would be lost with the comparison.
	unfinished := func() bool { return marking || len(toUnmark) > 0 || s.history.pending() }
	leaving := func(do func()) {
		if leave == nil {
			leave, leaveAt = do, time.Now()
		}
	}
	// pollRadarr shows what Radarr would do with the file in the main library. For the main loop.
	verdictAt := time.Time{}
	pollRadarr := func() {
		if s.radarr == nil || known == nil || time.Since(verdictAt) < 100*time.Millisecond {
			return
		}
		if word.active(time.Now()) == "" {
			if text := s.radarr.Failure(); text != "" {
				word.post(time.Now(), text)
			}
		}
		verdictAt = time.Now()
		now := radarrView{}
		if i := inMainLibrary(rows); i >= 0 {
			now = radarrView{number: rows[i].number, Answer: s.radarr.Ask(releases[i], releases)}
		}
		if !reflect.DeepEqual(now, verdict) {
			verdict = now
			listReleases()
		}
	}
	// pollBuilds takes over what became of the builds. For the main loop.
	pollBuilds := func() {
		if s.lib == nil {
			return
		}
		builds = s.building()
		s.guard(moves || builds)
		asking = asking && (moves || builds)
		if s.queue == nil {
			return
		}
		note := ""
		if s.builds.open {
			if note = word.active(time.Now()); note == wordBefore {
				note = "" // It is not about a click in the list.
			}
		}
		if known != nil && !marking {
			s.markNext(markOriginal)
		}
		s.pollBuilds(note, true)
		pollDesk()
		picture := ""
		if desk.isOpen() {
			picture = releases[picked]
		}
		s.pollReel(picture)
		if keptKnown < first { // What was kept is still to come.
			return
		}
		for _, b := range s.endedBuilds() {
			word.post(time.Now(), buildEnded(b))
			if s.builds.open { // The page says it already.
				wordBefore = word.text
			}
			if b.State != building.Done {
				continue
			}
			ours := false
			var free []int // Found first: letting one go can change the default of the others.
			for p, was := range s.queue.Kept(b.ID) {
				if i := slices.Index(releases, p); i >= 0 {
					ours = true
					if kept(i).Same(was) {
						free = append(free, i)
					}
				}
			}
			for _, i := range free {
				board.release(i)
				subs.release(i)
				if picked == i {
					picked = -1
				}
			}
			if !ours {
				continue
			}
			saveChoices()
			listReleases()
			if path := b.Path(); !slices.Contains(releases, path) {
				jobs.Go(func() { sendDrop(ctx, dropped{[]string{path}, -1}, arrivals) })
			}
		}
	}
	// buildControl is what a click in the form for the final file or in the list of builds does.
	buildControl := func(key int) error {
		show := func() {
			form := desk.form
			renderer.call(func() { showBuildForm(form) })
		}
		browse := func(form int, from string) {
			if desk.form.choosing {
				return
			}
			desk.form.choosing = true
			closeChooser = s.choose(ctx, from, folderPicks, form)
		}
		if key == keyBuild {
			switch off := offer().off; {
			case desk.isOpen() || s.builds.open || known == nil:
			case hand.on:
				word.post(time.Now(), "Finish the manual sync first.")
			case !offer().shown:
				word.post(time.Now(), noStaging+".")
			case off != "":
				word.post(time.Now(), off+".")
			default:
				if aligning { // The two moved by hand are what counts, as in playback.
					if e := adoptPair(); e != nil {
						return e
					}
				}
				desk.open(heading(releases, known))
				pollDesk()
				show()
			}
			return nil
		}
		if key == keyBuilds {
			wordBefore = word.text
		}
		if key == keyBuildTitles {
			if hand.on {
				word.post(time.Now(), "Finish the manual sync first.")
				return nil
			}
			if s.list && s.builds.open {
				leaving(func() {})
			}
		}
		if key >= keyBuilds && key < keyLeaveOut || key >= keyStopBuild {
			s.next = s.buildKey(key)
			return nil
		}
		if !desk.isOpen() {
			return nil
		}
		if name, folder := enteredBuild(); key != keyBuildCancel {
			desk.editName(name)
			desk.editFolder(folder)
		}
		switch {
		case key == keyBuildGo:
			if title, id := desk.form.title, desk.build(choice()); id > 0 {
				closeChooser()
				word.post(time.Now(), "Building the final file of "+title+". You can go on with the next title meanwhile.")
				wordBefore = word.text
				s.showBuild(id) // Before the form is taken away, so the comparison is not seen between them.
				watch.look()
				listReleases()
			}
		case key == keyBuildCancel:
			closeChooser()
			desk.close()
		case key == keyBuildSubs:
			closeChooser()
			desk.close()
			show()
			backlog.push(keyOpenPanel + panelSubtitles)
			return nil
		case key == keyBuildProposed:
			desk.proposed()
		case key == keyBuildBrowse:
			browse(desk.form.id, desk.form.folder)
		case key == keyBuildStaging:
			browse(-desk.form.id, "")
		case key == keyBuildPlaying:
			if id := choice().playing; id != noTrack {
				letLive(id.release, chosen(func() { board.keep(id) }, func() string {
					return trackText(trackKept, board.tracks[board.at(id)], false, rows[id.release].number)
				}))
				saveChoices()
				listReleases()
				pollDesk()
			}
		case key >= keyLeaveOut:
			desk.leaveOut(key)
		}
		show()
		return nil
	}
	// releaseControl is what a key or click of the panel does.
	releaseControl := func(key, side int) error {
		switch {
		case key == keySwapSides:
			was := pairNow()
			e := showSides([2]int{sides[1], sides[0]})
			noteSides(was, "Swapped the sides", false)
			return e
		case key == keyMark:
			markFile(sides[1], nil)
			return nil
		case key >= keyMoveFile:
			moveFile(key - keyMoveFile)
			return nil
		case key >= keyMarkFile:
			markFile(key-keyMarkFile, nil)
			return nil
		case key == keyKeep || key >= keyMarkRelease:
			mark := key - keyMarkRelease
			if key == keyKeep {
				mark = sides[1-side]
			}
			if mark == picked {
				mark = -1
			}
			was := picked
			letLive(mark, chosen(func() { picked, unsettled = mark, nil }, func() string {
				if picked < 0 {
					return "Took back the pick of " + versionText(rows[was].number)
				}
				return "Picked " + versionText(rows[picked].number)
			}))
			saveChoices()
			listReleases()
			if key == keyKeep {
				text := "PICK REMOVED"
				if picked >= 0 {
					text = fmt.Sprintf("PICKED: %d OF %d", rows[picked].number, len(releases))
				}
				onSide.post(time.Now(), text)
			}
			return nil
		case key >= keyPutRelease:
			was, i := pairNow(), key-keyPutRelease
			e := showSides(putRelease(sides, i, side))
			noteSides(was, sideText("Put", i, side), false)
			return e
		}
		// Presses that came while a file was loading are taken together, so that only
		// the last release is loaded.
		at := 1 - side
		target := sides[at]
		for {
			step := 1
			if key == keyPrevRelease {
				step = -1
			}
			target = nextRelease(rows, target, step, sides[side])
			event := backlog.next(nextInput)
			k, s := decodeInput(event)
			if (k == keyNextRelease || k == keyPrevRelease) && s == side {
				key = k
				continue
			}
			if event != 0 {
				backlog.events = slices.Insert(backlog.events, 0, event)
			}
			if target == sides[side] { // There is no other.
				return nil
			}
			was := pairNow()
			e := showSides(putRelease(sides, target, at))
			noteSides(was, sideText("Went to", target, at), true)
			return e
		}
	}
	// takeBest picks and keeps what is clearly the best (best.go), all as one step. It waits for a file that
	// is getting another name: the steps would be in the wrong order, and Ctrl+Z would take back the other one.
	takeBest := func() {
		if unread > 0 || slices.ContainsFunc(rows, func(r panelRow) bool { return r.facts == "" }) || s.lib != nil && keptKnown < len(releases) {
			word.post(time.Now(), "Not all versions have been read yet. Nothing was picked.")
			return
		}
		if i := slices.IndexFunc(rows, func(r panelRow) bool { return r.facts == unreadable && !r.marked }); i >= 0 {
			word.post(time.Now(), fmt.Sprintf("Version %d could not be read. Nothing was picked.", rows[i].number))
			return
		}
		if unfinished() {
			word.post(time.Now(), "A file is just getting its new name. Nothing was picked: try again in a moment.")
			return
		}
		p := pickBest(rows, picked >= 0 || len(unsettled) > 0, &board)
		chosen(func() {
			if p.picture >= 0 {
				picked = p.picture
			}
			for _, id := range p.sounds {
				board.keep(id) // The first one is the default, if there is none yet.
			}
		}, func() string { return "Picked the best" })
		saveChoices()
		listReleases()
		word.post(time.Now(), p.line)
	}
	// findAgain finds the automatic sync anew. What is in force stays until there is an
	// answer, and Backspace then goes back to it.
	findAgain := func() error {
		if aligning {
			if e := adoptPair(); e != nil {
				return e
			}
		}
		startAuto(true, true)
		return nil
	}
	// switchPanel changes to another panel. Those of the sound and the subtitles show the
	// picked picture alone, or the left one; the sides are put back afterwards. The film goes
	// on where it is, playing or paused.
	switchPanel := func(to int) error {
		if was := map[bool]int{true: panelSubtitles, false: panelSound}[subbing]; hand.on || solo && to == was || !solo && to == panelPicture {
			return nil
		}
		if solo && to != panelPicture {
			subbing = to == panelSubtitles
			onSide = noticeBoard{}
			listReleases()
			return pollSound()
		}
		onMain(func() { C.forward_detach() })
		if e := holdService(); e != nil {
			return e
		}
		playing := !paused && !pairHold
		pairHold, tapResume, paused = false, false, true
		if e := pause(true); e != nil {
			return e
		}
		if aligning {
			if e := adoptPair(); e != nil {
				return e
			}
		}
		if !solo {
			home = sides
			if picked >= 0 && picked != sides[0] {
				if e := showSides(putRelease(sides, picked, 0)); e != nil {
					return e
				}
			}
			solo, subbing, leftIsNew = true, to == panelSubtitles, false
			followerHeld = false
			reentry.reset()
			if e := commitRelation(currentRelation()); e != nil {
				return e
			}
		} else {
			solo, subbing = false, false
			if e := errFirst(cs[0].hideSubs(), commitRelation(currentRelation()), follow(), settle()); e != nil {
				return e
			}
			if e := showSides(home); e != nil {
				return e
			}
			for i := range cs {
				frontPTS[i], frontSerial[i] = cs[i].framePTS(), cs[i].serial
			}
			renderer.publish(&cs)
		}
		onSide = noticeBoard{}
		on := C.int(0)
		if solo || alone {
			on = 1
		}
		renderer.call(func() { C.show_single(on) })
		if solo {
			board.start(sides[0]) // The list has the track in use from the start, and does not move for it later.
		}
		listReleases()
		if e := pollSound(); e != nil {
			return e
		}
		if playing {
			paused = false
			controlling = true
			defer func() { controlling = false }()
			return pause(false)
		}
		return nil
	}
	// trackControl is what a key or click does in the panel of the sound or the subtitles. It
	// reports false for those that mean the same in all panels.
	trackControl := func(key, side int) bool {
		b, what := &board, "SOUND"
		if subbing {
			b, what = &subs, "SUBTITLES"
		}
		// note does something with a track, which is a step. is says whether that is so now, and it
		// is yes or no then.
		note := func(id trackID, do func(trackID), is func(soundTrack) bool, yes, no trackSteps) *deed {
			i := b.at(id)
			if i < 0 {
				return nil
			}
			t := b.tracks[i]
			return chosen(func() { do(id) }, func() string {
				what := no
				if is(t) {
					what = yes
				}
				return trackText(what, t, b.subtitles, rows[id.release].number)
			})
		}
		isKept := func(t soundTrack) bool { return slices.Contains(b.kept, t.id) }
		keep := func(id trackID) {
			if st := note(id, b.keep, isKept, trackKept, trackLetGo); slices.Contains(b.kept, id) {
				letLive(id.release, st)
			}
		}
		first := func(id trackID) {
			if i := b.at(id); i >= 0 && b.isCommentary(b.tracks[i]) {
				word.post(time.Now(), "A commentary can be kept, but it cannot be the default.")
				return
			}
			st := note(id, b.makeFirst, func(t soundTrack) bool { return b.first == t.id }, trackDefault, trackNoDefault)
			if slices.Contains(b.kept, id) {
				letLive(id.release, st)
			}
		}
		if ms, ok := nudgeStep(key, side); ok {
			if b.now != noTrack {
				b.nudge[b.now] += ms
			}
		} else {
			switch {
			case key == keyNextRelease:
				b.step(1)
			case key == keyPrevRelease:
				b.step(-1)
			case key == keyFlip:
				b.choose(b.last)
			case key == keyNoSubtitles && subbing:
				b.choose(noTrack)
			case key == keyUndo:
				delete(b.nudge, b.now)
			case key == keyKeep && side == 0:
				keep(b.now)
			case key == keyKeep:
				first(b.now)
			case key >= keyPutTrack:
				if i := key % 1000; i < len(b.tracks) {
					id := b.tracks[i].id
					switch key - i {
					case keyPutTrack:
						b.choose(id)
					case keyMarkTrack:
						keep(id)
					case keyDefaultTrack:
						first(id)
					case keyCommentaryTrack:
						note(id, b.changeCommentary, b.isCommentary, trackCommentary, trackNoCommentary)
					}
				}
			case isReleaseKey(key), isSyncKey(key):
				return true // Nothing here.
			default:
				return false
			}
		}
		if i := b.at(b.now); i >= 0 {
			t := b.tracks[i]
			text := fmt.Sprintf("%s %d OF %d: VERSION %d %s", what, i+1, len(b.tracks), rows[t.id.release].number, t.name)
			if n := nudgeText(b.nudge[t.id]); n != "" {
				text += " - " + n
			}
			if slices.Contains(b.kept, t.id) {
				text += " - KEPT"
			}
			onSide.post(time.Now(), fitNotice(text, noticeMax))
		} else if subbing {
			onSide.post(time.Now(), "SUBTITLES OFF")
		}
		saveChoices()
		listReleases()
		return true
	}
	dispatchControl := func(key, side int) error {
		var e error
		if key == keyEscape && cancelDrag() {
			return nil
		}
		if key != 0 {
			onPicture.dismiss()
		}
		if loose && key != 0 && key != keySeekTo && !isUIKey(key) {
			// Every other control starts from a pair that matches.
			if e := landDrag(looseAt); e != nil {
				return e
			}
		}
		if key != 0 && key != 46 && key != keyEscape {
			tapResume = false
		}
		if key == keyTakeBack || key == keyDoAgain {
			if hand.on {
				word.post(time.Now(), "Finish the manual sync first.")
			} else {
				s.wish(key == keyTakeBack)
			}
			return nil
		}
		if key == keyPickBest {
			switch {
			case desk.isOpen() || s.builds.open:
			case hand.on:
				word.post(time.Now(), "Finish the manual sync first.")
			default:
				takeBest()
			}
			return nil
		}
		if hand.on && key != 0 {
			if s, back, ok := manualStep(key); ok {
				return move(s, back, float64(side)) // side is 1 with Shift: one second.
			}
			switch {
			case key == keySetAnchor:
				return lockManual()
			case key == keyEscape:
				return cancelManual()
			case key == keyLeftRate:
				return setPace(paceLeft)
			case key == keyRightRate:
				return setPace(paceRight)
			case key >= 48 && key <= 57, key == keySeekTo:
				if aligning {
					if e := matchShown(); e != nil {
						return e
					}
				}
			case isUIKey(key), isReleaseKey(key):
			default:
				return nil
			}
		}
		if solo && trackControl(key, side) {
			return nil
		}
		if alone {
			switch key {
			case keyManualSync, keySetAnchor, keySyncMode, keySwapSides, keyNextRelease, keyPrevRelease:
				onPicture.post(time.Now(), dropAnother)
				return nil
			case keyForward, keyStepBack:
				side = 0
			}
		}
		switch key {
		case keyUndo:
			e = undoAuto()
		case 32:
			paused = !paused
			e = pause(paused)
		case 48, 49, 50, 51, 52, 53, 54, 55, 56, 57:
			target, ok := jumpTarget(key-48, cs[0].duration)
			if ok {
				e = seek(target)
			} else {
				fmt.Println("control warning: reference duration unavailable")
				notices.post(time.Now(), "REFERENCE DURATION UNAVAILABLE")
			}
		case keySeekTo:
			if to := barSeek.Swap(nil); to != nil {
				if to.rough {
					e = dragTo(to.at)
				} else {
					e = landDrag(to.at)
				}
			}
		case 262, 263:
			seconds := []float64{5, 60}[side] // Shift: a minute.
			if !o.AutoSync && !solo && !alone {
				e = move(0, key == 263, seconds)
				break
			}
			if key == 263 {
				seconds = -seconds
			}
			e = seek(math.Max(0, cs[0].framePTS()+seconds))
		case keyForward, keyStepBack:
			resume := key == 46 && (!paused || tapResume)
			if o.AutoSync && side == 0 || solo || alone {
				if aligning {
					if e = adoptPair(); e != nil {
						break
					}
				}
				paused = true
				e = step(key == 44)
				tapResume = resume && e == nil
				break
			}
			if key == 46 && !paused && !aligning {
				// Pausing from playback can land the pair a picture apart. Restore
				// the current relation first so the tap nudges it by exactly one.
				paused = true
				e = pause(true)
				if matched, valid := pairMatches(cs[0].framePTS(), cs[1].framePTS()); e == nil && valid && !matched {
					e = follow()
				}
			}
			if e == nil {
				e = move(side, key == 44, 0)
			}
			tapResume = resume && e == nil
		case 266, 267:
			e = chapter(key == 267)
		case keySetAnchor:
			e = setAnchor()
		case keyTab:
			at := panelPicture
			if solo {
				at = map[bool]int{true: panelSubtitles, false: panelSound}[subbing]
			}
			e = switchPanel((at + 1 + side*(panelCount-2)) % panelCount)
		case keyOpenPanel + panelPicture, keyOpenPanel + panelSound, keyOpenPanel + panelSubtitles:
			e = switchPanel(key - keyOpenPanel)
		case keyManualSync:
			if side == 0 {
				e = startManual()
			} else {
				e = findAgain()
			}
		case keySyncMode:
			choices := []syncChoice{}
			for _, m := range modesAfter(mode) {
				choices = append(choices, syncChoice{m, override})
			}
			e = setSync(choices)
		case keyRateChoice:
			e = rateKey(side)
		default:
			switch {
			case isUIKey(key):
				uiControl(key)
			case isReleaseKey(key):
				e = releaseControl(key, side)
			}
		}
		return e
	}
	if controlExercise != nil {
		if e := pause(true); e != nil {
			return e
		}
		paused = true
		return controlExercise(&cs, dispatchControl, service, present)
	}
	if o.Measure {
		if e := seek(2); e != nil {
			return e
		}
		// Independent controls have their own oracle: intentional mismatches are
		// never fed into the normal synchronized-content passing counts.
		if e := pause(true); e != nil {
			return e
		}
		paused = true

		// Physical events must not perturb a scripted measurement, even while a
		// control polls them. Exercise the real callback boundary explicitly.
		onMain(func() { C.measurement_physical_key(32, 1, 0) })
		onMain(func() { C.measurement_physical_key(46, 2, 1) })
		onMain(func() { C.measurement_physical_key(81, 1, 0) })
		if got := int(mainInt(func() C.int { return C.input() })); got != 0 {
			return fmt.Errorf("physical event contaminated measurement: encoded=%d", got)
		}
		// Drive real callback -> queued modifiers -> input -> production dispatch.
		for n, event := range []struct{ key, mods, action, side, delta int }{
			{46, 0, 1, 0, 1}, {44, 0, 1, 0, -1}, {46, 1, 1, 1, 1}, {44, 1, 1, 1, -1},
			{46, 0, 1, 0, 1}, {44, 1, 1, 1, -1},
		} {
			before, fixed := cs[event.side].id, cs[1-event.side].id
			onMain(func() {
				C.measurement_key(C.int(event.key), 0, 0)
				C.measurement_key(C.int(event.key), C.int(event.action), C.int(event.mods))
			})
			key, side := decodeInput(int(mainInt(func() C.int { return C.input() })))
			onMain(func() { C.measurement_key(C.int(event.key), 0, 0) })
			if key != event.key || side != event.side {
				return fmt.Errorf("hotkey modifier dispatch mismatch: event=%d expected key=%d side=%d action=%d mods=%d actual key=%d side=%d %s", n, event.key, event.side, event.action, event.mods, key, side, mainString(func() *C.char { return C.measurement_input_state() }))
			}
			if e := dispatchControl(key, side); e != nil {
				return e
			}
			present()
			// A side parked on its first or last picture cannot step past it
			// (a follower shorter than the seek position).
			want := stepLanding(before, event.delta, o.IdentityOrigins[event.side], len(truth[event.side].Timeline))
			if cs[event.side].id != want || cs[1-event.side].id != fixed || int(composedIdentity(C.int(event.side))) != want || int(composedIdentity(C.int(1-event.side))) != fixed {
				return fmt.Errorf("hotkey image dispatch mismatch: event=%d key=%d side=%d expected=%d fixed=%d decoded=%d/%d composed=%d/%d %s", n, key, side, want, fixed, cs[0].id, cs[1].id, int(composedIdentity(0)), int(composedIdentity(1)), mainString(func() *C.char { return C.measurement_input_state() }))
			}
		}
		for _, event := range []struct{ key, mods, side int }{{262, 0, 0}, {263, 0, 0}} {
			fixed := cs[1-event.side].id
			selection := cs[event.side].mapping()
			selection.Frames = truth[event.side].Timeline
			delta := 5.0
			if event.key == 263 {
				delta = -5
			}
			target, _ := selection.Target(math.Max(cs[event.side].startPTS, selection.ObservedStart(cs[event.side].pts())+delta) + cs[event.side].offset)
			n, ok := truth[event.side].Timeline.At(target)
			if !ok {
				return fmt.Errorf("hotkey seek oracle outside coverage")
			}
			onMain(func() { C.measurement_key(C.int(event.key), 1, C.int(event.mods)) })
			key, side := decodeInput(int(mainInt(func() C.int { return C.input() })))
			onMain(func() { C.measurement_key(C.int(event.key), 0, 0) })
			if key != event.key || side != event.side {
				return fmt.Errorf("arrow modifier dispatch mismatch: expected key=%d side=%d mods=%d actual key=%d side=%d %s", event.key, event.side, event.mods, key, side, mainString(func() *C.char { return C.measurement_input_state() }))
			}
			if e := dispatchControl(key, side); e != nil {
				return e
			}
			present()
			want := n + o.IdentityOrigins[event.side]
			if cs[event.side].id != want || int(composedIdentity(C.int(event.side))) != want || cs[1-event.side].id != fixed || int(composedIdentity(C.int(1-event.side))) != fixed {
				return fmt.Errorf("arrow hotkey image dispatch mismatch: key=%d side=%d target=%.9f expected=%d fixed=%d decoded=%d/%d composed=%d/%d %s", key, side, target, want, fixed, cs[0].id, cs[1].id, int(composedIdentity(0)), int(composedIdentity(1)), mainString(func() *C.char { return C.measurement_input_state() }))
			}
		}
		for _, side := range []int{0, 1} {
			for _, back := range []bool{false, true} {
				other := cs[1-side].id
				before := cs[side].id
				want := before + 1
				if back {
					want = before - 1
				}
				if e := move(side, back, 0); e != nil {
					return e
				}
				present()
				if cs[side].id != want || cs[1-side].id != other || int(composedIdentity(C.int(1-side))) != other || int(composedIdentity(C.int(side))) != cs[side].id {
					return fmt.Errorf("manual control changed fixed side or failed actual pair publication")
				}
			}
			for _, back := range []bool{false, true} {
				fixed := cs[1-side].id
				selection := cs[side].mapping()
				selection.Frames = truth[side].Timeline
				p := selection.ObservedStart(cs[side].pts())
				delta := 5.0
				if back {
					delta = -5
				}
				target, _ := selection.Target(math.Max(cs[side].startPTS, p+delta) + cs[side].offset)
				// The decoded-ID oracle comes from independently probed packets.
				oracle := timeline.Source{Frames: truth[side].Timeline}
				n, ok := truth[side].Timeline.At(oracle.ObservedStart(target))
				if !ok {
					return fmt.Errorf("manual seek oracle outside coverage")
				}
				if e := move(side, back, 5); e != nil {
					return e
				}
				present()
				if cs[side].id != n+o.IdentityOrigins[side] || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != cs[side].id || int(composedIdentity(C.int(1-side))) != fixed {
					return fmt.Errorf("manual five-second seek/publication failed side=%d back=%t got=%d want=%d", side, back, cs[side].id, n+o.IdentityOrigins[side])
				}
			}
		}
		// Resume a deliberately changed pair, then restore the fixture relation.
		savedOffset := cs[1].offset
		var savedAlignment timeline.FrameAlignment
		if o.FrameAlignment != nil {
			savedAlignment = *o.FrameAlignment
		}
		if e := move(1, false, 0); e != nil {
			return e
		}
		selected := [2]int{cs[0].id, cs[1].id}
		if e := pause(false); e != nil {
			return e
		}
		if cs[0].id != selected[0] || cs[1].id != selected[1] {
			return fmt.Errorf("resume replaced selected pictures")
		}
		if e := pause(true); e != nil {
			return e
		}
		for side := range cs {
			last, _ := cs[side].mapping().Target(math.MaxFloat64)
			if e := cs[side].cmd("seek", fmt.Sprint(last), "absolute+exact"); e != nil {
				return e
			}
			if e := settle(); e != nil {
				return e
			}
			cs[side].rebase(cs[side].pts())
			endID, fixed := cs[side].id, cs[1-side].id
			if e := move(side, false, 0); e != nil {
				return e
			}
			if cs[side].id != endID {
				return fmt.Errorf("manual forward escaped EOF")
			}
			if e := move(side, true, 0); e != nil {
				return e
			}
			present()
			if cs[side].id != endID-1 || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != cs[side].id || int(composedIdentity(C.int(1-side))) != fixed {
				return fmt.Errorf("manual EOF backstep/publication failed side=%d end=%d actual=%d fixed=%d/%d composed=%d/%d", side, endID, cs[side].id, fixed, cs[1-side].id, int(composedIdentity(C.int(side))), int(composedIdentity(C.int(1-side))))
			}
			if e := move(side, false, 0); e != nil {
				return e
			}
			present()
			if cs[side].id != endID || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != endID {
				return fmt.Errorf("manual EOF forward return failed side=%d", side)
			}
			if e := move(side, false, 0); e != nil {
				return e
			}
			if cs[side].id != endID {
				return fmt.Errorf("manual repeated forward escaped EOF")
			}
			if e := cs[side].cmd("seek", fmt.Sprint(cs[side].startPTS), "absolute+exact"); e != nil {
				return e
			}
			if e := settle(); e != nil {
				return e
			}
			first := cs[side].id
			if e := move(side, true, 0); e != nil {
				return e
			}
			present()
			if cs[side].id != first || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != first {
				return fmt.Errorf("manual back escaped first frame")
			}
			if e := move(side, false, 0); e != nil {
				return e
			}
			present()
			if cs[side].id != first+1 || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != first+1 {
				return fmt.Errorf("manual first forward failed")
			}
			fmt.Printf("manual_boundary side=%d end=%d back=%d forward=%d first=%d next=%d fixed=%d passed=true\n", side, endID, endID-1, endID, first, first+1, fixed)
		}
		aligning = false // Restore the fixture oracle, not the deliberate EOF pair.
		cs[1].offset = savedOffset
		if o.FrameAlignment != nil {
			*o.FrameAlignment = savedAlignment
		}
		if e := seek(2); e != nil {
			return e
		}
		// Both directions restore the original selected pictures here, so the
		// independent fixture content oracle remains valid after resume.
		if e := pause(false); e != nil {
			return e
		}
		paused = false
		if e := pause(true); e != nil {
			return e
		}
		paused = true
		if matched, valid := pairMatches(cs[0].framePTS(), cs[1].framePTS()); valid && !matched {
			return fmt.Errorf("manual resume lost selected relation: A=%s B=%s", cs[0].landingDiagnostic(), cs[1].landingDiagnostic())
		}
		if e := pause(false); e != nil {
			return e
		}
		paused = false
	}
	// Control checks are outside the requested playback measurement duration.
	// Only timed playback samples readbacks; controls verify every landing.
	sampled := o.Measure && o.ReadbackEvery > 1
	var lastReadback uint64
	if sampled {
		renderer.setReadbackPeriod(o.ReadbackEvery)
		lastReadback = renderer.readbackSequence()
		fmt.Printf("readback_period=%d\n", o.ReadbackEvery)
	}
	start = time.Now()
	if o.Measure {
		rateA, _ := timeline.DetectRate(truth[0].Timeline)
		rateB, _ := timeline.DetectRate(truth[1].Timeline)
		budgetScoring = timeline.MixedRates(rateA, rateB) && !o.IdentityCorrespondence && timestampMapped()
		seenRef, seenAt = -2, time.Time{}
		fmt.Printf("budget_scoring=%t rate_A=%.6f rate_B=%.6f\n", budgetScoring, rateA, rateB)
	}
	if resume != nil {
		if timeline.Finite(resume.at) {
			barSeek.Store(&barPlace{at: resume.at})
			backlog.push(keySeekTo)
		}
		if paused != resume.paused { // It is paused at first, but not in a run of a set length.
			backlog.push(32)
		}
	}
	resizeTick := 0
	nextTitle := time.Time{}
	injected := false
	held := false // The film was paused for the build page.
	for o.Duration == 0 || time.Since(start).Seconds() < o.Duration {
		t := time.Now()
		loopCount++
		key, side := 0, 0
		if leave != nil && time.Since(leaveAt) > patience && word.active(t) == "" {
			word.post(t, "Waiting for a file to get its new name...")
		}
		if leave == nil || time.Since(leaveAt) > patience { // Else the keys are for what comes next.
			key, side = decodeInput(backlog.next(nextInput))
		}
		if key == 0 && shown && leave == nil {
			// A step or arrow key held down: the next step, now that the last one is on screen.
			if k, s := decodeInput(heldKey()); isStepKey(k, hand.on) {
				key, side = k, s
			}
		}
		if key == keyQuit {
			break
		}
		if key == keyBack && s.list && !hand.on {
			leaving(func() {})
			key = 0
		}
		if s.lib != nil && key >= keyAskQuit && key <= keyStopQuit {
			if key == keyAskQuit && desk.isOpen() {
				_ = buildControl(keyBuildCancel)
			}
			s.askQuit(key, &asking)
			key = 0
		}
		if key == keyStopRadarr && s.radarr != nil {
			s.radarr.Stop(verdict.Answer)
			verdictAt, key = time.Time{}, 0
		}
		if isBuildKey(key) {
			if e := buildControl(key); e != nil {
				fmt.Printf("control warning: %v\n", e)
				notices.post(time.Now(), controlNotice(e))
			}
			if key = 0; s.next != nil {
				leaving(func() {})
			}
		}
		if key == keyMarkedHere {
			if key = 0; known != nil && known.marks.n > 0 {
				s.page = &known.marks.title
			}
		}
		if s.page != nil {
			if hand.on {
				s.page = nil
				word.post(time.Now(), "Finish the manual sync first.")
			} else { // The players end, so nothing keeps the files from being deleted.
				leaving(func() {
					from := comeBack{slices.Clone(releases), sides, cs[0].framePTS(), paused && !held}
					if solo {
						from.sides = home
					}
					s.from = &from
				})
			}
		}
		if leave != nil && !unfinished() {
			leave()
			s.back = true
			break
		}
		if key != 0 {
			shown = false
		}
		if o.FullscreenStress {
			key = 0
		} // Keep automated controls reproducible; Q still closes.
		e := dispatchControl(key, side)
		if e != nil {
			fmt.Printf("control warning: %v\n", e)
			notices.post(time.Now(), controlNotice(e))
		}
		if e := pollTiming(); e != nil {
			return e
		}
		if e := pollCleanup(); e != nil {
			fmt.Printf("control warning: %v\n", e)
			notices.post(time.Now(), controlNotice(e))
		}
		if e := pollTravel(); e != nil {
			fmt.Printf("control warning: %v\n", e)
			notices.post(time.Now(), controlNotice(e))
		}
		pollBuilds()
		// The build page covers the film, which waits for it.
		covered := desk.isOpen() || s.builds.open
		if hold := covered && !hand.on; held && !covered && leave == nil || hold && !held && !paused {
			var e error
			if held = hold; held != paused {
				e = dispatchControl(32, 0)
			}
			if e != nil {
				fmt.Printf("control warning: %v\n", e)
				notices.post(time.Now(), controlNotice(e))
			}
		}
		pollRadarr()
		takeDrops(&onPicture)
		select {
		case a := <-arrivals:
			key = keyPutRelease // Counts as one below: the pair may be new.
			if e := addReleases(a); e != nil {
				fmt.Printf("control warning: %v\n", e)
				notices.post(time.Now(), controlNotice(e))
			}
		default:
		}
		if o.FullscreenStress && int(time.Since(start).Seconds()/3) > fullscreenCount {
			fullscreenCount++
			before := time.Now()
			onMainTop(func() { C.fullscreen() })
			fmt.Printf("fullscreen_transition=%d call_ms=%.3f\n", fullscreenCount, time.Since(before).Seconds()*1000)
		}
		if o.ResizeStress && int(time.Since(start).Seconds()/2) > resizeTick {
			resizeTick++
			onMain(func() { C.resize_window(C.int(960+(resizeTick%3)*320), C.int(540+(resizeTick%3)*180)) })
		}
		if o.RepairStress && !injected && time.Since(start).Seconds() >= 3 {
			injected = true
			if e := cs[1].set("pause", "yes", false); e != nil {
				return e
			}
			if e := cs[1].cmd("seek", fmt.Sprint(math.Max(0, cs[0].pts()-.25)), "absolute+exact"); e != nil {
				return e
			}
			if e := settle(); e != nil {
				return e
			}
			if e := cs[1].set("pause", "no", false); e != nil {
				return e
			}
			fmt.Println("repair_stress=injected_follower_offset_250ms")
		}
		if e = service(); e != nil {
			return e
		}
		present()
		if key == 32 || key == keySeekTo || key == 262 || key == 263 || key == 46 || key == 44 || key == 266 || key == 267 || isSyncKey(key) || isReleaseKey(key) || key == keyEscape || key == keyTab || paused || cs[1].noMatch {
			health = timeline.PlaybackHealth{}
			healthStart = time.Now()
			lastRenders = pairPresented
			lastDrops = dropCounts()
		}
		if elapsed := time.Since(healthStart).Seconds(); !paused && elapsed >= 2 {
			d := dropCounts()
			if solo { // B stands still on purpose.
				pairPresented[1] = lastRenders[1] + pairPresented[0] - lastRenders[0]
			}
			fps := cs[0].fps * currentRelation().speeds()[0]
			health.Observe(pairPresented[0]-lastRenders[0], pairPresented[1]-lastRenders[1], elapsed*fps, d[0]-lastDrops[0]+d[1]-lastDrops[1])
			lastDrops = d
			lastRenders = pairPresented
			healthStart = time.Now()
		}
		if time.Now().After(nextTitle) || key != 0 {
			nextTitle = time.Now().Add(250 * time.Millisecond)
			state := "playing"
			if loose {
				state = "moving"
			} else if paused {
				state = "paused"
			}
			s := fmt.Sprintf("%s | A PTS %.3f | B PTS %.3f | decoder requested %s A %s/%s B %s/%s", state, cs[0].framePTS(), cs[1].framePTS(), o.HWDec, cs[0].decoder[0], cs[0].decoder[2], cs[1].decoder[0], cs[1].decoder[2])
			s += " | " + syncTitle(mode, o.FrameAlignment, cs[1].offset)
			af, am, as, ak := rateOf(0)
			bf, bm, bs, bk := rateOf(1)
			s += " | " + titleRate("A", af, am, as, ak) + " | " + titleRate("B", bf, bm, bs, bk)
			if cs[0].src.HDR || cs[1].src.HDR || cs[0].isHDR || cs[1].isHDR {
				s += " | SDR comparison only — brightness not trustworthy"
			}
			if pairWaiting {
				s += " | waiting for matching pair"
			}
			if cs[1].noMatch {
				s += " | B: no matching frame"
			}
			if !indexInstalled {
				switch {
				case timing.sampledBoth() && timing.fullPhase == fullOff:
					s += " | rates sampled, no full scan — approximate frame mapping"
				case timing.sampledBoth() && timing.fullPhase == fullFailed:
					s += " | packet index unavailable, rates sampled — approximate frame mapping"
				case timing.sampledBoth():
					s += " | rates sampled, full scan running — approximate frame mapping"
				case indexReceived && pendingIndex == nil:
					s += " | packet index unavailable — approximate frame mapping"
				default:
					s += " | indexing — approximate frame mapping"
				}
			}
			if health.Warning {
				s += " | playback cannot keep up — comparison not frame-accurate"
				if !warned {
					fmt.Println("playback_warning=playback cannot keep up — comparison not frame-accurate")
					warned = true
				}
			}
			ct := C.CString(s)
			onMain(func() { C.title(ct) })
			titleCount++
			C.free(unsafe.Pointer(ct))
		}
		if o.Measure {
			// Measure the identities actually bound by composition, rather
			// than transient decoder FBOs that have not been published.
			// Sampled runs score only presents that were actually read back.
			if !sampled {
				sampleComposed()
			} else if n := renderer.readbackSequence(); n != lastReadback {
				lastReadback = n
				sampleComposed()
			}
		}
		wall += time.Since(t).Seconds() * 1000
		// Target-time readiness supplies pacing; poll without consuming a frame budget.
		delay := time.Millisecond
		if paused && key == 0 {
			delay = 8 * time.Millisecond
		}
		time.Sleep(delay)
	}
	if sampled {
		// Restore per-present readback, then let both identities refresh before
		// the stall check compares decoder and composed IDs.
		renderer.setReadbackPeriod(1)
		for end := time.Now().Add(100 * time.Millisecond); time.Now().Before(end); time.Sleep(time.Millisecond) {
			if e := service(); e != nil {
				return e
			}
			present()
		}
	}
	if o.Measure {
		a, b := int(composedIdentity(0)), int(composedIdentity(1))
		fmt.Printf("composed_final_ID_A=%d composed_final_ID_B=%d decoder_ID_A=%d decoder_ID_B=%d\n", a, b, cs[0].id, cs[1].id)
		if !cs[1].noMatch && cs[0].id-a > 1 {
			measurementFailures++
			fmt.Println("measurement_warning=composed_pair_stalled")
			for i := range cs {
				fmt.Printf("stall core=%d frontPTS=%.9f framePTS=%.9f anchorPTS=%.9f serial=%d anchorSerial=%d seeking=%t command=%t completion=%t\n", i, frontPTS[i], cs[i].framePTS(), cs[i].cursor.PTS, cs[i].serial, cs[i].cursor.Serial, cs[i].seeking, cs[i].commandPending, cs[i].completionPending)
			}
		}
	}
	if o.Profile {
		var memEnd runtime.MemStats
		runtime.ReadMemStats(&memEnd)
		var maxPause uint64
		for n := memStart.NumGC; n < memEnd.NumGC && n < memStart.NumGC+256; n++ {
			if v := memEnd.PauseNs[n%256]; v > maxPause {
				maxPause = v
			}
		}
		fmt.Printf("profile readbacks=%t elapsed_s=%.3f go_allocs=%d go_bytes=%d go_gc=%d go_pause_ms=%.3f go_pause_max_ms=%.3f status_ms=%.3f command_builds=%d command_build_ms=%.3f peak_RSS_KiB=%d\n", o.Measure, time.Since(start).Seconds(), memEnd.Mallocs-memStart.Mallocs, memEnd.TotalAlloc-memStart.TotalAlloc, memEnd.NumGC-memStart.NumGC, float64(memEnd.PauseTotalNs-memStart.PauseTotalNs)/1e6, float64(maxPause)/1e6, statusWall.Seconds()*1000, commandBuilds, commandBuildWall.Seconds()*1000, int64(C.peak_memory_kib()))
		renderer.call(func() { C.profile_report(); fmt.Printf("profile present_withheld=%d\n", renderer.withheld) })
		onMain(func() { C.dispatch_report() })
		fmt.Printf("profile loops=%d titles=%d property_calls=%d property_ms=%.3f CPU_s=%.3f renders_A=%d renders_B=%d repairs=%d PTS_A=%.3f PTS_B=%.3f\n", loopCount, titleCount, propertyCalls, propertyWall.Seconds()*1000, float64(C.process_cpu())-cpuStart, cs[0].renders, cs[1].renders, repairs, cs[0].currentPTS, cs[1].currentPTS)
	}
	// Clients are destroyed at teardown; keep the declared rate through final controls.
	if o.Measure {
		report("play")
		budgetScoring = false
		fmt.Printf("repair_count=%d resize_count=%d\n", repairs, resizeTick)
		playDrops := dropCounts()
		if e := pause(true); e != nil {
			return e
		}
		paused = true
		wantRef = cs[0].id // A retained, internally correct pair must not pass final pause.
		present()
		// Linux skips a present while a core's serial is ahead of its last
		// snapshot, and the composite then still holds the last playback pair,
		// which for a mixed-rate pair is inside the budget but not the strict
		// relation a paused pair lands on. The pause does not land instantly:
		// until the next present the composite is in transient latency. This
		// allows up to 100 ms of it, as the sampled runs do, and then checks
		// the strict relation; a pair still wrong after that fails.
		for end := time.Now().Add(100 * time.Millisecond); time.Now().Before(end) && (int(composedIdentity(0)) != cs[0].id || int(composedIdentity(1)) != cs[1].id); time.Sleep(time.Millisecond) {
			if e := service(); e != nil {
				return e
			}
			present()
		}
		sampleComposed()
		report("pause")
		for _, p := range []float64{.125, math.Min(11.094416365, cs[0].duration/2), math.Min(12.387374663, cs[0].duration/2)} {
			if e := seek(p); e != nil {
				return e
			}
			wantRef = cs[0].id
			sample()
			present()
			sampleComposed()
			for _, back := range []bool{false, true} {
				if e := step(back); e != nil {
					return e
				}
				wantRef = cs[0].id
				sample()
				present()
				sampleComposed()
			}
		}
		report("post-index-controls")
		for side := range cs {
			first, fixed := cs[side].id, cs[1-side].id
			// Size the burst to the pictures that follow; short fixtures and
			// a follower parked at EOF have fewer than 48.
			burst := burstLength(48, len(truth[side].Timeline), first-o.IdentityOrigins[side])
			if first < 0 || burst < 1 {
				fmt.Printf("manual_forward_burst side=%d skipped=no_following_pictures first=%d frames=%d\n", side, first, len(truth[side].Timeline))
				continue
			}
			started := time.Now()
			for n := 1; n <= burst; n++ {
				if e := move(side, false, 0); e != nil {
					return e
				}
				present()
				if cs[side].id != first+n || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != first+n || int(composedIdentity(C.int(1-side))) != fixed {
					return fmt.Errorf("rapid forward selection failed side=%d step=%d expected=%d fixed=%d decoded=%d/%d composed=%d/%d A=%s B=%s", side, n, first+n, fixed, cs[0].id, cs[1].id, int(composedIdentity(0)), int(composedIdentity(1)), cs[0].landingDiagnostic(), cs[1].landingDiagnostic())
				}
			}
			fmt.Printf("manual_forward_burst side=%d frames=%d elapsed_ms=%.3f fps=%.1f fixed=%d\n", side, burst, time.Since(started).Seconds()*1000, float64(burst)/time.Since(started).Seconds(), fixed)
			for _, back := range []bool{true, false} {
				want := cs[side].id + 1
				if back {
					want = cs[side].id - 1
				}
				if e := move(side, back, 0); e != nil {
					return e
				}
				present()
				if cs[side].id != want || cs[1-side].id != fixed || int(composedIdentity(C.int(side))) != want || int(composedIdentity(C.int(1-side))) != fixed {
					return fmt.Errorf("post-index independent direction failed side=%d back=%t", side, back)
				}
			}

		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Printf("process_CPU_s=%.3f peak_RSS_KiB=%d\n", float64(C.process_cpu())-cpuStart, int64(C.peak_memory_kib()))
		fmt.Printf("rendered_frames_A=%d rendered_frames_B=%d final_ID_A=%d final_ID_B=%d\n", cs[0].renders, cs[1].renders, cs[0].id, cs[1].id)
		fmt.Printf("render_loop_wall_ms=%.3f Go_heap_bytes=%d drops_A=%d drops_B=%d cannot_keep_up=%t\n", wall, m.HeapInuse, playDrops[0], playDrops[1], warned)
	}
	if o.Measure {
		// Quit bypasses a saturated repeat queue and is observed before dequeue.
		for i := 0; i < 1024; i++ {
			onMain(func() { C.measurement_key(61, 2, C.int(i%2)) })
		}
		onMain(func() { C.measurement_key(81, 1, 0) })
		if mainInt(func() C.int { return C.poll_events() }) == 0 || mainInt(func() C.int { return C.input() }) != keyQuit {
			return fmt.Errorf("quit blocked by flooded input queue")
		}
	}
	if o.Measure && measurementFailures > 0 {
		return fmt.Errorf("measurement failed: %d invalid, mismatched, or stale samples", measurementFailures)
	}
	return nil
}
