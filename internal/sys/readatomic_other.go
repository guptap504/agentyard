//go:build !windows

package sys

import (
	"errors"
	"io/fs"
	"os"
)

// ReadAtomic is os.ReadFile; on Windows, of a file that WriteAtomic may be
// replacing just now.
func ReadAtomic(name string) ([]byte, error) { return os.ReadFile(name) }

// WhileFree is what read makes of the file name, for a read other than
// ReadAtomic's.
func WhileFree(_ string, read func() ([]byte, error)) ([]byte, error) { return read() }

// Remove deletes a file. One that isn't there is fine.
func Remove(name string) error {
	if err := os.Remove(name); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
