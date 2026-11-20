// SPDX-License-Identifier: GPL-3.0-or-later

package inventory

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
)

func partialOf(t *testing.T, path string) string {
	t.Helper()
	v, _, err := cache.ComputeFingerprint(ctx, path, cache.AlgoPartial)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestPrepareFingerprintsBothFilesReadOnlyAndRecordsThem(t *testing.T) {
	f := newFixture(t, 1)
	c := newCache(t)
	a, b := f.files[0][0], f.files[0][1]
	before := [2]snapshot{snap(t, a), snap(t, b)}
	p, _ := f.s.GetPair(ctx, f.ids[0])

	pr, err := Prepare(ctx, f.s, c, Checker{}, p)
	if err != nil {
		t.Fatal(err)
	}
	if after := [2]snapshot{snap(t, a), snap(t, b)}; after != before {
		t.Fatal("Prepare changed a media file")
	}
	for i, path := range []string{a, b} {
		fp := pr.Fingerprint[i]
		if fp.Algorithm != cache.AlgoPartial || fp.Value != partialOf(t, path) || fp.FromCache || pr.FingerprintErr[i] != nil {
			t.Fatalf("side %d: %+v %v", i, fp, pr.FingerprintErr[i])
		}
	}
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if got.A.Fingerprint != pr.Fingerprint[0].Value || got.B.Fingerprint != pr.Fingerprint[1].Value || got.A.FingerprintAlgorithm != cache.AlgoPartial {
		t.Fatalf("not recorded in frankenmux.db: %+v", got)
	}
	// The cache holds the fingerprints too: a second Prepare reads no content.
	pr2, err := Prepare(ctx, f.s, c, Checker{}, got)
	if err != nil || !pr2.Fingerprint[0].FromCache || !pr2.Fingerprint[1].FromCache {
		t.Fatalf("second prepare: %+v %v", pr2.Fingerprint, err)
	}
}

func TestPrepareWithoutCacheStillRecords(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	pr, err := Prepare(ctx, f.s, nil, Checker{}, p)
	if err != nil || pr.Fingerprint[0].Value != partialOf(t, f.files[0][0]) {
		t.Fatalf("%+v %v", pr, err)
	}
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if got.B.Fingerprint != partialOf(t, f.files[0][1]) {
		t.Fatalf("not recorded: %+v", got.B)
	}
}

func TestPrepareRefreshesAChangedSource(t *testing.T) {
	f := newFixture(t, 1)
	c := newCache(t)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	if _, err := Prepare(ctx, f.s, c, Checker{}, p); err != nil {
		t.Fatal(err)
	}
	old, _ := f.s.GetPair(ctx, f.ids[0])

	// B is replaced by different content of another size.
	if err := os.WriteFile(f.files[0][1], bytes.Repeat([]byte{9}, 77), 0o644); err != nil {
		t.Fatal(err)
	}
	q := f.build(t, nil)
	if q[0].B.File != FileChanged || q[0].A.File != FileOK {
		t.Fatalf("before: %v %v", q[0].A.File, q[0].B.File)
	}
	pr, err := Prepare(ctx, f.s, c, Checker{}, old)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Sources[1].File != FileChanged {
		t.Fatalf("Prepare must report what it found: %+v", pr.Sources[1])
	}
	now, _ := f.s.GetPair(ctx, f.ids[0])
	if now.B.Size != 77 || now.B.Fingerprint == old.B.Fingerprint || now.B.Fingerprint != partialOf(t, f.files[0][1]) {
		t.Fatalf("B not refreshed: %+v", now.B)
	}
	if now.A.Fingerprint != old.A.Fingerprint {
		t.Fatal("A was untouched and must keep its fingerprint")
	}
	if q := f.build(t, nil); q[0].B.File != FileOK {
		t.Fatalf("after: %v", q[0].B.File)
	}
}

func TestPrepareRefusesMissingOrUnavailableAndRecordsNothing(t *testing.T) {
	f := newFixture(t, 2)
	c := newCache(t)
	os.Remove(f.files[0][1])
	p, _ := f.s.GetPair(ctx, f.ids[0])
	_, err := Prepare(ctx, f.s, c, Checker{}, p)
	if !errors.Is(err, ErrSourceNotUsable) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing: %v", err)
	}
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if got.A.Fingerprint != "" || got.B.Fingerprint != "" {
		t.Fatalf("nothing may be recorded: %+v", got)
	}
	p2, _ := f.s.GetPair(ctx, f.ids[1])
	unreachable := Checker{Stat: func(path string) (cache.Identity, cache.Availability, error) {
		if path == f.files[1][0] {
			return cache.Identity{}, cache.Unreachable, errors.New("share not mounted")
		}
		return cache.Stat(path)
	}}
	if _, err := Prepare(ctx, f.s, c, unreachable, p2); !errors.Is(err, ErrSourceNotUsable) || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("unavailable: %v", err)
	}
}

func TestPrepareCancelledRecordsNothing(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Prepare(cctx, f.s, nil, Checker{}, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if got, _ := f.s.GetPair(ctx, f.ids[0]); got.A.Fingerprint != "" || got.B.Fingerprint != "" {
		t.Fatalf("recorded after cancel: %+v", got)
	}
}

func TestPrepareFingerprintFailureIsNotFatal(t *testing.T) {
	f := newFixture(t, 1)
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs an unreadable file")
	}
	if err := os.Chmod(f.files[0][0], 0); err != nil {
		t.Fatal(err)
	}
	p, _ := f.s.GetPair(ctx, f.ids[0])
	pr, err := Prepare(ctx, f.s, nil, Checker{}, p)
	if err != nil {
		t.Fatal(err)
	}
	if pr.FingerprintErr[0] == nil || pr.Fingerprint[0].Value != "" || pr.FingerprintErr[1] != nil {
		t.Fatalf("%+v %v", pr.Fingerprint, pr.FingerprintErr)
	}
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if got.A.Fingerprint != "" || got.B.Fingerprint == "" {
		t.Fatalf("%+v", got)
	}
}

// --- comparator lookup and launch ---

func exe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocateComparatorOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	root := t.TempDir()
	binDir, pathDir := filepath.Join(root, "bin dir 映画"), filepath.Join(root, "onpath")
	os.MkdirAll(binDir, 0o755)
	os.MkdirAll(pathDir, 0o755)
	self := exe(t, binDir, "frankenmux")
	onPath := exe(t, pathDir, ComparatorName)
	lookPath := func(name string) (string, error) {
		if name == ComparatorName {
			return onPath, nil
		}
		return "", errors.New("not found")
	}
	env := Env{Executable: func() (string, error) { return self, nil }, LookPath: lookPath}

	// Not next to the executable: PATH.
	if got, err := env.LocateComparator(""); err != nil || got != onPath {
		t.Fatalf("PATH: %q %v", got, err)
	}
	// Next to the executable wins over PATH.
	beside := exe(t, binDir, ComparatorName)
	if got, err := env.LocateComparator(""); err != nil || got != beside {
		t.Fatalf("beside: %q %v", got, err)
	}
	// A file that is not executable is not a comparator.
	os.Chmod(beside, 0o644)
	if got, _ := env.LocateComparator(""); got != onPath {
		t.Fatalf("non-executable beside: %q", got)
	}
	os.Chmod(beside, 0o755)
	// A symlinked frankenmux finds the comparator next to the real binary.
	linkDir := filepath.Join(root, "links")
	os.MkdirAll(linkDir, 0o755)
	link := filepath.Join(linkDir, "frankenmux")
	if err := os.Symlink(self, link); err != nil {
		t.Fatal(err)
	}
	envLink := Env{Executable: func() (string, error) { return link, nil }, LookPath: func(string) (string, error) { return "", errors.New("no") }}
	if got, err := envLink.LocateComparator(""); err != nil || got != beside {
		t.Fatalf("via symlink: %q %v", got, err)
	}
	// An explicit override is used as given.
	other := exe(t, root, "my comparator")
	envOverride := Env{LookPath: func(n string) (string, error) { return n, nil }}
	if got, err := envOverride.LocateComparator(other); err != nil || got != other {
		t.Fatalf("override: %q %v", got, err)
	}
	if _, err := (Env{}).LocateComparator(filepath.Join(root, "nope")); !errors.Is(err, ErrComparatorNotFound) {
		t.Fatalf("bad override: %v", err)
	}
	// Nowhere: a clear error that says where it looked and how to get one.
	none := Env{Executable: func() (string, error) { return filepath.Join(root, "empty", "frankenmux"), nil },
		LookPath: func(string) (string, error) { return "", errors.New("no") }}
	_, err := none.LocateComparator("")
	if !errors.Is(err, ErrComparatorNotFound) || !strings.Contains(err.Error(), "make wipe") || !strings.Contains(err.Error(), "PATH") {
		t.Fatalf("not found: %v", err)
	}
	// Windows adds .exe.
	winDir := filepath.Join(root, "win")
	os.MkdirAll(winDir, 0o755)
	winExe := exe(t, winDir, ComparatorName+".exe")
	envWin := Env{GOOS: "windows", Executable: func() (string, error) { return filepath.Join(winDir, "frankenmux.exe"), nil },
		LookPath: func(string) (string, error) { return "", errors.New("no") }}
	if got, err := envWin.LocateComparator(""); err != nil || got != winExe {
		t.Fatalf("windows: %q %v", got, err)
	}
}

