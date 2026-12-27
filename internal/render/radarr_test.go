// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"errors"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

func TestInMainLibrary(t *testing.T) {
	row := func(number int, group string, main, marked bool) panelRow {
		return panelRow{number: number, said: titles.Release{Group: group}, care: fileCare{main: main}, marked: marked}
	}
	for want, rows := range map[int][]panelRow{
		-1: {row(1, "A", false, false), row(2, "B", true, true)},
		0:  {row(2, "A", true, false), row(3, "B", true, false), row(1, "C", false, false)},
		1:  {row(1, "A", true, false), row(2, "MERGED", true, false)},
		2:  {row(1, "A", true, true), row(2, "MERGED", true, true), row(3, "C", true, false)},
	} {
		if got := inMainLibrary(rows); got != want {
			t.Errorf("%d, want %d", got, want)
		}
	}
}

func TestConnectForm(t *testing.T) {
	var b browser
	b.openConnect(radarr.Config{})
	if !b.connect.config.On {
		t.Error("off when it is opened for the first time")
	}
	first := b.connect.id
	if _, ok := b.testConnect(radarr.Config{}); !ok {
		t.Error("no test")
	}
	if _, ok := b.testConnect(radarr.Config{}); ok {
		t.Error("two tests at a time")
	}
	b.savedConnect(radarr.Config{}, nil)
	b.openConnect(radarr.Config{Address: "http://x"})
	if b.connect.config.On {
		t.Error("turned on by opening it")
	}
	if b.testedConnect(connectTest{first, "late", nil}); b.connect.said != "" {
		t.Error("took over the answer of a form that was closed")
	}
	if b.savedConnect(radarr.Config{}, errors.New("no")); b.connect.id == 0 || !b.connect.bad {
		t.Errorf("closed although it was not saved: %+v", b.connect)
	}
}
