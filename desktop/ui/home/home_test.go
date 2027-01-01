package home_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	uib "github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

func TestHome(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Warnings = []string{"mesh.yaml: projects.old has no folder"}
	m.Snap.Git = []gitguard.Warning{{Agent: "web", Summary: "core.fsmonitor set", Fingerprint: "f"}}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1700})
	r.Settle()
	r.Has("Needs you", "blocked: permission prompt", "Roll the new image out to staging, then run the smoke tests.", "Problems", "the folder ~/code/mobile isn't there",
		"Start the always-on agents", "Worth knowing", "mesh.yaml: projects.old has no folder", "agentyard git review web", "all shortcuts")
	// No list of the agents, which the sidebar is, and no second question
	// about a task in the corner.
	r.Hasnt("Agents on devbox", "All quiet", "Dismiss")
	if got := strings.Join(r.Texts(), "\n"); !strings.Contains(got, "5 of 8 running") {
		t.Errorf("no numbers in %q", got)
	}
	r.Shots("home")
	r.Click("Start the always-on agents")
	r.Called("Start")

	id := ""
	for _, x := range r.App.Snap.Peek().Tasks {
		if x.Held == "approval" {
			id = x.TaskID
		}
	}
	r.Click("Approve " + id)
	r.Called("Approve " + id)
	r.Until("it's settled", func() bool { return !r.HasText("Approve") })

	r.Click("api needs you")
	if v := r.App.View.Peek(); v.Agent != "api" {
		t.Errorf("went to %+v", v)
	}
	r.Press(keys.ViewHome)
	r.Settle()
	r.Click("Open: mobile")
	if v := r.App.View.Peek(); v.Agent != "mobile" {
		t.Errorf("went to %+v", v)
	}
	// The ones the user was at last are a click away, and the key goes back.
	r.Press(keys.ViewHome)
	r.Settle()
	r.Press(keys.ViewHome)
	if v := r.App.View.Peek(); v.Agent != "mobile" {
		t.Errorf("its key again went to %+v", v)
	}
	r.Click("Home")
	r.Click("Open api")
	if v := r.App.View.Peek(); v.Agent != "api" {
		t.Errorf("went to %+v", v)
	}
}

// A long task can be read whole where it's asked about. With only its start
// known, it's read in Messages first.
func TestLongTask(t *testing.T) {
	m := coretest.Sample()
	id := ""
	for i := range m.Snap.Tasks {
		if x := &m.Snap.Tasks[i]; x.Held == "approval" {
			id, x.Message = x.TaskID, strings.Repeat("Move the tables over. ", 60)+"Then drop the old database."
		}
	}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1500})
	r.Settle()
	r.Has("Approve", "Deny")
	was, _ := r.Find("Task " + id)
	r.Click("Show all of " + id)
	r.Settle()
	if b, _ := r.Find("Task " + id); b.H <= was.H {
		t.Errorf("it isn't all there: %v high, was %v", b.H, was.H)
	}
	r.Hasnt("Show all of it")
	r.Click("Approve " + id)
	r.Called("Approve " + id)

	r = uitest.New(t, uitest.Options{Mesh: coretest.Sample(), Width: 1320, Height: 1500, Before: func(r *uitest.Rig) { r.Daemon.Fail("Task", errors.New("busy")) }})
	r.Settle()
	r.Hasnt("Approve")
	r.Click("Read " + id)
	if v := r.App.View.Peek(); v.Kind != app.Messages {
		t.Errorf("went to %+v", v)
	}
}

// What happened is there until it's looked at; then all is quiet.
func TestNewsThenQuiet(t *testing.T) {
	m := coretest.Sample()
	for i := range m.Snap.Cards {
		m.Snap.Cards[i].State, m.Snap.Cards[i].StateReason, m.Snap.Cards[i].StartError, m.Snap.Cards[i].Inbox = state.Idle, nil, "", &registry.Inbox{}
	}
	m.Snap.Cards[1].State = state.Working
	who := m.Snap.Cards[1].Address
	m.Snap.Tasks, m.Snap.Links = nil, nil
	for i := range m.Results {
		m.Results[i].Seen = m.Results[i].Last().N
	}
	m.Schedules = nil
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1200})
	r.Settle()
	r.Until("all is quiet", func() bool { return r.HasText("All quiet") })
	r.Shots("home-quiet")

	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Cards[1].State = state.Idle
		now := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
		m.Snap.Tasks = []wire.Task{{TaskID: "t-7", From: "the user", To: "docs", Status: "completed", Message: "Write the guide", Summary: "The guide is in docs/guide.md", Created: now, Updated: now},
			{TaskID: "t-8", From: "lead", To: "docs", Status: "completed", Message: "Not the user's", Summary: "Between agents", Created: now, Updated: now}}
	})
	r.Until("the news", func() bool { return r.HasText("Since you last looked") && r.HasText(who+" finished") })
	r.Has("docs replied", "The guide is in docs/guide.md")
	r.Hasnt("All quiet", "Between agents")
	r.Shots("home-news")
	r.Click(who + " finished")
	r.Press(keys.ViewHome)
	r.Settle()
	r.Hasnt(who + " finished")
	r.Click("docs replied")
	if v := r.App.View.Peek(); v.Kind != app.Messages {
		t.Errorf("went to %+v", v)
	}
}

