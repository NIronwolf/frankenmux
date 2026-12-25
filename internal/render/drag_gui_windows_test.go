// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

package render

import (
	"context"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	findWindow       = user32.NewProc("FindWindowExW")
	windowThread     = user32.NewProc("GetWindowThreadProcessId")
	guiThreadInfo    = user32.NewProc("GetGUIThreadInfo")
	windowRect       = user32.NewProc("GetWindowRect")
	postMessage      = user32.NewProc("PostMessageW")
	errDragNotActive = fmt.Errorf("window did not enter the move/size loop")
)

type winRect struct{ Left, Top, Right, Bottom int32 }

// dragWindow is this process's own comparison window.
type dragWindow struct{ hwnd, thread uintptr }

func findDragWindow() (w dragWindow) {
	class, _ := syscall.UTF16PtrFromString("GLFW30")
	for h := uintptr(0); ; {
		h, _, _ = findWindow.Call(0, h, uintptr(unsafe.Pointer(class)), 0)
		if h == 0 {
			return
		}
		var pid uint32
		tid, _, _ := windowThread.Call(h, uintptr(unsafe.Pointer(&pid)))
		if int(pid) == os.Getpid() {
			return dragWindow{h, tid}
		}
	}
}

// modal reports whether Windows is inside its move/size loop on our window thread.
func (w dragWindow) modal() bool {
	var info struct {
		Size, Flags                                   uint32
		Active, Focus, Capture, Menu, MoveSize, Caret uintptr
		Rect                                          winRect
	}
	info.Size = uint32(unsafe.Sizeof(info))
	guiThreadInfo.Call(w.thread, uintptr(unsafe.Pointer(&info)))
	return info.Flags&2 != 0 // GUI_INMOVESIZE
}
func (w dragWindow) rect() (r winRect) {
	windowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	return
}
func (w dragWindow) key(vk uintptr) { postMessage.Call(w.hwnd, 0x100, vk, 1) } // WM_KEYDOWN

// presentedPairs counts new pairs reaching the window's front textures for d, and
// the longest time without one.
func presentedPairs(d time.Duration, each func()) (pairs int, gap time.Duration) {
	var last uint64
	first := true
	start := time.Now()
	changed := start
	for time.Since(start) < d {
		var now uint64
		currentRenderer.call(func() { now = uint64(currentRenderer.panels[0].front_revision) })
		if now != last && !first {
			pairs++
			gap = max(gap, time.Since(changed))
			changed = time.Now()
		}
		last, first = now, false
		if each != nil {
			each()
		}
		time.Sleep(2 * time.Millisecond)
	}
	return pairs, max(gap, time.Since(changed))
}

// TestDragKeepsPlaying holds the comparison window in Windows' own modal move and
// size loops (keyboard mode of the system menu's Move and Size, posted to our
// window only, so the shared pointer is not touched) and requires playback and
// injected input to go on. FRANKENMUX_GUI_DRAG=1; visible window.
func TestDragKeepsPlaying(t *testing.T) {
	if os.Getenv("FRANKENMUX_GUI_DRAG") != "1" {
		t.Skip("requires desktop")
	}
	path, err := testmedia.Generate(context.Background(), testmedia.Spec{Width: 640, Height: 360, FPSNum: 24, FPSDen: 1, Frames: 1440, VisualSync: true}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	holdInject = true
	defer func() { holdInject = false }()
	done := make(chan error, 1)
	go func() {
		done <- Run(Options{Paths: [2]string{path, path}, Width: 960, Height: 540, CanvasWidth: 640, CanvasHeight: 360, Duration: 45})
	}()
	select {
	case e := <-done:
		t.Fatalf("ended early: %v", e)
	case <-time.After(5 * time.Second): // loaded and playing
	}
	w := findDragWindow()
	if w.hwnd == 0 {
		t.Fatal("window not found")
	}
	const hold = 3 * time.Second
	playing := func(name string, each func()) {
		pairs, gap := presentedPairs(hold, each)
		t.Logf("%-7s pairs=%d in %v longest_gap=%v", name, pairs, hold, gap.Round(time.Millisecond))
		if pairs < 60 || gap > 500*time.Millisecond { // 72 at 24 fps
			t.Errorf("%s: playback stalled: %d pairs, longest gap %v", name, pairs, gap)
		}
	}
	playing("before", nil)
	for _, m := range []struct {
		name    string
		command uintptr
	}{{"move", 0xF010}, {"resize", 0xF000}} { // SC_MOVE, SC_SIZE
		from := w.rect()
		postMessage.Call(w.hwnd, 0x112, m.command, 0) // WM_SYSCOMMAND
		time.Sleep(200 * time.Millisecond)
		if !w.modal() {
			t.Error(m.name, errDragNotActive)
			continue
		}
		next, modal := time.Now(), true
		playing(m.name, func() {
			if time.Now().After(next) {
				next = time.Now().Add(100 * time.Millisecond)
				w.key(0x27) // VK_RIGHT
				modal = modal && w.modal()
			}
		})
		if !modal {
			t.Error(m.name, "left the move/size loop early")
		}
		if m.name == "move" && !t.Failed() {
			injectKey(32, 1, 0)
			time.Sleep(500 * time.Millisecond)
			if pairs, _ := presentedPairs(500*time.Millisecond, nil); pairs != 0 || !w.modal() {
				t.Errorf("pause during the move: %d pairs, modal=%t", pairs, w.modal())
			}
			injectKey(32, 1, 0)
			time.Sleep(500 * time.Millisecond)
		}
		w.key(0x0D) // VK_RETURN ends the loop
		for end := time.Now().Add(2 * time.Second); w.modal() && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if w.modal() || w.rect() == from {
			t.Errorf("%s: modal=%t from=%v to=%v", m.name, w.modal(), from, w.rect())
		}
		playing("after", nil)
	}
	injectKey(81, 1, 0) // Q
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("quit key ignored after dragging")
	}
}
