// SPDX-License-Identifier: GPL-3.0-or-later

// Package cleanup marks versions of a title for deletion, moves one into the main
// library, and deletes marked files (ADR 0005). It is the only part of the program that
// renames or deletes the person's files.
//
// Every call acts on one exact file that the person asked for, as the person saw it, and
// checks the rules on the disk at that moment. What it is told about the title only says
// where to look. Whenever something is not as expected nothing is done, and the error is a
// sentence for the person. No file is ever written over.
package cleanup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/filelock"
)

// Suffix is what marking adds to the end of a name.
const Suffix = ".deleteme"

// Reasons to refuse. There are others, which are not worth telling apart.
var (
	ErrLast    = errors.New("This is the last version left")
	ErrSame    = errors.New("The only other version is this same file under another name")
	ErrOther   = errors.New("The other version has changed since it was listed")
	ErrMain    = errors.New("Move the new one into the main library first")
	ErrChanged = errors.New("The file has changed since it was listed")
	ErrGone    = errors.New("The file is not there any more")
	ErrTaken   = errors.New("There is already a file with that name")
	ErrInMain  = errors.New("It is in the main library already")
	ErrInUse   = errors.New("a program has it open") // Only on Windows.
)

// File is a file as it was shown to the person.
type File struct {
	Path string
	Size int64
	Time int64 // Of the last change, in nanoseconds.
}

// Title is where the versions of a title were when the list was made.
type Title struct {
	Versions []File // Those not marked, as the list has them. The file in question can be among them.
	Marked   []string
	Folders  []string // All of the person's folders, of every group. A file belongs to the innermost.
	Main     string   // The one that is the main library of the title's group, or "".
	Mains    []string // The main libraries of the other groups. Nothing is moved out of these.
	// MainUsed says that the list has files in the main library. If that is empty now, its
	// disk or share is not connected.
	MainUsed bool
	// Kept says why a file is still needed for the final file, or returns nil. It is asked at
	// the moment of marking and deleting. The file can have the mark in its name.
	Kept func(File) error
}

func (t Title) kept(path string, s fs.FileInfo) error {
	if t.Kept == nil {
		return nil
	}
	return t.Kept(File{path, s.Size(), s.ModTime().UnixNano()})
}

// Cleaner does the work. Its calls wait for the disk, and Move can take very long.
type Cleaner struct {
	Dir  string // The data directory, for the log and a lock.
	Warn func(string)

	Rename func(from, to string) error // In place of the system's, for tests: Apart, or around it.
}

// IsMarked reports whether a path has the name of a marked file.
func IsMarked(path string) bool { return strings.HasSuffix(path, Suffix) }

// Original is a path without the mark.
func Original(path string) string { return strings.TrimSuffix(path, Suffix) }

// Mark adds Suffix to the name of a version, and returns the file under its new name.
func (c *Cleaner) Mark(t Title, f File) (File, error) {
	unlock, err := c.lock(context.Background())
	if err != nil {
		return File{}, err
	}
	defer unlock()
	return c.mark(t, f)
}

func (c *Cleaner) mark(t Title, f File) (File, error) {
	if IsMarked(f.Path) {
		return File{}, errors.New("It is marked already")
	}
	self, err := unchanged(f)
	if err != nil {
		return File{}, err
	}
	if err := mayMark(t, f.Path, self); err != nil {
		return File{}, err
	}
	to, err := c.renamed(f, self, f.Path+Suffix)
	if err != nil {
		return File{}, err
	}
	// Once more: another computer may have marked the other version just now, or it was
	// this same file, reached in a way that did not show.
	if err := mayMark(t, f.Path, self); err != nil {
		return File{}, c.putBack(to.Path, f.Path, err)
	}
	c.log("marked", f.Size, to.Path)
	return to, nil
}

// Unmark takes Suffix off again.
func (c *Cleaner) Unmark(f File) (File, error) {
	if !IsMarked(f.Path) {
		return File{}, errors.New("It is not marked")
	}
	unlock, err := c.lock(context.Background())
	if err != nil {
		return File{}, err
	}
	defer unlock()
	self, err := unchanged(f)
	if err != nil {
		return File{}, err
	}
	to, err := c.renamed(f, self, Original(f.Path))
	if err == nil {
		c.log("unmarked", f.Size, to.Path)
	}
	return to, err
}

