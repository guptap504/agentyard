// Named pipes: DialPipe dials a Windows named pipe, which is where Rex
// listens on Windows: its address is npipe:////./pipe/rex-<SID>, as rex
// server status prints it (rex -S takes it too).

package sys

import (
	"strings"
)

// PipeScheme starts a named pipe's address.
const PipeScheme = "npipe://"

// PipePath is the pipe's Windows path (\\.\pipe\name) for a named pipe's
// address, npipe:////./pipe/name or the path itself; ok is false for
// anything else.
func PipePath(addr string) (string, bool) {
	if rest, ok := strings.CutPrefix(addr, PipeScheme); ok {
		p := strings.ReplaceAll(rest, "/", `\`)
		return p, strings.HasPrefix(p, `\\.\pipe\`) && len(p) > len(`\\.\pipe\`)
	}
	if strings.HasPrefix(addr, `\\.\pipe\`) && len(addr) > len(`\\.\pipe\`) {
		return addr, true
	}
	return "", false
}

// IsPipe reports whether addr is a named pipe's.
func IsPipe(addr string) bool {
	_, ok := PipePath(addr)
	return ok
}
