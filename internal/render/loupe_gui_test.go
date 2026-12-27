// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// loupeClip is a film of 16 x 9 cells of 80 x 60 with a color each in a canvas of 1280x720:
// red has the column, green the row and blue is the file's own. The upper
// 40 lines have the time in grey, and lines 231 to 290 are as fine as the file can have it, in red.
// It is w wide; with bars it has the black above and below in the file.
func loupeClip(t *testing.T, name string, w, blue int, bars bool) string {
	return guiFixture(t, name, func(dir string) (string, error) {
		out, s := filepath.Join(dir, name+".mkv"), float64(w)/1280
		h, pad := int(540*s), "null"
		if bars {
			pad = fmt.Sprintf("pad=%d:%d:0:%d", w, int(720*s), int(90*s))
		}
		tags := "colorspace=bt709:color_primaries=bt709:color_trc=bt709"
		if strings.HasSuffix(name, "-hdr") {
			tags = "colorspace=bt2020nc:color_primaries=bt2020:color_trc=smpte2084"
		}
		still := fmt.Sprintf("nullsrc=s=%dx%d:r=24,format=gbrp,trim=end_frame=1,geq=r='if(between(Y,%v,%v),255*mod(X,2),40+12*floor(X/%v))':g='40+20*floor(Y/%v)':b=%d,loop=-1:1,setpts=N/24/TB",
			w, h, 231*s, 291*s-1, 80*s, 60*s, blue)
		clock := fmt.Sprintf("nullsrc=s=16x16:r=24,format=gbrp,geq=r='20*mod(N,12)':g='20*mod(N,12)':b='20*mod(N,12)',scale=%d:%d:flags=neighbor", w, int(40*s))
		b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-filter_complex",
			still+"[a];"+clock+"[b];[a][b]overlay=format=gbrp:shortest=1,"+pad+",scale=out_color_matrix=bt709:out_range=tv,format=yuv444p,setparams=range=tv:"+tags,
			"-t", "120", "-c:v", "libx264", "-preset", "ultrafast", "-qp", "4", "-g", "24", out).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
}

// loupeShape is such a film again as a file of another shape: the video filter vf makes it, and it
// is shown turned by so many degrees.
func loupeShape(t *testing.T, name, from, vf, turn string) string {
	return guiFixture(t, name, func(dir string) (string, error) {
		flat, out := filepath.Join(dir, name+"-flat.mkv"), filepath.Join(dir, name+".mkv")
		b, err := exec.Command("ffmpeg", "-v", "error", "-y", "-i", from, "-vf", vf, "-t", "30", "-c:v", "libx264", "-preset", "ultrafast", "-qp", "4", "-g", "24", flat).CombinedOutput()
		if err == nil {
			b, err = exec.Command("ffmpeg", "-v", "error", "-y", "-display_rotation", turn, "-i", flat, "-c", "copy", out).CombinedOutput()
		}
		if err != nil {
			return "", fmt.Errorf("%w: %s", err, b)
		}
		return out, nil
	})
}

// loupeFrame is a frame of the window and what is in it.
type loupeFrame struct {
	*image.RGBA
	places  map[string]barRect
	bar     barState
	numbers [2]int // Of the versions left and right, by the panel.
	unit    float64
	film    filmPixels
}

func (f loupeFrame) pixels(name string) image.Rectangle {
	r, px := f.places[name], func(v float64) int { return int(math.Round(v * f.unit)) }
	return image.Rect(px(r.x0), px(r.y0), px(r.x1), px(r.y1))
}

// The loupe, with the ordinary main loop and in the pixels of the window: the right version or, with
// Shift, the left one, the same place of files of different size, with and without bars; the
// wheel, the versions' numbers, what takes it away, and playback under it; a smaller file's own
// pixels, also of files that are cropped, rotated or have pixels that are not square. Visible window of a display of 2560x1440 or more, at any scaling, about three minutes.
//
//	FRANKENMUX_GUI_SYNC=smoke go test -tags 'mpvgl imgui' ./internal/render -run TestLoupe -v -count=1
func TestLoupe(t *testing.T) {
	guiSampledEnabled(t)
	full, small, cropped := loupeClip(t, "loupe-full", 1280, 60, true), loupeClip(t, "loupe-small", 640, 130, true), loupeClip(t, "loupe-cropped", 1280, 200, false)
	blues := map[string]int{filepath.Base(full): 60, filepath.Base(small): 130, filepath.Base(cropped): 200}
	places := map[string]barRect{} // On the render owner.
	placeHook = func(name string, at barRect) { places[name] = at }
	loupeNow.Store(&loupeLook{})
	panelTo("right") // Where the list is a column.
	defer panelTo("")
	r := &panelRun{t: t, done: make(chan error, 1)}
	holdInject, statusHook = true, r.status.add
	defer func() {
		holdInject, placeHook, frameHook, ownerTick, statusHook = false, nil, nil, nil, nil
		loupeNow.Store(&loupeLook{})
	}()
	go func() {
		r.done <- Run(Options{Paths: [2]string{full, small}, More: []string{cropped}, Duration: 240})
	}()
	r.until("the picture", func() bool { return r.status.last() != "" && panelIn() })
	scale := float64(layoutNow().k) // Of what is drawn. The picture has 1280x720 pixels all the same.
	px := func(n float64) int { return int(math.Ceil(n * scale)) }

	frames := make(chan loupeFrame, 1)
	frame := func() loupeFrame {
		t.Helper()
		currentRenderer.call(func() {
			clear(places)
			frameHook = func(w, h int, rgba []byte) {
				frameHook = nil
				f := loupeFrame{RGBA: image.NewRGBA(image.Rect(0, 0, w, h)), places: maps.Clone(places), bar: ov.bar, unit: float64(look.unit)}
				for y := range h {
					copy(f.Pix[y*f.Stride:(y+1)*f.Stride], rgba[(h-1-y)*w*4:])
				}
				for i, s := range ov.panel.sides {
					f.numbers[i] = ov.panel.rows[s].number
				}
				frames <- f
			}
			forceRedraw()
		})
		var f loupeFrame
		select {
		case f = <-frames:
		case <-time.After(5 * time.Second):
			t.Fatal("no frame")
		}
		w, h, percent, whole := windowState()
		f.film.w, f.film.h = int(math.Round(12.8*percent)), int(math.Round(7.2*percent))
		if f.film.x, f.film.y = (w-f.film.w)/2, (h-f.film.h+1)/2; !whole {
			room := layoutNow().room
			f.film.x, f.film.y = int(room.x)+(int(room.w)-f.film.w)/2, int(room.y)+(int(room.h)-f.film.h+1)/2
		}
		return f
	}
	rest := func() { time.Sleep(250 * time.Millisecond) }
	key := func(k, mods int) { injectKey(k, 1, mods); injectKey(k, 0, mods); rest() }
	shift := func(down int) { injectKey(340, down, down); rest() }
	near := func(a, b uint8) bool { return max(a, b)-min(a, b) <= 5 }
	within := func(a, b color.RGBA, most uint8) bool {
		return max(a.R, b.R)-min(a.R, b.R) <= most && max(a.G, b.G)-min(a.G, b.G) <= most && max(a.B, b.B)-min(a.B, b.B) <= most
	}
	alike := func(a, b color.RGBA) bool { return within(a, b, 5) }
	// point has the mouse on a pixel of the canvas.
	var canvas [2]int
	point := func(x, y int) {
		f := frame()
		canvas = [2]int{x, y}
		injectMove((float64(f.film.x)+(float64(x)+.5)*float64(f.film.w)/1280)/f.unit, (float64(f.film.y)+(float64(y)+.5)*float64(f.film.h)/720)/f.unit)
		rest()
	}
	// shows checks what is in the loupe against what the file has around the mouse.
	shows := func(what string, side int, file string) loupeFrame {
		t.Helper()
		f := frame()
		name := fmt.Sprint("loupe ", side)
		if _, ok := f.places[name]; !ok || f.places[fmt.Sprint("loupe ", 1-side)] != (barRect{}) {
			t.Fatalf("%s: the loupe is not that of side %d: %v", what, side, f.places)
		}
		in, times := f.pixels(name), loupeNow.Load().fit().Times
		for dx := -40; dx <= 40; dx += 5 {
			for dy := -40; dy <= 40; dy += 5 {
				x, y := canvas[0]+dx, canvas[1]+dy
				px, py := in.Min.X+in.Dx()/2+dx*times, in.Min.Y+in.Dy()/2+dy*times
				if margin := func(v, cell int) int { return min(v%cell, cell-1-v%cell) }; !image.Pt(px, py).In(in.Inset(60)) || margin(x, 80) < 3 || margin(y-90, 60) < 3 || y > 90+225 && y < 90+295 || image.Pt(px, py).In(f.pixels("place 1").Inset(-1)) ||
					image.Pt(px, py).In(f.pixels("loupe value").Inset(-1)) || image.Pt(px, py).In(f.pixels("loupe ticket").Inset(-1)) { // There are the fine lines, and what I shows.
					continue
				}
				want := color.RGBA{uint8(40 + 12*(x/80)), uint8(40 + 20*((y-90)/60)), uint8(blues[filepath.Base(file)]), 255}
				if got := f.RGBAAt(px, py); !alike(got, want) {
					t.Fatalf("%s: the loupe has %v for the picture's %d,%d, want %v", what, got, x, y, want)
				}
			}
		}
		if f.bar.loupe != f.numbers {
			t.Errorf("%s: the loupe has the numbers %v, the panel %v", what, f.bar.loupe, f.numbers)
		}
		ticket := f.pixels("loupe ticket")
		if !ticket.In(in) || ticket.Min.Y < in.Min.Y+in.Dy()/2 || (ticket.Min.X > in.Min.X+in.Dx()/2) != (side == 1) {
			t.Errorf("%s: the number is at %v in %v", what, ticket, in)
		}
		return f
	}
	none := func(what string) loupeFrame {
		t.Helper()
		f := frame()
		if f.places["loupe 0"] != (barRect{}) || f.places["loupe 1"] != (barRect{}) || loupe.shown.Load() {
			t.Fatalf("%s: a loupe", what)
		}
		return f
	}
	// tickets checks the numbers in the corners of the film.
	tickets := func(what string, low bool) {
		t.Helper()
		f := frame()
		for i := range 2 {
			at := f.pixels(fmt.Sprint("ticket ", i))
			film := image.Rect(f.film.x, f.film.y, f.film.x+f.film.w, f.film.y+f.film.h)
			if at.Empty() || !at.In(film) || (at.Min.X > film.Min.X+film.Dx()/2) != (i == 1) || (at.Min.Y > film.Min.Y+film.Dy()/2) != low {
				t.Fatalf("%s: the number of side %d is at %v in %v, want low %t", what, i, at, film, low)
			}
		}
	}
	save := func(name string) {
		if dir := os.Getenv("FRANKENMUX_GUI_SHOTS"); dir != "" {
			out, err := os.Create(filepath.Join(dir, name+".png"))
			if err == nil {
				err = png.Encode(out, frame())
				out.Close()
			}
			if err != nil {
				t.Error(err)
			}
		}
	}

	// blocks checks that the loupe on the right has each pixel of a file half as wide as the canvas as one square
	// of one color, or with scaled that it does not. The mouse is at the fine lines.
	blocks := func(what string, scaled bool) {
		t.Helper()
		f := frame()
		in, wide := f.pixels("loupe 1"), 2*loupeNow.Load().fit().Times
		x0 := in.Min.X + in.Dx()/2 - wide/4 - canvas[0]%2*wide/2 // Where the pixel in the middle begins.
		y0 := in.Min.Y + in.Dy()/2 - wide/4 - canvas[1]%2*wide/2
		wrong := 0
		for i := -12; i <= 12; i++ {
			for x := range wide {
				for y := range wide {
					if got := f.RGBAAt(x0+i*wide+x, y0+y); !near(got.R, uint8(255*((canvas[0]/2+i)&1))) {
						if wrong++; !scaled {
							t.Fatalf("%s: %v at %d,%d of the file's pixel %d", what, got, x, y, canvas[0]/2+i)
						}
					}
				}
			}
		}
		if scaled && wrong == 0 {
			t.Errorf("%s: the pixels are not scaled", what)
		}
	}

	key(32, 0)
	r.until("the pause", func() bool { return !frame().bar.playing })
	point(300, 420)
	time.Sleep(outlineTime + outlineFade) // The outline and the line at the split go.
	before := none("without L")
	key(keyLoupe, 0)
	f := shows("over the other half", 1, small)
	save("loupe")
	changed, room := image.Rectangle{}, layoutNow().room
	cover := []image.Rectangle{f.pixels("loupe 1").Inset(-px(4)), f.pixels("ticket 0").Inset(-1), f.pixels("ticket 1").Inset(-1)}
	for y := range int(room.y + room.h) {
		for x := range int(room.x + room.w) { // The lengths of the files come into the panel meanwhile.
			// Letters can differ by a hair where ImGui has moved them in its texture.
			if !within(f.RGBAAt(x, y), before.RGBAAt(x, y), 2) && !slices.ContainsFunc(cover, func(r image.Rectangle) bool { return image.Pt(x, y).In(r) }) {
				changed = changed.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if !changed.Empty() || f.film != before.film {
		t.Errorf("the loupe at %v changed pixels in %v", cover[0], changed)
	}
	tickets("away from them", false)
	shift(1)
	shows("Shift", 0, full)
	key(keyNextRelease, 1) // The left one changes, and the loupe with it.
	r.until("another version on the left", func() bool { f := frame(); return f.numbers == f.bar.loupe && f.numbers[0] != before.numbers[0] })
	time.Sleep(time.Second)
	shows("Shift+Down", 0, cropped)
	key(keyPrevRelease, 1)
	time.Sleep(time.Second)
	shows("Shift+Up", 0, full)
	shift(0)
	shows("Shift let go", 1, small)

	// The pixels of the smaller file.
	point(301, 351)
	usual := frame()
	blocks("as in the picture", true)
	raw := func(on bool) {
		loupeNow.Store(&loupeLook{Raw: on})
		forceRedraw()
		rest()
		r.until(fmt.Sprint("raw pixels ", on), func() bool { frame(); return loupe.own == on })
	}
	raw(true)
	blocks("raw pixels", false)
	save("loupe-raw")
	f = shows("raw pixels", 1, small)
	for y := range int(room.y + room.h) {
		for x := range int(room.x + room.w) {
			if f.RGBAAt(x, y) != usual.RGBAAt(x, y) && !image.Pt(x, y).In(f.pixels("loupe 1")) {
				t.Fatalf("raw pixels: the picture has %v at %d,%d, not %v", f.RGBAAt(x, y), x, y, usual.RGBAAt(x, y))
			}
		}
	}
	if f.bar.areas != usual.bar.areas || f.film != usual.film {
		t.Errorf("raw pixels: the areas are %v, not %v", f.bar.areas, usual.bar.areas)
	}
	shift(1)
	if shows("raw pixels, Shift", 0, full); loupe.own {
		t.Error("the larger file has a picture of its own")
	}
	shift(0)
	r.until("raw pixels after Shift", func() bool { frame(); return loupe.own })
	shows("raw pixels again", 1, small)
	// timed checks that the two halves and the loupe have the pictures whose times the status says.
	// The mouse is at the clock, and lets the raw picture come if the film is paused.
	when := regexp.MustCompile(`[AB] PTS ([0-9.]+)`)
	timed := func(what string) int {
		t.Helper()
		point(860, 105)
		if !frame().bar.playing {
			r.until(what+": raw pixels", func() bool { frame(); return loupe.own })
		}
		said := when.FindAllStringSubmatch(r.status.last(), -1)
		f := frame()
		in, y := f.pixels("loupe 1"), f.film.y+f.film.h*105/720
		got := [3]color.RGBA{f.RGBAAt(f.film.x+f.film.w*2/5, y), f.RGBAAt(f.film.x+f.film.w*9/10, y), f.RGBAAt(in.Min.X+in.Dx()/2, in.Min.Y+in.Dy()/2)}
		if len(said) != 2 {
			t.Fatalf("%s: the status says %q", what, r.status.last())
		}
		var n [2]int // Without a sync by the picture the keys step the left one alone.
		for i := range n {
			at, _ := strconv.ParseFloat(said[i][1], 64)
			n[i] = int(math.Round(at * 24))
		}
		for i, c := range got {
			if of := n[min(i, 1)]; !near(c.R, uint8(20*(of%12))) {
				t.Fatalf("%s: pictures %v, and on the left, on the right and in the loupe is %v, want grey %d", what, n, got, 20*(of%12))
			}
		}
		return n[0]
	}
	first := timed("before playback")
	key(32, 0) // Playing: the picture as it is in the canvas, and none is lost.
	clocks := map[uint8]bool{}
	var serials [2][2]int
	var front uint64
	count := func(i int) {
		currentRenderer.call(func() { serials[i] = currentRenderer.serial; front = uint64(currentRenderer.panels[1].front_revision) })
	}
	count(0)
	shownBefore := front
	for i := range 60 {
		point(860+2*i, 105)
		f := frame()
		in := f.pixels("loupe 1")
		got, want := f.RGBAAt(in.Min.X+in.Dx()/2, in.Min.Y+in.Dy()/2), f.RGBAAt(f.film.x+f.film.w*2/5, f.film.y+f.film.h*105/720)
		if !alike(got, want) || loupe.own {
			t.Fatalf("raw pixels in playback, %d: %v in the loupe, %v in the picture, its own %t", i, got, want, loupe.own)
		}
		clocks[got.R] = true
	}
	count(1)
	if d := [2]int{serials[1][0] - serials[0][0], serials[1][1] - serials[0][1]}; max(d[0], d[1])-min(d[0], d[1]) > 1 || front-shownBefore < uint64(d[1]-1) {
		t.Errorf("raw pixels in playback: %v pictures rendered, %d shown", d, front-shownBefore)
	}
	if len(clocks) < 8 {
		t.Errorf("raw pixels: %d different pictures in playback", len(clocks))
	}
	point(301, 351)
	blocks("raw pixels in playback", true)
	key(32, 0)
	r.until("a pause", func() bool { return !frame().bar.playing })
	if now := timed("a pause"); now <= first {
		t.Errorf("picture %d after %d", now, first)
	}
	// Steps, jumps and playback at any time around the render of the raw picture, which is about 250 ms after the last one.
	for i := range 40 {
		what := fmt.Sprint("round ", i)
		was := timed(what)
		wait := time.Duration(i%8) * 45 * time.Millisecond
		tap := func(k int) { injectKey(k, 1, 0); injectKey(k, 0, 0); time.Sleep(wait) }
		switch i % 4 {
		case 0:
			tap('.')
			tap('.')
			if now := timed(what + ", two steps"); now != was+2 {
				t.Errorf("%s: picture %d after %d", what, now, was)
			}
		case 1:
			tap(262) // 5 seconds on, and a step in it or after.
			tap(',')
			timed(what + ", a jump and a step")
		case 2:
			tap(32)
			tap(32)
			r.until("a pause", func() bool { return !frame().bar.playing })
			timed(what + ", play and pause")
		case 3:
			tap(263)
			tap(32)
			tap(32)
			r.until("a pause", func() bool { return !frame().bar.playing })
			timed(what + ", back, play and pause")
		}
	}
	key(32, 0)
	key(32, 0)
	r.until("the pause again", func() bool { return !frame().bar.playing })
	time.Sleep(outlineTime + outlineFade)
	point(301, 351)
	r.until("raw pixels after playback", func() bool { frame(); return loupe.own })
	blocks("raw pixels after playback", false)
	raw(false)
	blocks("as in the picture again", true)
	point(300, 420)

	key(keyNextRelease, 0)
	time.Sleep(time.Second)
	shows("Down, without bars", 1, cropped)
	key(keySwapSides, 0)
	time.Sleep(time.Second)
	shows("X", 1, full)
	key(keySwapSides, 0)
	time.Sleep(time.Second)
	point(900, 500)
	shows("over its own half", 1, cropped)

	// The wheel.
	size := func() int { f := frame(); return f.pixels("loupe 1").Dx() }
	was := size()
	injectWheel(2)
	if loupeNow.Load().Times != 5 || size() != was {
		t.Errorf("two steps of the wheel: %+v", loupeNow.Load())
	}
	if f := shows("closer", 1, cropped); f.places["loupe value"] == (barRect{}) {
		t.Error("the magnification is not shown")
	}
	injectKey(341, 1, 2)
	injectWheel(3)
	injectKey(341, 0, 0)
	rest()
	if now := size(); now <= was || loupeNow.Load().Times != 5 {
		t.Errorf("Ctrl and the wheel: %d wide after %d, %+v", now, was, loupeNow.Load())
	}
	time.Sleep(loupeValueTime)
	if f := shows("larger", 1, cropped); f.places["loupe value"] != (barRect{}) {
		t.Error("the magnification stays")
	}

	// Every pixel of the file is there where the picture itself has half of them.
	key(keySizeHalf-keyAltDigit+48, 4)
	time.Sleep(500 * time.Millisecond)
	if _, _, percent, _ := windowState(); percent != 50 {
		t.Fatalf("the picture is at %v%%", percent)
	}
	point(601, 350)
	f = frame()
	in := f.pixels("loupe 1")
	for dx := -20; dx <= 20; dx++ {
		for px := range 5 {
			got := f.RGBAAt(in.Min.X+in.Dx()/2-2+dx*5+px, in.Min.Y+in.Dy()/2)
			if want := uint8(255 * ((canvas[0] + dx) & 1)); !near(got.R, want) {
				t.Fatalf("pixel %d of the file, %d: %v, want red %d", canvas[0]+dx, px, got, want)
			}
		}
	}
	// The middle is the pixel that the picture has there. The fine lines begin in an odd row.
	for y := 318; y <= 324; y += 2 {
		point(901, y)
		f = frame()
		in = f.pixels("loupe 1")
		key(keyLoupe, 0)
		under := none("half the size").RGBAAt(f.film.x+450, f.film.y+y/2)
		key(keyLoupe, 0)
		if got := f.RGBAAt(in.Min.X+in.Dx()/2, in.Min.Y+in.Dy()/2); !alike(got, under) {
			t.Errorf("row %d at half the size: %v in the middle of the loupe, %v in the picture", y, got, under)
		}
	}
	key(keySizeFull-keyAltDigit+48, 4)
	time.Sleep(500 * time.Millisecond)

	// The numbers make room, with two limits.
	loupeNow.Store(&loupeLook{Size: 200})
	point(640, 400)
	tickets("in the middle", false)
	point(px(140), px(120))
	tickets("near one of them", true)
	save("loupe-corner")
	point(px(190), px(120))
	tickets("a little away", true)
	point(640, 400)
	tickets("back in the middle", false)
	point(px(190), px(120))
	tickets("a little away, from there", false)
	point(1280-px(140), 720-px(120))
	tickets("in a lower corner", false)
	loupeNow.Store(&loupeLook{Size: loupeMost})
	point(300, 360)
	tickets("as high as the picture", false)
	loupeNow.Store(&loupeLook{})

	// What takes it away.
	point(900, 500)
	shows("again", 1, cropped)
	f = frame()
	for name, at := range map[string]barRect{"the panel": {x0: float64(layoutNow().panel.x+60) / f.unit, y0: float64(layoutNow().panel.y+90) / f.unit}, "the bar": f.places["position"]} {
		injectMove(at.x0+20, at.y0+5)
		rest()
		none(name)
		tickets(name, false)
	}
	point(900, 500)
	shows("back from there", 1, cropped)
	// The panel goes from under the mouse, which stays: the wheel is the loupe's.
	f = frame()
	injectMove(float64(layoutNow().panel.x+20)/f.unit, float64(layoutNow().panel.y+20)/f.unit)
	rest()
	none("the panel again")
	key(keyPanel, 0)
	r.until("the loupe where the panel was", func() bool { return loupe.shown.Load() })
	injectWheel(1)
	if got := loupeNow.Load().Times; got != loupeTimes+1 {
		t.Errorf("the wheel where the panel was: %dx", got)
	}
	loupeNow.Store(&loupeLook{})
	key(keyPanel, 0)
	point(900, 500)
	key(keyInfo, 0)
	if f := shows("I", 1, cropped); f.places["ticket 0"] != (barRect{}) || f.places["info 1"] == (barRect{}) {
		t.Error("the numbers are there with I")
	}
	key(keyInfo, 0)
	key(keyTab, 0)
	time.Sleep(500 * time.Millisecond)
	f = frame()
	if f.places["loupe 0"] == (barRect{}) || f.places["ticket 1"] != (barRect{}) {
		t.Error("the sound panel, with the left picture alone, has no loupe of that")
	}
	key(keyTab, 1)
	time.Sleep(500 * time.Millisecond)
	key(keyManualSync, 0)
	r.until("sync by hand", func() bool { return frame().bar.manual })
	none("sync by hand")
	moved := frame().bar.moved
	key(keyLoupe, 0)
	r.until("a step of the right picture", func() bool { return frame().bar.moved != moved })
	none("L in sync by hand")
	key(keyEscape, 0)
	r.until("the end of sync by hand", func() bool { return !frame().bar.manual })
	time.Sleep(500 * time.Millisecond)
	shows("after sync by hand", 1, cropped)

	// At one pixel for one, over its own half and the picture at 100%, it cannot be seen but
	// for its edge: the colors are the same, for HDR too.
	same := func(what string) {
		t.Helper()
		key(keyLoupe, 0)
		time.Sleep(time.Second)
		under := none(what)
		key(keyLoupe, 0)
		loupeNow.Store(&loupeLook{Times: 1})
		rest()
		f := frame()
		in, ticket := f.pixels("loupe 1").Inset(px(8)), f.pixels("loupe ticket").Inset(-1)
		in.Min.X = max(in.Min.X, f.film.x+f.film.w/2+px(2)) // A large one reaches over the split.
		colors := map[color.RGBA]bool{}
		for y := in.Min.Y; y < in.Max.Y; y++ {
			for x := in.Min.X; x < in.Max.X; x++ {
				got, want := f.RGBAAt(x, y), under.RGBAAt(x, y)
				if !within(got, want, 1) && !image.Pt(x, y).In(ticket) { // Some GPUs round one level lower at the seams of the shape.
					t.Fatalf("%s: %v in the loupe at %d,%d, %v in the picture", what, got, x, y, want)
				}
				colors[got] = true
			}
		}
		if float64(in.Dx()) < 280*scale || len(colors) < 15 {
			t.Errorf("%s: only %d colors in %v", what, len(colors), in)
		}
		loupeNow.Store(&loupeLook{})
	}
	same("the colors in SDR")
	right := frame().numbers[1]
	f = frame()
	injectDrop((float64(f.film.x)+.75*float64(f.film.w))/f.unit, (float64(f.film.y)+.5*float64(f.film.h))/f.unit, loupeClip(t, "loupe-hdr", 1280, 200, false))
	r.until("the HDR file on the right", func() bool { return frame().numbers[1] == 4 })
	time.Sleep(time.Second)
	same("the colors in HDR")
	key(keyPrevRelease, 0)
	time.Sleep(time.Second)
	for frame().bar.loupe[1] != right {
		key(keyPrevRelease, 0)
		time.Sleep(time.Second)
	}
	shows("the version from before", 1, cropped)

	// Playback: both halves have the same time, and pictures come as evenly as without it.
	key(32, 0)
	times := map[uint8]bool{}
	for i := range 60 {
		point(500+5*i, 500)
		f := frame()
		y := f.film.y + f.film.h*105/720
		l, rr := f.RGBAAt(f.film.x+f.film.w*2/5, y), f.RGBAAt(f.film.x+f.film.w*3/5, y)
		if !alike(l, rr) {
			t.Fatalf("frame %d: the left half is at %v, the right one at %v", i, l, rr)
		}
		times[l.R] = true
	}
	if len(times) < 8 {
		t.Errorf("%d different pictures in playback", len(times))
	}
	shows("in playback", 1, cropped)
	var at []time.Time // The new pictures, on the render owner.
	last := currentRenderer.panels[0].front_revision
	currentRenderer.call(func() {
		ownerTick = func() {
			if now := currentRenderer.panels[0].front_revision; now != last {
				last, at = now, append(at, time.Now())
			}
		}
	})
	late := [2]int{}
	for round := range 4 {
		on := 1 - round%2
		if (frame().bar.loupe != [2]int{}) != (on == 1) {
			key(keyLoupe, 0)
		}
		currentRenderer.call(func() { at = nil })
		f := frame()
		for i := range 500 { // The mouse moves all the time.
			injectMove((float64(f.film.x)+float64(f.film.w)*(.3+.0008*float64(i)))/f.unit, (float64(f.film.y+f.film.h/2))/f.unit)
			time.Sleep(8 * time.Millisecond)
		}
		var gaps []float64
		currentRenderer.call(func() {
			for i := 1; i < len(at); i++ {
				gaps = append(gaps, at[i].Sub(at[i-1]).Seconds()*1000)
			}
		})
		for _, g := range gaps {
			if g > 1.5*1000/24 {
				late[on]++
			}
		}
		slices.Sort(gaps)
		t.Logf("loupe %t: %d pictures, gaps ms p50=%.1f p99=%.1f max=%.1f", on == 1, len(gaps)+1, gaps[len(gaps)/2], gaps[len(gaps)*99/100], gaps[len(gaps)-1])
	}
	if late[1] > late[0]+5 {
		t.Errorf("%d pictures were late with the loupe, %d without", late[1], late[0])
	}
	// Files of other shapes, with their own pixels. The columns of one whose pixels are not square are scaled.
	key(32, 0)
	r.until("the last pause", func() bool { return !frame().bar.playing })
	key(keyLoupe, 0)
	for _, c := range []struct {
		name, vf, turn string
		even           bool
	}{
		{"loupe-small-cropped", "crop=640:270", "0", true},
		{"loupe-small-turned", "transpose=clock", "90", true},
		{"loupe-small-wide", "scale=320:360,setsar=2", "0", false},
	} {
		file := loupeShape(t, c.name, small, c.vf, c.turn)
		blues[filepath.Base(file)] = 130
		f := frame()
		was := f.numbers[1]
		injectDrop((float64(f.film.x)+.75*float64(f.film.w))/f.unit, (float64(f.film.y)+.5*float64(f.film.h))/f.unit, file)
		r.until(c.name, func() bool { return frame().numbers[1] != was })
		time.Sleep(time.Second)
		loupeNow.Store(&loupeLook{Raw: true})
		point(301, 351)
		r.until(c.name+": raw pixels", func() bool { frame(); return loupe.own })
		shows(c.name, 1, file)
		if c.even {
			blocks(c.name, false)
		}
		save(c.name)
	}
	// The black above the picture ends in the same row in both, where mpv rounds its place otherwise in the size of the file.
	number := frame().numbers[1]
	f = frame()
	injectDrop((float64(f.film.x)+.75*float64(f.film.w))/f.unit, (float64(f.film.y)+.5*float64(f.film.h))/f.unit, loupeShape(t, "loupe-odd", small, "crop=640:270,scale=480:202:flags=neighbor,setsar=1", "0"))
	r.until("a film with bars of its own", func() bool { return frame().numbers[1] != number })
	time.Sleep(time.Second)
	loupeNow.Store(&loupeLook{Raw: true, Times: 16})
	point(300, 91)
	for _, own := range []bool{true, false} {
		loupeNow.Store(&loupeLook{Raw: own, Times: 16})
		r.until(fmt.Sprint("the edge of it, raw ", own), func() bool { frame(); return loupe.own == own })
		f := frame()
		in := f.pixels("loupe 1")
		x, y := in.Min.X+in.Dx()/2, in.Min.Y+in.Dy()/2-8 // Where row 91 begins.
		if up, down := f.RGBAAt(x, y-1), f.RGBAAt(x, y); max(up.R, up.G, up.B) > 8 || max(down.R, down.G, down.B) < 60 {
			t.Errorf("raw %t: the edge of the picture has %v above and %v below", own, up, down)
		}
	}
	loupeNow.Store(&loupeLook{})
	key(keyLoupe, 0)
	if f := none("L again"); f.places["ticket 0"] != (barRect{}) || f.places["ticket 1"] != (barRect{}) {
		t.Error("the numbers stay without the loupe")
	}
	injectKey(keyQuit, 1, 0)
	if e := <-r.done; e != nil {
		t.Fatal(e)
	}
}
