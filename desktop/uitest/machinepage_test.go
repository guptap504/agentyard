package uitest

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/internal/harness"
)

// The page of a machine: in the sidebar, as another takes its place, and when
// it can't be asked.

// fleet is the sample with n more machines, each like devbox.
func fleet(n int) *coretest.Mesh {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	for i := range n {
		name := fmt.Sprintf("node-%02d", i)
		m.Hosts = append(m.Hosts, core.Host{Name: name, Target: "me@" + name + ".example.com"})
		l := m.Snap.Links[0]
		l.Host = name
		m.Snap.Links = append(slices.Clone(m.Snap.Links), l)
		x := m.Machines["devbox"]
		x.Host = name
		m.Machines[name] = x
	}
	return m
}

func onPage(r *Rig, host string, at app.Entry) {
	r.T.Helper()
	r.Settle()
	if v := r.App.View.Peek(); v != (app.View{Kind: app.Machine, Host: host, Entry: at}) {
		r.T.Fatalf("on %+v, not on %q at %s", v, host, at)
	}
}

// link changes devbox's link.
func link(r *Rig, fn func(m *coretest.Mesh)) {
	r.T.Helper()
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Links = slices.Clone(m.Snap.Links)
		fn(m)
	})
	r.Refresh()
	r.Settle()
}

func screen(r *Rig) string { return strings.Join(r.Texts(), "\n") }

func pick(r *Rig, menu, item string) {
	r.T.Helper()
	r.ScrollTo(menu)
	r.Click(menu)
	if err := r.ChooseMenuItem(item); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

// A machine's name and its menu open its page, of this computer's too; the
// one that's open is marked, and another one's opens at the same entry.
func TestMachinePageFromTheSidebar(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0)})
	r.Go("web")
	marked := func(want string) {
		t.Helper()
		for _, name := range []string{"This computer", "devbox"} {
			if x, ok := r.AccessByRole(ui.RoleButton, "Open "+name); !ok || x.Checked != (name == want) {
				t.Errorf("%s is marked: %v, with %s open", name, x.Checked, want)
			}
		}
	}
	marked("")
	r.Click("Open This computer")
	onPage(r, "", app.Overview)
	marked("This computer")
	r.Shots("page-overview-here")
	r.MachineMenu("devbox", "Settings")
	onPage(r, "devbox", app.Overview)
	marked("devbox")
	r.Has("me@devbox.example.com")
	r.Shots("page-overview")
	r.MachineMenu("", "Settings")
	onPage(r, "", app.Overview)
	for _, v := range app.MachineViews {
		r.Click(v.Title)
		onPage(r, "", v.Entry)
		if x, ok := r.AccessByRole(ui.RoleButton, v.Title); !ok || !x.Checked {
			t.Errorf("%s isn't marked in the list", v.Title)
		}
		r.Click("Open devbox")
		onPage(r, "devbox", v.Entry)
		marked("devbox")
		r.Shots("page-" + string(v.Entry))
		r.Click("Open This computer")
		onPage(r, "", v.Entry)
	}
	r.Press(keys.Back)
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "web" {
		t.Errorf("back went to %+v", v)
	}
}

// The settings are the app's own, and the machines have an entry in the menu.
func TestMachinesAreNoSetting(t *testing.T) {
	r := New(t)
	r.Press(keys.Settings)
	r.Settle()
	for _, v := range []string{"Machines", "Connectors", "Coding agents"} {
		if _, ok := r.AccessByRole(ui.RoleButton, v); ok {
			t.Errorf("%s is in the settings", v)
		}
	}
	pick(r, "Menu", "Machines")
	if v := r.App.View.Peek(); v.Kind != app.Machines {
		t.Fatalf("on %+v", v)
	}
	r.Click("Details of devbox")
	onPage(r, "devbox", app.Overview)
}

