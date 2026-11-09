// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

import (
	"context"
	"math"
	"path/filepath"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// Src is a fixture plus its alignment model. The review timeline is "content
// time": source identity n of a fixture at fps f was generated at n/f seconds,
// so identity/fps is the shared timeline across rates, offsets and cuts.
type Src struct {
	Name string
	Spec testmedia.Spec
	Path string
}

func (s Src) FPS() float64 { return float64(s.Spec.FPSNum) / float64(s.Spec.FPSDen) }

// Frame duration in seconds.
func (s Src) Dur() float64 { return 1 / s.FPS() }

// ContentTime of a source identity (start of its presentation interval).
func (s Src) ContentTime(id int) float64 {
	return float64(id) * float64(s.Spec.FPSDen) / float64(s.Spec.FPSNum)
}

// IDAt is the identity a sample-and-hold player must show at review time T.
func (s Src) IDAt(T float64) int { return int(math.Floor(T*s.FPS() + 1e-6)) }

// PTSOf maps an identity to its container PTS (seconds from file start).
func (s Src) PTSOf(id int) (float64, bool) {
	if id < s.Spec.StartOffset || (id >= s.Spec.CutStart && id < s.Spec.CutEnd) || id >= s.Spec.Frames {
		return 0, false
	}
	n := id - s.Spec.StartOffset
	if id >= s.Spec.CutEnd && s.Spec.CutEnd > s.Spec.CutStart {
		n -= s.Spec.CutEnd - s.Spec.CutStart
	}
	return float64(n) * s.Dur(), true
}

// NaivePTS maps review time to container time continuously (offset subtraction
// only, no snapping to frame starts).
func (s Src) NaivePTS(T float64) float64 {
	p := T - float64(s.Spec.StartOffset)*s.Dur()
	if s.Spec.CutEnd > s.Spec.CutStart && T*s.FPS() >= float64(s.Spec.CutEnd) {
		p -= float64(s.Spec.CutEnd-s.Spec.CutStart) * s.Dur()
	}
	return p
}

// Align is the content time of the source's first frame.
func (s Src) Align() float64 { return float64(s.Spec.StartOffset) * s.Dur() }

func gen(ctx context.Context, dir, name string, s testmedia.Spec) (Src, error) {
	p, err := testmedia.Generate(ctx, s, filepath.Join(dir, "fixtures"))
	return Src{Name: name, Spec: s, Path: p}, err
}

func sd(fpsNum, fpsDen, frames, offset int) testmedia.Spec {
	return testmedia.Spec{Width: 640, Height: 360, FPSNum: fpsNum, FPSDen: fpsDen, Frames: frames, StartOffset: offset}
}

// gap is the distance in seconds between the presentation intervals of the
// two displayed frames (0 if a perfect player could show both at one instant).
func gap(a Src, ida int, b Src, idb int) float64 {
	a0, a1 := a.ContentTime(ida), a.ContentTime(ida+1)
	b0, b1 := b.ContentTime(idb), b.ContentTime(idb+1)
	switch {
	case b0 >= a1:
		return b0 - a1
	case a0 >= b1:
		return -(a0 - b1)
	}
	return 0
}
