//go:build !windows

package projectfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// soon fails the test if f waits.
func soon(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waits on a named pipe", what)
	}
}

// An agent's named pipe is refused, not waited for.
func TestPipes(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("pipe", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"pipe", "link"} {
		soon(t, "Read "+p, func() {
			if _, err := f.Read(p); err == nil || !strings.Contains(err.Error(), "isn't a regular file") {
				t.Errorf("read %s: %v", p, err)
			}
		})
		soon(t, "List "+p, func() {
			if _, err := f.List(p); err == nil {
				t.Errorf("listed %s", p)
			}
		})
		soon(t, "ReadSmall "+p, func() {
			if _, err := ReadSmall(dir, p, 100); !errors.Is(err, errNotRegular) {
				t.Errorf("ReadSmall %s: %v", p, err)
			}
		})
		soon(t, "ReadSmallAt "+p, func() {
			if _, err := ReadSmallAt(filepath.Join(dir, p), 100); !errors.Is(err, errNotRegular) {
				t.Errorf("ReadSmallAt %s: %v", p, err)
			}
		})
	}
}

func TestReadSmall(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	for p, s := range map[string]string{filepath.Join(dir, "a"): "12345", filepath.Join(out, "key"): "secret"} {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(out, "key"), filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadSmall(dir, "a", 5); err != nil || string(b) != "12345" {
		t.Errorf("%q, %v", b, err)
	}
	if _, err := ReadSmall(dir, "a", 4); err == nil {
		t.Error("read a file larger than its limit")
	}
	if _, err := ReadSmall(dir, "none", 5); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	if b, err := ReadSmall(dir, "out", 50); err == nil {
		t.Errorf("read %q outside the folder", b)
	}
}
