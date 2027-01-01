package machines_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
)

func many(n int) func(*coretest.Mesh) {
	return func(m *coretest.Mesh) {
		dev := m.Machines["devbox"]
		for i := range n {
			name := fmt.Sprintf("node-%02d", i)
			m.Hosts = append(m.Hosts, core.Host{Name: name, Target: "me@" + name + ".example.com"})
			l := m.Snap.Links[0]
			l.Host = name
			if i%5 == 3 {
				l.Up, l.LastError, l.Dials = false, "ssh: connect to host "+name+" port 22: Connection refused", true
			}
			m.Snap.Links = append(append([]control.LinkInfo(nil), m.Snap.Links...), l)
			dev.Host = name
			m.Machines[name] = dev
		}
	}
}

// Many machines fit in one window, a search finds one, and what's done most
// with it is a click away.
func TestManyMachines(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	many(10)(m)
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 840})
	r.App.Show(app.View{Kind: app.Machines})
	r.Settle()
	for i := range 10 {
		if b, ok := r.Find(fmt.Sprintf("Details of node-%02d", i)); !ok || b.Y+b.H > 840 {
			t.Errorf("node-%02d is at %v, out of the window", i, b)
		}
	}
	r.Shots("machines-many")
	search := "Find a machine"
	for q, want := range map[string]string{"node-07": "node-07", "infra": "devbox", "DEVBOX example.com": "devbox", "daemon running": "This computer"} {
		r.Fill(search, q)
		r.Has("Details of " + want)
		if n := rows(r); n != 1 {
			t.Errorf("%q finds %d machines", q, n)
		}
	}
	r.Fill(search, "not linked")
	if n := rows(r); n != 2 {
		t.Errorf("%d machines aren't linked", n)
	}
	r.Has("is there, but takes no ssh connections.")
	r.Fill(search, "nothing like it")
	r.Has("No machine matches.")
	r.Fill(search, "")

	// The quick actions, as buttons and in the menu of a right click.
	if !r.Off("Add a project on node-03") || r.Off("Add a project on node-04") {
		t.Error("a project can be added only where it's linked")
	}
	r.Click("Add a project on node-04")
	if q := r.App.AddProject.Peek(); q == nil || q.Host != "node-04" {
		t.Errorf("asks for %+v", q)
	}
	r.App.AddProject.Set(nil)
	r.Settle()
	r.Click("Update node-04")
	if q := r.App.AddMachine.Peek(); q == nil || q.Name != "node-04" || !q.Update {
		t.Errorf("asks for %+v", q)
	}
	r.Click("Done")
	r.Choose("Details of node-05", "Details")
	r.Has("None yet: sign in below")
	r.Shots("machines-many-details")
}

func rows(r *uitest.Rig) (n int) {
	for _, x := range r.AccessAll() {
		if strings.HasPrefix(x.Name, "Details of ") {
			n++
		}
	}
	return n
}
