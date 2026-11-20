// SPDX-License-Identifier: GPL-3.0-or-later

package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// EnvDir names the environment variable that overrides the config directory.
const EnvDir = "FRANKENMUX_CONFIG_DIR"

// appDir is the directory name every store location ends in (ADR 0003).
const appDir = "frankenmux"

// pathEnv is everything the OS-specific defaults depend on, so each OS's answer
// can be tested on any machine.
type pathEnv struct {
	goos   string
	getenv func(string) string
	home   string
}

func realPathEnv() pathEnv {
	home, _ := os.UserHomeDir()
	return pathEnv{goos: runtime.GOOS, getenv: os.Getenv, home: home}
}

// DefaultDir returns the per-user config directory of this OS, where
// settings.json lives (ADR 0003):
//
//	Linux    $XDG_CONFIG_HOME/frankenmux, else ~/.config/frankenmux
//	Windows  %LOCALAPPDATA%\frankenmux\config
//	macOS    ~/Library/Application Support/frankenmux
//
// Windows uses the local profile, not the roaming one, because paths such as
// the staging directory are specific to one machine.
func DefaultDir() (string, error) { return realPathEnv().configDir() }

func (e pathEnv) configDir() (string, error) {
	switch e.goos {
	case "windows":
		base := e.getenv("LOCALAPPDATA")
		if base == "" {
			return "", errors.New("%LOCALAPPDATA% is not set")
		}
		return filepath.Join(base, appDir, "config"), nil
	case "darwin":
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, "Library", "Application Support", appDir), nil
	default:
		// The XDG specification says a relative $XDG_CONFIG_HOME is invalid.
		if x := e.getenv("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
			return filepath.Join(x, appDir), nil
		}
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, ".config", appDir), nil
	}
}

// DefaultStagingDir returns the OS default staging directory. Staged files are
// the product, not a cache, so it sits beside the data store of ADR 0003:
//
//	Linux    $XDG_DATA_HOME/frankenmux/staging, else ~/.local/share/frankenmux/staging
//	Windows  %LOCALAPPDATA%\frankenmux\data\staging
//	macOS    ~/Library/Application Support/frankenmux/staging
//
// Staged files are large, so the owner will often point this at a bigger disk.
func DefaultStagingDir() (string, error) { return realPathEnv().stagingDir() }

func (e pathEnv) stagingDir() (string, error) {
	switch e.goos {
	case "windows":
		base := e.getenv("LOCALAPPDATA")
		if base == "" {
			return "", errors.New("%LOCALAPPDATA% is not set")
		}
		return filepath.Join(base, appDir, "data", "staging"), nil
	case "darwin":
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, "Library", "Application Support", appDir, "staging"), nil
	default:
		if x := e.getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
			return filepath.Join(x, appDir, "staging"), nil
		}
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, ".local", "share", appDir, "staging"), nil
	}
}

// cacheDir mirrors cache.DefaultDir (kept separate so this package does
// not import the cache). It is used only to check that the staging directory
// does not overlap the cache, and to show the effective cache path.
func (e pathEnv) cacheDir() (string, error) {
	switch e.goos {
	case "windows":
		base := e.getenv("LOCALAPPDATA")
		if base == "" {
			return "", errors.New("%LOCALAPPDATA% is not set")
		}
		return filepath.Join(base, appDir, "cache"), nil
	case "darwin":
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, "Library", "Caches", appDir), nil
	default:
		if x := e.getenv("XDG_CACHE_HOME"); filepath.IsAbs(x) {
			return filepath.Join(x, appDir), nil
		}
		if e.home == "" {
			return "", errors.New("cannot find the home directory")
		}
		return filepath.Join(e.home, ".cache", appDir), nil
	}
}

// ResolveDir picks the config directory: the flag value if set, else the
// FRANKENMUX_CONFIG_DIR environment variable, else the OS default. The result
// is absolute.
func ResolveDir(flagValue string) (string, error) {
	dir := flagValue
	if dir == "" {
		dir = os.Getenv(EnvDir)
	}
	if dir == "" {
		return DefaultDir()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("config directory %q: %w", dir, err)
	}
	return abs, nil
}

// normalizePath checks one configured path and returns it cleaned. The empty
// string is allowed only when allowEmpty (it means "the OS default").
func normalizePath(in string, allowEmpty bool) (string, error) {
	if in == "" {
		if allowEmpty {
			return "", nil
		}
		return "", errors.New("empty path")
	}
	if strings.ContainsRune(in, 0) {
		return "", errors.New("path contains a NUL character")
	}
	if !filepath.IsAbs(in) {
		return "", fmt.Errorf("%q is not an absolute path (relative paths and ~ are not expanded)", in)
	}
	clean := filepath.Clean(in)
	if filepath.Dir(clean) == clean {
		return "", fmt.Errorf("%q is a filesystem root", in)
	}
	return clean, nil
}

// resolveExisting follows symbolic links in the part of p that exists and keeps
// the rest as written, so a staging directory reached through a link into a
// media root is still seen as inside it.
//
// Only "does not exist" lets it step up to the parent. Any other error (access
// denied, a stale network handle, an I/O error, a path through a file) means the
// real location of p is unknown, and it returns that error: a caller must not
// certify that p is clear of anything. A call into a hung network mount can still
// block inside the operating system; staging (M5) checks again before it writes.
func resolveExisting(p string) (string, error) {
	rest := ""
	cur := p
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			if rest != "" {
				// cur exists and the rest of the path hangs below it, so cur must be
				// a directory. Windows reports a path through a regular file as "not
				// found" rather than "not a directory", so the walk-up above cannot
				// tell the two apart; check the ancestor itself.
				fi, serr := os.Stat(r)
				if serr != nil {
					return "", serr
				}
				if !fi.IsDir() {
					return "", &fs.PathError{Op: "resolve", Path: p, Err: syscall.ENOTDIR}
				}
			}
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// lexicalForms returns the cleaned absolute-path forms of a media root entry
// that cannot be resolved or is not valid, for comparing without touching the
// file system: the entry as written, and the entry with surrounding white space
// removed (a stray space is the likeliest way a path stops being valid, and a
// false alarm only costs the user a different path). A relative entry is cleaned
// but not made absolute: what it is relative to is unknown, so it can only match
// a path written the same way.
func lexicalForms(entry string) []string {
	var out []string
	for _, c := range []string{entry, strings.TrimSpace(entry)} {
		if c == "" || strings.ContainsRune(c, 0) {
			continue
		}
		if f := filepath.Clean(c); !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// overlaps reports whether a and b are the same directory or one is inside the
// other. It errs on the side of "yes": Windows and macOS volumes are usually
// case-insensitive, so there the comparison folds case, and a false alarm only
// costs the user a different path. It returns an error, and no answer, when
// either path cannot be resolved (see resolveExisting).
func overlaps(goos, a, b string) (bool, error) {
	ra, err := resolveExisting(a)
	if err != nil {
		return false, err
	}
	rb, err := resolveExisting(b)
	if err != nil {
		return false, err
	}
	return overlapsResolved(goos, ra, rb), nil
}

// overlapsResolved compares two paths already passed through resolveExisting.
func overlapsResolved(goos, a, b string) bool {
	if goos == "windows" || goos == "darwin" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	return inside(a, b) || inside(b, a)
}

// inside reports whether child is parent or below it.
func inside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