// What's chosen for one machine is another's only once the user says so, and
// what couldn't be done there is said.
func TestEachMachineHasItsOwn(t *testing.T) {
	r := New(t, Options{Mesh: fleet(2), Height: 1000})
	r.Sys.Answer = func(native.Question) int { return 0 }
	x := harness.All()[0].Info() // one that's up to date
	r.Machine("devbox", app.CodingAgents)
	r.Click(x.Label + "'s version")
	r.Click("Stay on 3.1.2")
	r.Called("SetCodingAgent devbox " + x.Name + " 3.1.2")
	r.Until("devbox's own version", func() bool { return r.HasText("Stay on 3.1.2") })
	r.Machine("", app.CodingAgents)
	r.Until("this computer's", func() bool { return r.HasText("Look for updates") })
	r.Hasnt("Stay on 3.1.2")
	r.Machine("devbox", app.CodingAgents)
	r.Until("devbox's own version still", func() bool { return r.HasText("Stay on 3.1.2") })

	// To all of them; one can't.
	r.Daemon.Update(func(m *coretest.Mesh) { m.Older = map[string]bool{"node-01": true} })
	pick(r, "More for "+x.Label, "Use on all machines…")
	if q := r.Sys.Asked(); !strings.Contains(q[len(q)-1].Detail, "version 3.1.2") {
		t.Errorf("asked %+v", q[len(q)-1])
	}
	r.Called("CodingAgentEverywhere devbox " + x.Name)
	r.Until("who couldn't", func() bool {
		return strings.Contains(screen(r), "node-01's agentyard is older than this one: update it on its page first")
	})
	r.Shots("page-everywhere-failed")
	r.Machine("", app.CodingAgents)
	r.Until("it's here too", func() bool { return r.HasText("Stay on 3.1.2") })
	if strings.Contains(screen(r), "node-01's agentyard") {
		t.Error("another machine's page has the error of devbox's")
	}
	r.Daemon.Update(func(m *coretest.Mesh) { m.Older = nil })
	pick(r, "More for "+x.Label, "Use on all machines…")
	r.Until("they all have it", func() bool { return strings.Contains(screen(r), x.Label+" is now the same on all machines") })

	// A repository.
	r.Machine("devbox", app.CodingAgents)
	r.Click("Repositories…")
	r.Hasnt("Folder…") // it would be one of this computer's
	r.Click("Repository")
	r.Type("git@github.com:acme/agents.git")
	r.Key(0, ui.KeyEnter)
	r.Until("it's there", func() bool { return r.HasText("git@github.com:acme/agents") })
	r.Called("AddAgentRepo devbox git@github.com:acme/agents.git")
	pick(r, "More for git@github.com:acme/agents", "Use on all machines")
	r.Called("AgentRepoEverywhere git@github.com:acme/agents.git")
	r.Shots("page-repositories")
	r.Click("Close")
	r.Machine("", app.CodingAgents)
	r.Click("Repositories…")
	r.Until("it's here too", func() bool { return r.HasText("git@github.com:acme/agents") })
}

// A machine that isn't linked has its page: what's known shows, the rest says
// why it can't, and comes by itself.
func TestMachinePageOffline(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0)})
	why := "ssh: connect to host devbox port 22: Operation timed out"
	is := true
	set := func(up bool) {
		if up == is {
			return
		}
		is = up
		link(r, func(m *coretest.Mesh) {
			l := &m.Snap.Links[0]
			if l.Up, l.LastError = up, ""; !up {
				l.LastError = why
			}
		})
	}
	set(false)
	r.Click("Open devbox")
	onPage(r, "devbox", app.Overview)
	r.Has("infra@devbox", "0.8.5", "Its isolation and logins show here once it's linked.", why)
	r.Shots("page-offline-overview")
	for _, v := range app.MachineViews[1:] {
		r.Click(v.Title)
		r.Has("devbox isn't linked now", why)
		r.Shots("page-offline-" + string(v.Entry))
	}
	for entry, want := range map[app.Entry]string{app.CodingAgents: "Look for updates", app.Connectors: "Add account…", app.Programs: "gVisor"} {
		set(false)
		r.Machine("devbox", entry)
		r.Hasnt(want)
		set(true)
		r.Until(string(entry)+" by itself", func() bool { return r.HasText(want) })
		r.Hasnt("devbox isn't linked now")
	}
	// It goes while it shows.
	set(false)
	r.Has("devbox isn't linked now")
}

// Whatever entry is open says that the list of machines couldn't be read.
func TestMachinePageUnlisted(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0)})
	r.Daemon.Fail("Hosts", errors.New("mesh.yaml has a mistake"))
	for _, v := range app.MachineViews {
		r.Show(app.Home)
		r.Machine("devbox", v.Entry)
		r.Until(v.Title, func() bool {
			return r.HasText("The list of machines couldn't be read: mesh.yaml has a mistake")
		})
	}
}

