// SPDX-License-Identifier: GPL-3.0-or-later

package filelock

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestAcquireExcludesAndReleaseFrees(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	a, err := Acquire(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Acquire(short, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a held lock must time out the second taker, got %v", err)
	}

	got := make(chan error, 1)
	go func() {
		b, err := Acquire(context.Background(), path)
		if err == nil {
			err = b.Release()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("second Acquire returned while the lock was held: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := a.Release(); err != nil {
		t.Fatal(err)
	}
	if err := a.Release(); err != nil {
		t.Fatalf("a second Release must be harmless: %v", err)
	}
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter never got the lock after Release")
	}
	var nilLock *Lock
	if err := nilLock.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestCancelledContextDoesNotLeakTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l, err := Acquire(ctx, path); err == nil {
		// An uncontended lock may be taken before the context is looked at;
		// either way it must be releasable.
		l.Release()
	} else if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	l, err := Acquire(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	l.Release()
}

// TestHolderProcess is the child of TestLockExcludesAnotherProcess: it takes the
// lock, says so, and holds it until its stdin closes.
func TestHolderProcess(t *testing.T) {
	path := os.Getenv("FRANKENMUX_TEST_LOCK_PATH")
	if path == "" {
		t.Skip("helper for TestLockExcludesAnotherProcess")
	}
	l, err := Acquire(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout.WriteString("locked\n")
	io.Copy(io.Discard, os.Stdin)
	l.Release()
}

func TestLockExcludesAnotherProcess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHolderProcess$")
	cmd.Env = append(os.Environ(), "FRANKENMUX_TEST_LOCK_PATH="+path)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); cmd.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("child did not lock: %q %v", line, err)
	}

	short, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := Acquire(short, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the lock held by another process must exclude this one, got %v", err)
	}

	stdin.Close() // the child releases and exits; the OS drops the lock either way
	long, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	l, err := Acquire(long, path)
	if err != nil {
		t.Fatalf("the lock must be free once the holder is gone: %v", err)
	}
	l.Release()
}
