package home_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
)

func TestOverview(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Warnings = []string{"mesh.yaml: projects.old has no folder"}
	m.Snap.Git = []gitguard.Warning{{Agent: "web", Summary: "core.fsmonitor set", Fingerprint: "f"}}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1500})
	r.Has("5 of 8 running · 3 need you", "Needs you", "blocked: permission prompt", "This computer", "devbox", "Vite and React front end",
		"Start the always-on agents", "Worth knowing", "mesh.yaml: projects.old has no folder", "agentyard git review web", "all shortcuts")
	r.Hasnt("no isolation")
	r.Shots("home")
	r.Click("Start the always-on agents")
	r.Called("Start")
	r.Click("api needs you")
	if v := r.App.View.Peek(); v.Agent != "api" {
		t.Errorf("went to %+v", v)
	}
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.Click("Open web")
	if v := r.App.View.Peek(); v.Agent != "web" {
		t.Errorf("went to %+v", v)
	}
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
	here.Sandboxes = []ui.Sandbox{
		{ID: "vm", Label: "smolvm microVM", Why: "you can't use /dev/kvm yet", Upgrade: &ui.Upgrade{Command: "sudo usermod -aG kvm $USER", Gives: "microVMs", Relogin: true}},
		{ID: "gvisor", Label: "gVisor", Why: "it isn't installed", Upgrade: &ui.Upgrade{Command: "sudo install-runsc"}},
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

// A long description takes a few lines of its row, and is whole in a tooltip.
func TestLongDescription(t *testing.T) {
	m := coretest.Sample()
	long := strings.TrimSpace(strings.Repeat("Plans the releases of every project and hands out the work. ", 8))
	for i, c := range m.Snap.Cards {
		if c.Address == "web" {
			m.Snap.Cards[i].Description = &long
		}
	}
	for _, width := range []float32{1320, 760} {
		r := uitest.New(t, uitest.Options{Mesh: m, Width: width, Height: 1500})
		r.Shots("home-long")
		tips := func() int { return strings.Count(strings.Join(r.Texts(), "\n"), long) }
		before := tips()
		if err := r.Hover(long); err != nil {
			t.Fatal(err)
		}
		r.Advance(2 * time.Second)
		if tips() <= before {
			t.Errorf("%v wide: no tooltip shows the whole description", width)
		}
	}
}

// An agent that isn't up says why in its row, one on another machine as one
// here does; one that nobody gave a reason for keeps what it's for.
func TestWhyAnAgentIsntUp(t *testing.T) {
	m := coretest.Sample()
	set := func(agent string, s state.State, reason state.Reason, why string) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == agent {
				c.State, c.StartError, c.StateReason = s, why, nil
				if reason != "" {
					r := string(reason)
					c.StateReason = &r
				}
			}
		}
	}
	const disk = "not enough disk space to build template 0123: 1.1 GB free on the volume of ~/.agentyard, needs about 5.4 GB; on devbox, agentyard clean frees 2.1 GB"
	set("infra@devbox", state.Error, state.ReasonNoDiskSpace, disk)
	set("etl@devbox", state.Stopped, "", "couldn't reach registry.example: is devbox's network up?")
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1500})
	r.Has(disk, "couldn't reach registry.example: is devbox's network up?", "the folder ~/code/mobile isn't there")
	r.Hasnt("Terraform and deploys", "iOS and Android app")
	r.Shots("home-why")
	r.Daemon.Update(func(m *coretest.Mesh) { set("infra@devbox", state.Error, state.ReasonStartFailed, "") }) // an older agentyard there
	r.Daemon.Update(func(m *coretest.Mesh) { set("etl@devbox", state.Unknown, state.ReasonLinkDown, "") })
	r.Refresh()
	r.Has("Terraform and deploys")
	r.Hasnt(disk, "couldn't reach registry.example")
}
