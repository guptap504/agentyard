package gitsafe

import (
	"os"
	"path/filepath"
	"testing"
)

// The hooks folder agentyard's git calls name can't be made: a program that
// writes hooks (Git LFS) would else do so in the project.
func TestNoHooks(t *testing.T) {
	at := filepath.FromSlash(noHooks())
	if !filepath.IsAbs(at) {
		t.Errorf("%s is in whatever folder git runs in", at)
	}
	if err := os.MkdirAll(at, 0o755); err == nil {
		t.Errorf("%s can be made", at)
	}
}
