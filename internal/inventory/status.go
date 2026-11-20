// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// FileState is what a source file looks like now compared with what frankenmux
// recorded.
type FileState string

const (
	// FileOK: the file is there and its size and modification time are the
	// recorded ones.
	FileOK FileState = "ok"
	// FileChanged: the file is there but its size or modification time differs
	// from the recorded one (ADR 0003 decision 8: a heuristic, not proof).
	FileChanged FileState = "changed"
	// FileMissing: the path does not exist and its volume answers.
	FileMissing FileState = "missing"
	// FileUnavailable: the path cannot be checked (an unmounted share,
	// permissions, an I/O error, or it is no longer a regular file). It may
	// well still exist.
	FileUnavailable FileState = "unavailable"
)

// Usable reports whether the file can be opened: it exists as a regular file.
func (f FileState) Usable() bool { return f == FileOK || f == FileChanged }

// SourceStatus is the checked state of one source.
type SourceStatus struct {
	Source store.Source
	File   FileState
	// Current is the file's identity now; set when File is FileOK or FileChanged.
	Current cache.Identity
	// Why is the stat error text for FileMissing and FileUnavailable.
	Why string
	// ChangedBy lists what differs for FileChanged: "size", "mtime".
	ChangedBy []string
}

// Checker checks source files. Stat is cache.Stat unless a test replaces it.
type Checker struct {
	Stat func(path string) (cache.Identity, cache.Availability, error)
}

// Check compares one source with its file. It reads metadata only.
func (c Checker) Check(s store.Source) SourceStatus {
	stat := c.Stat
	if stat == nil {
		stat = cache.Stat
	}
	st := SourceStatus{Source: s}
	id, avail, err := stat(s.Path)
	switch avail {
	case cache.Present:
		st.Current = id
		st.File = FileOK
		if id.Size != s.Size {
			st.ChangedBy = append(st.ChangedBy, "size")
		}
		if id.MTimeSec != s.MTimeSec || id.MTimeNsec != s.MTimeNsec {
			st.ChangedBy = append(st.ChangedBy, "mtime")
		}
		if len(st.ChangedBy) > 0 {
			st.File = FileChanged
		}
	case cache.Gone:
		st.File = FileMissing
	default:
		st.File = FileUnavailable
	}
	if err != nil {
		st.Why = err.Error()
	}
	return st
}