// One whose agentyard is older says so, with the button that updates it.
func TestMachinePageOlder(t *testing.T) {
	m := fleet(0)
	m.Older = map[string]bool{"devbox": true}
	m.Snap.Links[0].Outdated = true
	r := New(t, Options{Mesh: m})
	r.Machine("devbox", app.Overview)
	r.Has("devbox runs an older agentyard (0.8.5) than this app")
	for entry, want := range map[app.Entry]string{app.CodingAgents: "Update it, and its coding agents show here by themselves. Its agents keep running.", app.Connectors: "Update it, and its connectors show here by themselves. Its agents keep running."} {
		r.Machine("devbox", entry)
		r.Until("what to do", func() bool { return r.HasText(want) })
		r.Hasnt("update it on its page first")
		r.Shots("page-older-" + string(entry))
	}
	r.Click("Update devbox")
	r.Called("AddHost devbox")
	r.Click("Done")
	link(r, func(m *coretest.Mesh) {
		m.Older = nil
		m.Snap.Links[0].Outdated, m.Snap.Links[0].Build = false, "newer"
	})
	r.Until("they load", func() bool { return r.HasText("Add account…") || r.HasText("Look for updates") })
	r.Hasnt("is older than on this computer")
}

// Another failure can be tried again.
func TestMachinePageUnread(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0)})
	for method, entry := range map[string]app.Entry{"CodingAgents": app.CodingAgents, "Connectors": app.Connectors} {
		r.Daemon.Fail(method, errors.New("the disk is full"))
		r.Machine("devbox", entry)
		r.Until("why", func() bool { return strings.Contains(screen(r), "on devbox couldn't be read: the disk is full") })
		r.Daemon.Fail(method, nil)
		r.Click("Try again")
		r.Until("it's there", func() bool { return r.HasText("Look for updates") })
	}
}

// A machine that's removed elsewhere while its page is open leaves the list of
// those that are left, and a word.
func TestMachineGoneWhileOpen(t *testing.T) {
	r := New(t, Options{Mesh: fleet(1)})
	r.Go("web")
	r.Machine("node-00", app.CodingAgents)
	link(r, func(m *coretest.Mesh) {
		m.Hosts = m.Hosts[:1]
		m.Snap.Links = m.Snap.Links[:1]
	})
	r.Until("the list", func() bool { return r.App.View.Peek().Kind == app.Machines })
	r.Has("node-00 isn't one of your machines any more")
	r.Press(keys.Back)
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "web" {
		t.Errorf("back went to %+v", v)
	}
}

// With little room the list is its icons, and nothing on the page is cut.
func TestMachinePageNarrow(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0), Width: 720, Height: 620})
	for _, host := range []string{"", "devbox"} {
		for _, v := range app.MachineViews {
			r.Machine(host, v.Entry)
			r.Shots("page-narrow-" + host + string(v.Entry))
			if nav, ok := r.AccessByRole(ui.RoleNavigation, "The page of "+map[string]string{"": "This computer", "devbox": "devbox"}[host]); !ok || nav.Bounds.W > 60 {
				t.Errorf("the list is %+v", nav.Bounds)
			}
			for _, x := range r.AccessAll() {
				if x.Role == ui.RoleButton && x.Bounds.X+x.Bounds.W > 721 {
					t.Errorf("%s of %q: %q ends at %v", v.Title, host, x.Name, x.Bounds.X+x.Bounds.W)
				}
			}
		}
	}
}

// Forty machines: each page is a click away, and only what's looked at is
// asked.
func TestFortyMachines(t *testing.T) {
	r := New(t, Options{Mesh: fleet(40)})
	began := time.Now()
	for _, i := range []int{0, 20, 39} {
		name := fmt.Sprintf("node-%02d", i)
		r.ScrollTo("Open " + name)
		r.Click("Open " + name)
		onPage(r, name, app.Overview)
		r.Click("Coding agents")
		r.Until("its coding agents", func() bool { return r.HasText("Look for updates") })
		r.Click("Overview")
	}
	r.Shots("page-forty")
	if d := time.Since(began); d > 20*time.Second {
		t.Errorf("it took %s", d)
	}
	r.App.Palette.Set(true)
	r.Settle()
	r.Type("node-20 connectors")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	onPage(r, "node-20", app.Connectors)
}