// recorder writes a shell script that records its arguments, one per line.
func recorder(t *testing.T, dir string, exit int) (script, out string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake comparator")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	out = filepath.Join(dir, "argv.txt")
	script = filepath.Join(dir, "fake comparator")
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > '" + out + "'\necho from-comparator\necho err-from-comparator >&2\nexit " + string(rune('0'+exit)) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script, out
}

func TestStartPassesArgumentsVerbatimDetachedAndWaiting(t *testing.T) {
	dir := workDir(t)
	script, out := recorder(t, dir, 0)
	args := []string{"/m/a b/Ünï 映画 $(touch pwned) ;&|.mkv", "/m/-leading dash.mkv"}

	// Detached: returns without waiting; the comparator does its work on its own.
	if _, err := Start(script, args, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var got []byte
	for time.Now().Before(deadline) {
		if got, _ = os.ReadFile(out); len(got) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if string(got) != args[0]+"\n"+args[1]+"\n" {
		t.Fatalf("argv: %q", got)
	}
	if _, err := os.Stat("pwned"); err == nil {
		t.Fatal("a shell interpreted an argument")
	}

	// Waiting: output is connected and the exit status is reported.
	os.Remove(out)
	var so, se bytes.Buffer
	proc, err := Start(script, args, true, &so, &se)
	if err != nil {
		t.Fatal(err)
	}
	if err := proc.Wait(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	if so.String() != "from-comparator\n" || se.String() != "err-from-comparator\n" {
		t.Fatalf("output %q %q", so.String(), se.String())
	}
	if b, _ := os.ReadFile(out); string(b) != args[0]+"\n"+args[1]+"\n" {
		t.Fatalf("argv: %q", b)
	}
	failing, _ := recorder(t, t.TempDir(), 3)
	proc, err = Start(failing, args, true, &so, &se)
	if err != nil {
		t.Fatal(err)
	}
	err = proc.Wait(ctx, time.Second)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 {
		t.Fatalf("exit status: %v", err)
	}
}

func TestStartReportsAProgramThatCannotStart(t *testing.T) {
	if _, err := Start(filepath.Join(t.TempDir(), "nope"), nil, false, nil, nil); err == nil {
		t.Fatal("start failure not reported")
	}
	if _, err := Start(filepath.Join(t.TempDir(), "nope"), nil, true, nil, nil); err == nil {
		t.Fatal("start failure not reported (wait)")
	}
}

// shell writes an executable sh script with the given body.
func shell(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script as the fake comparator")
	}
	p := filepath.Join(t.TempDir(), "fake")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWaitCancelledInterruptsAndReapsTheComparator(t *testing.T) {
	proc, err := Start(shell(t, "exec sleep 30"), nil, true, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if err := proc.Wait(cctx, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("took %v: the interrupt was not forwarded", time.Since(start))
	}
	if proc.cmd.ProcessState == nil {
		t.Fatal("the comparator was not reaped")
	}
}

func TestWaitCancelledKillsAComparatorThatIgnoresTheInterrupt(t *testing.T) {
	proc, err := Start(shell(t, "trap '' INT TERM\nwhile :; do sleep 0.05; done"), nil, true, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(150*time.Millisecond, cancel)
	if err := proc.Wait(cctx, 200*time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if proc.cmd.ProcessState == nil {
		t.Fatal("not reaped")
	}
}

func TestDetachedStartIgnoresTheCallersContext(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	proc, err := Start(shell(t, "sleep 0.3; touch '"+marker+"'"), nil, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := proc.Wait(cctx, time.Second); err != nil {
		t.Fatalf("Wait on a detached comparator must return nil at once: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the detached comparator was stopped with the context")
}

// --- background fingerprinting ---

func TestStartFingerprintingReturnsWhileAHashIsBlocked(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	srcs, err := CheckPair(Checker{}, p)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	hash := func(ctx context.Context, c *cache.Cache, path string) (Fingerprint, cache.Identity, error, error) {
		if path == srcs[1].Source.Path {
			<-release // B's disk is stalled
		}
		return DefaultHash(ctx, c, path)
	}
	started := make(chan *Fingerprinting)
	go func() { started <- StartFingerprinting(ctx, f.s, nil, hash, srcs) }()
	var job *Fingerprinting
	select {
	case job = <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("StartFingerprinting waited for a stalled hash")
	}
	// A is recorded while B is still blocked.
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, _ := f.s.GetPair(ctx, f.ids[0])
		if got.A.Fingerprint != "" {
			if got.B.Fingerprint != "" {
				t.Fatal("B recorded before its hash finished")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("A was not recorded while B was stalled")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	pr := job.Wait()
	if !pr.Recorded[0] || !pr.Recorded[1] || pr.FingerprintErr != [2]error{} {
		t.Fatalf("%+v", pr)
	}
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if got.B.Fingerprint != partialOf(t, f.files[0][1]) {
		t.Fatalf("B: %+v", got.B)
	}
}

func TestFingerprintingRecordsTheIdentityTheHashWasComputedAt(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	srcs, _ := CheckPair(Checker{}, p)
	// B changes after it was checked and before it is hashed.
	if err := os.WriteFile(f.files[0][1], bytes.Repeat([]byte{5}, 321), 0o644); err != nil {
		t.Fatal(err)
	}
	pr := StartFingerprinting(ctx, f.s, nil, nil, srcs).Wait()
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if !pr.Recorded[1] || got.B.Size != 321 || got.B.Fingerprint != partialOf(t, f.files[0][1]) {
		t.Fatalf("the value and the identity must belong together: %+v %+v", pr, got.B)
	}
}

func TestFingerprintingDoesNotRecordAFailedOrChangedHash(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	srcs, _ := CheckPair(Checker{}, p)
	hash := func(ctx context.Context, c *cache.Cache, path string) (Fingerprint, cache.Identity, error, error) {
		if path == srcs[0].Source.Path {
			return Fingerprint{}, cache.Identity{}, nil, cache.ErrChangedDuringRead
		}
		return DefaultHash(ctx, c, path)
	}
	pr := StartFingerprinting(ctx, f.s, nil, hash, srcs).Wait()
	got, _ := f.s.GetPair(ctx, f.ids[0])
	if pr.Recorded[0] || !errors.Is(pr.FingerprintErr[0], cache.ErrChangedDuringRead) || got.A.Fingerprint != "" {
		t.Fatalf("A: %+v %+v", pr, got.A)
	}
	if !pr.Recorded[1] || got.B.Fingerprint == "" {
		t.Fatalf("B must still be recorded: %+v", got.B)
	}
}

func TestFingerprintingCancelledFinishesWithoutTheStalledRead(t *testing.T) {
	f := newFixture(t, 1)
	p, _ := f.s.GetPair(ctx, f.ids[0])
	srcs, _ := CheckPair(Checker{}, p)
	block := make(chan struct{})
	defer close(block)
	hash := func(context.Context, *cache.Cache, string) (Fingerprint, cache.Identity, error, error) {
		<-block // an uninterruptible read
		return Fingerprint{}, cache.Identity{}, nil, errors.New("late")
	}
	cctx, cancel := context.WithCancel(ctx)
	job := StartFingerprinting(cctx, f.s, nil, hash, srcs)
	time.AfterFunc(50*time.Millisecond, cancel)
	done := make(chan Prepared)
	go func() { done <- job.Wait() }()
	select {
	case pr := <-done:
		if !errors.Is(pr.FingerprintErr[0], context.Canceled) || !errors.Is(pr.FingerprintErr[1], context.Canceled) {
			t.Fatalf("%+v", pr.FingerprintErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Wait hung on a stalled read after cancel")
	}
	if got, _ := f.s.GetPair(ctx, f.ids[0]); got.A.Fingerprint != "" || got.B.Fingerprint != "" {
		t.Fatalf("recorded after cancel: %+v", got)
	}
}
