//go:build !windows

package spec

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/gitguard"
)

// The daemon reads these of an agent's project itself, some under the lock
// every request takes: a named pipe there stopped all of agentyard.
func TestPipesInTheProject(t *testing.T) {
	for _, name := range []string{".agentyard.yaml", ".mcp.json", ".tool-versions", "package.json", "go.mod", "pyproject.toml", ".git/config", ".git/commondir", ".git"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, filepath.FromSlash(name))
			if filepath.Dir(p) != dir {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := syscall.Mkfifo(p, 0o600); err != nil {
				t.Skip(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if _, err := config.LoadRepoSpec(dir, dir); name == ".agentyard.yaml" && err == nil {
					t.Error("a named pipe is a spec")
				}
				(&Spec{Kind: KindProject, Path: dir, Harness: "claude"}).projectNodeServers()
				detect.Scan(dir)
				detect.FoundIn(dir)
				_, _ = gitguard.Snapshot(t.Context(), dir)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("waits on the pipe")
			}
		})
	}
}
