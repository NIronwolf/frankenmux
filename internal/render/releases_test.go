// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"context"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
)

func TestShortNames(t *testing.T) {
	for _, c := range []struct{ paths, want []string }{
		{[]string{"d/Film.1978.1080p.BluRay-X.mkv", "d/Film.1978.2160p.UHD.mkv", "d/Film.1978.1080i.mkv"}, []string{"1080p.BluRay-X", "2160p.UHD", "1080i"}},
		{[]string{"d/Film (1978) [WEB].mkv", "d/Film (1978) [DVD].mkv"}, []string{"[WEB]", "[DVD]"}},
		{[]string{"one/film.mkv", "two/film.mkv", "two/other.mkv"}, []string{"one/film", "two/film", "other"}},
		{[]string{"d/Film.mkv", "d/Film.2160p.mkv"}, []string{"Film", "Film.2160p"}},
		{[]string{"d/Film.1978.1080p.mkv"}, []string{"Film.1978.1080p"}},
		{[]string{"d/a.mkv", "d/a.mkv"}, []string{"a", "a"}},
		{[]string{"d/Été.x.mkv", "d/Èté.x.mkv"}, []string{"Été.x", "Èté.x"}},
	} {
		if got := shortNames(c.paths); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.paths, got, c.want)
		}
	}
}

func TestReleaseSides(t *testing.T) {
	for _, c := range []struct {
		from, step, skip, n int
		marked              []int
		want                int
	}{
		{1, 1, 0, 3, nil, 2}, {2, 1, 0, 3, nil, 1}, {1, -1, 0, 3, nil, 2}, {2, 1, 3, 4, nil, 0}, {1, 1, 0, 2, nil, 1},
		{1, 1, 0, 5, []int{2, 3}, 4}, {4, 1, 0, 5, []int{1, 2}, 3}, {1, -1, 0, 5, []int{4}, 3},
		{1, 1, 0, 3, []int{1}, 2},       // Just marked: on to the next.
		{1, 1, 0, 3, []int{1, 2}, 1},    // The other one is all that is left: it stays.
		{0, 1, 0, 1, nil, 0},            // Alone.
		{2, 1, 1, 3, []int{0, 1, 2}, 2}, // None is left.
	} {
		rows := make([]panelRow, c.n)
		for i := range rows {
			rows[i].number, rows[i].marked = i+1, slices.Contains(c.marked, i)
		}
		if got := nextRelease(rows, c.from, c.step, c.skip); got != c.want {
			t.Errorf("%+v: got %d", c, got)
		}
	}
	for _, c := range []struct {
		i, side int
		want    [2]int
	}{{2, 0, [2]int{2, 1}}, {2, 1, [2]int{0, 2}}, {1, 0, [2]int{1, 0}}, {0, 1, [2]int{1, 0}}, {0, 0, [2]int{0, 1}}} {
		if got := putRelease([2]int{0, 1}, c.i, c.side); got != c.want {
			t.Errorf("release %d to side %d: got %v, want %v", c.i, c.side, got, c.want)
		}
	}
	// A click carries its side as Shift does, and is not taken for a key.
	key, side := decodeInput(keyPutRelease + 12 | 1<<16)
	if key != keyPutRelease+12 || side != 1 || !isReleaseKey(key) || isUIKey(key) || isSyncKey(key) {
		t.Errorf("a click came back as %d on side %d", key, side)
	}
}

