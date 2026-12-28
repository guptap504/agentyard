package sys

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// patience is how long a file in use is tried again: a virus scanner, the
// search index or a sync program has each new file open for a moment.
var patience = time.Second

func rename(root *os.Root, from, to string) error {
	return whenFree(func() error { return root.Rename(from, to) }, func() (os.FileInfo, error) { return root.Stat(to) }, to)
}

// ReplaceFile is os.Rename over a file that another program may have open.
func ReplaceFile(from, to string) error { return ReplaceFileIf(from, to, func() error { return nil }) }

// ReplaceFileIf is ReplaceFile unless ok, asked just before each try, returns
// an error: who has the file open may be writing it.
func ReplaceFileIf(from, to string, ok func() error) error {
	return whenFree(func() error {
		if err := ok(); err != nil {
			return err
		}
		return os.Rename(from, to)
	}, func() (os.FileInfo, error) { return os.Stat(to) }, to)
}

func whenFree(rename func() error, stat func() (os.FileInfo, error), to string) error {
	end := time.Now().Add(patience)
	for {
		err := rename()
		if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
		if fi, serr := stat(); serr != nil || !fi.Mode().IsRegular() || fi.Mode()&0o200 == 0 {
			return err // not for being in use
		}
		if time.Now().After(end) {
			return fmt.Errorf("%s: %w", filepath.Base(to), ErrInUse)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