// The connectors of another machine are its own, for all agents, and with no
// standby: that's for accounts on this computer.
func TestConnectorsOfAnotherMachine(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0), Height: 1000})
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Machine("devbox", app.Connectors)
	r.Until("there are none", func() bool {
		return r.HasText("No accounts live on devbox yet. Add one that's available, or an MCP server.")
	})
	r.Has("Accounts that live on devbox. They work while devbox is on, for agents on any machine. You sign in once, and agentyard makes the calls: no agent gets the sign-in. Each agent can use only what you turn on for it.")
	r.Shots("page-connectors-none")
	r.Click("Add account…")
	r.Has("Add an account on devbox")
	r.Shots("page-add-account")
	r.Fill("Search the services", "github")
	r.Click("An account of GitHub")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Click("Add")
	r.Until("it's open", func() bool { return r.HasText("Agents") && strings.Contains(screen(r), "No agent can use it yet.") })
	r.Called("AddPlugin devbox github GitHub")
	r.ScrollTo("Choose agents…")
	r.Click("Choose agents…")
	r.Until("its agents", func() bool { return r.HasText("infra@devbox") })
	if a, b := r.Texts(), "infra@devbox"; slices.Index(a[slices.Index(a, "Agents that may use GitHub"):], b) > slices.Index(a[slices.Index(a, "Agents that may use GitHub"):], "docs") {
		t.Error("its own aren't first")
	}
	r.Click("infra@devbox")
	r.Shots("page-connectors-agents")
	r.Click("Save")
	r.Called("LetUse devbox github infra@devbox read")
	r.Key(0, ui.KeyEscape)
	r.Settle()

	// As it is there, on this computer.
	pick(r, "More for the connector GitHub", "Use on all machines…")
	r.Called("PluginEverywhere devbox github")
	r.Machine("", app.Connectors)
	r.Has("GitHub", "Gmail")
}

// "More coding agents…" adds to the machine the new agent is for.
func TestMoreCodingAgentsThere(t *testing.T) {
	r := New(t, Options{Mesh: fleet(0), Height: 1000})
	r.App.MoreAgents.Set(&app.MoreAgents{Host: "devbox", Then: func(string) {}})
	r.Settle()
	free := ""
	for _, x := range harness.All() {
		if _, ok := r.Find("Add " + x.Info().Label); ok {
			free = x.Info().Name
			r.ScrollTo("Add " + x.Info().Label)
			r.Click("Add " + x.Info().Label)
			break
		}
	}
	if free == "" {
		t.Fatalf("nothing to add: %q", r.Texts())
	}
	r.Settle()
	r.Until("it's added", func() bool {
		if _, ok := r.AccessByRole(ui.RoleButton, "Add"); ok {
			r.Click("Add")
		}
		return r.Daemon.Called("AddCodingAgent devbox " + free)
	})
}

// A machine's menu in the sidebar: an agent there, its page, and its shells.
func TestMachineMenu(t *testing.T) {
	r := New(t)
	r.Settle()
	r.MachineMenu("devbox", "Shell")
	shells := func(host string) {
		t.Helper()
		r.Settle()
		if v := r.App.View.Peek(); v != (app.View{Kind: app.Shell, Host: host}) {
			t.Errorf("shows %+v", v)
		}
		if _, ok := r.AccessByRole(ui.RoleNavigation, "The page of "+cmp.Or(host, "This computer")); ok {
			t.Error("the settings' list is beside the shells")
		}
	}
	shells("devbox")
	r.Shots("machine-shell")
	r.MachineMenu("devbox", "Settings")
	onPage(r, "devbox", app.Overview)
	r.MachineMenu("", "Shell")
	shells("")
	r.MachineMenu("devbox", "Add an agent…")
	if x := r.App.AddProject.Peek(); x == nil || x.Host != "devbox" {
		t.Errorf("the form is for %+v", x)
	}
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Go("web") // from the shells of a machine, back to them
	r.Press(keys.Back)
	shells("")

	// None can be added where nothing can be asked.
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Links[0].Up = false })
	r.Until("it's away", func() bool {
		_, s := app.HostStatus(r.App.Snap.Peek(), "devbox", time.Now())
		return strings.Contains(s, "not linked")
	})
	r.Click("devbox: actions")
	if err := r.ChooseMenuItem("Add an agent…"); err == nil {
		t.Error("an agent can be added to a machine that isn't linked")
	}
}