func TestReleaseFacts(t *testing.T) {
	s, err := media.Parse([]byte(`{"streams":[{"index":0,"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"pix_fmt":"yuv420p","avg_frame_rate":"24000/1001"}],"format":{"size":"14100000000","bit_rate":"12340000"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := releaseFacts(s), "1920x1080, H.264, 23.976 fps\nSDR, 12.3 Mb/s total, 14.1 GB"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	s.Video[0].BitRate = media.Fact[int64]{Value: 11e6, Basis: media.BasisDeclared}
	if got := releaseFacts(s); !strings.HasSuffix(got, "SDR, 11.0 Mb/s, 14.1 GB") {
		t.Errorf("with the video's bit rate: %q", got)
	}
	if got := releaseFacts(media.Source{}); got != "No picture found in this file" {
		t.Errorf("no video: %q", got)
	}
}

// What is stored for a pair also holds for the same pair the other way round.
func TestStoredPairSwapped(t *testing.T) {
	ctx, store := context.Background(), &memStore{}
	ab, ba := [2]string{filepath.Join("d", "a"), filepath.Join("d", "b")}, [2]string{filepath.Join("d", "b"), filepath.Join("d", "a")}
	m := timeline.TimeMap{Scale: .5, Segments: []timeline.Segment{{From: 0, Shift: 3}, {From: 10, Shift: 4}}}
	p := &pairSync{store: store, paths: ab}
	if err := p.found(ctx, m); err != nil {
		t.Fatal(err)
	}
	got, ok := loadPair(ctx, store, ba)
	want := timeline.TimeMap{Scale: 2, Segments: []timeline.Segment{{From: 3, Shift: -6}, {From: 9, Shift: -8}}}
	if !ok || !reflect.DeepEqual(got.Map, want) || !got.RateOfB {
		t.Errorf("swapped: %+v, want %+v at the rate of B", got, want)
	}
	if err := p.lock(ctx, m.Shifted(1), true); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadPair(ctx, store, ba); got.Map.Segments[0].Shift != -8 || got.RateOfB {
		t.Errorf("after a lock: %+v", got)
	}
	if err := p.unlock(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadPair(ctx, store, ba); !reflect.DeepEqual(got.Map, want) {
		t.Errorf("after undoing the lock: %+v", got)
	}
	fresh := &pairSync{store: store, paths: [2]string{"c", "d"}}
	if err := fresh.lock(ctx, m, false); err != nil {
		t.Fatal(err)
	}
	if err := fresh.unlock(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := loadPair(ctx, store, [2]string{"d", "c"}); ok {
		t.Error("undoing the first lock left the swapped pair stored")
	}
	// Stored by an older version: in one order only.
	if err := saveOrdered(ctx, store, [2]string{"e", "f"}, pairRecord{Schema: pairSchema, Map: m}); err != nil {
		t.Fatal(err)
	}
	if got, ok := loadPair(ctx, store, [2]string{"f", "e"}); !ok || !reflect.DeepEqual(got.Map, want) {
		t.Errorf("stored in one order: %+v", got)
	}
	// Locked with the sides on screen turned round.
	turned := &pairSync{store: store, paths: ab, turned: true}
	if err := turned.lock(ctx, want, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadPair(ctx, store, ab); !reflect.DeepEqual(got.Map, m) || got.RateOfB {
		t.Errorf("locked turned round: %+v, want %+v", got, m)
	}
}

func TestNumberRows(t *testing.T) {
	rows := []panelRow{
		{name: "low", weight: weight{1e6, 9}}, {name: "unread"}, {name: "high", weight: weight{5e6, 1}},
		{name: "low, larger", weight: weight{1e6, 10}}, {name: "high again", weight: weight{5e6, 1}},
	}
	numberRows(rows)
	if got := inOrder(rows); !slices.Equal(got, []int{2, 4, 3, 0, 1}) || rows[0].name != "low" || rows[0].number != 4 {
		t.Fatalf("order %v, %+v", got, rows)
	}
	// One that is added has the last place.
	rows = append(rows, panelRow{number: 6, weight: weight{rate: 9e6}})
	if got := inOrder(rows); got[5] != 5 {
		t.Fatalf("added: %v", got)
	}
	rows[4].marked = true
	if numberRows(rows[:5]); !slices.Equal(inOrder(rows), []int{2, 4, 3, 0, 1, 5}) {
		t.Fatalf("a mark changed the order: %v", inOrder(rows))
	}
}

// What a card says: the names give source, edition and group, the file all else.
func TestCard(t *testing.T) {
	s, err := media.Parse([]byte(`{"streams":[{"index":0,"codec_type":"video","codec_name":"hevc","width":3840,"height":1600,"pix_fmt":"yuv420p10le","avg_frame_rate":"24/1","color_transfer":"smpte2084","color_primaries":"bt2020","color_space":"bt2020nc"},
		{"index":1,"codec_type":"audio","codec_name":"dts","profile":"DTS-HD MA","channels":6,"channel_layout":"5.1(side)"},{"index":2,"codec_type":"audio","codec_name":"ac3","channels":2,"channel_layout":"stereo"}],
		"format":{"size":"14100000000","bit_rate":"12340000","duration":"6727.6"}}`))
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]panelRow, 4)
	paths := []string{"d/Film (2001) [Remux-2160p]-Grp.mkv", "d/Film (2001) {edition-Extended} [WEBDL-1080p].mkv", "d/Film (2001) a.mkv", "d/Film (2001) b.mkv"}
	nameRows(rows, paths)
	for i := range rows[:3] {
		rows[i].is = measure(s)
	}
	texts := func(r panelRow) (out []string) {
		for _, tag := range r.tags() {
			out = append(out, tag.text)
		}
		return
	}
	hdr := kindNames[s.Video[0].Color.Class.Kind]
	if got, want := texts(rows[0]), []string{"Remux", "3840x1600", hdr, "HEVC", "DTS-HD MA 5.1 +1 more", "Grp"}; hdr == "" || !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := texts(rows[1])[:2]; !slices.Equal(got, []string{"WEB-DL", "Extended"}) {
		t.Errorf("by the name: %q", got)
	}
	if m := rows[0].is; m.time != "1:52:07" || m.rest != "24 fps, 12.3 Mb/s total, 14.1 GB" {
		t.Errorf("got %+v", m)
	}
	// Dolby Atmos in any track counts; what only the name says looks different.
	atmos := func(r panelRow) (kinds []tagKind) {
		for _, tag := range r.tags() {
			if tag.text == "Atmos" {
				kinds = append(kinds, tag.kind)
			}
		}
		return
	}
	films := []panelRow{{is: measure(s)}, {is: measure(s)}}
	nameRows(films, []string{"d/Film (2001) 2160p Atmos.mkv", "d/Atmos (2001) 2160p.mkv"})
	if got := atmos(films[0]); !slices.Equal(got, []tagKind{tagObjectsSaid}) || len(atmos(films[1])) != 0 {
		t.Errorf("by the name: %v, %v", got, atmos(films[1]))
	}
	s.Audio[1].Profile = media.Some("Dolby Digital Plus + Dolby Atmos")
	films[0].is = measure(s)
	if got := atmos(films[0]); !slices.Equal(got, []tagKind{tagObjects}) {
		t.Errorf("in the second track: %v", got)
	}
	named := func() (out []bool) {
		tellApart(rows)
		for _, r := range rows {
			out = append(out, r.named)
		}
		return
	}
	if got := named(); !slices.Equal(got, []bool{false, false, false, true}) {
		t.Errorf("the one that is not read shows its name: %v", got)
	}
	rows[3].is = rows[2].is
	rows[3].is.rest = "a little larger"
	if got := named(); !slices.Equal(got, []bool{false, false, true, true}) {
		t.Errorf("two that look the same show their names: %v", got)
	}
	// The exact running times come one after the other, and need not be what the files state.
	long := pictureLength{Seconds: 70, Pictures: 1680, Rate: 24}
	rows[2].is.lasts(long)
	if got := named(); !slices.Equal(got, []bool{false, false, true, true}) {
		t.Errorf("one of the two is measured: %v", got)
	}
	rows[3].is.lasts(long)
	if got := named(); !slices.Equal(got, []bool{false, false, true, true}) {
		t.Errorf("both are measured: %v", got)
	}
	rows[3].is.lasts(pictureLength{Seconds: 90, Pictures: 2160, Rate: 24})
	if got := named(); !slices.Equal(got, []bool{false, false, false, false}) {
		t.Errorf("another running time: %v", got)
	}
	s.Container.Duration, s.Audio = media.Opt[float64]{}, nil
	if m := measure(s); m.time != "" || m.sound != "No sound" {
		t.Errorf("no running time, no sound: %+v", m)
	}
	if m := measure(media.Source{}); m != (measured{}) {
		t.Errorf("nothing known: %+v", m)
	}
}
