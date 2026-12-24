package peers_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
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
	r.Has("who may send tasks to whom", "5 links among 8 agents", "No peers", "web and api may send each other tasks", "infra may send api tasks", "devbox")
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
	r.Click("infra may send api tasks")
	choose(t, r, "Unlink")
	r.Has("Unlinking api and infra failed", "mesh.yaml can't be written")
}

func TestNeedsTwo(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Cards = m.Snap.Cards[:1]
	r := open(t, m)
	r.Has("Peers need two agents")
	r.Shots("peers-empty")
}
