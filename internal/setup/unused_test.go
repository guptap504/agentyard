package setup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// What no agent uses goes, and the home is as setup left it: still set up,
// and the next agent that needs it gets it again.
func TestDropUnused(t *testing.T) {
	m, _ := aRelease(t, "9.8.7")
	ctx := context.Background()
	if _, err := Ensure(ctx, m.o, m.rep()); err != nil {
		t.Fatal(err)
	}
	for range 2 { // again, with nothing there
		if err := DropSmolvm(ctx, m.o); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(smolvmDir(m.o, SmolvmVersion)); err == nil || linkedTarget(m.o.GOOS, m.o.Home, Smolvm) != "" {
			t.Errorf("smolvm stayed: %v", err)
		}
		if man, ok := m.o.load(); !ok || man.Smolvm != nil {
			t.Errorf("the manifest: %v %+v", ok, man.Smolvm)
		}
		if _, err := EnsureSmolvm(ctx, m.o, m.rep()); err != nil {
			t.Fatal(err)
		}
	}
	if man, ok := m.o.load(); !ok || man.Smolvm == nil {
		t.Errorf("got again: %v %+v", ok, man.Smolvm)
	}
}

func TestDropHarness(t *testing.T) {
	for _, a := range harness.All() {
		m, name := newMachine(t, false, nil), a.Info().Name
		if HasHarness(m.o, name) || DropHarness(m.o, name) != nil {
			t.Errorf("%s: one that was never here", name)
		}
		ctx, version := context.Background(), harness.VersionOf(a)
		if _, err := InstallVersion(ctx, m.o, m.rep(), name, version); err != nil {
			t.Fatal(err)
		}
		// An agent's first start takes that one.
		got, err := EnsureHostHarness(ctx, m.o, m.rep(), name)
		if err != nil || len(m.installed) != 1 || !HasHarness(m.o, name) {
			t.Fatalf("%s: %+v %v %v", name, got, err, m.installed)
		}
		if err := DropHarness(m.o, name); err != nil {
			t.Fatal(err)
		}
		left, _ := filepath.Glob(filepath.Join(m.o.installs(), name+"-*"))
		if HasHarness(m.o, name) || len(left) != 0 {
			t.Errorf("%s: %v stayed", name, left)
		}
		if _, err := os.Lstat(got.Path); err == nil {
			t.Errorf("%s: its link stayed", name)
		}
		if _, err := EnsureHostHarness(ctx, m.o, m.rep(), name); err != nil || len(m.installed) != 2 {
			t.Errorf("%s again: %v %v", name, err, m.installed)
		}
	}
}
