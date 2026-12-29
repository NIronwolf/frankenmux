// SPDX-License-Identifier: GPL-3.0-or-later

package building

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/merge"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

type bench struct {
	*testing.T
	lib                    *titles.Library
	queue                  *Queue
	library, staging, a, b string
	placed                 chan string   // What the library told of.
	gate                   chan struct{} // A finished file leaves the staging folder when this has something.
}

func newBench(t *testing.T) *bench {
	b := &bench{T: t, library: t.TempDir(), staging: t.TempDir(), gate: make(chan struct{}, 9), placed: make(chan string, 9)}
	other, state := t.TempDir(), t.TempDir()
	b.lib = titles.Open(titles.WithCache(nil, titles.Options{Config: state, Data: filepath.Join(state, "data"), Cache: state, Changed: func(path string, _ []string) { b.placed <- path }, Rename: func(from, to string) error {
		if strings.HasPrefix(from, b.staging) {
			<-b.gate
		}
		return cleanup.Apart(from, to) // Copies, which can be cancelled.
	}}))
	t.Cleanup(b.lib.Close)
	b.a, b.b = filepath.Join(other, "Amber Road (1999) 1080p-ONE.mkv"), filepath.Join(other, "Amber Road (1999) 480p-TWO.mkv")
	for i, p := range []string{b.a, b.b} {
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=160x90:r=24:d=4", "-f", "lavfi", "-i", "sine=300:r=48000:d=4",
			"-metadata", "comment="+string(rune('a'+i)), "-c:v", "libx264", "-preset", "veryfast", "-c:a", "ac3", p).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, f := range []titles.Folder{{Path: b.library, Kind: titles.Movies, Main: true}, {Path: other, Kind: titles.Movies}} {
		if err := b.lib.Put("", f); err != nil {
			t.Fatal(err)
		}
	}
	b.lib.Start()
	b.until("the versions", func() bool {
		v := b.lib.View()
		return v.Reading == 0 && len(v.Titles) == 1 && len(v.Titles[0].Versions) == 2
	})
	b.queue = New(b.lib)
	t.Cleanup(func() { close(b.gate); b.queue.Close() })
	b.lib.SetKept(b.keeps())
	return b
}

func (b *bench) keeps() map[string]titles.Keep {
	return map[string]titles.Keep{b.a: {Picture: true}, b.b: {Sounds: []titles.Sound{{Default: true}}}}
}

func (b *bench) until(what string, cond func() bool) {
	b.Helper()
	for end := time.Now().Add(30 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			b.Fatalf("%s: not reached: %+v", what, b.queue.Builds())
		}
	}
}

func (b *bench) job(name string) Job {
	b.Helper()
	plan, err := merge.Make(context.Background(), merge.Job{Picture: b.a, Sound: []merge.Track{{File: b.b, Default: true}}})
	if err != nil {
		b.Fatal(err)
	}
	folder, _, err := b.lib.Folder(b.a, false)
	if err != nil {
		b.Fatal(err)
	}
	return Job{Title: "Amber Road", Plan: plan, Staging: b.staging, Folder: folder, Proposed: true, Name: name, Kept: b.keeps()}
}

func (b *bench) add(j Job) {
	b.Helper()
	if _, err := b.queue.Add(j); err != nil {
		b.Fatal(err)
	}
}

func (b *bench) is(id int, s State) func() bool {
	return func() bool { return b.queue.Builds()[id-1].State == s }
}

func (b *bench) empty(dir string) {
	b.Helper()
	if e, err := os.ReadDir(dir); err != nil || len(e) != 0 {
		b.Errorf("in %s: %v, %v", dir, e, err)
	}
}

func (b *bench) mark(path string) error {
	places := b.lib.Places([]string{path})
	_, err := b.lib.Mark(places[0].File)
	return err
}

