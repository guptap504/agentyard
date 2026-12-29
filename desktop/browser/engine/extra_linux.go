//go:build e2e

package main

import (
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// The checks run where Chromium wouldn't use the GPU by itself.
func init() {
	extra = map[string]string{}
	for _, s := range strings.Fields(os.Getenv("AGENTYARD_BROWSER_SWITCHES")) {
		n, v, _ := strings.Cut(strings.TrimLeft(s, "-"), "=")
		extra[n] = v
	}
	if n := os.Getenv("AGENTYARD_BROWSER_LOG"); n != "" {
		if f, err := os.OpenFile(n, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_ = unix.Dup3(int(f.Fd()), 2, 0)
		}
	}
	if os.Getenv("AGENTYARD_BROWSER_SHARES") != "" {
		shares = func() bool { return true }
	}
}
