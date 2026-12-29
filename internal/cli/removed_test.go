package cli

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/store"
)

// The daemon of a Store package that's gone runs guest uninstall from its own
// program, and only while no other agentyard is installed. One that is no
// package's copy never looks.
func TestStopOnceRemoved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	dir, local := t.TempDir(), t.TempDir()
	exe, ran := filepath.Join(dir, "agentyard.exe"), filepath.Join(dir, "ran")
	os.WriteFile(exe, []byte("#!/bin/sh\necho \"$@\" >> '"+ran+"'\n"), 0o755)
	wasExe, wasLook := selfExe, storeLook
	t.Cleanup(func() { selfExe, storeLook = wasExe, wasLook })
	selfExe = func() (string, error) { return exe, nil }
	storeLook = store.Removal{Every: time.Millisecond, Times: 2, Installed: func(string) (bool, error) { return false, nil }}
	env := testEnv(t, t.TempDir(), t.TempDir(), nil)
	env.Getenv = func(k string) string {
		return map[string]string{"LOCALAPPDATA": local, "AGENTYARD_HOME": dir}[k]
	}
	run := func(d time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		stopOnceRemoved(ctx, env)
	}
	run(5 * time.Second) // returns at once: no copy
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("stopped another install")
	}
	os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"fullName":"a_1_p","family":"a_p"}`), 0o600)
	other := filepath.Join(local, "Programs", "agentyard", "app")
	os.MkdirAll(other, 0o755)
	os.WriteFile(filepath.Join(other, "agentyard.exe"), nil, 0o755)
	run(100 * time.Millisecond)
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("stopped what the other install runs")
	}
	os.Remove(filepath.Join(other, "agentyard.exe"))
	run(2 * time.Second)
	if b, _ := os.ReadFile(ran); !strings.HasPrefix(string(b), "guest uninstall\n") {
		t.Errorf("ran %q", b)
	}
}
