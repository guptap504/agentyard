package disk

import (
	"errors"
	"io/fs"
	"runtime"
	"testing"
	"testing/synctest"
)

// A program that still writes into the folder makes a delete of it fail a few
// times.
func TestGoneTriesAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		busy, n := errors.New("directory not empty"), 0
		if err := Gone(func() error {
			if n++; n < 4 {
				return busy
			}
			return nil
		}); err != nil || n != 4 {
			t.Errorf("%v after %d tries", err, n)
		}
		if err := Gone(func() error { return busy }); err != busy {
			t.Errorf("one that never stops: %v", err)
		}
	})
}

func TestGoneGivesUpAtOnceWhereItMayNot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("there it may be a file in use")
	}
	n := 0
	if err := Gone(func() error { n++; return fs.ErrPermission }); err == nil || n != 1 {
		t.Errorf("%v after %d tries", err, n)
	}
}
