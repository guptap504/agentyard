//go:build !windows

package rex

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/rexhome"
)

// A rex that hangs, with a child that holds its output open, fails the
// start: it doesn't hold it for good.
func TestRexHangs(t *testing.T) {
	was, wasStatus := startTimeout, statusTimeout
	defer func() { startTimeout, statusTimeout = was, wasStatus }()
	startTimeout, statusTimeout = 300*time.Millisecond, 300*time.Millisecond
	for name, script := range map[string]string{
		"always":   "#!/bin/sh\nsleep 30\nexit 1\n",
		"to start": "#!/bin/sh\ncase \"$*\" in *start*) sleep 30;; esac\nexit 4\n",
	} {
		home := ownHome(t)
		bin := filepath.Join(home, "rex-hangs")
		if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		o := New(WithBinary(bin), WithServer(rexhome.Addr(home))).Own(home)
		done := make(chan error, 1)
		go func() { _, err := o.Ensure(context.Background()); done <- err }()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "didn't finish in") {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("%s: still starting", name)
		}
	}
}
