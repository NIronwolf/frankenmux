// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/inventory"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
)

func pairOpen(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs, dataDir := newFlags("pair open", stderr, pairUsage)
	wait := fs.Bool("wait", false, "wait for the comparator to exit and show its output (default: start it detached and return)")
	comparator := fs.String("comparator", "", "comparator program (default: frankenmux-wipe next to this program, then on PATH)")
	noCache := fs.Bool("no-cache", false, "do not store the fingerprints in the probe cache (they are still stored in frankenmux.db)")
	cacheDir := fs.String("cache-dir", "", "cache directory (default: the OS per-user cache; env FRANKENMUX_CACHE_DIR)")
	configDir := fs.String("config-dir", "", "config directory whose settings.json lists the media roots the cache must stay out of (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	pos, code, ok := parse(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return 2
	}
	id, err := parsePairID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "frankenmux: pair open: %v\n", err)
		return 2
	}
	// Opening the stores is quick and not worth interrupting; a Ctrl-C then
	// stops the fingerprinting, which is next, before anything is recorded.
	setup := context.WithoutCancel(ctx)
	s, ok := openStore(setup, *dataDir, stderr)
	if !ok {
		return 1
	}
	defer s.Close()
	p, err := s.GetPair(setup, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fmt.Fprintf(stderr, "frankenmux: pair open: no pair with id %d\n", id)
		} else {
			fmt.Fprintf(stderr, "frankenmux: pair open: %v\n", err)
		}
		return 1
	}
	var c *cache.Cache
	if !*noCache {
		if c = openCache(setup, *cacheDir, *configDir, stderr); c != nil {
			defer c.Close()
		}
	}
	srcs, err := inventory.CheckPair(sourceChecker, p)
	switch {
	case errors.Is(err, inventory.ErrSourceNotUsable):
		fmt.Fprintf(stderr, "frankenmux: pair open: pair %d was not opened: %v\n", id, err)
		return 1
	case ctx.Err() != nil:
		fmt.Fprintf(stderr, "frankenmux: pair open: cancelled; pair %d was not marked opened\n", id)
		return 130
	case err != nil:
		fmt.Fprintf(stderr, "frankenmux: pair open: %v\n", err)
		return 1
	}

	// Playback never waits for fingerprinting (ADR 0003 decision 9): the
	// comparator starts first; the two files are hashed, read-only, while it
	// runs, and each fingerprint is recorded against the identity it was
	// computed at.
	path, err := inventory.Env{}.LocateComparator(*comparator)
	var proc *inventory.Process
	if err == nil {
		if proc, err = inventory.Start(path, []string{p.A.Path, p.B.Path}, *wait, stdout, stderr); err != nil {
			err = fmt.Errorf("cannot run %s: %w", quoteText(path), err)
		}
	}
	launchErr := err
	fp := inventory.StartFingerprinting(ctx, s, c, fingerprintHash, srcs)
	markErr := s.MarkPairOpened(setup, id)

	var waitErr error
	if launchErr == nil {
		if *wait {
			waitErr = proc.Wait(ctx, inventory.StopGrace)
		} else {
			fmt.Fprintf(stdout, "pair %d opened; started %s\n", id, quoteText(path))
			fmt.Fprint(stdout, "fingerprinting… ")
		}
	}
	prep := fp.Wait()
	if launchErr == nil && !*wait {
		if ctx.Err() != nil {
			fmt.Fprintln(stdout, "stopped")
		} else {
			fmt.Fprintln(stdout, "done")
		}
	}
	reportFingerprints(stdout, stderr, prep)

	switch {
	case markErr != nil:
		fmt.Fprintf(stderr, "frankenmux: pair open: record last opened: %v\n", markErr)
		return 1
	case launchErr != nil:
		fmt.Fprintf(stderr, "frankenmux: pair open: %v\npair %d is marked opened\n", launchErr, id)
		return 1
	case ctx.Err() != nil:
		if *wait {
			fmt.Fprintf(stderr, "frankenmux: pair open: interrupted; %s was stopped; pair %d is marked opened\n", quoteText(path), id)
		} else {
			fmt.Fprintf(stderr, "frankenmux: pair open: interrupted while fingerprinting; the comparator keeps running; pair %d is marked opened\n", id)
		}
		return 130
	case waitErr != nil:
		var ee interface{ ExitCode() int }
		if errors.As(waitErr, &ee) {
			fmt.Fprintf(stderr, "frankenmux: pair open: %s exited with status %d\n", quoteText(path), ee.ExitCode())
		} else {
			fmt.Fprintf(stderr, "frankenmux: pair open: %s: %v\n", quoteText(path), waitErr)
		}
		return 1
	}
	if *wait {
		fmt.Fprintf(stdout, "pair %d opened; %s exited\n", id, quoteText(path))
	}
	return 0
}

// reportFingerprints prints what the fingerprinting job found and recorded.
func reportFingerprints(stdout, stderr io.Writer, prep inventory.Prepared) {
	for _, w := range prep.Warnings {
		fmt.Fprintf(stderr, "frankenmux: warning: %s\n", w)
	}
	for i, role := range []string{"A", "B"} {
		st := prep.Sources[i]
		switch {
		case prep.FingerprintErr[i] != nil:
			fmt.Fprintf(stderr, "frankenmux: warning: no fingerprint for %s %s, nothing recorded: %v\n", role, quoteText(st.Source.Path), prep.FingerprintErr[i])
		case prep.Recorded[i]:
			if st.File == inventory.FileChanged {
				fmt.Fprintf(stdout, "%s changed since it was recorded (%s differ); its identity and fingerprint are updated\n",
					role, strings.Join(st.ChangedBy, ", "))
			}
			fmt.Fprintf(stdout, "%s fingerprint %s %s\n", role, prep.Fingerprint[i].Algorithm, prep.Fingerprint[i].Value[:12]+"…")
		}
	}
}
