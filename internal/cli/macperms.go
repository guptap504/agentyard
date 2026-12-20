package cli

import (
	"context"
	"path/filepath"
	"runtime"

	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
)

// MacPrograms: the harness agents without isolation run here, for adding
// to macOS's Screen Recording and Device Control lists by hand. In Rex
// each program is its own responsible process (unlike under a terminal
// app, which vouches for what it runs), so the grant goes to the file
// itself: the one runtime/bin/claude links to.
func (b *uiBackend) MacPrograms(ctx context.Context) ([]ui.MacProgram, error) {
	if runtime.GOOS != "darwin" {
		return nil, nil
	}
	p := filepath.Join(b.env.dir(), "runtime", "bin", "claude")
	v := ""
	if man, ok := setup.Load(b.env.dir()); ok && man.Claude != nil {
		if man.Claude.Path != "" {
			p = man.Claude.Path
		}
		v = man.Claude.Version
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return nil, nil // not set up yet: nothing to grant
	}
	return []ui.MacProgram{{Harness: "claude", Label: "Claude Code", Version: v, Path: r}}, nil
}
