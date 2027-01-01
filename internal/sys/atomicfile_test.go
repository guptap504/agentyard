package sys_test

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/testkit"
)

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	p := filepath.Join(dir, "f")
	if err := sys.WriteAtomic(p, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o644)
	if err := sys.WriteAtomic(p, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	b, _ := os.ReadFile(p)
	if string(b) != "two" || (testkit.UnixModes && fi.Mode().Perm() != 0o600) {
		t.Errorf("%q %v", b, fi.Mode())
	}
	if d, _ := os.Stat(dir); testkit.UnixModes && d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp files left: %v", entries)
	}
}

func TestWriteReplacesSymlink(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "target")
	os.WriteFile(target, []byte("host"), 0o600)
	os.Symlink(target, filepath.Join(dir, "f"))
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	if _, ok, err := sys.ReadRegular(root, "f"); ok || err != nil {
		t.Errorf("read a symlink: ok=%v err=%v", ok, err)
	}
	if err := sys.WriteAtomicIn(root, "f", []byte("guest"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(target); string(b) != "host" {
		t.Errorf("wrote through the link: %q", b)
	}
	if b, ok, _ := sys.ReadRegular(root, "f"); !ok || string(b) != "guest" {
		t.Errorf("f = %q %v", b, ok)
	}
}

// ReadAtomic is a plain read where nothing is in the way, and says at once
// that a file isn't there.
func TestReadAtomic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	start := time.Now()
	if _, err := sys.ReadAtomic(p); !errors.Is(err, os.ErrNotExist) || time.Since(start) > 500*time.Millisecond {
		t.Fatalf("a missing file: %v after %v", err, time.Since(start))
	}
	if err := sys.WriteAtomic(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := sys.ReadAtomic(p); err != nil || string(b) != "x" {
		t.Fatalf("%q %v", b, err)
	}
	if _, err := sys.ReadAtomic(filepath.Dir(p)); err == nil || time.Since(start) > 900*time.Millisecond {
		t.Fatalf("a folder: %v after %v", err, time.Since(start))
	}
}

// A file is removed also while it's being written, and while it's read.
func TestRemoveWhileInUse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	end := time.Now().Add(time.Second)
	var busy sync.WaitGroup
	for _, do := range []func(){
		func() { _ = sys.WriteAtomic(p, []byte("x"), 0o600) },
		func() { _, _ = os.ReadFile(p) },
	} {
		busy.Go(func() {
			for time.Now().Before(end) {
				do()
				time.Sleep(time.Millisecond)
			}
		})
	}
	for time.Now().Before(end) {
		if err := sys.Remove(p); err != nil {
			t.Error(err)
			break
		}
	}
	busy.Wait()
	if err := errors.Join(sys.Remove(p), sys.Remove(p)); err != nil {
		t.Errorf("one that's gone: %v", err)
	}
}
