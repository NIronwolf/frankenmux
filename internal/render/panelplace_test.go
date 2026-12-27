// SPDX-License-Identifier: GPL-3.0-or-later

package render

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPanelPlaceFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "panel.json")
	if p, err := readPanelPlace(path); err != nil || p != (panelPlace{}) {
		t.Fatalf("without a file: %+v, %v", p, err)
	}
	want := panelPlace{Out: true, Width: 500, Height: 900, Placed: true, X: -1200, Y: 40}
	for range 2 { // The second replaces the first.
		if err := want.write(path); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := readPanelPlace(path); err != nil || p != want {
		t.Fatalf("got %+v, %v", p, err)
	}
	if err := os.WriteFile(path, []byte(`{"out": true, "width"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, err := readPanelPlace(path); err == nil || p != (panelPlace{}) {
		t.Errorf("a damaged file: %+v, %v", p, err)
	}
}

func TestPanelPlace(t *testing.T) {
	for _, c := range []struct {
		p    panelPlace
		w, h int
	}{
		{panelPlace{}, panelWindowWide, panelWindowHigh},
		{panelPlace{Width: 500, Height: 900}, 500, 900},
		{panelPlace{Width: 5, Height: 900}, panelWindowWide, panelWindowHigh},
		{panelPlace{Width: 500, Height: 1 << 30}, panelWindowWide, panelWindowHigh},
	} {
		if w, h := c.p.size(); w != c.w || h != c.h {
			t.Errorf("%+v: %dx%d", c.p, w, h)
		}
	}
	both := []workArea{{0, 0, 2560, 1400, 1}, {-1920, 0, 1920, 1080, 1.5}}
	for _, c := range []struct {
		p    panelPlace
		at   []workArea
		want bool
	}{
		{panelPlace{X: 50, Y: 50}, both, false}, // Its place was not known.
		{panelPlace{Placed: true, X: 50, Y: 50}, both, true},
		{panelPlace{Placed: true, X: -1900, Y: 50}, both, true},
		{panelPlace{Placed: true, X: -1900, Y: 50}, both[:1], false}, // That display is gone.
		{panelPlace{Placed: true, X: 50, Y: 1390}, both, false},
		{panelPlace{Placed: true, X: 50, Y: -30}, both, false},
	} {
		if got := c.p.on(c.at) >= 0; got != c.want {
			t.Errorf("%+v on %v: %t", c.p, c.at, got)
		}
	}
	for _, c := range []struct {
		name    string
		p, want panelPlace
		at      []workArea
	}{
		{"fits", panelPlace{Width: 500, Height: 900, Placed: true, X: 700, Y: 400}, panelPlace{Width: 500, Height: 900, Placed: true, X: 700, Y: 400}, both},
		{"too tall", panelPlace{Width: 500, Height: 2000, Placed: true, X: 700, Y: 600}, panelPlace{Width: 500, Height: 1350, Placed: true, X: 700, Y: 40}, both},
		{"too wide", panelPlace{Width: 3000, Height: 900, Placed: true, X: 700, Y: 300}, panelPlace{Width: 2540, Height: 900, Placed: true, X: 10, Y: 300}, both},
		{"too tall for the scaled one", panelPlace{Width: 500, Height: 900, Placed: true, X: -500, Y: 200}, panelPlace{Width: 500, Height: 670, Placed: true, X: -765, Y: 60}, both},
		{"a little too tall, at the edges", panelPlace{Width: 500, Height: 1369, Placed: true, X: 0, Y: 31}, panelPlace{Width: 500, Height: 1350, Placed: true, X: 10, Y: 40}, both},
		{"just at the edges", panelPlace{Width: 500, Height: 1000, Placed: true, X: 2060, Y: 400}, panelPlace{Width: 500, Height: 1000, Placed: true, X: 2060, Y: 400}, both},
		{"over the right", panelPlace{Width: 500, Height: 900, Placed: true, X: 2300, Y: 100}, panelPlace{Width: 500, Height: 900, Placed: true, X: 2050, Y: 100}, both},
		{"over the bottom", panelPlace{Width: 500, Height: 900, Placed: true, X: 700, Y: 1000}, panelPlace{Width: 500, Height: 900, Placed: true, X: 700, Y: 490}, both},
		{"over the left", panelPlace{Width: 500, Height: 900, Placed: true, X: -50, Y: 100}, panelPlace{Width: 500, Height: 900, Placed: true, X: 10, Y: 100}, both[:1]},
		{"over the right of the scaled one", panelPlace{Width: 500, Height: 600, Placed: true, X: -300, Y: 100}, panelPlace{Width: 500, Height: 600, Placed: true, X: -765, Y: 100}, both},
		{"its display is gone", panelPlace{Width: 500, Height: 1400, Placed: true, X: 5000, Y: 40}, panelPlace{Width: 500, Height: 1350, X: 2050, Y: 40}, both},
		{"Wayland", panelPlace{Width: 500, Height: 2000}, panelPlace{Width: 500, Height: 2000}, nil},
	} {
		if got := c.p.fit(c.at); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
