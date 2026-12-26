package uitest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	uib "github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's name is unique on its machine, and another machine may have
// one of the same name. These run the app with a web on this computer and
// a web on devbox: every place that names, finds or acts on one of them
// has to mean that one.

// twoWebs is the sample mesh with a web on devbox too, idle, where this
// computer's is working.
func twoWebs() *coretest.Mesh {
	m := coretest.Sample()
	host, desc, dir := "devbox", "devbox's own site", "~/srv/web"
	m.Snap.Cards = append(m.Snap.Cards, registry.Card{Address: "web@devbox", Name: "web", Host: &host, Kind: "project", State: state.Idle,
		Harness: m.Snap.Cards[1].Harness, Lifecycle: "resident", Inbound: "auto", RexSession: "web", Path: &dir, Description: &desc, Inbox: &registry.Inbox{}})
	m.Windows["web@devbox"] = []uib.Window{{ID: "w-web-far", Label: "web", Active: true}}
	m.Settings["web@devbox"] = uib.Settings{Host: "devbox", Description: desc, Model: "haiku", Auth: "forward"}
	return m
}

func heading(r *Rig, name string) bool {
	_, ok := r.AccessByRole(ui.RoleHeading, name)
	return ok
}

func stateOf(r *Rig, addr string) state.State {
	var st state.State
	r.Daemon.Update(func(m *coretest.Mesh) {
		for _, c := range m.Snap.Cards {
			if c.Address == addr {
				st = c.State
			}
		}
	})
	return st
}

func addresses(r *Rig) []string {
	var out []string
	for _, x := range r.App.Snap.Peek().Agents {
		out = append(out, x.Address)
	}
	slices.Sort(out)
	return out
}

func TestNamesakesInTheSidebar(t *testing.T) {
	r := New(t, Options{Mesh: twoWebs()})
	here, there := r.Row("web"), r.Row("web@devbox")
	if here.Bounds == there.Bounds || here.Bounds.Y > there.Bounds.Y {
		t.Fatalf("this computer's row %v, devbox's %v", here.Bounds, there.Bounds)
	}
	if !strings.HasSuffix(here.Description, "working") || !strings.HasSuffix(there.Description, "idle") {
		t.Errorf("each row's state: %q here, %q there", here.Description, there.Description)
	}
	// Each row shows its own agent, and the page says which by its address:
	// no machine's heading is beside it.
	r.ClickAgent("web@devbox")
	if v := r.App.View.Peek(); v != (app.View{Kind: app.Agent, Agent: "web@devbox"}) {
		t.Fatalf("devbox's row showed %+v", v)
	}
	if !heading(r, "web@devbox") || heading(r, "web") {
		t.Errorf("the page's heading: %q", r.Texts())
	}
	r.Shots("names-page")
	r.ClickAgent("web")
	if v := r.App.View.Peek(); v != (app.View{Kind: app.Agent, Agent: "web"}) {
		t.Fatalf("this computer's row showed %+v", v)
	}
	if !heading(r, "web") || heading(r, "web@devbox") {
		t.Errorf("the page's heading: %q", r.Texts())
	}

	// Stop and start, from each row's menu: the other never moves.
	r.ChooseAgent("web@devbox", "Stop")
	r.Called("Stop web@devbox")
	if r.Daemon.Called("Stop web") || stateOf(r, "web") != state.Working || stateOf(r, "web@devbox") != state.Stopped {
		t.Errorf("stopping devbox's: calls %q; web %s, web@devbox %s", r.Daemon.Calls(), stateOf(r, "web"), stateOf(r, "web@devbox"))
	}
	r.Until("devbox's row to say so", func() bool { return strings.HasSuffix(r.Row("web@devbox").Description, "stopped") })
	r.ChooseAgent("web", "Stop")
	r.Called("Stop web")
	r.Until("this computer's row to say so", func() bool { return strings.HasSuffix(r.Row("web").Description, "stopped") })
	r.ChooseAgent("web@devbox", "Start")
	r.Until("devbox's start", func() bool { return r.Daemon.Called("Open web@devbox") && stateOf(r, "web@devbox") == state.Idle })
	if stateOf(r, "web") != state.Stopped {
		t.Errorf("starting devbox's started this computer's: calls %q", r.Daemon.Calls())
	}
}

