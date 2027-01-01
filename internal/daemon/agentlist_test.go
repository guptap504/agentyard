package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// The agents of a machine show on every computer that dials it, whichever
// made them: one that's new there is listed here, one that's gone is not;
// one taken off this computer's list stays off; and one listed by hand that
// the machine never had is left alone.
func TestAgentsFollowTheirMachine(t *testing.T) {
	t.Parallel()
	l := newLender(t, true)
	here, there := filepath.Join(l.homeA, "mesh.yaml"), filepath.Join(l.homeB, "mesh.yaml")
	lists := func(name string) bool {
		m, err := config.LoadMesh(here, l.tmp)
		if err != nil {
			t.Fatal(err)
		}
		return m.ProjectAt(config.Address{Name: name, Host: "b"}) != nil
	}
	wait := func(name string, want bool) {
		t.Helper()
		what := name + " to be listed"
		if !want {
			what = name + " to go from the list"
		}
		waitUntil(t, what, 15*time.Second, func() bool { return lists(name) == want })
	}
	add := func(name string) {
		t.Helper()
		if repo := filepath.Join(l.tmp, "repo", name); !isDir(repo) {
			gitInit(t, repo)
		}
		l.mesh(l.homeB, "projects:\n", "projects:\n  "+name+": { path: "+filepath.Join(l.tmp, "repo", name)+" }\n")
		l.reload(l.b)
	}
	remove := func(name string) {
		t.Helper()
		if _, err := config.RemoveProject(there, l.tmp, name); err != nil {
			t.Fatal(err)
		}
		l.reload(l.b)
	}

	l.mesh(l.homeA, "projects:\n", "projects:\n  byhand: { host: b }\n")
	l.reload(l.a)
	add("scripts")
	wait("scripts", true)
	waitUntil(t, "its state here", 10*time.Second, func() bool {
		live, _ := l.a.d.Live(l.ctx)
		_, ok := live["scripts@b"]
		return ok
	})

	// Taken off here only: it stays off, also when the link comes back and
	// when another is added.
	if _, err := config.RemoveProject(here, l.tmp, "scripts@b"); err != nil {
		t.Fatal(err)
	}
	l.reload(l.a)
	l.link(false)
	add("late") // while this computer is away
	l.link(true)
	wait("late", true)
	if lists("scripts") {
		t.Error("one that was taken off this list is back")
	}

	// One whose settings don't resolve has no card, but is there.
	if err := os.WriteFile(filepath.Join(l.tmp, "repo", "late", ".agentyard.yaml"), []byte("nonsense: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	add("other") // and with it all are looked at
	wait("other", true)
	if l.b.d.Broker.SpecErrors()["late"] == "" {
		t.Error("late's settings resolve, so this shows nothing")
	}
	if !lists("late") {
		t.Error("one whose settings don't resolve is off the list")
	}

	remove("late")
	wait("late", false)
	remove("scripts")
	waitUntil(t, "a to hear of it", 10*time.Second, func() bool {
		b, err := os.ReadFile(filepath.Join(l.homeA, config.ListedFile))
		return err == nil && !strings.Contains(string(b), "scripts")
	})
	add("scripts") // another of that name is a new one
	wait("scripts", true)

	if !lists("byhand") {
		t.Error("an entry made by hand is gone")
	}
	b, err := os.ReadFile(there)
	if err != nil || strings.Contains(string(b), "byhand") {
		t.Errorf("the machine's own list: %v\n%s", err, b)
	}
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }
