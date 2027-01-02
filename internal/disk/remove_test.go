package disk

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

// A program that still writes into the folder makes a delete of it fail a few
// times.
func TestGoneTriesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		busy, n := errors.New("directory not empty"), 0
		f := files{func(name string) error {
			if name == "x" {
				if n++; n < 4 {
					return busy
				}
			}
			return nil
		}, func(_, _ string) error { return errors.New("in use") }}
		if err := gone(f, "x"); err != nil || n != 4 {
			t.Errorf("%v after %d tries", err, n)
		}
		f.remove = func(string) error { return busy }
		if err := gone(f, "x"); err != busy {
			t.Errorf("one that never stops: %v", err)
		}
	})
}

func TestGoneGivesUpAtOnceWhereItMayNot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there it may be a file in use")
	}
	n := 0
	f := files{func(string) error { n++; return fs.ErrPermission }, func(_, _ string) error { t.Error("renamed"); return nil }}
	if err := gone(f, "x"); err == nil || n != 1 {
		t.Errorf("%v after %d tries", err, n)
	}
}

// One that goes on writing for as long as the folder is there, as a shell's
// writer of completions does, doesn't keep it from being deleted.
func TestGoneUnderAWriter(t *testing.T) {
	writers, pause := 4, time.Duration(0)
	if runtime.GOOS == "windows" { // with a file open at every moment nothing can be done there
		writers, pause = 1, 2*time.Millisecond
	}
	for range 5 {
		top := t.TempDir()
		dir := filepath.Join(top, "web", "cache")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		stop, done := make(chan struct{}), make(chan struct{})
		for w := range writers {
			go func() {
				defer func() { done <- struct{}{} }()
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
						os.WriteFile(filepath.Join(dir, strconv.Itoa(w)+"-"+strconv.Itoa(i%500)), nil, 0o644)
						time.Sleep(pause)
					}
				}
			}()
		}
		time.Sleep(20 * time.Millisecond)
		r, err := os.OpenRoot(top)
		if err != nil {
			t.Fatal(err)
		}
		err = GoneIn(r, "web")
		left, _ := os.ReadDir(top)
		close(stop)
		for range writers {
			<-done
		}
		r.Close()
		if err != nil || len(left) != 0 {
			t.Fatalf("%v, and %v is left", err, left)
		}
	}
}
