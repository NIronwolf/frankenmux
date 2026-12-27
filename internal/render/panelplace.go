// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
)

// panelPlace is what is remembered of the panel, and of the loupe, between runs (Options.PanelFile): whether the panel
// has a window of its own, and that window's size and place. Width and Height are for 100%
// display scaling, 0 for the usual size. X and Y are as the desktop counts them, and only
// known where it tells (not on Wayland).
type panelPlace struct {
	Out    bool `json:"out"`
	Width  int  `json:"width,omitempty"`
	Height int  `json:"height,omitempty"`
	Placed bool `json:"placed,omitempty"`
	X      int  `json:"x,omitempty"`
	Y      int  `json:"y,omitempty"`

	Side  string    `json:"side,omitempty"`  // Of the film; "" for what the shape of the display is good for.
	Light *int      `json:"light,omitempty"` // lightNow; nil for the usual.
	Loupe loupeLook `json:"loupe,omitzero"`
}

// The size of the panel's window the first time, and the smallest and largest one that is taken from the file.
const (
	panelWindowWide, panelWindowHigh = 420, 800
	panelWindowLeast                 = 200
	panelWindowMost                  = 8000
)

func (p panelPlace) size() (w, h int) {
	ok := func(n int) bool { return n >= panelWindowLeast && n <= panelWindowMost }
	if !ok(p.Width) || !ok(p.Height) {
		return panelWindowWide, panelWindowHigh
	}
	return p.Width, p.Height
}

// workArea is what a display has for windows, in its pixels, and its scaling (1 is 100%).
type workArea struct {
	x, y, w, h int
	scale      float64
}

// The room for the title bar and for each of the other edges of a window, at 100% scaling.
const panelTitleRoom, panelEdgeRoom = 40, 10

// on is the display on which the window can be put back where it was: its upper left part, by
// which it can be moved, is there. It is -1 without one.
func (p panelPlace) on(displays []workArea) int {
	for i, d := range displays {
		if p.Placed && p.X+100 > d.x && p.X+100 < d.x+d.w && p.Y >= d.y && p.Y+100 < d.y+d.h {
			return i
		}
	}
	return -1
}

// fit is where and how large the window opens. Placed is false when the system chooses the
// place, most likely on the first display. A window that is too large for its display is made
// smaller, and one that hangs over the edge is moved so that all of it is there. Without displays, as on Wayland, only the
// size is checked.
func (p panelPlace) fit(displays []workArea) panelPlace {
	p.Width, p.Height = p.size()
	i := p.on(displays)
	p.Placed = i >= 0
	if len(displays) == 0 {
		return p
	}
	d := displays[max(i, 0)]
	if d.w <= 0 || d.h <= 0 {
		return p
	}
	if d.scale <= 0 {
		d.scale = 1
	}
	px := func(n int) int { return int(math.Ceil(float64(n) * d.scale)) }
	edge, title := px(panelEdgeRoom), px(panelTitleRoom)
	w := int(float64(d.w-2*edge) / d.scale)
	h := int(float64(d.h-title-edge) / d.scale)
	shrunk := p.Width > w || p.Height > h
	p.Width, p.Height = max(1, min(p.Width, w)), max(1, min(p.Height, h))
	// One that is just at the edge stays there.
	if shrunk || p.X < d.x || p.X+px(p.Width) > d.x+d.w {
		p.X = max(d.x+edge, min(p.X, d.x+d.w-edge-px(p.Width)))
	}
	if shrunk || p.Y+px(p.Height) > d.y+d.h {
		p.Y = max(d.y+title, min(p.Y, d.y+d.h-edge-px(p.Height)))
	}
	return p
}

// readPanelPlace is what was remembered. Without it, or with a damaged file, the panel is in the
// main window.
func readPanelPlace(path string) (p panelPlace, err error) {
	if path == "" {
		return p, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		return panelPlace{}, err
	}
	return p, nil
}

func (p panelPlace) write(path string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	part := path + ".part"
	return errors.Join(os.WriteFile(part, append(b, '\n'), 0o600), os.Rename(part, path))
}
