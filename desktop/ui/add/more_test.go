package add_test

import (
	"slices"
	"strings"
	"testing"

	mygo "github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/ui"
)

// pick opens the drop-down, which has the name of its tab.
func pick(r *uitest.Rig) {
	r.T.Helper()
	x, ok := r.AccessByRole(mygo.RolePopUpButton, "Agent")
	if !ok {
		r.T.Fatal("no coding agents to choose from")
	}
	r.ClickAt(x.Bounds.Center())
	r.Settle()
}

// An agent can be a coding agent that isn't here yet: it's added from the
// form, which keeps what was filled in, and is chosen there.
func TestMoreCodingAgents(t *testing.T) {
	r := uitest.New(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Name", "keepme")
	pick(r)
	r.Click("More coding agents…")
	r.Settle()
	r.Has("Small ones")
	r.Hasnt("\x00more")
	r.Shots("add-more-coding-agents")
	r.Click("The folder Small ones")
	r.Click("Add Quill")
	r.Settle()
	r.Click("Add")
	r.Settle()
	r.Called("AddCodingAgent quill")
	r.Hasnt("Small ones", "More coding agents")
	r.Has("quill")
	r.Has("keepme")

	// Nothing is chosen when it's left.
	pick(r)
	r.Click("Default")
	pick(r)
	r.Click("More coding agents…")
	r.Settle()
	r.Click("Cancel")
	r.Settle()
	r.Hasnt("\x00more")
}

// Where the user doesn't have agentyard's default, a new agent says what it
// is, and there's no default to choose.
func TestNoDefault(t *testing.T) {
	all := harness.All()
	harness.Shelve(func(n string) bool { return n == all[0].Info().Name })
	t.Cleanup(func() { harness.Shelve(func(string) bool { return false }) })
	m := coretest.Sample()
	for host, x := range m.Machines { // the one signed in to
		x.Logins = []ui.Login{{Harness: all[2].Info().Name, Here: true, Known: true}}
		m.Machines[host] = x
	}
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Until("it's chosen", func() bool { return r.HasText(all[2].Info().Label) })
	pick(r)
	r.Has(all[1].Info().Label)
	if got := strings.Join(r.Texts(), "\n"); strings.Contains(got, ", unless the project or your defaults say otherwise") || strings.Contains(got, all[0].Info().Label) {
		t.Errorf("%q", got)
	}
}

// On another machine the form offers that machine's coding agents, one that
// this computer hasn't got included, and then this computer's.
func TestAnotherMachinesCodingAgents(t *testing.T) {
	all := harness.All()
	m := coretest.Sample()
	x := m.Machines["devbox"]
	x.Harnesses = []ui.Choice{{ID: "quill", Label: "Quill", Detail: "a small one", Available: true}}
	x.Logins = []ui.Login{{Harness: "quill", Here: true, Known: true}}
	m.Machines["devbox"] = x
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Until("the one signed in to there is chosen", func() bool { return r.HasText("Quill") })
	pick(r)
	r.Has("a small one")
	r.Has(all[0].Info().Label)
	r.Has(all[1].Info().Label)
	if slices.Contains(r.Texts(), all[0].Info().Name+", unless the project or your defaults say otherwise") {
		t.Error("the default by its short name")
	}
}
