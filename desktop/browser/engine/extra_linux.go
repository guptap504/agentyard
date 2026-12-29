//go:build e2e

package main

import (
	"os"
	"strings"
)

// The checks run where Chromium wouldn't use the GPU by itself.
func init() {
	extra = map[string]string{}
	for _, s := range strings.Fields(os.Getenv("AGENTYARD_BROWSER_SWITCHES")) {
		n, v, _ := strings.Cut(s, "=")
		extra[n] = v
	}
}
