// SPDX-License-Identifier: GPL-3.0-or-later

package cleanup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Progress is how far a copy is. Its file is read twice: to copy it and to compare.
type Progress struct {
	Comparing  bool
	Done, Size int64 // Bytes of this one of the two.
}

// Moved is what a move did. File is the version in the main library; its path is empty if
// it did not get there. Only if it had to be copied is there an Original, now marked.
type Moved struct {
	File     File
	Original File
}

// Move puts a version into the main library, under its own name, or where that is taken with
// " (2)" and so on added, as file managers do; Moved.File tells. It goes into the folder where the
// title is there, else into a new one that is named like the version's folder. It is a
// renaming where the system can do that. Otherwise the file is copied, the copy compared
// with it, and the original marked; ctx can end that until the copy has its name, and
// progress, which may be nil, hears of it.
//
// With an error and a path in Moved.File the version is in the main library, but the
// original could not be marked.
func (c *Cleaner) Move(ctx context.Context, t Title, f File, progress func(Progress)) (m Moved, err error) {
	unlock, err := c.lock(ctx)
	if err != nil {
		return m, err
	}
	defer func() { unlock() }()
	if IsMarked(f.Path) {
		return m, errors.New("It is marked for deletion")
	}
	self, err := unchanged(f)
	if err != nil {
		return m, err
	}
	dir, made, err := target(t, f.Path)
	if err != nil {
		return m, err
	}
	if made {
		defer func() {
			if m.File.Path == "" {
				os.Remove(dir) // Which only works on an empty one.
			}
		}()
	}
	now, err := c.arrive(f, self, dir, filepath.Base(f.Path))
	if err == nil {
		m.File = now
		c.log("moved", f.Size, f.Path, now.Path)
		return m, nil
	}
	if !otherDisk(err) {
		return m, err
	}

	// The copy can take an hour. Nothing that others could do meanwhile is trusted after.
	unlock()
	unlock = func() {}
	part, err := copyFile(ctx, f, self, dir, progress)
	if err != nil {
		return m, err
	}
	defer func() {
		if m.File.Path == "" {
			os.Remove(part.Path)
		}
	}()
	again, err := c.lock(ctx)
	if err != nil {
		return m, err
	}
	unlock = again
	if s, err := unchanged(f); err != nil {
		return m, err
	} else if !os.SameFile(s, self) {
		return m, ErrChanged
	}
	whole, err := unchanged(part)
	if err != nil {
		return m, err
	}
	if ctx.Err() != nil {
		return m, ctx.Err()
	}
	if now, err = c.arrive(part, whole, dir, filepath.Base(f.Path)); err != nil {
		return m, err
	}
	m.File = now
	c.log("copied", f.Size, f.Path, now.Path)
	t.Versions = append([]File{now}, t.Versions...)
	t.Kept = nil // What is kept of it is kept of the copy now; the caller sees to that.
	if m.Original, err = c.mark(t, f); err != nil {
		return m, fmt.Errorf("It is in the main library now, but the original could not be marked. %w", err)
	}
	return m, nil
}

// Place moves a file that the program made itself into dir, under exactly this name, which must
// be free. It is a renaming where the system can do that. Otherwise the file is copied, the
// copy compared with it, and the first one deleted.
func (c *Cleaner) Place(ctx context.Context, f File, dir, name string, progress func(Progress)) (now File, err error) {
	unlock, err := c.lock(ctx)
	if err != nil {
		return now, err
	}
	defer func() { unlock() }()
	self, err := unchanged(f)
	if err != nil {
		return now, err
	}
	if s, err := os.Stat(dir); err != nil || !s.IsDir() || !filepath.IsAbs(dir) {
		return now, fmt.Errorf("The folder %s is not there", dir)
	}
	to := filepath.Join(dir, name)
	if _, err := os.Lstat(to); err == nil {
		return now, ErrTaken // Also so that nothing is copied for an hour first.
	}
	if now, err = c.renamed(f, self, to); err == nil {
		c.log("placed", f.Size, f.Path, to)
	}
	if err == nil || !otherDisk(err) {
		return now, err
	}

	unlock()
	unlock = func() {}
	part, err := copyFile(ctx, f, self, dir, progress)
	if err != nil {
		return File{}, err
	}
	defer func() {
		if now.Path == "" {
			os.Remove(part.Path)
		}
	}()
	again, err := c.lock(ctx)
	if err != nil {
		return File{}, err
	}
	unlock = again
	whole, err := unchanged(part)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return File{}, err
	}
	if now, err = c.renamed(part, whole, to); err != nil {
		return File{}, err
	}
	c.log("placed", f.Size, f.Path, to)
	if err := os.Remove(f.Path); err != nil && c.Warn != nil { // It is in place, which is what counts.
		c.Warn(fmt.Sprintf("%s is left in the staging folder: %v", f.Path, bare(err)))
	}
	return now, nil
}