// Delete deletes one marked file for good.
func (c *Cleaner) Delete(t Title, f File) error {
	if !IsMarked(f.Path) {
		return errors.New("It is not marked")
	}
	unlock, err := c.lock(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	self, err := unchanged(f)
	if err != nil {
		return err
	}
	if _, err := others(t, f.Path, self); err != nil {
		return err
	}
	// Looking at the others can have taken a while.
	if now, err := unchanged(f); err != nil {
		return err
	} else if !os.SameFile(now, self) {
		return ErrChanged
	}
	if err := t.kept(f.Path, self); err != nil {
		return err
	}
	if err := os.Remove(f.Path); err != nil {
		return plain("deleted", err)
	}
	c.log("deleted", f.Size, f.Path)
	return nil
}

// mayMark is the rules for marking a version (ADR 0005, points 5 to 7).
func mayMark(t Title, path string, self fs.FileInfo) error {
	if err := t.kept(path, self); err != nil {
		return err
	}
	left, err := others(t, path, self)
	if err != nil {
		return err
	}
	p, err := newPlaces(t)
	if err != nil {
		return err
	}
	home := p.home(path)
	if home == nil {
		return nil
	}
	for _, v := range left {
		if h := p.home(v); h != nil && os.SameFile(h, home) {
			return nil
		}
	}
	return ErrMain
}

// others is the good versions that are left without the file at path: not marked, regular
// files that can be read, are not empty and still as they were listed (a changed one may
// be half written), and not this same file under another name. It is an error if there are
// none.
func others(t Title, path string, self fs.FileInfo) ([]string, error) {
	var left []string
	reason := ErrLast
	for _, v := range t.Versions {
		if v.Path == path || IsMarked(v.Path) {
			continue
		}
		s, err := look(v.Path, true)
		switch {
		case err != nil:
		case os.SameFile(s, self):
			if reason == ErrLast {
				reason = ErrSame
			}
		case !v.is(s):
			reason = ErrOther
		default:
			left = append(left, v.Path)
		}
	}
	if len(left) == 0 {
		return nil, reason
	}
	return left, nil
}

// look returns what the disk says about a regular file now; a link is none. It opens the
// file, since a network share may answer from memory otherwise.
func look(path string, content bool) (fs.FileInfo, error) {
	s, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, plain("read", err)
	}
	if !s.Mode().IsRegular() {
		return nil, errors.New("It is not an ordinary file")
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, plain("read", err)
	}
	defer f.Close()
	now, err := f.Stat()
	if err != nil {
		return nil, plain("read", err)
	}
	if !os.SameFile(s, now) {
		return nil, ErrChanged
	}
	if content {
		if _, err := io.ReadFull(f, make([]byte, 1)); err != nil {
			return nil, plain("read", err)
		}
	}
	return now, nil
}

// unchanged looks at a file and refuses if it is not as it was shown.
func unchanged(f File) (fs.FileInfo, error) {
	if !filepath.IsAbs(f.Path) {
		return nil, fmt.Errorf("%s is not a full path", f.Path)
	}
	s, err := look(f.Path, false)
	if err != nil {
		return nil, err
	}
	if !f.is(s) {
		return nil, ErrChanged
	}
	return s, nil
}

// is reports whether the disk says the same of the file as was known.
func (f File) is(s fs.FileInfo) bool { return s.Size() == f.Size && s.ModTime().UnixNano() == f.Time }

// renamed gives a file another name, which must be free, and makes sure that it was this
// file, self. The error is that of the system if the new name is on another disk.
func (c *Cleaner) renamed(f File, self fs.FileInfo, to string) (File, error) {
	rename := c.Rename
	if rename == nil {
		rename = renameNew
	}
	now := File{to, f.Size, f.Time}
	if err := rename(f.Path, to); err != nil {
		if otherDisk(err) {
			return File{}, err
		}
		// The answer of a network share can get lost, and asked again it says that there
		// is no such file, or that the new name is taken: by this same file.
		if _, gone := os.Lstat(f.Path); errors.Is(gone, fs.ErrNotExist) {
			if s, e := unchanged(now); e == nil && os.SameFile(s, self) {
				return now, nil
			}
		}
		return File{}, plain("renamed", err)
	}
	if _, err := unchanged(now); err != nil {
		return File{}, c.putBack(to, f.Path, err)
	}
	return now, nil
}

