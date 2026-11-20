// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

const exportUsage = `usage: frankenmux export [--data-dir DIR] [--out FILE]

Write everything in frankenmux.db as one JSON document: stdout by default, or
FILE. The document has "export_schema_version" (the version of this layout, not
of the database) and lists its sources, pairs and decisions (with their evidence,
probes included) ordered by id, so exporting the same database twice gives the
same bytes. There is no export time in it.

FILE is written whole and then moved into place, so an interrupted export never
leaves half a file; an existing FILE is replaced. It must not be the database
or one of its sidecar files.

frankenmux.db lives in the per-user data directory (Linux: $XDG_DATA_HOME or
~/.local/share; Windows: %LOCALAPPDATA%\frankenmux\data; macOS: ~/Library/
Application Support; each in a frankenmux directory). Override it with --data-dir
or the FRANKENMUX_DATA_DIR environment variable. Like every command that reads
it, export creates an empty database there if none exists yet, and migrates an
older one (after taking a backup).
`

const dbUsage = `usage: frankenmux db path [--data-dir DIR]
       frankenmux db check [--data-dir DIR]

path   print the file name of frankenmux.db (nothing is created or opened).
check  open frankenmux.db the way every command does, then print its schema
       versions, min_reader and min_writer, journal mode, row counts and backups,
       and run SQLite's integrity and foreign-key checks. Nothing is repaired:
       the exit code is 1 when a check fails or the file cannot be used.

A frankenmux.db that is damaged or not ours is never renamed, recreated or
changed; the message names the file and the newest backup, if there is one.
Backups taken before each migration are in the backups directory next to the
database.
`

// storeClock is the clock frankenmux.db stamps rows with; nil means time.Now.
// Tests set it, because last_opened has a resolution of one second.
var storeClock func() time.Time

// sourceChecker and fingerprintHash are what the pair and queue commands check
// and hash files with. Tests replace them to count stats, cancel mid-scan, or
// stall a hash.
var (
	sourceChecker   = inventory.Checker{}
	fingerprintHash inventory.HashFunc
)

// openStore resolves the data directory and opens frankenmux.db, printing the
// reason on stderr when it cannot.
func openStore(ctx context.Context, dirFlag string, stderr io.Writer) (*store.Store, bool) {
	dir, err := store.ResolveDir(dirFlag)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: %v\n", err)
		return nil, false
	}
	s, err := store.Open(ctx, dir, store.Options{
		Warn: func(m string) { fmt.Fprintf(stderr, "frankenmux: warning: %s\n", m) },
		Now:  storeClock,
	})
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: cannot use %s: %v\n", filepath.Join(dir, store.DBName), err)
		return nil, false
	}
	return s, true
}

func exportCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "data directory (default: the OS per-user data directory; env FRANKENMUX_DATA_DIR)")
	out := fs.String("out", "", "write the JSON to this file instead of stdout")
	fs.Usage = func() { fmt.Fprint(stderr, exportUsage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	if *out != "" {
		if err := checkExportTarget(*out, s.Path()); err != nil {
			fmt.Fprintf(stderr, "frankenmux: %v\n", err)
			return 1
		}
	}
	ex, err := s.Export(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: export failed: %v\n", err)
		return 1
	}
	if *out == "" {
		if err := ex.WriteJSON(stdout); err != nil {
			fmt.Fprintf(stderr, "frankenmux: write export: %v\n", err)
			return 1
		}
		return 0
	}
	if err := writeFileAtomic(*out, ex.WriteJSON); err != nil {
		fmt.Fprintf(stderr, "frankenmux: write %s: %v\n", *out, err)
		return 1
	}
	fmt.Fprintf(stderr, "frankenmux: exported %d sources, %d pairs and %d decisions to %s\n", len(ex.Sources), len(ex.Pairs), len(ex.Decisions), *out)
	return 0
}

// checkExportTarget refuses an output file that is the database, one of its
// sidecar files, or its lock: an export must never be able to overwrite the
// data it is meant to protect.
func checkExportTarget(out, dbPath string) error {
	target, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(target); err == nil && fi.IsDir() {
		return fmt.Errorf("%s is a directory; give a file name", out)
	}
	for _, suffix := range []string{"", "-wal", "-shm", ".lock"} {
		p := dbPath + suffix
		if target == p {
			return fmt.Errorf("refusing to write the export over %s", p)
		}
		if a, errA := os.Stat(target); errA == nil {
			if b, errB := os.Stat(p); errB == nil && os.SameFile(a, b) {
				return fmt.Errorf("refusing to write the export over %s (%s is the same file)", p, out)
			}
		}
	}
	return nil
}

// writeFileAtomic writes through a temporary file in the destination's
// directory, syncs it, then renames it over the destination.
func writeFileAtomic(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".frankenmux-export-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := write(f); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

func dbCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "path" && args[0] != "check") {
		if len(args) > 0 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help") {
			fmt.Fprint(stderr, dbUsage)
			return 0
		}
		fmt.Fprint(stderr, dbUsage)
		return 2
	}
	sub := args[0]
	fs := flag.NewFlagSet("db "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := fs.String("data-dir", "", "data directory (default: the OS per-user data directory; env FRANKENMUX_DATA_DIR)")
	fs.Usage = func() { fmt.Fprint(stderr, dbUsage); fs.PrintDefaults() }
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}
	if sub == "path" {
		dir, err := store.ResolveDir(*dataDir)
		if err != nil {
			fmt.Fprintf(stderr, "frankenmux: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, filepath.Join(dir, store.DBName))
		return 0
	}
	s, ok := openStore(ctx, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	rep, err := s.Check(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: check failed: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, rep.String())
	if !rep.OK() {
		return 1
	}
	return 0
}