// Settle has the system write a new file to the disk, and read it from there again.
func Settle(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	forget(f)
	return errors.Join(err, f.Close())
}

// arrive gives a file its name in dir, or the first of "name (2)" and so on that is free.
func (c *Cleaner) arrive(f File, self fs.FileInfo, dir, name string) (File, error) {
	ext := filepath.Ext(name)
	for n := 1; n < 100; n++ {
		to := filepath.Join(dir, name)
		if n > 1 {
			to = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
		}
		if _, err := os.Lstat(to); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return File{}, plain("moved", err)
		}
		now, err := c.renamed(f, self, to)
		if errors.Is(err, ErrTaken) { // Just now.
			continue
		}
		return now, err
	}
	return File{}, ErrTaken
}

// target is the folder in the main library that a version goes to, and whether it was
// made for that.
func target(t Title, path string) (dir string, made bool, err error) {
	if t.Main == "" {
		return "", false, errNoMain
	}
	p, err := newPlaces(t)
	if err != nil {
		return "", false, err
	}
	if p.inMain(path) {
		return "", false, ErrInMain
	}
	if p.home(path) != nil {
		return "", false, errors.New("It is in the main library of another group")
	}
	return p.folder(t, path, true)
}

var errNoMain = errors.New("Choose a main library folder first")

// Folder is where the final file of a title goes in the main library: the folder that the title
// has there, else the one that Move would make for the version at path. It is only made if
// create is set, and made reports that.
func Folder(t Title, path string, create bool) (dir string, made bool, err error) {
	if t.Main == "" {
		return "", false, errNoMain
	}
	p, err := newPlaces(t)
	if err != nil {
		return "", false, err
	}
	if p.inMain(path) {
		return filepath.Dir(path), false, nil
	}
	return p.folder(t, path, create)
}

