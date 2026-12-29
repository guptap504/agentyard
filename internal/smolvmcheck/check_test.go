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

// smolvm on Windows names the pack t.exe.smolmachine; elsewhere it's right
// already.
func TestPackedName(t *testing.T) {
	for _, name := range []string{"t.exe.smolmachine", "t.smolmachine"} {
		c := &try{dir: t.TempDir()}
		if err := os.WriteFile(c.at(name), []byte("pack"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.packed(); err != nil {
			t.Error(err)
		}
		if b, err := os.ReadFile(c.at("t.smolmachine")); err != nil || string(b) != "pack" {
			t.Errorf("%s: %q %v", name, b, err)
		}
	}
	if limitOn("windows") <= 3*stepIn || limitOn("darwin") != stepIn {
		t.Error("no time to try a stuck step again")
	}
}
