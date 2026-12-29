// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"math"
	"os"
	"slices"
	"sync"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// The film of the build page: a strip of 70 mm film with the parts of the final file, frame below
// frame. It has the units of the small film frame (film.go): 700 across. All of the picture's frames,
// the holes and the patterns of the sound come again after reelShots frames.

// reelShots is how many pictures of the film it has, and reelFrames how many frames go by while the
// file is built. That is a multiple, so the strip ends as it began.
const (
	reelShots  = 6
	reelFrames = 5 * reelShots
	reelMiddle = 2 // The frame in the middle while nothing runs.

	reelLeft, reelRight = 60, 640 // Between the holes.
	reelGate            = .62     // What is written is above this part of the height.
	reelLeast           = 13      // The height of a subtitle.
)

// filmReel is where the parts are. All places are in units, from the upper edge of a frame.
type filmReel struct {
	picture           int // The parts by their place in the form; -1 for no picture.
	sounds, subtitles []int

	soundWide, pictureX, pictureWide, pictureHigh float32
	barHigh, barGap                               float32
	frame                                         float32 // The height of one frame with all that is below its picture.
}

// layReel is the film for these parts in a strip that is high units high. A part that is left out
// keeps its place.
func layReel(parts []buildPart, high float32) filmReel {
	r := filmReel{picture: -1}
	for i, p := range parts {
		switch {
		case p.id.trackID == noTrack:
			r.picture = i
		case p.id.subtitles:
			r.subtitles = append(r.subtitles, i)
		default:
			r.sounds = append(r.sounds, i)
		}
	}
	n := float32(len(r.sounds))
	r.soundWide, r.pictureX = min(40, 170/max(1, n)), reelLeft
	if n > 0 {
		r.pictureX += n*(r.soundWide+filmGap) + 5
	}
	r.pictureWide = reelRight - r.pictureX
	r.pictureHigh = r.pictureWide * filmPictureHigh / filmPictureWide
	subs := float32(len(r.subtitles))
	if r.barGap = 3; subs > 12 {
		r.barGap = 2
	}
	r.barHigh = max(reelLeast, min(27, (high-r.pictureHigh-30)/max(1, subs)-r.barGap))
	r.frame = r.pictureHigh + subs*(r.barHigh+r.barGap) + 14
	return r
}

const reelTop = 7 // Above a picture.

// bar is where the subtitle i begins in a frame.
func (r filmReel) bar(i int) float32 {
	return reelTop + r.pictureHigh + r.barGap + float32(i)*(r.barHigh+r.barGap)
}

// offset is what of the strip is above the window, high units high, when so much of the file is
// done. It ends where it began, with a frame in the middle.
func (r filmReel) offset(done float64, high float32) float32 {
	return (reelMiddle+.5)*r.frame - high/2 + float32(done-1)*reelFrames*r.frame
}

// at is the part at x, y of the strip, or -1.
func (r filmReel) at(x, y float32) int {
	if n := int((x - reelLeft) / (r.soundWide + filmGap)); x >= reelLeft && n < len(r.sounds) && x < reelLeft+float32(n)*(r.soundWide+filmGap)+r.soundWide {
		return r.sounds[n]
	}
	if x < r.pictureX || x >= reelRight {
		return -1
	}
	y -= float32(math.Floor(float64(y/r.frame))) * r.frame
	if y >= reelTop && y < reelTop+r.pictureHigh {
		return r.picture
	}
	for i, p := range r.subtitles {
		if top := r.bar(i); y >= top && y < top+r.barHigh {
			return p
		}
	}
	return -1
}

func shotOf(frame int) int { return ((frame % reelShots) + reelShots) % reelShots }

// shotTime is where in the film the still for a frame is from.
func shotTime(shot int) float64 { return .08 + .15*float64(shot) }

// A still of the strip is as large as its place there on a UHD display.
const reelStillWide, reelStillHigh = 3 * filmPictureWide, 3 * filmPictureHigh

// stills is those that are there of a strip.
type stills [reelShots]*still

// filled has another still where one is missing.
func (s stills) filled() stills {
	for i := range s {
		for n := 0; s[i] == nil && n < len(s); n++ {
			s[i] = s[n]
		}
	}
	return s
}

// reelStills reads the stills for the strip that is shown, one after another. They are only ever in
// memory, those of the last titles.
type reelStills struct {
	probe func(context.Context, string) (media.Source, error)

	mu    sync.Mutex
	of    string   // The picture's version, "" for none.
	most  int      // How many of them.
	from  []string // The files that have it: the first one that is there is read.
	stop  context.CancelFunc
	ended chan struct{} // The last reading has.
	had   map[string]*stills
	order []string
}

const mostReels = 3

func newReelStills(probe func(context.Context, string) (media.Source, error)) *reelStills {
	ended := make(chan struct{})
	close(ended)
	return &reelStills{probe: probe, stop: func() {}, ended: ended, had: map[string]*stills{}}
}

// want has those of a version read from these files, until there are so many, and nothing else any more. Without a version
// nothing is read, so no file is kept open.
func (r *reelStills) want(of string, most int, from ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.of == of && r.most == most && slices.Equal(r.from, from) {
		return
	}
	r.stop()
	r.of, r.most, r.from, r.stop = of, most, from, func() {}
	if of == "" {
		return
	}
	if r.had[of] == nil {
		r.had[of] = &stills{}
		r.order = append(r.order, of)
		if len(r.order) > mostReels {
			delete(r.had, r.order[0])
			r.order = r.order[1:]
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	before, ended := r.ended, make(chan struct{})
	r.stop, r.ended = stop, ended
	go func() {
		defer close(ended)
		<-before
		r.read(ctx, of, most, from)
	}()
}

func (r *reelStills) read(ctx context.Context, of string, most int, from []string) {
	enough := func() bool {
		n := 0
		for _, s := range r.have(of) {
			if s != nil {
				n++
			}
		}
		return n >= most
	}
	if enough() {
		return
	}
	at := slices.IndexFunc(from, func(p string) bool { _, err := os.Stat(p); return err == nil })
	if at < 0 || ctx.Err() != nil {
		return
	}
	source, err := r.probe(ctx, from[at])
	if err != nil {
		return
	}
	failed := 0
	for _, shot := range [reelShots]int{reelMiddle, 1, 3, 0, 4, 5} { // The one in the middle first.
		if enough() {
			return
		}
		if r.have(of)[shot] != nil {
			continue
		}
		s, err := readStillAt(ctx, from[at], source, shotTime(shot), reelStillWide, reelStillHigh)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if failed++; failed > 1 {
				return
			}
			continue
		}
		r.mu.Lock()
		if h := r.had[of]; h != nil {
			h[shot] = s
		}
		r.mu.Unlock()
	}
}

// have is what is there of a version's by now.
func (r *reelStills) have(of string) stills {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h := r.had[of]; h != nil {
		return *h
	}
	return stills{}
}

// end waits until nothing is read.
func (r *reelStills) end() {
	r.want("", 0)
	r.mu.Lock()
	ended := r.ended
	r.mu.Unlock()
	<-ended
}
