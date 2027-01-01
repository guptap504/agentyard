package agy

import (
	"runtime"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// What can't work in agy's own sandbox is said up front, where it has one.
func TestOwnSandbox(t *testing.T) {
	f := Adapter{}.Context().OwnSandbox
	for mode, says := range map[string]bool{"": true, harness.PermDefault: true, harness.PermAllow: true, harness.PermSkip: false} {
		if got := strings.Contains(f(mode), "BypassSandbox"); got != (says && runtime.GOOS != "windows") {
			t.Errorf("%q: %q", mode, f(mode))
		}
	}
}
