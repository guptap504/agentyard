//go:build !linux && !windows

package sys

func memoryNow() (Memory, bool) { return Memory{}, false }
