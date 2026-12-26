package sys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A second handle on the file can't take the lock until the first lets go.
func TestTryLock(t *testing.T) {
	p := filepath.Join(t.TempDir(), "lock")
	a, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := TryLock(a); err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if err := TryLock(b); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock while held = %v, want ErrBusy", err)
	}
	if err := Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err := TryLock(b); err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
}

// A locked file can still be read (the daemon's pid, for stop and the
// "already running" message): on Windows a lock is mandatory for the
// bytes it covers.
func TestLockedFileReads(t *testing.T) {
	p := filepath.Join(t.TempDir(), "pid")
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := TryLock(f); err != nil {
		t.Fatal(err)
	}
	f.WriteAt([]byte("4242"), 0)
	if b, err := os.ReadFile(p); err != nil || string(b) != "4242" {
		t.Errorf("read %q, %v", b, err)
	}
}

// twoHandles opens one lock file twice, as two processes would.
func twoHandles(t *testing.T) (a, b *os.File) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "lock")
	a, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	b, err = os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return a, b
}

// Lock waits for the holder to let go, and gives up with ctx's error when
// ctx ends first.
func TestLock(t *testing.T) {
	a, b := twoHandles(t)
	if err := Lock(context.Background(), a, time.Millisecond); err != nil {
		t.Fatalf("a free lock: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() { got <- Lock(ctx, b, time.Millisecond) }()
	select {
	case err := <-got:
		t.Fatalf("Lock came back while the lock was held: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if err := Unlock(a); err != nil {
		t.Fatal(err)
	}
	if err := <-got; err != nil {
		t.Fatalf("after the holder let go: %v", err)
	}
	cancel()

	// b holds it now: a cancelled wait says so with ctx's error.
	ctx, cancel = context.WithCancel(context.Background())
	go func() { got <- Lock(ctx, a, time.Millisecond) }()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v, want context.Canceled", err)
	}
	// A ctx that has ended already still gets its one try.
	if err := Unlock(b); err != nil {
		t.Fatal(err)
	}
	if err := Lock(ctx, a, time.Millisecond); err != nil {
		t.Fatalf("one try with an ended ctx: %v", err)
	}
}

// LockWithin says ErrLocked when time is up, and tries once even with no
// time at all.
func TestLockWithin(t *testing.T) {
	a, b := twoHandles(t)
	if err := LockWithin(a, 0, time.Millisecond); err != nil {
		t.Fatalf("a free lock, no time: %v", err)
	}
	start := time.Now()
	if err := LockWithin(b, 40*time.Millisecond, time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("held past the wait = %v, want ErrLocked", err)
	}
	if d := time.Since(start); d < 40*time.Millisecond {
		t.Errorf("gave up after %v, before its 40ms", d)
	}
	let := make(chan error, 1)
	time.AfterFunc(20*time.Millisecond, func() { let <- Unlock(a) })
	if err := LockWithin(b, 5*time.Second, time.Millisecond); err != nil {
		t.Fatalf("let go within the wait: %v", err)
	}
	if err := <-let; err != nil {
		t.Fatal(err)
	}
}
