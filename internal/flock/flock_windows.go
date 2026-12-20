package flock

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// lockAt is the byte the lock covers: far past any content, because
// Windows' locks are mandatory, and a lock on the first byte would keep
// other processes from reading the file (a daemon's pid, say).
func lockAt() *windows.Overlapped { return &windows.Overlapped{OffsetHigh: 0x7fffffff} }

// TryLock takes f's exclusive lock without waiting: ErrBusy if another
// process holds it.
func TryLock(f *os.File) error {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, lockAt())
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return ErrBusy
	}
	return err
}

// Unlock releases it (closing f does too).
func Unlock(f *os.File) error {
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, lockAt())
}
