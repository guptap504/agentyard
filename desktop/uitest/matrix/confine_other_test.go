//go:build !linux

package matrix

import "strings"

// confine does nothing: there's no such limit that needs no administrator.
// The stand-in in every window (echo_test.go) is what holds.
func confine() error { return nil }

func isConfined() bool { return true }

func confinedNow() ([]string, error) { return nil, nil }

// programOf is a process's program, by its command line.
func programOf(_ int, command string) string {
	at, _, _ := strings.Cut(strings.TrimLeft(command, `"`), " ")
	return strings.TrimRight(at, `"`)
}
