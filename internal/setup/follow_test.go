package setup

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/testkit"
)

// The account's own binary updates itself, each version in a file of its
// own: an agent's next start runs the new one. It doesn't go back to an older
// one, doesn't take one agentyard can't use, and downloads nothing for it.
func TestFollowsTheUsersUpdates(t *testing.T) {
	testkit.NeedSymlinks(t)
	for _, a := range harness.All() {
		ins, _ := a.Install(harness.InstallInput{})
		if ins.Host == nil {
			continue
		}
		in := a.Info()
		t.Run(in.Name, func(t *testing.T) {
			m := pinMachine(t)
			if _, err := Ensure(context.Background(), m.o, m.rep()); err != nil {
				t.Fatal(err)
			}
			dir, _ := filepath.EvalSymlinks(t.TempDir())
			cmd := filepath.Join(dir, in.Binary)
			m.onPath[in.Binary] = cmd
			install := func(v string) string {
				t.Helper()
				at := filepath.Join(dir, "versions", v)
				os.MkdirAll(filepath.Dir(at), 0o755)
				m.version[at] = v + "\n"
				os.Remove(cmd)
				if err := os.WriteFile(at, []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(at, cmd); err != nil {
					t.Fatal(err)
				}
				return at
			}
			runs := func(want string) {
				t.Helper()
				p, err := EnsureHostHarness(context.Background(), m.o, m.rep(), in.Name)
				if err != nil {
					t.Fatal(err)
				}
				if got, _ := filepath.EvalSymlinks(p.Path); got != want {
					t.Errorf("runs %s, want %s", got, want)
				}
				if len(m.installed) != 0 {
					t.Errorf("installed %v", m.installed)
				}
			}
			pin := ins.Host.Version
			patch := func(n string) string { return releaseLine(pin) + "." + n }
			runs(install(pin))
			newer := install(patch("99990"))
			runs(newer)
			man, _ := Load(m.o.Home)
			tool := man.HostHarnesses[in.Name]
			if in.Name == hostHarness().Info().Name {
				tool = man.Claude
			}
			if tool == nil || tool.Version != patch("99990") {
				t.Errorf("the manifest says %+v", tool)
			}
			install(pin)
			runs(newer)
			install("0.0.1")
			runs(newer)
			runs(install(patch("99991")))
		})
	}
}
