package add_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/state"
)

// TestRealDaemon adds an agent with no isolation through the form to a real
// daemon, which it starts, and stops the agent. It runs only with
// AGENTYARD_REAL=1 and a mesh of its own: AGENTYARD_HOME, SMOLVM_DATA_DIR and
// HOME in a temporary folder, AGENTYARD_BIN a build of this tree. Run
// agentyard down on that mesh after it.
func TestRealDaemon(t *testing.T) {
	if os.Getenv("AGENTYARD_REAL") == "" {
		t.Skip("needs AGENTYARD_REAL=1 and a mesh of its own")
	}
	home := os.Getenv("AGENTYARD_HOME")
	if home == "" || os.Getenv("AGENTYARD_BIN") == "" || strings.HasPrefix(filepath.Base(home), ".agentyard") {
		t.Fatal("not on the user's mesh: set AGENTYARD_HOME and AGENTYARD_BIN")
	}
	c, err := core.NewHost(&nativetest.Fake{}, t.TempDir(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	r := uitest.New(t, uitest.Options{Core: c, Width: 1320, Height: 2400})
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(6 * time.Minute); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("waited for %s; on screen: %s", what, strings.Join(r.Texts(), " | "))
			}
			r.App.Drain()
			r.Frame()
		}
	}
	wait("the daemon", func() bool { return r.App.Snap.Peek().Daemon != nil })
	wait("what this computer has", func() bool { return r.HasText("Logins agents here can reuse") })
	r.Shots("real-new")
	dir := filepath.Join(filepath.Dir(home), "Real Project")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	click := func(label string) {
		t.Helper()
		wait(label, func() bool { return r.Tester.Click(label) == nil })
		r.Frame()
	}
	r.App.AddProject.Set(&app.AddProject{})
	wait("the form", func() bool { return r.HasText("Isolation: ") && !r.HasText("Asking") })
	r.Fill("Folder", dir)
	click("More options")
	r.Fill("Description", "a throwaway")
	click("Isolation & login")
	click("No isolation")
	click("API key")
	r.Fill("Where the API key is kept", "env:AGENTYARD_FAKE_KEY")
	r.Shots("real-login")
	click("Review")
	wait("the plan", func() bool { return r.HasText("Add real-project?") })
	r.Shots("real-review")
	click("Add and start real-project")
	find := func() (a core.Agent, ok bool) {
		for _, x := range r.App.Snap.Peek().Agents {
			if x.Name == "real-project" {
				return x, true
			}
		}
		return
	}
	wait("the agent to run", func() bool {
		a, ok := find()
		if ok && a.State == state.Error {
			t.Fatalf("it failed: %s", a.StartError)
		}
		return ok && (a.State == state.Idle || a.State == state.Working || a.State == state.Blocked)
	})
	r.Shots("real-running")
	b, err := os.ReadFile(filepath.Join(home, "mesh.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"real-project:", dir, "none", "api_key", "env:AGENTYARD_FAKE_KEY", "a throwaway"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("mesh.yaml has no %q:\n%s", want, b)
		}
	}
	// The same folder again: the form says so by itself.
	r.App.AddProject.Set(&app.AddProject{})
	wait("the form", func() bool { return r.HasText("Isolation: ") })
	r.Fill("Folder", dir)
	r.Has("It's real-project's folder already")
	if err := c.Stop("real-project"); err != nil {
		t.Error(err)
	}
	wait("it to stop", func() bool { a, _ := find(); return a.State == state.Stopped })
}
