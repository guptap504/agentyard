package sys

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// hold opens p as a program that lets others read it, and not replace it.
func hold(t *testing.T, p string) (letGo func()) {
	t.Helper()
	name, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func TestWriteWaitsForAFileInUse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("old"), 0o644)
	letGo := hold(t, p)
	time.AfterFunc(200*time.Millisecond, letGo)
	if err := WriteAtomic(p, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Errorf("it has %q", b)
	}
}

func TestWriteSaysAFileIsInUse(t *testing.T) {
	defer func(d time.Duration) { patience = d }(patience)
	patience = 100 * time.Millisecond
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	os.WriteFile(p, []byte("old"), 0o644)
	defer hold(t, p)()
	if err := WriteAtomic(p, []byte("new"), 0o644); !errors.Is(err, ErrInUse) || err.Error() != "f: another program has it open" {
		t.Errorf("got %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "old" {
		t.Errorf("it has %q", b)
	}
	if l, _ := os.ReadDir(dir); len(l) != 1 {
		t.Errorf("left %v", l)
	}
}

// A file that another program has to itself for a moment is still read.
func TestReadWaitsForAFileInUse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "f")
	os.WriteFile(p, []byte("kept"), 0o644)
	name, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(p); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("a plain read of a file in use: %v", err)
	}
	time.AfterFunc(200*time.Millisecond, func() { windows.CloseHandle(h) })
	if b, err := ReadAtomic(p); err != nil || string(b) != "kept" {
		t.Fatalf("%q %v", b, err)
	}
}

// A folder can't be moved while a file in it is open: a new one is once it
// isn't, and what never can be says why.
func TestMoveNewWaitsForAScanner(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "x.new"), filepath.Join(dir, "x")
	os.Mkdir(from, 0o755)
	p := filepath.Join(from, "f")
	os.WriteFile(p, []byte("new"), 0o644)
	letGo := hold(t, p)
	if err := os.Rename(from, to); err == nil {
		t.Fatal("it could be moved all the same")
	}
	time.AfterFunc(300*time.Millisecond, letGo)
	if err := MoveNew(from, to); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(to, "f")); string(b) != "new" {
		t.Errorf("it has %q", b)
	}
	defer func(d time.Duration) { moveFor = d }(moveFor)
	moveFor = 100 * time.Millisecond
	defer hold(t, filepath.Join(to, "f"))()
	if err := MoveNew(to, from); !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Errorf("got %v", err)
	}
}
