package peers_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

func open(t *testing.T, m *coretest.Mesh) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.App.Show(app.View{Kind: app.Peers})
	r.Settle()
	return r
}

func has(r *uitest.Rig, label string) bool { _, ok := r.AccessNamed(label); return ok }

func choose(t *testing.T, r *uitest.Rig, item string) {
	t.Helper()
	if err := r.ChooseMenuItem(item); err != nil {
		t.Fatalf("%v; the menu: %q", err, r.Menu())
	}
	r.Settle()
}

func TestLinks(t *testing.T) {
	r := open(t, nil)
	r.Has("who may send tasks to whom", "5 links among 8 agents", "No peers", "web and api may send each other tasks", "infra@devbox may send api tasks", "devbox")
	r.Shots("peers")

	r.Click("web and api may send each other tasks")
	if want := []string{"Both ways", "Only web sends api tasks", "Only api sends web tasks", "-", "Unlink"}; !slices.Equal(r.Menu(), want) {
		t.Errorf("menu %q", r.Menu())
	}
	choose(t, r, "Only web sends api tasks")
	r.Called("Unpeer api web")
	r.Until("the link's new way", func() bool { return has(r, "web may send api tasks") })

	// An orchestrator's links go one way, from it.
	r.Click("lead may send docs tasks")
	if len(r.Menu()) != 3 {
		t.Errorf("an orchestrator's menu %q", r.Menu())
	}
	choose(t, r, "Unlink")
	r.Called("Unpeer lead docs")
}

func TestAddSeveral(t *testing.T) {
	r := open(t, nil)
	r.Click("Link docs with another agent")
	r.Shots("peers-link")
	r.Type("bill")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("Peer docs billing", "Peer billing docs")
	r.Has("Link docs with") // still open, for another
	r.Type("mob")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("Peer docs mobile")

	// With an orchestrator only the way it can go.
	r.Key(0, ui.KeyEscape)
	r.Click("Link lead with another agent")
	r.Type("bill")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("Peer lead billing")
	if r.Daemon.Called("Peer billing lead") {
		t.Error("asked for a link to an orchestrator")
	}
}

func TestFilterAndFailure(t *testing.T) {
	r := open(t, nil)
	r.Focus("Filter agents")
	r.Type("infra")
	r.Settle()
	if _, ok := r.AccessNamed("Links of billing"); ok {
		t.Error("billing shows")
	}
	if _, ok := r.AccessNamed("Links of api"); !ok { // linked to it
		t.Error("api doesn't show")
	}
	r.Type("zzz")
	r.Settle()
	r.Has("No agent matches “infrazzz”.")

	r = open(t, nil)
	r.Daemon.Fail("Unpeer", errors.New("mesh.yaml can't be written"))
	r.Click("infra@devbox may send api tasks")
	choose(t, r, "Unlink")
	r.Has("Unlinking api and infra@devbox failed", "mesh.yaml can't be written")
}

func TestNeedsTwo(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Cards = m.Snap.Cards[:1]
	r := open(t, m)
	r.Has("Peers need two agents")
	r.Shots("peers-empty")
}

// A link with an agent on another machine works only once that machine
// allows it: until then it's shown as such, with what to write there, and
// while the machine can't say, as not known.
func TestOtherMachinesLeave(t *testing.T) {
	r := open(t, nil)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Peers["web"] = []string{"api", "infra@devbox"}
		m.Snap.Peers["infra@devbox"] = []string{"api", "web"}
		m.Snap.Links[0].Self = "mac"
	})
	allow := func(st state.State, x *registry.Allows) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Links[0].Up = st != state.Unknown
			for i := range m.Snap.Cards {
				if c := &m.Snap.Cards[i]; c.Address == "infra@devbox" {
					c.State, c.Allows = st, x
				}
			}
		})
		r.Refresh()
		r.Settle()
	}
	const both = "web and infra@devbox may send each other tasks"

	allow(state.Idle, &registry.Allows{All: true})
	if has(r, both) || !has(r, "web and infra@devbox are linked here, but devbox doesn't allow it yet") {
		t.Errorf("not allowed there: %q", r.Texts())
	}
	r.Has("devbox doesn't allow it yet: it refuses the tasks between web and infra@devbox. Allowing it writes this to its mesh.yaml, there:",
		"projects: { web: { host: mac } }\npeers: { web@mac: [infra], infra: [web@mac] }")
	r.Shots("peers-not-allowed")
	r.Click("Allow it on devbox")
	r.Called("AllowLinks devbox mac [[web infra@devbox] [infra@devbox web]]")

	allow(state.Idle, &registry.Allows{From: []string{"web"}, To: []string{"api"}, All: true})
	if !has(r, "web may send infra@devbox tasks; devbox doesn't allow the other way yet") || !has(r, "infra@devbox may send api tasks") {
		t.Errorf("one way: %q", r.Texts())
	}
	r.Has("devbox doesn't allow it yet: only web may send infra@devbox tasks. Allowing it writes this to its mesh.yaml, there:", "projects: { web: { host: mac } }\npeers: { infra: [web@mac] }")

	allow(state.Idle, &registry.Allows{From: []string{"web"}, To: []string{"api", "web"}, All: true})
	if !has(r, both) {
		t.Errorf("allowed: %q", r.Texts())
	}
	r.Hasnt("devbox doesn't allow it yet")

	allow(state.Unknown, nil)
	if has(r, both) || !has(r, "web and infra@devbox are linked here; whether devbox allows it isn't known") {
		t.Errorf("offline: %q", r.Texts())
	}
	r.Has("It isn't known whether devbox allows web and infra@devbox's link: devbox can't be asked now. Tasks between them need its mesh.yaml to allow them too.")
	r.Shots("peers-unknown")
	allow(state.Idle, nil)
	r.Has("It isn't known whether devbox allows web and infra@devbox's link: devbox's agentyard is older and doesn't say: update it in Machines. Tasks between them need its mesh.yaml to allow them too.")
}
