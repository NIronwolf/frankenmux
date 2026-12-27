// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/tool"
)

// Black bars that are part of a file's picture. Info shows them, so that they are not taken for
// the empty part of the window. They are looked for when Info is opened, in ten pictures of the film.

// blackBars is how much of a picture they take at each side, from 0 to 1.
type blackBars struct{ top, bottom, left, right float64 }

const (
	barSamples = 10
	barDark    = 24  // Of 255: a row that is darker on average is black.
	barLeast   = .01 // Of the picture. Less is not worth showing.
	barTime    = 30 * time.Second
)

// barCount counts in how many of the pictures each row and column is black.
type barCount struct {
	lit      int
	row, col []int
}

// add takes in a gray picture. One that is dark as a whole tells nothing.
func (c *barCount) add(gray []byte, wide, high int) {
	if c.row == nil {
		c.row, c.col = make([]int, high), make([]int, wide)
	}
	row, col, all := make([]int, high), make([]int, wide), 0
	for y := range high {
		for x, v := range gray[y*wide : (y+1)*wide] {
			row[y] += int(v)
			col[x] += int(v)
		}
		all += row[y]
	}
	if all < barDark*wide*high {
		return
	}
	c.lit++
	for y := range row {
		if row[y] < barDark*wide {
			c.row[y]++
		}
	}
	for x := range col {
		if col[x] < barDark*high {
			c.col[x]++
		}
	}
}

// bars are the rows and columns at the edges that are black in every picture. Films lie in the
// middle, so the narrower bar counts for both: something dark in the film does not make one wider.
func (c barCount) bars() (b blackBars) {
	if c.lit < 3 {
		return
	}
	side := func(count []int) float64 {
		n := len(count)
		first, last := 0, 0
		for first < n && count[first] == c.lit {
			first++
		}
		for last < n && count[n-1-last] == c.lit {
			last++
		}
		if part := float64(min(first, last)) / float64(max(1, n)); part >= barLeast && part < .5 {
			return part
		}
		return 0
	}
	b.top, b.left = side(c.row), side(c.col)
	b.bottom, b.right = b.top, b.left
	return
}

// findBars looks for them in a file whose picture has this size.
func findBars(ctx context.Context, path string, size [2]int, seconds float64) (blackBars, error) {
	if size[0] <= 0 || size[1] <= 0 || !(seconds > 0) || math.IsInf(seconds, 0) {
		return blackBars{}, fmt.Errorf("its size or length is not known")
	}
	ctx, cancel := context.WithTimeout(ctx, barTime)
	defer cancel()
	// Rows and columns are what counts, so half of the size will do for large pictures.
	wide, high := size[0], size[1]
	for wide > 1920 {
		wide, high = wide/2, high/2
	}
	var count barCount
	gray := make([]byte, wide*high)
	for i := range barSamples {
		cmd := tool.Command(ctx, "ffmpeg", "-v", "error", "-nostdin", "-threads", "2", "-skip_frame", "nokey",
			"-ss", strconv.FormatFloat(seconds*(float64(i)+.5)/barSamples, 'f', 3, 64), "-i", "file:"+path,
			"-map", "0:v:0", "-vf", fmt.Sprintf("scale=%d:%d:flags=area,format=gray", wide, high), "-frames:v", "1", "-f", "rawvideo", "-")
		from, err := cmd.StdoutPipe()
		if err != nil {
			return blackBars{}, err
		}
		if err := cmd.Start(); err != nil {
			return blackBars{}, err
		}
		_, err = io.ReadFull(from, gray)
		io.Copy(io.Discard, from)
		cmd.Wait()
		if ctx.Err() != nil {
			return blackBars{}, ctx.Err()
		}
		if err == nil { // There may be no key picture after the last ones.
			count.add(gray, wide, high)
		}
	}
	return count.bars(), nil
}