func TestNamesakesSettingsAndRemove(t *testing.T) {
	r := New(t, Options{Mesh: twoWebs()})
	// Settings of each are its own.
	r.ChooseAgent("web@devbox", "Settings…")
	if at := r.App.AgentSettings.Peek(); at == nil || at.Agent != "web@devbox" {
		t.Fatalf("settings of %+v", at)
	}
	field := func(value string) bool {
		return slices.ContainsFunc(r.AccessAll(), func(x ui.AccessInfo) bool { return x.Role == ui.RoleTextField && x.Value == value })
	}
	r.Until("its settings", func() bool { return field("devbox's own site") })
	if field("Vite and React front end") {
		t.Error("this computer's description is in devbox's settings")
	}
	r.Advance(time.Second)
	r.Click("Save")
	r.Called("SaveSettings web@devbox")
	if r.Daemon.Called("SaveSettings web") {
		t.Errorf("saved this computer's too: %q", r.Daemon.Calls())
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		if here, there := m.Settings["web"], m.Settings["web@devbox"]; here.Model != "opus" || here.Description != "Vite and React front end" || there.Host != "devbox" || there.Description != "devbox's own site" {
			t.Errorf("after saving devbox's: here %+v, there %+v", here, there)
		}
	})
	r.ChooseAgent("web", "Settings…")
	if at := r.App.AgentSettings.Peek(); at == nil || at.Agent != "web" {
		t.Fatalf("settings of %+v", at)
	}
	r.Until("its settings", func() bool { return field("Vite and React front end") })
	if field("devbox's own site") {
		t.Error("devbox's description is in this computer's settings")
	}
	r.Click("Cancel")

	// Removing: the dialog says which, and only that one goes.
	const ask = "Remove from agentyard…"
	r.ChooseAgent("web@devbox", ask)
	r.Settle()
	r.Has("Remove web@devbox?")
	r.Hasnt("Remove web?")
	r.Click("Cancel")
	r.ChooseAgent("web", ask)
	r.Settle()
	r.Has("Remove web?")
	r.Hasnt("Remove web@devbox?")
	r.Click("Remove")
	r.Called("Remove web")
	r.Until("it to go", func() bool { return !slices.Contains(addresses(r), "web") })
	if got := addresses(r); slices.Contains(got, "web") || !slices.Contains(got, "web@devbox") {
		t.Fatalf("after this computer's went: %v", got)
	}
	r.Row("web@devbox") // still there, and now the only web
	r.ChooseAgent("web@devbox", ask)
	r.Settle()
	r.Has("Remove web@devbox?")
	r.Click("Remove")
	r.Called("Remove web@devbox")
	r.Until("it to go", func() bool { return !slices.Contains(addresses(r), "web@devbox") })
}

// The other way round: devbox's goes first, and this computer's stays.
func TestRemoveTheFarNamesake(t *testing.T) {
	r := New(t, Options{Mesh: twoWebs()})
	r.Go("web") // its page is on screen while the other goes
	r.ChooseAgent("web@devbox", "Remove from agentyard…")
	r.Settle()
	r.Click("Remove")
	r.Called("Remove web@devbox")
	r.Until("it to go", func() bool { return !slices.Contains(addresses(r), "web@devbox") })
	r.Settle()
	if got := addresses(r); !slices.Contains(got, "web") || slices.Contains(got, "web@devbox") {
		t.Fatalf("after devbox's went: %v", got)
	}
	if v := r.App.View.Peek(); v != (app.View{Kind: app.Agent, Agent: "web"}) || !heading(r, "web") {
		t.Errorf("this computer's page went with it: %+v", v)
	}
	if r.Daemon.Called("Remove web") || r.Daemon.Called("Stop web") {
		t.Errorf("calls %q", r.Daemon.Calls())
	}
}

func TestSwitcherAndPaletteTellNamesakesApart(t *testing.T) {
	r := New(t, Options{Mesh: twoWebs()})
	r.Go("api")
	r.Press(keys.Agents)
	r.Type("web")
	r.Settle()
	// Two rows, each read out with its address; the machine is the badge.
	var rows []string
	for _, x := range r.AccessAll() {
		if x.Role == ui.RoleListItem && strings.HasPrefix(x.Name, "web") {
			rows = append(rows, x.Name)
		}
	}
	slices.Sort(rows)
	if !slices.Equal(rows, []string{"web", "web@devbox"}) {
		t.Fatalf("the switcher's rows for web: %q of %q", rows, r.Texts())
	}
	r.Shots("names-switcher")
	r.Click("web@devbox")
	if v := r.App.View.Peek(); v.Agent != "web@devbox" {
		t.Fatalf("choosing web@devbox went to %+v", v)
	}
	// Typing the address finds that one alone.
	r.Press(keys.Agents)
	r.Type("web@devbox")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "web@devbox" {
		t.Errorf("web@devbox, typed, went to %+v", v)
	}
	r.Go("api")
	r.Press(keys.Agents)
	r.Type("web")
	r.Settle()
	r.Click("web")
	if v := r.App.View.Peek(); v.Agent != "web" {
		t.Fatalf("choosing web went to %+v", v)
	}

	// The palette's commands are those of the agent on screen, under its address.
	r.Press(keys.Palette)
	r.Has("Restart web")
	r.Hasnt("Restart web@devbox")
	r.Type("stop")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("Stop web")
	r.Go("web@devbox")
	r.Press(keys.Palette)
	r.Has("Restart web@devbox")
	r.Type("stop")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Called("Stop web@devbox")
}

