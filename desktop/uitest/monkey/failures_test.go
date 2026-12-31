package monkey

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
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
	r.Press(keys.ViewMachines)
	r.Settle()
	fails("Machine", "Machines", func() { a.SetUp.Set(app.SetUp{Times: a.SetUp.Peek().Times + 1}) }, func() { r.Press(keys.ViewHome) })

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

// What keeps settings from being saved gets the keyboard, and comes into view,
// however often it's asked for and also on the tab that shows.
func TestBlockedGoesThere(t *testing.T) {
	r := rig(t, 900, 460, nil)
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "api"})
	r.Settle()
	for _, x := range []struct {
		tab, field, bad, good, why string
	}{
		{"Advanced", "Memory", "much", "", "Its CPUs or memory need a look."},
		{"Agent", "Model", "a b", "", "Its model ID has a space in it."},
	} {
		r.Click(x.tab)
		r.Fill(x.field, x.bad)
		r.Settle()
		for _, from := range []string{x.tab, "Tools & MCP"} {
			r.Click(from)
			r.Click(x.why)
			r.Settle()
			if at := keyboard(r); !strings.Contains(at, x.field) {
				t.Errorf("from %s, %q leaves the keyboard on %s", from, x.why, at)
			}
			clean(t, r, x.why)
		}
		r.Fill(x.field, x.good)
	}
	r.Click("Access")
	r.Resize(1280, 1000)
	r.Settle()
	r.Click("Type a path")
	r.Fill("Where it appears in the sandbox", "relative")
	r.Settle()
	r.Click("One of its folders needs a look.")
	r.Settle()
	if at := keyboard(r); !strings.Contains(at, "Folder to share") {
		t.Errorf("the keyboard is on %s", at)
	}
	r.Click("Remove the folder")
	r.Click("Isolation & login")
	r.Click("API key")
	r.Settle()
	r.Click("Say where its API key is kept first.")
	r.Settle()
	if at := keyboard(r); !strings.Contains(at, "Where the API key is kept") {
		t.Errorf("the keyboard is on %s", at)
	}
}

// The restore dialog says why it can't tell what a file is like now, and
// doesn't go on "comparing" beside what kept the file from being restored.
func TestRestoreSaysWhy(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "mine\n", "README.md")
	r := uitest.New(t, uitest.Options{StateDir: dir, Width: 1280, Height: 800, Before: func(r *uitest.Rig) {
		r.Daemon.Fail("FileStat", errors.New("the disk is away"))
	}})
	r.Settle()
	r.Has("The file can't be read now: the disk is away")
	r.Click("Restore")
	r.Settle()
	r.Has("Not restored: the disk is away")
	r.Hasnt("Comparing with the file", "can't be read now")
	r.Daemon.Fail("FileStat", nil)
	r.Click("Restore")
	r.Settle()
	r.Has("unsaved")
}

// Home reads what this computer has to isolate agents with, and says when it
// can't.
func TestHomeSaysMachineFailed(t *testing.T) {
	r := rig(t, 1320, 840, nil)
	r.App.Show(app.View{Kind: app.Peers})
	r.Settle()
	r.Daemon.Fail("Machine", errors.New("the disk is on fire"))
	r.Press(keys.ViewHome)
	r.Settle()
	r.Has("couldn't be read: the disk is on fire")
}

// An agent that can't be started says so over its editor, too.
func TestOpenFailsUnderEditor(t *testing.T) {
	for _, method := range []string{"Open", "RepoSpec"} {
		t.Run(method, func(t *testing.T) {
			r := rig(t, 1320, 840, nil)
			r.Daemon.Fail(method, errors.New("the disk is on fire"))
			r.Go("billing")
			r.App.ShowPane("billing", app.Editor)
			r.Settle()
			r.Press(keys.Palette)
			r.Settle()
			r.Type("Start billing")
			r.Settle()
			r.Key(0, ui.KeyEnter)
			r.Settle()
			r.Has("Opening billing failed", "the disk is on fire")
			clean(t, r, "the editor")
		})
	}
}
