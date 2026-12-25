package setup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// Agents that start at once in a fresh home link the same program.
func TestLinkAtOnce(t *testing.T) {
	home := t.TempDir()
	real, err := filepath.EvalSymlinks(home) // macOS' temp folder is behind a link
	if err != nil {
		t.Fatal(err)
	}
	targets := []string{filepath.Join(real, "one"), filepath.Join(real, "two")}
	for _, p := range targets {
		if err := os.WriteFile(p, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			if err := link(runtime.GOOS, home, "tool", targets[i%2]); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := linkedTarget(runtime.GOOS, home, "tool"); got != targets[0] && got != targets[1] {
		t.Errorf("linked to %q", got)
	}
	if es, _ := os.ReadDir(BinDir(home)); len(es) != 1 {
		t.Errorf("left behind: %v", es)
	}
}

// Agents that start at once install their harness once, and each program's
// record survives the others'.
func TestInstallAtOnce(t *testing.T) {
	m := agyMachine(t)
	if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := EnsureHostHarness(context.Background(), m.o, m.rep(), "agy"); err != nil {
				t.Error(err)
			}
		})
	}
	for i := range 50 {
		wg.Go(func() {
			if err := m.o.record(func(man *Manifest) {
				if man.HostHarnesses == nil {
					man.HostHarnesses = map[string]*Tool{}
				}
				man.HostHarnesses[fmt.Sprint("other", i)] = &Tool{}
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if len(m.installed) != 1 {
		t.Errorf("installed %d times", len(m.installed))
	}
	if man, _ := m.o.load(); len(man.HostHarnesses) != 51 {
		t.Errorf("%d of 51 programs recorded", len(man.HostHarnesses))
	}
}

// Waiting for another agent's install ends with the start that waits.
func TestInstallWaitEnds(t *testing.T) {
	home := t.TempDir()
	done, err := oneInstall(context.Background(), home, "tool")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := oneInstall(ctx, home, "tool"); err == nil {
		t.Error("two at once")
	}
	done()
	if done, err = oneInstall(context.Background(), home, "tool"); err != nil {
		t.Fatal(err)
	}
	done()
}
