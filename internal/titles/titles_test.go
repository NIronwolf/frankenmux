// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

func add(t *testing.T, l *Library, paths ...string) {
	t.Helper()
	for _, p := range paths {
		p, err := CheckFolder(p)
		if err == nil {
			err = l.Put("", Folder{Path: p, Kind: Movies})
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestIdentify(t *testing.T) {
	root := filepath.FromSlash("/films")
	for _, c := range []struct{ path, id, title, key string }{
		{"The Glass Harbor (1998)/The Glass Harbor (1998) {imdb-tt0123456} [Bluray-1080p][x264]-GRP.mkv", "tt0123456", "The Glass Harbor", "glassharbor|1998"},
		{"Glass Harbor, The (1998)/tgh.1080p.mkv", "", "Glass Harbor, The", "glassharbor|1998"},
		{"The.Glass.Harbor.1998.1080p.BluRay.x264-GRP.mkv", "", "The Glass Harbor", "glassharbor|1998"},
		{"2049.Winters.2017.1080p.mkv", "", "2049 Winters", "2049winters|2017"},
		{"2012.2009.720p.mkv", "", "2012", "2012|2009"},
		{"1920x1080 Test (2001).mkv", "", "1920x1080 Test", "1920x1080test|2001"},
		{"Salt & Iron (2003) [tt7654321]/a.mkv", "tt7654321", "Salt & Iron", "saltandiron|2003"},
		{"No Year Here 720p.mkv", "", "No Year Here", "noyearhere|0"},
		{"...And Then (2001).mkv", "", "...And Then", "andthen|2001"},
	} {
		n := identify(Movies, root, filepath.Join(root, filepath.FromSlash(c.path)))
		if n.id != c.id || n.title != c.title || n.key != c.key {
			t.Errorf("%s: %+v, want %q %q %q", c.path, n, c.id, c.title, c.key)
		}
	}
	a := identify(Generic, root, filepath.Join(root, "x", "[Grp] Harbor Live - 01 [1080p].mkv"))
	b := identify(Generic, root, filepath.Join(root, "Grp_Harbor_Live-01.720p.x264.mp4"))
	for _, n := range []string{"big_buck_bunny_crf18.mkv", "big_buck_bunny_crf23.mkv", "Big Buck Bunny 4000k.mp4", "big-buck-bunny.crf.28.mkv", "Big Buck Bunny.mov", "big_buck_bunny_1920x1080_10bit.mkv"} {
		for _, k := range []Kind{Generic, Movies} {
			if n := identify(k, root, filepath.Join(root, n)); !strings.HasPrefix(strings.TrimPrefix(n.key, "name:"), "bigbuckbunny") || strings.ContainsAny(n.title, "0123456789_") {
				t.Errorf("an encode: %+v", n)
			}
		}
	}
	if a.key != b.key || a.key == identify(Generic, root, filepath.Join(root, "Grp Harbor Live 02.mkv")).key {
		t.Errorf("by name: %+v, %+v", a, b)
	}
}

func TestLargestFirst(t *testing.T) {
	of := func(path string, size, video, whole int64) File {
		return File{Path: path, Size: size, Facts: &Facts{VideoRate: video, Rate: whole}}
	}
	files := []File{of("a", 9, 1e6, 8e6), of("b", 1, 5e6, 6e6), of("c", 2, 0, 3e6), of("d", 3, 0, 3e6), {Path: "e", Size: 99, failed: true}}
	order := func() (s string) {
		largestFirst(files)
		for _, f := range files {
			s += f.Path
		}
		return
	}
	if got := order(); got != "bdcae" {
		t.Errorf("by bit rate: %s", got)
	}
	files[4].failed = false // Still to be read.
	if got := order(); got != "eadcb" {
		t.Errorf("by size: %s", got)
	}
}

func TestEasy(t *testing.T) {
	eng, fre := Track{Sound: true, Language: "eng", Channels: 6}, Track{Language: "fre"}
	big := &Facts{Width: 1920, Height: 1080, VideoRate: 9e6, Tracks: []Track{eng, fre}}
	small := func(change func(*Facts)) *Facts {
		f := &Facts{Width: 1280, Height: 720, VideoRate: 3e6, Tracks: []Track{eng}}
		change(f)
		return f
	}
	for what, c := range map[string]struct {
		f    *Facts
		less bool
	}{
		"lower in all":          {small(func(*Facts) {}), true},
		"the same resolution":   {small(func(f *Facts) { f.Width, f.Height = 1920, 800 }), false},
		"a higher bit rate":     {small(func(f *Facts) { f.VideoRate = 10e6 }), false},
		"no bit rate":           {small(func(f *Facts) { f.VideoRate = 0 }), false},
		"another language":      {small(func(f *Facts) { f.Tracks = append(f.Tracks, Track{Language: "ger"}) }), false},
		"a commentary":          {small(func(f *Facts) { f.Tracks = []Track{{Sound: true, Language: "eng", Type: "commentary"}} }), false},
		"more channels":         {small(func(f *Facts) { f.Tracks = []Track{{Sound: true, Language: "eng", Channels: 8}} }), false},
		"an unknown language":   {small(func(f *Facts) { f.Tracks = []Track{{Sound: true}} }), false},
		"a file not read (yet)": {nil, false},
	} {
		if got := c.f.less(big); got != c.less {
			t.Errorf("%s: %t", what, got)
		}
	}
	files := []File{{Size: 9, Facts: big}, {Size: 5, Facts: small(func(*Facts) {})}}
	if s, note := easy(files); !strings.HasPrefix(s, "Version 2 is lower") || note != "2 is lower than 1" {
		t.Errorf("%q, %q", s, note)
	}
	files = append(files, File{Size: 5, Look: "x"}, File{Size: 5, Look: "x"})
	if s, note := easy(files); s != "Versions 3 and 4 look the same" || note != "3 and 4 look the same" {
		t.Errorf("%q, %q", s, note)
	}
	files[3].Look = "y"
	if s, _ := easy(files[2:]); s != "" {
		t.Errorf("%q", s)
	}
}

func TestPick(t *testing.T) {
	titles := []Title{
		{Key: "a", match: "amber road 1999", Versions: make([]File, 2), Size: 5},
		{Key: "b", match: "blue road 2001", Versions: make([]File, 4), Size: 3, Easy: "yes", Note: "yes", Seen: true},
		{Key: "c", match: "cold river 2001", Versions: make([]File, 3), Size: 9, Done: true},
	}
	keys := func(search string, how Listing, keep ...string) (out string) {
		k := map[string]bool{}
		for _, key := range keep {
			k[key] = true
		}
		for _, f := range Pick(titles, search, how, k) {
			out += f.Key
		}
		return
	}
	for i, c := range []struct{ got, want string }{
		{keys("", Listing{}), "bac"},
		{keys("", Listing{By: ByTitle}), "abc"},
		{keys("", Listing{By: ByTitle, Down: true}), "cba"},
		{keys("", Listing{By: ByVersions}), "acb"},
		{keys("", Listing{By: ByVersions, Down: true}), "bca"},
		{keys("", Listing{By: BySize}), "bac"},
		{keys("", Listing{By: BySize, Down: true}), "cab"},
		{keys("", Listing{By: ByStatus}), "abc"},
		{keys("", Listing{By: ByStatus, Down: true}), "cba"},
		{keys("", Listing{By: ByEasy}), "bac"},
		{keys("", Listing{By: ByEasy, Down: true}), "bac"},
		{keys("", Listing{Show: NotSeen}), "a"},
		{keys("", Listing{Show: NotSeen}, "b"), "ba"},
		{keys("", Listing{Show: Done}), "c"},
		{keys("ROAD 20", Listing{}), "b"},
		{keys("nothing here", Listing{}), ""},
		{keys("river 2001", Listing{By: ByVersions}), "c"},
	} {
		if c.got != c.want {
			t.Errorf("%d: got %q, want %q", i, c.got, c.want)
		}
	}
	if n := Counts(titles); n != [Shows]int{3, 1, 1} {
		t.Errorf("counted %v", n)
	}
}

// What was read by the version before is kept, but for the facts, which have more in them now.
func TestCacheOfTheLastForm(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	for form, want := range map[int]bool{1: false, 2: true, cacheForm: true} {
		l := Open(Options{Config: dir, Data: dir, Cache: filepath.Join(dir, "cache")})
		if err := l.Put("", Folder{Path: root, Kind: Movies}); err != nil {
			t.Fatal(err)
		}
		l.save(l.cachePath(), cached{Form: form, Folders: map[string][]File{root: {
			{Path: filepath.Join(root, "Harbor (1999) 1.mkv"), Size: 2, Facts: &Facts{Width: 9}, Look: "a"}, {Path: filepath.Join(root, "Harbor (1999) 2.mkv"), Size: 1},
		}}})
		l.unsaved = false
		l.Close()
		l = Open(Options{Config: dir, Data: dir, Cache: filepath.Join(dir, "cache")})
		v := l.View()
		if (len(v.Titles) == 1) != want {
			t.Fatalf("form %d: %+v", form, v.Titles)
		}
		if want && (v.Titles[0].Versions[0].Look != "a" || (v.Titles[0].Versions[0].Facts != nil) != (form == cacheForm)) {
			t.Errorf("form %d: %+v", form, v.Titles[0].Versions[0])
		}
		l.Remove(root)
		l.Close()
	}
}

func TestListing(t *testing.T) {
	dir := t.TempDir()
	l := Open(Options{Config: dir, Data: dir, Cache: filepath.Join(dir, "cache")})
	defer l.Close()
	want := Listing{By: BySize, Down: true, Show: Done, Group: "g1", Last: "g1", Folded: []string{"movies"}, Explained: true}
	l.KeepListed(want)
	if got := l.Listed(); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	// That of the version before had numbers for the sorting.
	if err := os.WriteFile(l.listedPath(), []byte(`{"sort":2,"show":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := l.Listed(); !reflect.DeepEqual(got, Listing{Show: NotSeen}) {
		t.Errorf("%+v", got)
	}
}

// reader is a stand-in for ffprobe that notes what it was asked for.
type reader struct {
	mu     sync.Mutex
	probed []string
	looked []string
}

func (r *reader) take() (probed, looked []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	probed, looked, r.probed, r.looked = r.probed, r.looked, nil, nil
	slices.Sort(probed)
	slices.Sort(looked)
	return
}

func (r *reader) options(dir string) Options {
	return Options{
		Config: filepath.Join(dir, "config"), Data: filepath.Join(dir, "data"), Cache: filepath.Join(dir, "cache"),
		Probe: func(_ context.Context, p string) (media.Source, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.probed = append(r.probed, filepath.Base(p))
			if strings.Contains(p, "broken") {
				return media.Source{}, errors.New("no title")
			}
			return media.Source{}, nil
		},
		Look: func(ctx context.Context, p string) (string, error) {
			r.mu.Lock()
			r.looked = append(r.looked, filepath.Base(p))
			r.mu.Unlock()
			s, _, err := cache.ComputeFingerprint(ctx, p, cache.AlgoPartial)
			return s, err
		},
	}
}

func put(t testing.TB, root, name, content string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func settled(t testing.TB, l *Library) *View {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		l.build()
		v := l.View()
		if v.Reading == 0 && !slices.ContainsFunc(v.Folders, func(f FolderState) bool { return f.Looking }) {
			return v
		}
	}
	t.Fatalf("still busy: %+v", l.View())
	return nil
}

func TestLibrary(t *testing.T) {
	state, a, b, c := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	first := put(t, a, "Amber Road (1999)/Amber Road (1999) {imdb-tt0000011} 1080p.mkv", "large one")
	put(t, a, "Amber Road (1999)/Deleted Scenes/one.mkv", "x")
	put(t, a, "Amber Road (1999)/Amber Road (1999) {imdb-tt0000011} 1080p-trailer.mkv", "x")
	put(t, a, "Amber Road (1999)/Amber Road (1999) {imdb-tt0000011}.srt", "x")
	put(t, a, "Single (2000)/Single (2000).mkv", "x")
	second := put(t, b, "Amber.Road.1999.720p.mkv", "small") // Has no ID.
	put(t, b, "Cold River (2001).broken.mkv", "same")
	put(t, b, "Cold River (2001) copy.mkv", "same")
	// The same title and year with two IDs: two titles.
	put(t, b, "Twins (2005) tt0000021.mkv", "1")
	put(t, b, "Twins (2005) tt0000022.mkv", "2")
	put(t, c, "big_buck_bunny_crf18.mkv", "1")
	put(t, c, "sub/Big Buck Bunny 4000k.mp4", "22")

	var r reader
	l := Open(r.options(state))
	l.Start()
	add(t, l, b, a, state)
	if _, err := CheckFolder(second); err == nil {
		t.Error("a file was taken for a folder")
	}
	if l.Put("", Folder{Path: a, Kind: Movies}) == nil || l.Put(b, Folder{Path: a, Kind: Movies}) == nil {
		t.Error("a folder was taken twice")
	}
	for _, e := range []struct {
		was string
		to  Folder
	}{{a, Folder{a, Movies, true, ""}}, {state, Folder{c, Movies, false, ""}}, {c, Folder{c, Generic, false, ""}}, {b, Folder{b, Movies, true, ""}}} {
		if err := l.Put(e.was, e.to); err != nil {
			t.Fatal(err)
		}
	}
	if f := l.View().Folders; len(f) != 3 || !f[0].Main || f[1].Main || f[2].Folder != (Folder{c, Generic, false, "generic"}) {
		t.Errorf("the folders: %+v", f)
	}
	v := settled(t, l)
	describe := func(v *View) string {
		var out []string
		for _, f := range v.Titles {
			out = append(out, fmt.Sprintf("%s %d x%d %s", f.Name, f.Year, len(f.Versions), f.Easy))
		}
		return strings.Join(out, "; ")
	}
	want := "Amber Road 1999 x2 ; Big Buck Bunny 0 x2 ; Cold River 2001 x2 Versions 1 and 2 look the same"
	if got := describe(v); got != want || v.Total != 6 || len(v.Folders) != 3 || v.Titles[0].Key != "tt0000011" {
		t.Errorf("got %q, %+v", got, v)
	}
	if v.Titles[0].Versions[0].Path != first {
		t.Error("the largest version is not the first")
	}
	probed, looked := r.take()
	if len(probed) != 6 || slices.Contains(probed, "Single (2000).mkv") || !slices.Equal(looked, []string{"Cold River (2001) copy.mkv", "Cold River (2001).broken.mkv"}) {
		t.Errorf("read %q, looked at %q", probed, looked)
	}
	l.Seen("tt0000011")
	l.ToggleDone("tt0000011")
	if f := l.View().Titles[0]; !f.Seen || !f.Done {
		t.Errorf("not marked: %+v", f)
	}
	l.Close()

	// The second start shows it all before it looks, and reads only what has changed.
	if err := os.WriteFile(second, []byte("another one"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := put(t, c, "New 720p.mkv", "1")
	put(t, c, "New 1080p.mkv", "333")
	l = Open(r.options(state))
	if v = l.View(); describe(v) != want {
		t.Errorf("at once: %q", describe(v))
	}
	if f := v.Titles[0]; !f.Seen || !f.Done || !v.Folders[0].Main || v.Folders[2].Kind != Generic {
		t.Errorf("not kept: %+v, %+v", f, v.Folders)
	}
	l.Pause(true)
	l.Start()
	time.Sleep(100 * time.Millisecond)
	if probed, _ := r.take(); len(probed) != 0 || len(l.View().Titles) != 3 {
		t.Errorf("read while paused: %q", probed)
	}
	l.Pause(false)
	if v = settled(t, l); len(v.Titles) != 4 {
		t.Errorf("after the change: %q", describe(v))
	}
	probed, _ = r.take()
	probed = slices.DeleteFunc(probed, func(s string) bool { return strings.Contains(s, "broken") }) // Tried again.
	if !slices.Equal(probed, []string{"Amber.Road.1999.720p.mkv", "New 1080p.mkv", "New 720p.mkv"}) {
		t.Errorf("read again: %q", probed)
	}
	l.Remove(b)
	if v = l.View(); len(v.Titles) != 2 || len(v.Folders) != 2 {
		t.Errorf("without a folder: %q", describe(v))
	}
	l.Close()

	// A file that is gone goes; a folder that cannot be reached keeps what was in it.
	os.Remove(gone)
	if err := os.Rename(a, a+"-away"); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(a + "-away")
	l = Open(r.options(state))
	l.Start()
	v = settled(t, l)
	if len(v.Titles) != 1 || !v.Folders[0].Problem || v.Folders[0].Files != 2 || v.Folders[1].Files != 3 {
		t.Errorf("after files went: %q, %+v", describe(v), v.Folders)
	}
	l.Close()
}

// A title that is done comes back when it gets another version, not when it loses one.
func TestDoneUntilNew(t *testing.T) {
	m := mark{Done: true, Of: 2}
	if !m.done(2) || !m.done(1) || m.done(3) || (mark{Of: 2}).done(2) {
		t.Error("done with 1, 2 and 3 versions:", m.done(1), m.done(2), m.done(3))
	}
}

// Real files through ffprobe and the cache: a small version that has nothing of its own,
// and one with a track that the large one lacks.
func TestGeneratedMedia(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	root, state := t.TempDir(), t.TempDir()
	make := func(name, size, rate string, languages ...string) {
		p := filepath.Join(root, name)
		args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=s=" + size + ":r=24:d=2", "-f", "lavfi", "-i", "sine=d=2", "-map", "0:v"}
		for i, l := range languages {
			args = append(args, "-map", "1:a", fmt.Sprintf("-metadata:s:a:%d", i), "language="+l)
		}
		args = append(args, "-c:v", "mpeg4", "-b:v", rate, "-c:a", "aac", p)
		if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	make("Amber Road (1999) 1080p.mkv", "640x360", "3000k", "eng", "fre")
	make("Amber Road (1999) 720p.mkv", "320x180", "200k", "eng")
	make("Cold River (2001) 1080p.mkv", "640x360", "3000k", "eng")
	make("Cold River (2001) 720p.mkv", "320x180", "200k", "ger")
	c, err := cache.Open(context.Background(), filepath.Join(state, "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l := Open(WithCache(c, Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}))
	defer l.Close()
	l.Start()
	add(t, l, root)
	v := settled(t, l)
	if len(v.Titles) != 2 || !strings.HasPrefix(v.Titles[0].Easy, "Version 2 is lower in resolution") || v.Titles[1].Easy != "" {
		t.Errorf("%+v", v.Titles)
	}
}

// How long a large library takes: 5000 titles with two versions each, in folders of
// their own. It only measures.
//
//	FRANKENMUX_MEASURE_TITLES=1 go test ./internal/titles -run TestMeasureTitles -v -count=1
func TestMeasureTitles(t *testing.T) {
	if os.Getenv("FRANKENMUX_MEASURE_TITLES") == "" {
		t.Skip("set FRANKENMUX_MEASURE_TITLES=1")
	}
	const many = 5000
	root, state := t.TempDir(), t.TempDir()
	for _, size := range []string{"320x180", "640x360"} {
		clip := filepath.Join(state, "clip.mkv")
		if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc2=s="+size+":d=1", "-c:v", "mpeg4", clip).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		content, err := os.ReadFile(clip)
		if err != nil {
			t.Fatal(err)
		}
		for i := range many {
			put(t, root, fmt.Sprintf("Harbor %04d (%d)/Harbor %04d (%d) %s.mkv", i, 1950+i%70, i, 1950+i%70, size), string(content))
		}
	}
	c, err := cache.Open(context.Background(), filepath.Join(state, "cache"), cache.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	until := func(l *Library, cond func(*View) bool) {
		for !cond(l.View()) {
			time.Sleep(time.Millisecond)
		}
	}
	walked := func(v *View) bool { return len(v.Folders) == 1 && !v.Folders[0].Looking && len(v.Titles) == many }
	for _, what := range []string{"first scan", "second start"} {
		start := time.Now()
		l := Open(WithCache(c, Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")}))
		if what == "first scan" {
			l.Start()
			add(t, l, root)
		}
		until(l, func(v *View) bool { return len(v.Titles) > 0 })
		some := time.Since(start)
		until(l, func(v *View) bool { return what != "first scan" || walked(v) })
		all := time.Since(start)
		l.Start()
		until(l, func(v *View) bool { return walked(v) && v.Reading == 0 })
		t.Logf("%s: first titles after %v, all %d after %v, folders walked and all files read after %v", what, some, len(l.View().Titles), all, time.Since(start))
		l.Close()
	}
	start := time.Now()
	l := Open(Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")})
	v := l.View()
	opened := time.Since(start)
	start = time.Now()
	n := len(Pick(v.Titles, "harbor 12", Listing{}, nil))
	t.Logf("opened again in %v; a search with %d results took %v", opened, n, time.Since(start))
	l.Close()
}