func TestQueue(t *testing.T) {
	b := newBench(t)
	kept := b.lib.Kept([]string{b.a, b.b})
	b.add(b.job("one.mkv"))
	if _, err := b.queue.Add(b.job("ONE.mkv")); err == nil {
		t.Error("two files of one name")
	}
	b.add(b.job("two.mkv"))
	b.until("the first at the gate", b.is(1, Placing))
	if !b.is(2, Waiting)() {
		t.Error("two at a time")
	}

	// One that waits ends at once, and the other at the gate. Nothing is left, and what was kept is still.
	b.queue.Cancel(2)
	if !b.is(2, Cancelled)() {
		t.Error("the second one still waits")
	}
	b.lib.SetKept(map[string]titles.Keep{b.b: {}})
	if err := b.mark(b.b); err == nil || !strings.Contains(err.Error(), "being built") {
		t.Errorf("marked while it is needed: %v", err)
	}
	b.lib.SetKept(b.keeps())
	b.queue.Cancel(1)
	b.gate <- struct{}{}
	b.until("cancelled", b.is(1, Cancelled))
	b.empty(b.staging)
	b.empty(b.library)
	if now := b.lib.Kept([]string{b.a, b.b}); !reflect.DeepEqual(now, kept) {
		t.Errorf("kept: %+v, before %+v", now, kept)
	}
	if err := b.mark(b.b); err == nil || !strings.Contains(err.Error(), "kept") {
		t.Errorf("marked while its sound is kept: %v", err)
	}

	// A name that somebody takes meanwhile.
	b.add(b.job("taken.mkv"))
	b.until("at the gate", b.is(3, Placing))
	folder := b.queue.Builds()[2].Folder
	if err := os.WriteFile(filepath.Join(folder, "taken.mkv"), []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.gate <- struct{}{}
	b.until("refused", b.is(3, Failed))
	if why := b.queue.Builds()[2].Why; why == "" {
		t.Error("no reason")
	}
	if theirs, _ := os.ReadFile(filepath.Join(folder, "taken.mkv")); string(theirs) != "theirs" {
		t.Error("it was written over")
	}
	b.empty(b.staging)
	if now := b.lib.Kept([]string{b.a, b.b}); !reflect.DeepEqual(now, kept) {
		t.Errorf("kept: %+v, before %+v", now, kept)
	}

	// Something else is kept of one by the time it is done: that stays.
	b.gate <- struct{}{}
	b.gate <- struct{}{}
	b.add(b.job("changed.mkv"))
	other := map[string]titles.Keep{b.b: {Sounds: []titles.Sound{{Nudge: 10, Default: true}}}}
	b.lib.SetKept(other)
	b.until("done", func() bool { return b.queue.Builds()[3].State.Ended() })
	if got := b.queue.Builds()[3]; got.State != Done || !got.Changed {
		t.Errorf("%+v", got)
	}
	if now := b.lib.Kept([]string{b.a, b.b}); !reflect.DeepEqual(now, []titles.Keep{{}, other[b.b]}) {
		t.Errorf("kept: %+v", now)
	}
	if err := b.mark(b.b); err == nil {
		t.Error("marked although something is kept of it since")
	}
	b.lib.SetKept(b.keeps())

	// To the end.
	b.add(b.job("final.mkv"))
	b.until("done", b.is(5, Done))
	done := b.queue.Builds()[4]
	if done.Changed {
		t.Error("nothing was changed")
	}
	b.until("in the list", func() bool { return b.lib.Places([]string{done.Path()})[0].Main })
	// The cancelled ones and the one that failed are not among them.
	if len(b.placed) != 2 || <-b.placed != b.queue.Builds()[3].Path() || <-b.placed != done.Path() {
		t.Error("told of other files than the two in their places")
	}
	b.empty(b.staging)
	if now := b.lib.Kept([]string{b.a, b.b}); !reflect.DeepEqual(now, make([]titles.Keep, 2)) {
		t.Errorf("still kept: %+v", now)
	}
	versions, marked, listed := b.lib.Beside(done.Path())
	if !listed || len(versions) != 3 || len(marked) != 0 {
		t.Errorf("beside it: %v, %v, %v", versions, marked, listed)
	}
	if err := b.mark(b.b); err != nil {
		t.Error(err)
	}
	if _, marked, _ := b.lib.Beside(done.Path()); len(marked) != 1 {
		t.Errorf("marked: %v", marked)
	}
	if ended := b.queue.Ended(0); len(ended) != 5 || ended[0].ID != 2 || len(b.queue.Ended(4)) != 1 {
		t.Errorf("ended: %+v", ended)
	}
}

// Closing ends a running build, and leaves nothing of it.
func TestClose(t *testing.T) {
	b := newBench(t)
	b.add(b.job("one.mkv"))
	b.until("at the gate", b.is(1, Placing))
	go func() { time.Sleep(50 * time.Millisecond); b.gate <- struct{}{} }()
	b.queue.Close()
	if !b.is(1, Cancelled)() {
		t.Errorf("%+v", b.queue.Builds())
	}
	b.empty(b.staging)
	b.empty(b.library)
	if _, err := b.queue.Add(b.job("two.mkv")); err == nil {
		t.Error("it takes another one")
	}
}

func TestSweep(t *testing.T) {
	state, staging := t.TempDir(), t.TempDir()
	q := New(titles.Open(titles.WithCache(nil, titles.Options{Config: state, Data: state, Cache: filepath.Join(state, "cache")})))
	defer q.lib.Close()
	ours := []string{".frankenmux-12-3.part", ".frankenmux-12-3.part.cover0"}
	others := []string{".frankenmux-12-3.part.mkv", "frankenmux-12-3.part", ".frankenmux-x.part", "film.mkv"}
	for _, n := range append(append([]string{}, ours...), others...) {
		if err := os.WriteFile(filepath.Join(staging, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	there := func(names []string, want bool) {
		t.Helper()
		for _, n := range names {
			if _, err := os.Lstat(filepath.Join(staging, n)); (err == nil) != want {
				t.Errorf("%s: %v", n, err)
			}
		}
	}
	lock, err := filelock.Acquire(context.Background(), q.lockPath()) // Another window builds.
	if err != nil {
		t.Fatal(err)
	}
	q.Sweep(staging)
	there(ours, true)
	lock.Release()
	q.Sweep(staging)
	there(ours, false)
	there(others, true)
}

// The proposed folder has gone to another group when the file is ready: it is not put there. And
// while a file is on its way, folders cannot be changed.
func TestFolderOfAnotherGroup(t *testing.T) {
	b := newBench(t)
	j := b.job("one.mkv")
	if err := os.Mkdir(j.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if b.lib.OfAnother(b.a, j.Folder) {
		t.Error("its own folder")
	}
	if err := b.lib.Put("", titles.Folder{Path: j.Folder, Kind: titles.Generic}); err != nil {
		t.Fatal(err)
	}
	if !b.lib.OfAnother(b.a, j.Folder) {
		t.Error("not known to be of another group")
	}
	if _, _, err := b.lib.Folder(b.a, false); err == nil {
		t.Error("proposed")
	}
	b.add(j)
	b.until("refused", b.is(1, Failed))
	if why := b.queue.Builds()[0].Why; !strings.Contains(why, "not a part of the main folder") {
		t.Error(why)
	}
	b.empty(j.Folder)
	b.empty(b.staging)

	if err := b.lib.Remove(j.Folder); err != nil {
		t.Fatal(err)
	}
	b.add(b.job("two.mkv"))
	b.until("on its way", b.is(2, Placing))
	if err := b.lib.Remove(b.library); err != titles.ErrFixed {
		t.Errorf("removed meanwhile: %v", err)
	}
	b.gate <- struct{}{}
	b.until("done", b.is(2, Done))
	if err := b.lib.Remove(b.library); err != nil {
		t.Error(err)
	}
}
