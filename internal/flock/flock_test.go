package flock

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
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
	if err := TryLock(b); !errors.Is(err, ErrBusy) {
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
