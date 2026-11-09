// SPDX-License-Identifier: GPL-3.0-or-later

// Throwaway spike code for issue #5. Not product code.
package main

/*
#include "gl.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
)

type dstat struct {
	mean, maxv float64
	pctOver2   float64
	signed     [3]float64
}

func (d dstat) String() string {
	return fmt.Sprintf("mean|d|=%6.3f max=%3.0f >2:%5.1f%% signedRGB=(%+.2f %+.2f %+.2f)", d.mean, d.maxv, d.pctOver2, d.signed[0], d.signed[1], d.signed[2])
}

// diff compares a w×h region of a at (ax,0) with the same-sized region of b at (bx,0).
// The frame-code rows (top quarter) are excluded: they are binary and not
// representative of color handling.
func diff(a *image.RGBA, ax int, b *image.RGBA, bx int, w, h int) dstat {
	var sum, over float64
	var mx float64
	var sg [3]float64
	n := 0
	for y := h / 4; y < h; y++ {
		for x := 0; x < w; x++ {
			pa := a.PixOffset(ax+x, y)
			pb := b.PixOffset(bx+x, y)
			px := false
			for c := 0; c < 3; c++ {
				d := float64(a.Pix[pa+c]) - float64(b.Pix[pb+c])
				sum += math.Abs(d)
				sg[c] += d
				mx = math.Max(mx, math.Abs(d))
				if math.Abs(d) > 2 {
					px = true
				}
			}
			if px {
				over++
			}
			n++
		}
	}
	for c := range sg {
		sg[c] /= float64(n)
	}
	return dstat{mean: sum / float64(3*n), maxv: mx, pctOver2: 100 * over / float64(n), signed: sg}
}

type csp struct{ matrix, levels, prim, gamma, peak string }

func (c csp) String() string {
	return fmt.Sprintf("%s/%s/%s/%s", c.matrix, c.levels, c.prim, c.gamma)
}

func params(c *Core, prefix string) csp {
	g := func(k string) string { return c.Get(prefix + "/" + k) }
	return csp{g("colormatrix"), g("colorlevels"), g("primaries"), g("gamma"), g("sig-peak")}
}

const colorFrame = 30

// reference renders one source alone in a single core (libmpv render API,
// default options = libmpv's no-config defaults) and returns the RGBA frame.
func reference(s Src, opts [][2]string) (*image.RGBA, csp, csp) {
	c, err := NewCore("ref", s.Spec.Width, s.Spec.Height, 1, opts)
	must(err)
	defer c.Close()
	must(load(s.Path, c))
	must(waitLoaded(c))
	p, _ := s.PTSOf(colorFrame)
	t0 := time.Now()
	must(c.Cmd("seek", ff(p), "absolute+exact"))
	settle(t0, quiet, c)
	if c.ids[0] != colorFrame {
		fmt.Printf("  WARN ref %s shows %d\n", s.Name, c.ids[0])
	}
	return c.ReadAll(), params(c, "video-params"), params(c, "video-target-params")
}

func readTarget(t *C.fm_target) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, int(t.w), int(t.h)))
	C.fm_read(t, 0, t.h, (*C.uint8_t)(unsafe.Pointer(&img.Pix[0])))
	return img
}

func savePNG(path string, img image.Image) {
	f, err := os.Create(path)
	must(err)
	defer f.Close()
	must(png.Encode(f, img))
}

// zscale names for mpv's resolved parameters.
var zMatrix = map[string]string{"bt.709": "709", "bt.601": "170m", "bt.2020-ncl": "2020_ncl"}
var zPrim = map[string]string{"bt.709": "709", "bt.601-525": "170m", "bt.601-625": "bt470bg", "bt.2020": "2020"}
var zTrc = map[string]string{"bt.1886": "709", "srgb": "iec61966-2-1", "pq": "smpte2084", "hlg": "arib-std-b67"}
var zRange = map[string]string{"limited": "limited", "full": "full"}

// zscaleChain converts one input from its resolved (declared or mpv-assumed)
// parameters into the common space. common is "sdr709" or "pq2020".
func zscaleChain(in csp, common string) string {
	src := fmt.Sprintf("zscale=matrixin=%s:rangein=%s:primariesin=%s:transferin=%s", zMatrix[in.matrix], zRange[in.levels], zPrim[in.prim], zTrc[in.gamma])
	switch common {
	case "pq2020":
		return src + ":npl=203:matrix=2020_ncl:range=full:primaries=2020:transfer=smpte2084,format=gbrp16le"
	case "sdr709-tonemap":
		if in.gamma == "pq" {
			return src + ":transfer=linear:npl=100,format=gbrpf32le,tonemap=tonemap=hable:desat=0,zscale=matrix=709:range=full:primaries=709:transfer=709,format=gbrp16le"
		}
		fallthrough
	default:
		return src + ":matrix=709:range=full:primaries=709:transfer=709,format=gbrp16le"
	}
}

func runColor(ctx context.Context) {
	vs := testmedia.Variants()
	names := []string{"tags_bt709_full", "tags_matrix_only", "tags_none", "range_full", "tags_bt601", "hdr10"}
	src := map[string]Src{}
	for _, n := range names {
		s, err := gen(ctx, *dir, n, vs[n])
		if errors.Is(err, testmedia.ErrUnsupported) {
			fmt.Println("skip", n, err)
			continue
		}
		must(err)
		src[n] = s
	}
	out := filepath.Join(*dir, "color")
	must(os.MkdirAll(out, 0o755))
	refs := map[string]*image.RGBA{}
	in := map[string]csp{}
	fmt.Println("## References: libmpv render API, single core, defaults (vo_gpu renderer), 640x360 RGBA8 FBO")
	for _, n := range names {
		img, vp, tp := reference(src[n], xopts())
		refs[n], in[n] = img, vp
		savePNG(filepath.Join(out, "ref_"+n+".png"), img)
		fmt.Printf("  %-17s video-params=%-40s target=%s\n", n, vp, tp)
	}
	W, H := 640, 360
	if *only == "cli" {
		goto cli
	}
	{
		pairs := [][2]string{{"tags_bt709_full", "tags_none"}, {"tags_matrix_only", "range_full"}, {"tags_bt601", "tags_none"}, {"hdr10", "tags_none"}, {"tags_none", "hdr10"}}

		fmt.Println("\n## B: two cores, composited by wipe shader at x=0.5; each half vs its own reference")
		for _, pr := range pairs {
			r, err := NewDualRig(src[pr[0]], src[pr[1]], nil)
			must(err)
			r.Seek(src[pr[0]].ContentTime(colorFrame), "framepts")
			var o C.fm_target
			C.fm_target_new(&o, C.int(W), C.int(H), 0)
			C.fm_composite(&r.ca.t, &r.cb.t, &o, 0.5, 0)
			img := readTarget(&o)
			C.fm_target_free(&o)
			fmt.Printf("  %-17s | %-17s  L: %s\n  %37s R: %s\n", pr[0], pr[1], diff(img, 0, refs[pr[0]], 0, W/2, H), "", diff(img, W/2, refs[pr[1]], W/2, W/2, H))
			for _, c := range r.Cores() {
				c.Close()
			}
		}

		type conv struct {
			name string
			mk   func(a, b string) (string, string)
			raw  string // full graph override
		}
		convs := []conv{
			{name: "none (lavfi auto-negotiation)", mk: func(a, b string) (string, string) { return "", "" }},
			{name: "zscale->sdr709 (declared-or-assumed in)", mk: func(a, b string) (string, string) {
				return zscaleChain(in[a], "sdr709"), zscaleChain(in[b], "sdr709")
			}},
			{name: "zscale->sdr709+hable for PQ", mk: func(a, b string) (string, string) {
				return zscaleChain(in[a], "sdr709-tonemap"), zscaleChain(in[b], "sdr709-tonemap")
			}},
			{name: "zscale->pq2020 (npl=203)", mk: func(a, b string) (string, string) {
				return zscaleChain(in[a], "pq2020"), zscaleChain(in[b], "pq2020")
			}},
			{name: "libplacebo filter (C) ->sdr709", raw: "libplacebo"},
		}
		for _, cv := range convs {
			fmt.Printf("\n## A2 single core, lavfi-complex stack, conversion: %s; each half vs its own reference\n", cv.name)
			for _, pr := range pairs {
				a, b := src[pr[0]], src[pr[1]]
				var g string
				if cv.raw == "libplacebo" {
					g = fmt.Sprintf("[vid1]null[a];[vid2]setpts=PTS+%s/TB[b];[a][b]libplacebo=inputs=2:w=%d:h=%d:pos_x='if(eq(in_idx\\,1)\\,%d\\,0)':pos_y=0:pos_w=%d:pos_h=%d:colorspace=bt709:color_primaries=bt709:color_trc=bt709:range=pc:format=gbrp16le:dithering=none[vo]",
						ff(b.Align()-a.Align()), 2*W, H, W, W, H)
				} else {
					ca, cb := cv.mk(pr[0], pr[1])
					g = StackGraph(a, b, ca, cb, "overlay-guard")
				}
				st, err := NewStackRig(a, b, "A2", g, [][2]string{{"hr-seek-demuxer-offset", "3"}})
				if err != nil {
					fmt.Printf("  %-17s | %-17s  FAILED: %v\n", pr[0], pr[1], err)
					continue
				}
				st.Seek(a.ContentTime(colorFrame), "framepts")
				img := st.c.ReadAll()
				ida, idb := st.Shown()
				tag := strings.NewReplacer(" ", "_", "(", "", ")", "", ">", "", "-", "_", "+", "_", "=", "").Replace(cv.name)
				savePNG(filepath.Join(out, fmt.Sprintf("a2_%s_%s_%s.png", tag, pr[0], pr[1])), img)
				fmt.Printf("  %-17s | %-17s  L: %s  (ids %d/%d, out=%s)\n  %37s R: %s\n", pr[0], pr[1], diff(img, 0, refs[pr[0]], 0, W, H), ida, idb, params(st.c, "video-params"), "", diff(img, W, refs[pr[1]], 0, W, H))
				st.c.Close()
			}
		}

	}
cli:
	if *only != "nocli" {
		fmt.Println("\n## Render API reference vs standalone `mpv --no-config` screenshots (needs a window; runs on the Wayland session)")
		for _, n := range names {
			if *only == "cli" && len(xopts()) > 0 && n != "hdr10" {
				continue
			}
			for _, vo := range []string{"gpu-next", "gpu"} {
				shots, err := cliShots(src[n], vo, filepath.Join(out, "cli_"+vo+"_"+n))
				if err != nil {
					fmt.Printf("  %-17s %-8s FAILED: %v\n", n, vo, err)
					continue
				}
				for _, m := range []string{"window", "video-tagged", "video-untagged"} {
					img := shots[m]
					if img == nil {
						fmt.Printf("  %-17s %-8s %-15s missing\n", n, vo, m)
						continue
					}
					if img.Bounds().Dx() != W || img.Bounds().Dy() != H {
						fmt.Printf("  %-17s %-8s %-15s size %v (skipped)\n", n, vo, m, img.Bounds())
						continue
					}
					fmt.Printf("  %-17s %-8s %-15s vs render-API ref: %s\n", n, vo, m, diff(img, 0, refs[n], 0, W, H))
				}
			}
		}
	}
}

// cliShots runs standalone mpv (no config) paused at the color frame and takes
// screenshots through JSON IPC. Arguments are passed as an array.
func cliShots(s Src, vo, prefix string) (map[string]*image.RGBA, error) {
	// Unix socket paths are limited to ~108 bytes; use a short relative path
	// (the spike runs with the scratch dir as working directory).
	sock := "s.sock"
	os.Remove(sock)
	p, _ := s.PTSOf(colorFrame)
	cmd := exec.Command("mpv", "--no-config", "--vo="+vo, "--pause", "--start="+ff(p), "--hr-seek=yes",
		"--geometry=640x360", "--autofit-smaller=640x360", "--no-hidpi-window-scale", "--focus-on=never", "--no-border", "--osd-level=0",
		"--screenshot-format=png", "--screenshot-png-compression=1", "--screenshot-high-bit-depth=no",
		"--input-ipc-server="+sock, "--really-quiet")
	for _, o := range xopts() {
		cmd.Args = append(cmd.Args, "--"+o[0]+"="+o[1])
	}
	cmd.Args = append(cmd.Args, s.Path)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() { cmd.Process.Kill(); cmd.Wait(); os.Remove(sock) }()
	var conn net.Conn
	var err error
	for i := 0; i < 100; i++ {
		if conn, err = net.Dial("unix", sock); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dec := json.NewDecoder(conn)
	send := func(args ...any) error {
		b, _ := json.Marshal(map[string]any{"command": args, "request_id": 1})
		if _, err := conn.Write(append(b, '\n')); err != nil {
			return err
		}
		for {
			var m map[string]any
			if err := dec.Decode(&m); err != nil {
				return err
			}
			if _, ok := m["request_id"]; ok {
				if m["error"] != "success" {
					return fmt.Errorf("%v: %v", args, m["error"])
				}
				return nil
			}
		}
	}
	time.Sleep(1200 * time.Millisecond) // let the window map and the frame render
	res := map[string]*image.RGBA{}
	for _, m := range []struct{ name, mode, tag string }{{"window", "window", "no"}, {"video-tagged", "video", "yes"}, {"video-untagged", "video", "no"}} {
		if err := send("set_property", "screenshot-tag-colorspace", m.tag); err != nil {
			return nil, err
		}
		f := prefix + "_" + m.name + ".png"
		if err := send("screenshot-to-file", f, m.mode); err != nil {
			return nil, err
		}
		fh, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		img, err := png.Decode(fh)
		fh.Close()
		if err != nil {
			return nil, err
		}
		rgba := image.NewRGBA(img.Bounds())
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				rgba.Set(x, y, img.At(x, y))
			}
		}
		res[m.name] = rgba
	}
	send("quit")
	return res, nil
}

func xopts() [][2]string {
	var o [][2]string
	for _, kv := range strings.Split(*xopt, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			o = append(o, [2]string{k, v})
		}
	}
	return o
}
