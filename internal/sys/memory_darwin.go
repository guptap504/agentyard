//go:build darwin

package sys

import "golang.org/x/sys/unix"

func memoryNow() (Memory, bool) { return Memory{}, false }

// MemoryShort reports whether little memory is left, where MemoryNow can't
// tell how much: a Mac says what share of it could still be had.
func MemoryShort() bool {
	left, err := unix.SysctlUint32("kern.memorystatus_level")
	return err == nil && left < 25
}
