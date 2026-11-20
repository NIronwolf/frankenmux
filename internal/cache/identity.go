// SPDX-License-Identifier: GPL-3.0-or-later

package cache

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Identity is what the cache knows about a file's state: size and the
// modification time as the OS reports it, at full nanosecond precision (stored
// as whole seconds plus nanoseconds). It is a cache-validity heuristic, not
// proof: a same-size replacement that keeps its timestamp goes undetected.
// Inode, device and volume serial numbers are deliberately not used.
type Identity struct {
	Size      int64
	MTimeSec  int64
	MTimeNsec int64
}

// Key is the cache key for path: the absolute, cleaned path, compared exactly.
// There is no case folding and no symlink resolution; two spellings of one file
// are two entries (a duplicate probe, never a wrong match).
func Key(path string) (string, error) {
	return filepath.Abs(path)
}

// statIdentity stats path (following symlinks) and returns its identity and
// whether it is a regular file.
func statIdentity(path string) (id Identity, regular bool, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return Identity{}, false, err
	}
	mt := st.ModTime()
	return Identity{Size: st.Size(), MTimeSec: mt.Unix(), MTimeNsec: int64(mt.Nanosecond())}, st.Mode().IsRegular(), nil
}

// ErrChangedDuringRead is returned when a file's size or modification time
// differs before and after it was probed or hashed. The result is discarded.
var ErrChangedDuringRead = errors.New("file changed while it was being read")

// Availability says why a path could not be statted.
type Availability int

const (
	// Present: the path can be statted.
	Present Availability = iota
	// Gone: the path does not exist (not found) although its volume is reachable.
	Gone
	// Unreachable: the answer is unknown: a permission error, a volume or share
	// that cannot be reached, an I/O error. Not the same as the file being gone.
	Unreachable
)

// classify turns the error of a failed stat into Gone or Unreachable.
//
// A not-found error is Gone only if the volume (a drive letter or a UNC share)
// still answers. On Unix a share that is not mounted often looks like an empty
// directory, which this cannot tell from a deleted file.
func classify(path string, err error) Availability {
	if err == nil {
		return Present
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		if vol := filepath.VolumeName(path); vol != "" {
			if _, serr := os.Stat(vol + string(filepath.Separator)); serr != nil {
				return Unreachable
			}
		}
		return Gone
	}
	return Unreachable
}

// Stat reports the current identity of path and whether it can be used as a
// media file: Present with its identity, Gone (the file is not there), or
// Unreachable (the answer is unknown: permissions, an unmounted share, an I/O
// error; also a path that is no longer a regular file). It reads metadata only,
// never content, and never the cache.
func Stat(path string) (Identity, Availability, error) {
	id, regular, err := statIdentity(path)
	if err != nil {
		return Identity{}, classify(path, err), err
	}
	if !regular {
		return Identity{}, Unreachable, errors.New("not a regular file")
	}
	return id, Present, nil
}
