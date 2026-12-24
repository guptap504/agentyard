package monkey

import (
	"errors"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
)

// What can't be read says so where it's missed, with the reason.
func TestFailuresSayWhy(t *testing.T) {
	r := rig(t, 1280, 900, nil)
	fails := func(method, where string, show, hide func()) {
		t.Helper()
		r.Daemon.Fail(method, errors.New("the reason"))
		show()
		r.Settle()
		if !r.HasText("the reason") && !r.HasText("The reason") {
			t.Errorf("%s fails, and %s doesn't say why", method, where)
		}
		clean(t, r, where)
		r.Daemon.Fail(method, nil)
		if hide != nil {
			hide()
			r.Settle()
		}
	}
	a := r.App
	fails("SSHStatus", "the SSH setting", func() {
		a.AgentSettings.Set(&app.AgentSettings{Agent: "api"})
		r.Settle()
		r.Click("Access")
		r.Click("Use my SSH keys, for git over SSH")
	}, func() { a.AgentSettings.Set(nil) })
	fails("Hosts", "Add a machine", func() { a.AddMachine.Set(&app.AddMachine{}) }, func() { a.AddMachine.Set(nil) })
	fails("Machine", "Add a project", func() { a.AddProject.Set(&app.AddProject{}) }, func() { a.AddProject.Set(nil) })

	// Known already, and read again after a check.
	r.Click("Machines")
	r.Settle()
	fails("Machine", "Machines", func() { a.SetUp.Set(app.SetUp{Times: a.SetUp.Peek().Times + 1}) }, func() { r.Click("Agents") })

	fails("GitDiff", "the editor", func() {
		r.Go("web")
		a.ShowPane("web", app.Editor)
		a.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "src/App.tsx", Line: 1})
		r.Settle()
		r.Has("no marks of what changed")
		if err := r.Hover("no marks of what changed"); err != nil {
			t.Fatal(err)
		}
		r.Advance(2e9)
	}, nil)
}
