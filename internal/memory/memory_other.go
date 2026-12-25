//go:build !linux && !windows

package memory

func now() (Room, bool) { return Room{}, false }