// A machine that isn't linked, and a connector to sign in to again.
func TestProblemsOfTheFeatures(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Links[0].Up, m.Snap.Links[0].Dials, m.Snap.Links[0].LastError = false, true, "connection refused"
	for i := range m.Connectors {
		if m.Connectors[i].ID == "gmail" {
			m.Connectors[i].Error = "the sign-in ran out"
		}
	}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1700})
	r.Until("the connector", func() bool { return r.HasText("Gmail: sign in again") })
	r.Has("devbox isn't linked", "connection refused", "the sign-in ran out")
	r.Click("Open: Gmail: sign in again")
	r.Settle()
	if v := r.App.View.Peek(); v.Kind != app.Connectors {
		t.Errorf("went to %+v", v)
	}
	if _, ok := r.AccessByRole(ui.RoleDialog, "Connector"); !ok {
		t.Error("it isn't open")
	}
}

// Many of them leave room for the rest, until all are asked for.
func TestManyNews(t *testing.T) {
	m := coretest.Sample()
	one := m.Results[0]
	m.Results = nil
	for i := range 40 {
		x := one
		x.ID, x.Title, x.Seen = "r-"+strconv.Itoa(i), "Result "+strconv.Itoa(i), 0
		m.Results = append(m.Results, x)
	}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1000, Height: 1500})
	r.Settle()
	r.Has("Show all", "Result 4")
	r.Hasnt("Result 5")
	r.Click("Show all: Since you last looked")
	r.Settle()
	r.Has("Result 39")
	r.Hasnt("Show all")
}

func TestNoProjects(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Cards = nil
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1500})
	r.Has("No projects yet.", "run in isolation: smolvm microVM", "Logins agents here can reuse")
	r.Shots("home-empty")
	r.Click("On devbox")
	if p := r.App.AddProject.Peek(); p == nil || p.Host != "devbox" {
		t.Errorf("asked to add %+v", p)
	}
}

func TestWithoutIsolation(t *testing.T) {
	m := coretest.Sample()
	here := m.Machines[""]
	here.Default = "none"
	here.Sandboxes = []uib.Sandbox{
		{ID: "vm", Label: "smolvm microVM", Why: "you can't use /dev/kvm yet", Upgrade: &uib.Upgrade{Command: "sudo usermod -aG kvm $USER", Gives: "microVMs", Relogin: true}},
		{ID: "gvisor", Label: "gVisor", Why: "it isn't installed", Upgrade: &uib.Upgrade{Command: "sudo install-runsc"}},
		{ID: "none", Label: "No isolation", Available: true},
	}
	m.Machines[""] = here
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1800})
	r.Has("run with no isolation", "You can't use /dev/kvm yet", "sudo usermod -aG kvm $USER", "Log out and back in", "Or: How to get gVisor on "+forms.Here())
	r.Hasnt("sudo install-runsc")
	r.Click("Or: How to get gVisor on " + forms.Here())
	r.Has("sudo install-runsc")
	r.Shots("home-unisolated")
	r.Click("Check again")
	r.Called("Recheck")
}

// With no answer from a daemon, nobody knows which agents run: none is said to.
func TestCountsNothingUnknown(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Daemon = nil
	r := uitest.New(t, uitest.Options{Mesh: m, Before: func(r *uitest.Rig) { r.Daemon.Fail("Snapshot", errors.New("something else answers")) }})
	r.Has("8 agents", "something else answers")
	r.Hasnt("of 8 running")
}

// An agent that isn't up says why, one on another machine as one here does.
func TestWhyAnAgentIsntUp(t *testing.T) {
	m := coretest.Sample()
	const disk = "not enough disk space to build template 0123: 1.1 GB free on the volume of ~/.agentyard, needs about 5.4 GB; on devbox, agentyard clean frees 2.1 GB"
	set := func(m *coretest.Mesh, agent string, s state.State, why string) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == agent {
				c.State, c.StartError, c.StateReason = s, why, nil
			}
		}
	}
	set(m, "infra@devbox", state.Error, disk)
	set(m, "etl@devbox", state.Stopped, "couldn't reach registry.example: is devbox's network up?")
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1500})
	r.Has(disk, "couldn't reach registry.example: is devbox's network up?", "the folder ~/code/mobile isn't there")
	r.Shots("home-why")
	r.Daemon.Update(func(m *coretest.Mesh) { set(m, "infra@devbox", state.Error, "") }) // an older agentyard there
	r.Daemon.Update(func(m *coretest.Mesh) { set(m, "etl@devbox", state.Unknown, "") })
	r.Refresh()
	r.Has("It ended with an error.")
	r.Hasnt(disk, "couldn't reach registry.example")
}