// folder is the title's in the main library, for a version that is not there.
func (p places) folder(t Title, path string, create bool) (dir string, made bool, err error) {
	entries, err := os.ReadDir(t.Main)
	if err != nil {
		return "", false, fmt.Errorf("The main library folder cannot be read: %w", bare(err))
	}
	// Without this a copy would go to the disk below a share that is not connected.
	if len(entries) == 0 && t.MainUsed {
		return "", false, errors.New("The main library folder is empty now. Is its disk or share connected?")
	}
	known := false
	there := make([]string, len(t.Versions))
	for i, v := range t.Versions {
		there[i] = v.Path
	}
	for _, v := range append(there, t.Marked...) {
		if v == path || !p.inMain(v) {
			continue
		}
		known = true
		if _, err := look(v, false); err == nil {
			return filepath.Dir(v), false, nil
		}
	}
	if known {
		return "", false, errors.New("The version in the main library cannot be read now")
	}

	own := filepath.Dir(path)
	name := filepath.Base(own)
	if s, err := os.Stat(own); err != nil {
		return "", false, plain("read", err)
	} else if p.isFolder(s) {
		// It is in none of its own, but among all others. Its name stands in.
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	name = strings.TrimRight(name, ". ") // Windows cannot have these at the end.
	if name == "" {
		return "", false, errors.New("There is no name for its folder in the main library")
	}
	dir = filepath.Join(t.Main, name)
	// An existing one can be another of the person's folders, of this group or another.
	if s, err := os.Stat(dir); err == nil && s.IsDir() && !p.inMain(filepath.Join(dir, "x")) {
		return "", false, fmt.Errorf("%s is not a part of the main library", dir)
	}
	if !create {
		return dir, false, nil
	}
	err = os.Mkdir(dir, 0o777)
	made = err == nil
	if errors.Is(err, fs.ErrExist) {
		if s, serr := os.Stat(dir); serr == nil && s.IsDir() {
			err = nil
		}
	}
	if err != nil {
		return "", false, fmt.Errorf("The folder in the main library could not be made: %w", bare(err))
	}
	// Once more: it may have been made by another just now.
	if !p.inMain(filepath.Join(dir, "x")) {
		return "", false, fmt.Errorf("%s is not a part of the main library", dir)
	}
	return dir, made, nil
}

const (
	chunk = 4 << 20  // Compared at a time,
	piece = 32 << 20 // and copied: the system does that alone where it can, on the server of a share too.
)

// copyFile copies a file to a temporary name in dir and compares the two. Nothing is left
// behind if that fails.
func copyFile(ctx context.Context, f File, self fs.FileInfo, dir string, progress func(Progress)) (part File, err error) {
	if progress == nil {
		progress = func(Progress) {}
	}
	from, err := os.Open(f.Path)
	if err != nil {
		return part, plain("copied", err)
	}
	defer from.Close()
	if s, err := from.Stat(); err != nil || !os.SameFile(s, self) {
		return part, ErrChanged
	}
	// With a dot in front and this end no list takes it for a video.
	path := filepath.Join(dir, fmt.Sprintf(".frankenmux-%d-%d.part", os.Getpid(), time.Now().UnixNano()))
	to, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, self.Mode().Perm()|0o200)
	if err != nil {
		return part, plain("copied", err)
	}
	defer func() {
		if err != nil {
			to.Close() // Windows deletes no open file. A second Close does nothing.
			os.Remove(path)
		}
	}()
	for done := int64(0); ; {
		if ctx.Err() != nil {
			return part, ctx.Err()
		}
		progress(Progress{Done: done, Size: f.Size})
		n, err := io.CopyN(to, from, piece)
		done += n
		if err == io.EOF {
			break
		}
		if err != nil {
			return part, plain("copied", err)
		}
	}
	if err := errors.Join(to.Sync(), to.Close()); err != nil {
		return part, plain("copied", err)
	}
	// Not every file system can keep these, and the copy is as good without.
	os.Chtimes(path, time.Time{}, self.ModTime())
	os.Chmod(path, self.Mode().Perm())

	if err := compare(ctx, from, path, f.Size, progress); err != nil {
		return part, err
	}
	s, err := look(path, false)
	if err != nil {
		return part, err
	}
	return File{path, s.Size(), s.ModTime().UnixNano()}, nil
}

// compare reads both files whole, from the disk if the system lets it.
func compare(ctx context.Context, from *os.File, path string, size int64, progress func(Progress)) error {
	different := errors.New("The copy is not the same as the original")
	to, err := os.Open(path)
	if err != nil {
		return plain("compared", err)
	}
	defer to.Close()
	forget(from)
	forget(to)
	if _, err := from.Seek(0, io.SeekStart); err != nil {
		return plain("compared", err)
	}
	a, b := make([]byte, chunk), make([]byte, chunk)
	for done := int64(0); ; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		progress(Progress{Comparing: true, Done: done, Size: size})
		n, aerr := io.ReadFull(from, a)
		k, berr := io.ReadFull(to, b)
		for _, err := range []error{aerr, berr} {
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return plain("compared", err)
			}
		}
		if !bytes.Equal(a[:n], b[:k]) {
			return different
		}
		done += int64(n)
		if aerr != nil { // The end, of both.
			if done != size {
				return ErrChanged
			}
			return nil
		}
	}
}

// Apart is a rename for Cleaner.Rename in tests: every folder is a disk of its own.
func Apart(from, to string) error {
	if filepath.Dir(from) != filepath.Dir(to) {
		return errOtherDisk
	}
	return renameNew(from, to)
}
