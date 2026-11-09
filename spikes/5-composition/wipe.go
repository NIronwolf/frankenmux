// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

import (
	"context"
	"fmt"
	"image"
	"strconv"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

// boundary finds the wipe position from the bottom marker strips: A carries a
// green strip, B a magenta one. It returns the first magenta column, or -1 if
// the strip is not a clean green run followed by a magenta run.
func boundary(img *image.RGBA) int {
	y := img.Rect.Dy() - 5
	b, unknown := -1, 0
	for x := 0; x < img.Rect.Dx(); x++ {
		o := img.PixOffset(x, y)
		r, g, bl := img.Pix[o], img.Pix[o+1], img.Pix[o+2]
		mag := r > 180 && g < 80 && bl > 180
		grn := g > 100 && r < 80 && bl < 80
		switch {
		case mag && b < 0:
			b = x
		case grn && b >= 0:
			return -1
		case !mag && !grn:
			unknown++ // chroma-subsampled transition columns
		}
	}
	if unknown > 4 {
		return -2
	}
	if b < 0 {
		return img.Rect.Dx()
	}
	return b
}

func runWipe(ctx context.Context) {
	for _, sz := range [][3]int{{640, 360, 300}, {1920, 1080, 600}} {
		spec := testmedia.Spec{Width: sz[0], Height: sz[1], FPSNum: 24000, FPSDen: 1001, Frames: sz[2]}
		a, err := gen(ctx, *dir, "wipeA", spec)
		must(err)
		W := sz[0]
		markA := "drawbox=x=0:y=ih-16:w=iw:h=16:color=0x00C000:t=fill"
		mark := "drawbox=x=0:y=ih-16:w=iw:h=16:color=0xFF00FF:t=fill"
		stack := StackGraph(a, a, markA, mark, "overlay-guard")
		wipeGraph := func(x int) string {
			return fmt.Sprintf("@wipe:lavfi=[split[s1][s2];[s1]crop@wa=w=iw/2:h=ih:x=0:y=0[a];[s2]pad=w=iw*3/2:h=ih:x=0:y=0[p];[p]crop@wb=w=iw/3:h=ih:x=iw/3+%d:y=0[b];[a][b]overlay@wo=x=%d:y=0]", x, x)
		}
		c, err := NewCore("W", W, sz[1], 1, [][2]string{{"lavfi-complex", stack}, {"external-files", a.Path}, {"vf", wipeGraph(W / 2)}})
		must(err)
		c.decode = false
		must(load(a.Path, c))
		must(waitLoaded(c))
		t0 := time.Now()
		must(c.Cmd("seek", "5", "absolute+exact"))
		settle(t0, quiet, c)
		fmt.Printf("\n## %dx%d in-graph wipe (vf-command on --vf crop/overlay over a lavfi-complex stack); initial boundary=%d\n", W, sz[1], boundary(c.ReadAll()))

		move := func(x int) {
			must(c.Cmd("vf-command", "wipe", "x", strconv.Itoa(W+x), "crop@wb"))
			must(c.Cmd("vf-command", "wipe", "x", strconv.Itoa(x), "overlay@wo"))
		}
		// Paused: does a command alone change the picture?
		r0 := c.renders
		move(W / 4)
		t1 := time.Now()
		for time.Since(t1) < time.Second {
			pumpAll(c)
			time.Sleep(time.Millisecond)
		}
		fmt.Printf("  paused, vf-command only: new renders in 1s=%d boundary=%d (wanted %d)\n", c.renders-r0, boundary(c.ReadAll()), W/4)
		// Paused: force a re-filter with an exact seek to the current position.
		var lat []int64
		ok := 0
		for i := 0; i < 10; i++ {
			x := W/8 + i*W/16
			x -= x % 2
			tp := c.Get("time-pos")
			t2 := time.Now()
			move(x)
			must(c.Cmd("seek", tp, "absolute+exact"))
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				pumpAll(c)
				if boundary(c.ReadAll()) == x {
					lat = append(lat, time.Since(t2).Nanoseconds())
					ok++
					break
				}
				time.Sleep(500 * time.Microsecond)
			}
			settle(time.Now(), 50*time.Millisecond, c)
		}
		fmt.Printf("  paused, vf-command + exact re-seek: %d/10 applied, latency mean=%.1fms max=%.1fms\n", ok, meanMs(lat), pct(lat, 1))
		// Paused: rebuild via lavfi-complex property (wipe baked into the graph).
		lat = nil
		ok = 0
		must(c.SetProp("vf", ""))
		settle(time.Now(), quiet, c)
		for i := 0; i < 5; i++ {
			x := W/3 + i*W/20
			x -= x % 2
			g := StackGraph(a, a, markA, mark, "overlay-guard")
			g = g[:len(g)-len("[vo]")] + fmt.Sprintf("[st];[st]split[s1][s2];[s1]crop=w=iw/2:h=ih:x=0:y=0[a2];[s2]pad=w=iw*3/2:h=ih:x=0:y=0[p];[p]crop=w=iw/3:h=ih:x=iw/3+%d:y=0[b2];[a2][b2]overlay=x=%d:y=0[vo]", x, x)
			t2 := time.Now()
			if err := c.SetProp("lavfi-complex", g); err != nil {
				fmt.Println("  lavfi-complex set:", err)
				break
			}
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				pumpAll(c)
				if boundary(c.ReadAll()) == x {
					lat = append(lat, time.Since(t2).Nanoseconds())
					ok++
					break
				}
				time.Sleep(500 * time.Microsecond)
			}
			settle(time.Now(), 50*time.Millisecond, c)
		}
		fmt.Printf("  paused, lavfi-complex rebuild: %d/5 applied, latency mean=%.1fms max=%.1fms, time-pos after=%s\n", ok, meanMs(lat), pct(lat, 1), c.Get("time-pos"))
		c.Close()

		// Playing: vf-command latency.
		c, err = NewCore("W", W, sz[1], 1, [][2]string{{"lavfi-complex", stack}, {"external-files", a.Path}, {"vf", wipeGraph(W / 2)}})
		must(err)
		c.decode = false
		must(load(a.Path, c))
		must(waitLoaded(c))
		must(c.SetProp("pause", "no"))
		lat = nil
		ok = 0
		for i := 0; i < 10; i++ {
			x := W/8 + i*W/16
			x -= x % 2
			t2 := time.Now()
			move(x)
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				pumpAll(c)
				if boundary(c.ReadAll()) == x {
					lat = append(lat, time.Since(t2).Nanoseconds())
					ok++
					break
				}
				time.Sleep(500 * time.Microsecond)
			}
		}
		fmt.Printf("  playing, vf-command: %d/10 applied, latency mean=%.1fms max=%.1fms (frame period 41.7ms)\n", ok, meanMs(lat), pct(lat, 1))
		c.Close()
	}
}
