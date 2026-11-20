// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

// Add records the manual pair of two files and returns it. Both paths must
// exist, be regular files (after following symlinks) and differ; they are stored
// as absolute cleaned paths, exactly as spelled otherwise (no symlink
// resolution). On Windows and macOS, whose volumes are normally case-insensitive,
// a file that is already known under a spelling that differs only in case reuses
// that source and its spelling (confirmed with os.SameFile); on other systems the
// spelling is exact. If a pair of the same two paths exists, in either order,
// it is returned unchanged and created is false. The files are only statted.
func Add(ctx context.Context, s *store.Store, pathA, pathB, title string) (p store.Pair, created bool, err error) {
	return add(ctx, s, pathA, pathB, title, defaultMatchPolicy())
}

// matchPolicy is how a source that is not stored under its exact spelling is
// recognized. It is a value so tests can exercise the folding logic on any OS.
type matchPolicy struct {
	foldCase bool                        // paths differing only in case may be one file
	sameFile func(a, b os.FileInfo) bool // confirms that they are
}

func defaultMatchPolicy() matchPolicy {
	return matchPolicy{
		foldCase: runtime.GOOS == "windows" || runtime.GOOS == "darwin",
		sameFile: os.SameFile,
	}
}

// matcher returns the store fallback for the files in infos (keyed by the path
// they were added under), or nil when exact spelling is the rule.
func (m matchPolicy) matcher(infos map[string]os.FileInfo) store.SameSource {
	if !m.foldCase {
		return nil
	}
	return func(want store.SourceInput, stored string) bool {
		if !strings.EqualFold(want.Path, stored) {
			return false
		}
		sfi, err := os.Stat(stored)
		if err != nil {
			return false
		}
		return m.sameFile(infos[want.Path], sfi)
	}
}

func add(ctx context.Context, s *store.Store, pathA, pathB, title string, policy matchPolicy) (p store.Pair, created bool, err error) {
	var ins [2]store.SourceInput
	var infos [2]os.FileInfo
	byPath := map[string]os.FileInfo{}
	for i, raw := range []string{pathA, pathB} {
		role := "A"
		if i == 1 {
			role = "B"
		}
		if raw == "" {
			return store.Pair{}, false, fmt.Errorf("%s: the path is empty", role)
		}
		abs, err := cache.Key(raw)
		if err != nil {
			return store.Pair{}, false, fmt.Errorf("%s: %w", role, err)
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return store.Pair{}, false, fmt.Errorf("%s: %w", role, err)
		}
		if !fi.Mode().IsRegular() {
			return store.Pair{}, false, fmt.Errorf("%s: %s is not a regular file", role, abs)
		}
		mt := fi.ModTime()
		ins[i] = store.SourceInput{Path: abs, Size: fi.Size(), MTimeSec: mt.Unix(), MTimeNsec: int64(mt.Nanosecond())}
		infos[i] = fi
		byPath[abs] = fi
	}
	if ins[0].Path == ins[1].Path || os.SameFile(infos[0], infos[1]) {
		return store.Pair{}, false, fmt.Errorf("A and B are the same file (%s); a pair needs two different files", ins[0].Path)
	}
	return s.AddPairMatching(ctx, ins[0], ins[1], strings.TrimSpace(title), policy.matcher(byPath))
}
