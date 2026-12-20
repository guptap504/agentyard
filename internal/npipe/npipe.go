// Package npipe dials a Windows named pipe, which is where Rex listens on
// Windows: its address is npipe:////./pipe/rex-<SID>, as rex server
// status prints it (rex -S takes it too).
package npipe

import (
	"strings"
)

// Scheme starts a named pipe's address.
const Scheme = "npipe://"

// Path is the pipe's Windows path (\\.\pipe\name) for a named pipe's
// address, npipe:////./pipe/name or the path itself; ok is false for
// anything else.
func Path(addr string) (string, bool) {
	if rest, ok := strings.CutPrefix(addr, Scheme); ok {
		p := strings.ReplaceAll(rest, "/", `\`)
		return p, strings.HasPrefix(p, `\\.\pipe\`) && len(p) > len(`\\.\pipe\`)
	}
	if strings.HasPrefix(addr, `\\.\pipe\`) && len(addr) > len(`\\.\pipe\`) {
		return addr, true
	}
	return "", false
}

// Is reports whether addr is a named pipe's.
func Is(addr string) bool {
	_, ok := Path(addr)
	return ok
}
