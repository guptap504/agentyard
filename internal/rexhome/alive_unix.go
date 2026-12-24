//go:build unix

package rexhome

import (
	"errors"
	"syscall"
)

// Alive reports whether pid runs (EPERM: it does, as someone else). One that
// has ended and waits for its parent to hear of it doesn't: in a container
// whose first process never does, it waits for good.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return (err == nil || errors.Is(err, syscall.EPERM)) && !zombie(pid)
}
