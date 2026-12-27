package smolvmcheck

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestHoldWithoutATemplate(t *testing.T) {
	if Hold("", t.TempDir()) == "" {
		t.Error("tried with no template")
	}
}

// A smolvm in use that can't make a machine here says nothing of the new
// one: it isn't tried, which is no failure of it.
func TestNotTriedIsNoFailure(t *testing.T) {
	dir := t.TempDir()
	none := filepath.Join(dir, "none")
	res, err := Run(context.Background(), Options{New: none, Working: none, Template: filepath.Join(dir, "t.smolmachine"), Dir: dir})
	if err == nil || res.Failed != "" {
		t.Errorf("%+v %v", res, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if res, err := Run(ctx, Options{New: none, Working: none, Dir: dir}); err == nil || res.Failed != "" {
		t.Errorf("stopped: %+v %v", res, err)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "1", "d")); len(left) != 0 {
		t.Errorf("left %v", left)
	}
}
