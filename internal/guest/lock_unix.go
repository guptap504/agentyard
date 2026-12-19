//go:build unix

package guest

import (
	"os"
	"syscall"
)

var errBusy = syscall.EWOULDBLOCK

// tryLock takes f's exclusive lock without waiting.
func tryLock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