// Both need you: the list over the machines says which by address.
func TestNamesakesNeedYou(t *testing.T) {
	m := twoWebs()
	for i := range m.Snap.Cards {
		if c := &m.Snap.Cards[i]; c.Name == "web" {
			c.State, c.StateReason = state.Blocked, ptr("permission prompt")
		}
	}
	r := New(t, Options{Mesh: m})
	for _, label := range []string{"web needs you", "web@devbox needs you"} {
		if _, ok := r.AccessByRole(ui.RoleButton, label); !ok {
			t.Errorf("no %q: %q", label, r.Texts())
		}
	}
	r.Click("web@devbox needs you")
	if v := r.App.View.Peek(); v.Agent != "web@devbox" {
		t.Errorf("it showed %+v", v)
	}
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.Click("web needs you")
	if v := r.App.View.Peek(); v.Agent != "web" {
		t.Errorf("it showed %+v", v)
	}
}

func ptr[T any](v T) *T { return &v }

// Links both ways between namesakes, and the tasks between them.
func TestNamesakesLinksAndMessages(t *testing.T) {
	m := twoWebs()
	m.Snap.Links[0].Self = "mac"
	m.Snap.Tasks = append(m.Snap.Tasks,
		wire.Task{TaskID: "t-21", Status: "completed", From: "web", To: "web@devbox", Message: "Which version do you serve?", Summary: "4.2, since Tuesday.", Trace: "tr-9"},
		wire.Task{TaskID: "t-22", Status: "working", From: "web@devbox", To: "web", Message: "And you?", Trace: "tr-9"})
	r := New(t, Options{Mesh: m, Width: 1320, Height: 1800}) // the whole list shows
	r.App.Show(app.View{Kind: app.Peers})
	r.Settle()
	r.Click("Link web with another agent")
	r.Type("web")
	r.Settle()
	if _, ok := r.AccessByRole(ui.RoleListItem, "web@devbox"); !ok {
		t.Fatalf("no web@devbox to link with: %q", r.Texts())
	}
	r.Click("web@devbox")
	r.Called("Peer web web@devbox")
	r.Key(0, ui.KeyEscape) // the list stays open, to link several
	r.Settle()
	// devbox hasn't said it allows it: what to write there names this
	// computer's web by the key it can have beside devbox's own.
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "web@devbox" {
				c.Allows = &registry.Allows{All: true}
			}
		}
	})
	r.Refresh()
	r.Settle()
	r.Has("web and web@devbox are linked here, but devbox doesn't allow it yet",
		"devbox doesn't allow it yet: it refuses the tasks between web and web@devbox. Allowing it writes this to its mesh.yaml, there:",
		"projects: { web@mac: {} }\npeers: { web@mac: [web], web: [web@mac] }")
	r.Shots("names-peers")
	r.Click("Allow it on devbox")
	r.Called("AllowLinks devbox mac [[web web@devbox] [web@devbox web]]")
	// Allowed there too: one link, both ways, between two agents.
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "web@devbox" {
				c.Allows = &registry.Allows{From: []string{"web"}, To: []string{"web"}, All: true}
			}
		}
	})
	r.Refresh()
	r.Settle()
	r.Has("web and web@devbox may send each other tasks")
	r.Click("web and web@devbox may send each other tasks")
	if want := []string{"Both ways", "Only web sends web@devbox tasks", "Only web@devbox sends web tasks", "-", "Unlink"}; !slices.Equal(r.Menu(), want) {
		t.Errorf("the link's menu %q", r.Menu())
	}
	if err := r.ChooseMenuItem("Only web@devbox sends web tasks"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	r.Called("Unpeer web web@devbox")
	if r.Daemon.Called("Unpeer web@devbox web") {
		t.Errorf("the other way went too: %q", r.Daemon.Calls())
	}

	// Messages: who sent whom what, by address.
	r.App.Show(app.View{Kind: app.Messages})
	r.Settle()
	r.Has("Which version do you serve?", "And you?", "Go to web", "Go to web@devbox")
	r.Click("Go to web@devbox")
	if v := r.App.View.Peek(); v.Agent != "web@devbox" {
		t.Errorf("a task's web@devbox went to %+v", v)
	}
}
