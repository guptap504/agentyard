//go:build unix

package flock

import (
	"errors"
	"os"
	"syscall"
)

// TryLock takes f's exclusive lock without waiting: ErrBusy if another
// process holds it.
func TryLock(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}

// Unlock releases it (closing f does too).
func Unlock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
