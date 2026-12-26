package sys

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// ReadAtomic is os.ReadFile of a file that WriteAtomic may be replacing
// just now: for the moment of the replacement, and while a scanner has a
// new file to itself, Windows refuses to open it.
func ReadAtomic(name string) ([]byte, error) {
	end := time.Now().Add(patience)
	for {
		b, err := os.ReadFile(name)
		if err == nil || !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return b, err
		}
		if fi, serr := os.Stat(name); serr != nil || !fi.Mode().IsRegular() || time.Now().After(end) {
			return b, err // not for being in use, or in use for too long
		}
		time.Sleep(5 * time.Millisecond)
	}
}
