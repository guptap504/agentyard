//go:build unix

package rexhome

import (
	"errors"
	"syscall"
)

// Alive reports whether pid runs (EPERM: it does, as someone else).
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
