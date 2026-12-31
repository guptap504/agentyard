package add_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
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

// A project that's on the machine already and isn't listed here is listed,
// with the settings it has there: not the form's, and not started.
func TestListsWhatIsThere(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) { m.Already = map[string]string{"~/shop": "store"} })
	r.Show(app.Activity)
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/shop")
	r.Click("More options")
	r.Fill("Description", "Sells things.")
	r.Click("Isolation & login")
	r.Click("Login of " + forms.Here())
	r.Click("Add and start")
	r.Has("already project store", "store@devbox")
	r.Hasnt("Add and start store", "Login")
	r.Click("List store@devbox here")
	r.Called("Add store")
	if r.Daemon.Called("SaveSettings store@devbox") || r.Daemon.Called("Start store@devbox") {
		t.Error("its settings were changed, or it was started")
	}
}
