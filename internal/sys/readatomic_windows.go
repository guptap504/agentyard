package sys

import (
	"errors"
	"io/fs"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// ReadAtomic is os.ReadFile of a file that WriteAtomic may be replacing
// just now: for the moment of the replacement, and while a scanner has a
// new file to itself, Windows refuses to open it.
func ReadAtomic(name string) ([]byte, error) {
	return WhileFree(name, func() ([]byte, error) { return os.ReadFile(name) })
}

// WhileFree is what read makes of the file name, tried again as ReadAtomic
// does, for a read other than its.
func WhileFree(name string, read func() ([]byte, error)) ([]byte, error) {
	end := time.Now().Add(patience)
	for {
		b, err := read()
		if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return b, err
		}
		if fi, serr := os.Stat(name); serr != nil || !fi.Mode().IsRegular() || time.Now().After(end) {
			return b, err // not for being in use, or in use for too long
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Remove deletes a file that may be in use just now, such as one WriteAtomic
// is replacing: Windows refuses it for that moment. One that isn't there is
// fine.
func Remove(name string) error {
	for end := time.Now().Add(patience); ; time.Sleep(5 * time.Millisecond) {
		err := os.Remove(name)
		switch {
		case err == nil || errors.Is(err, fs.ErrNotExist):
			return nil
		case !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION), time.Now().After(end):
			return err
		}
	}
}
