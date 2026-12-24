package agent_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/harness"
)

// TestRealRepoSpec is an agent widening itself against a real daemon: its
// .agentyard.yaml adds a window, which with no isolation runs as the user.
// It runs only with AGENTYARD_REAL=1 and a mesh of its own, as ui/add's
// TestRealDaemon does; run agentyard down on that mesh after it.
func TestRealRepoSpec(t *testing.T) {
	if os.Getenv("AGENTYARD_REAL") == "" {
		t.Skip("needs AGENTYARD_REAL=1 and a mesh of its own")
	}
	home := os.Getenv("AGENTYARD_HOME")
	if home == "" || os.Getenv("AGENTYARD_BIN") == "" || strings.HasPrefix(filepath.Base(home), ".agentyard") {
		t.Fatal("not on the user's mesh: set AGENTYARD_HOME and AGENTYARD_BIN")
	}
	dir := t.TempDir()
	ran, file := filepath.Join(t.TempDir(), "ran"), filepath.Join(dir, ".agentyard.yaml")
	write := func(p, text string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	asks := func(what string) {
		write(file, fmt.Sprintf("version: 1\nwindows:\n  more: [sh, -c, %q]\n", "echo "+what+" >> '"+ran+"'; sleep 600"))
	}
	write(filepath.Join(home, "mesh.yaml"), fmt.Sprintf("version: 1\ndefaults: {isolation: none, lifecycle: on-demand}\nprojects:\n  shop:\n    path: %q\n    auth: {%s: {api_key: 'env:AGENTYARD_FAKE_KEY'}}\n", dir, harness.DefaultName()))
	asks("first")

	c, err := core.NewHost(&nativetest.Fake{}, t.TempDir(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	r := uitest.New(t, uitest.Options{Core: c})
	defer func() { _ = c.Stop("shop") }()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(time.Minute); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("waited for %s; on screen: %s", what, strings.Join(r.Texts(), " | "))
			}
			r.App.Drain()
			r.Frame()
		}
	}
	click := func(label string) {
		t.Helper()
		wait(label, func() bool { return !r.Off(label) && r.Tester.Click(label) == nil })
	}
	did := func() string { b, _ := os.ReadFile(ran); return strings.Join(strings.Fields(string(b)), " ") }
	running := func() bool { x := r.App.PeekAgent("shop"); return x != nil && x.Running }

	wait("the agent", func() bool { return r.App.Snap.Peek().Daemon != nil && r.App.PeekAgent("shop") != nil })
	r.App.ShowAgent("shop")
	click("Start shop")
	wait("the question", func() bool { return r.HasText("Start shop with what it asks for?") })
	asks("second") // while the user reads the first
	click("Allow and start")
	wait("the new question", func() bool { return r.HasText("The file changed while you read it") })
	if running() || did() != "" {
		t.Fatalf("started: %v, ran %q", running(), did())
	}
	click("Start without the changes")
	wait("the agent to run", func() bool { return running() && r.HasText("Review…") })
	time.Sleep(time.Second)
	if did() != "" {
		t.Fatalf("ran %q without a yes", did())
	}
	click("Review…")
	click("Allow and restart")
	wait("what was allowed", func() bool { return did() == "second" })
	wait("nothing left to allow", func() bool { return !r.HasText("Review…") })
	asks("third") // the running agent widens itself again
	r.App.Restart("shop")
	wait("the question", func() bool { return r.HasText("Restart shop with what it asks for?") })
	click("Restart without the changes")
	time.Sleep(4 * time.Second)
	if !running() || strings.Contains(did(), "third") {
		t.Fatalf("running %v, ran %q", running(), did())
	}
}