// putBack undoes a renaming because of why, which it returns.
func (c *Cleaner) putBack(from, to string, why error) error {
	if err := renameNew(from, to); err != nil {
		c.log("renamed, and could not be put back", 0, from)
		return fmt.Errorf("%w. It could not get its old name back and is now %s: %w", why, from, err)
	}
	return why
}

// renameChecked is for file systems that cannot refuse to write over a file themselves,
// such as NFS. The directory is read first, or a share may not know of a file that another
// computer has just put there. What comes in the instant after the check is not noticed.
func renameChecked(from, to string) error {
	entries, err := os.ReadDir(filepath.Dir(to))
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Name() == filepath.Base(to) {
			return fs.ErrExist
		}
	}
	if _, err := os.Lstat(to); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(from, to)
}

// plain is a sentence for an error of the system.
func plain(what string, err error) error {
	switch {
	case errors.Is(err, fs.ErrExist):
		return ErrTaken
	case inUse(err):
		return fmt.Errorf("The file could not be %s, because %w", what, ErrInUse)
	}
	return fmt.Errorf("The file could not be %s: %w", what, bare(err))
}

// bare is an error of the system without the paths in it, which are long and known.
func bare(err error) error {
	var path *fs.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &path):
		return path.Err
	case errors.As(err, &link):
		return link.Err
	}
	return err
}

// lock keeps other windows of the program from changing files at the same time: two could
// each mark the version that the other one counts on.
func (c *Cleaner) lock(ctx context.Context) (unlock func(), err error) {
	if !filepath.IsAbs(c.Dir) {
		return nil, errors.New("There is no data folder")
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("The data folder cannot be used: %w", err)
	}
	wait, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	l, err := filelock.Acquire(wait, filepath.Join(c.Dir, "cleanup.lock"))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("Another window is changing files: %w", err)
	}
	return func() { l.Release() }, nil
}

// log adds a line to cleanup.log, which is for the person alone.
func (c *Cleaner) log(what string, size int64, paths ...string) {
	line := time.Now().Format(time.RFC3339) + "\t" + what + "\t" + strconv.FormatInt(size, 10) + " bytes"
	for _, p := range paths {
		if strings.ContainsAny(p, "\t\r\n") {
			p = strconv.Quote(p)
		}
		line += "\t" + p
	}
	f, err := os.OpenFile(filepath.Join(c.Dir, "cleanup.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = f.WriteString(line + "\n")
		err = errors.Join(err, f.Close())
	}
	if err != nil && c.Warn != nil {
		c.Warn(fmt.Sprintf("cleanup.log: %v", err))
	}
}

// places tells which of the person's folders a file is in, by the folders themselves and
// not by their paths, since one can be reached in several ways.
type places struct {
	main    fs.FileInfo // nil if there is none.
	mains   []fs.FileInfo
	folders []fs.FileInfo
}

func newPlaces(t Title) (p places, err error) {
	if t.Main != "" {
		if p.main, err = os.Stat(t.Main); err != nil {
			return p, fmt.Errorf("The main library folder cannot be read: %w", err)
		}
	}
	// One of another group that cannot be read now holds no file that can.
	for _, f := range t.Mains {
		if s, err := os.Stat(f); err == nil {
			p.mains = append(p.mains, s)
		}
	}
	for _, f := range t.Folders {
		if s, err := os.Stat(f); err == nil {
			p.folders = append(p.folders, s)
		}
	}
	return p, nil
}

func (p places) isFolder(s fs.FileInfo) bool {
	for _, f := range p.folders {
		if os.SameFile(f, s) {
			return true
		}
	}
	return false
}

// inMain reports whether the innermost of the folders around a file is the main library of
// the title's group.
func (p places) inMain(path string) bool {
	h := p.home(path)
	return h != nil && p.main != nil && os.SameFile(h, p.main)
}

// home is the innermost of the folders around a file if that is a main library, of whichever
// group, or nil. A folder of one group can lead to the main library of another by a link.
func (p places) home(path string) fs.FileInfo {
	if p.main == nil && len(p.mains) == 0 {
		return nil
	}
	dir := filepath.Dir(path)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for {
		if s, err := os.Stat(dir); err == nil {
			if p.main != nil && os.SameFile(s, p.main) {
				return p.main
			}
			for _, m := range p.mains {
				if os.SameFile(s, m) {
					return m
				}
			}
			if p.isFolder(s) {
				return nil
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return nil
		}
		dir = up
	}
}
