package add_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/ui"
)

// A form that opens just before its machine's link is up, as right after the
// machine was added: once the link is up it offers what the machine has.
func TestFormWaitsForTheLink(t *testing.T) {
	m := coretest.Sample()
	was := m.Machines["devbox"]
	delete(m.Machines, "devbox") // no answer yet
	m.Snap.Links[0].Up = false
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1100})
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Has("offers couldn't be read")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Machines = map[string]ui.Machine{"": m.Machines[""], "devbox": was}
		m.Snap.Links[0].Up = true
	})
	r.Refresh()
	r.Settle()
	r.Hasnt("offers couldn't be read")
	r.Click("Isolation & login")
	r.Has("No isolation")
}
