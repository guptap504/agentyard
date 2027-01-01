package uitest

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/state"
)

func withSubs(t *testing.T, o ...Options) *Rig {
	t.Helper()
	m := coretest.Sample()
	m.AddSubs()
	var opt Options
	if len(o) > 0 {
		opt = o[0]
	}
	opt.Mesh = m
	return New(t, opt)
}

func tabIDs(r *Rig) (ids []string, at string) {
	b := r.App.PeekBar(r.App.View.Peek().Agent)
	for _, x := range b.Tabs {
		ids = append(ids, x.ID)
	}
	if b.At >= 0 {
		at = b.Tabs[b.At].ID
	}
	return ids, at
}

// terminalOf is the agent and window of the terminal on screen.
func terminalOf(r *Rig) string {
	x := r.Showing()
	if x == nil {
		return ""
	}
	at, err := x.Options.Attach()
	if err != nil {
		return err.Error()
	}
	return at.Agent + " " + at.Window
}

func wantTabs(t *testing.T, r *Rig, at string, want ...string) {
	t.Helper()
	r.Until("its tabs", func() bool { ids, on := tabIDs(r); return slices.Equal(ids, want) && on == at })
}

// An agent and its subagents have one tab bar, whichever is on screen: each
// subagent that runs has a tab, and its window isn't one of its agent's.
func TestSubagentsShareTheTabs(t *testing.T) {
	r := withSubs(t)
	all := []string{"w-web", "sub:web/review", "sub:web/tests", "sh-web"}
	r.Go("web")
	wantTabs(t, r, "w-web", all...)
	r.Shots("subagents-main")
	r.ClickAgent("web/review")
	wantTabs(t, r, "sub:web/review", all...)
	r.Until("its terminal", func() bool { return terminalOf(r) == "web/review w-web/review" })
	r.Has("web/review")
	r.Shots("subagents-sub")

	// The keys go through all of them, from either.
	for i, id := range all {
		r.Press(keys.WindowAt(i))
		wantTabs(t, r, id, all...)
	}
	r.Press(keys.NextWindow)
	wantTabs(t, r, "w-web", all...)
	r.Press(keys.NextWindow)
	wantTabs(t, r, "sub:web/review", all...)
	if v := r.App.View.Peek(); v.Agent != "web/review" {
		t.Errorf("on %+v", v)
	}
	// A move is kept from there too.
	r.App.MoveTab("web/review", 1, 3)
	r.Settle()
	wantTabs(t, r, "sub:web/review", "w-web", "sub:web/tests", "sh-web", "sub:web/review")

	// A shell, the canvas and the editor are the agent's.
	r.Press(keys.NewShell)
	r.Until("a shell", func() bool { _, at := tabIDs(r); return strings.HasPrefix(at, "sh-") })
	r.Called("Shell web")
	r.Go("web/review")
	r.App.ShowPane("web/review", app.Canvas)
	r.Settle()
	if v, o := r.App.View.Peek(), r.App.PeekTabs("web"); v.Agent != "web" || o.Pane != app.Canvas {
		t.Errorf("the canvas is on %+v, %q", v, o.Pane)
	}
	// ⌘P finds a file of the project from a subagent.
	r.Go("web/review")
	r.Press(keys.GoFile)
	r.Until("the files", func() bool { return r.HasText("package.json") })
}

// Closing a subagent's tab stops it, after asking if it's at work, and leaves it
// in the sidebar.
func TestClosingASubagentsTab(t *testing.T) {
	r := withSubs(t)
	var asked native.Question
	answer := 1
	r.Sys.Answer = func(q native.Question) int { asked = q; return answer }
	r.Go("web/review")
	wantTabs(t, r, "sub:web/review", "w-web", "sub:web/review", "sub:web/tests", "sh-web")
	r.Press(keys.CloseWindow)
	r.Called("Stop web/review")
	wantTabs(t, r, "w-web", "w-web", "sub:web/tests", "sh-web")
	if asked.Message != "" {
		t.Errorf("asked %q", asked.Message)
	}
	r.Row("web/review")

	r.Click("Close tests")
	r.Until("the question", func() bool { return strings.Contains(asked.Message, "web/tests") })
	if r.Daemon.Called("Stop web/tests") {
		t.Fatal("it was stopped with Cancel")
	}
	r.Settle()
	wantTabs(t, r, "w-web", "w-web", "sub:web/tests", "sh-web") // it isn't shown, either
	if r.Daemon.Called("Open web/tests") {
		t.Error("closing it opened it")
	}
	answer = 0
	r.Click("Close tests")
	r.Until("the stop", func() bool { return r.Daemon.Called("Stop web/tests") })
	wantTabs(t, r, "w-web", "w-web", "sh-web")

	// One that's stopped has a tab while it's on screen, and its own page.
	r.ClickAgent("web/docs")
	wantTabs(t, r, "sub:web/docs", "w-web", "sub:web/docs", "sh-web")
	r.Until("its page", func() bool { return r.HasText("Start docs") })
	r.Shots("subagents-stopped")
	r.Click("Start docs")
	r.Called("Open web/docs")
	r.Until("its terminal", func() bool { return terminalOf(r) == "web/docs w-web/docs" })
}

// The sidebar has them under their agent. Folded away, the agent's row says the
// most urgent of all their states, and a restart remembers it.
func TestSubagentsFold(t *testing.T) {
	r := withSubs(t)
	r.Daemon.SetState("web/review", state.Blocked, "permission prompt")
	r.Refresh()
	r.Shots("subagents-home")
	if got := r.Row("web").Description; !strings.HasSuffix(got, "\nworking") {
		t.Errorf("web is %q", got)
	}
	if got := r.Row("web/review").Description; !strings.HasSuffix(got, "\nblocked") {
		t.Errorf("web/review is %q", got)
	}
	r.Row("infra/audit@devbox")
	r.Click("Hide the subagents of web")
	r.Settle()
	r.Shots("subagents-folded")
	if got := r.Row("web").Description; !strings.HasSuffix(got, "\nblocked") || !strings.Contains(got, "web/review: ") {
		t.Errorf("web is %q, folded", got)
	}
	rows := func() (out []string) {
		for _, x := range r.AccessAll() {
			if x.Role == ui.RoleButton && strings.HasPrefix(x.Name, "web/") && !strings.Contains(x.Name, " ") {
				out = append(out, x.Name)
			}
		}
		return out
	}
	if got := rows(); len(got) > 0 {
		t.Errorf("%q show, folded", got)
	}
	// Stepping leaves them out, but one that's gone to shows.
	r.Go("web")
	r.Press(keys.NextAgent)
	r.Settle()
	if v := r.App.View.Peek(); app.MainOf(v.Agent) == "web" {
		t.Errorf("on %+v", v)
	}
	r.Go("web/review")
	if got := rows(); !slices.Equal(got, []string{"web/review"}) {
		t.Errorf("%q show, folded, with web/review on screen", got)
	}
	r.Click("Show 3 subagents of web")
	r.Settle()
	r.Row("web/tests")
}

func TestAddingASubagent(t *testing.T) {
	r := withSubs(t)
	r.Go("web")
	r.ChooseAgent("web", "Add a subagent…")
	r.Until("the form", func() bool { return r.HasText("Add a subagent") })
	if !r.Off("Add and start") {
		t.Error("it can be added with no name")
	}
	r.Shots("subagents-add")
	r.Fill("Name", "review")
	r.Until("the name's problem", func() bool { return r.HasText("web has a subagent called review already.") })
	r.Fill("Name", "Bad Name")
	if !r.Off("Add and start") {
		t.Error("it can be added with a bad name")
	}
	r.Fill("Name", "perf")
	r.Until("its address", func() bool { return r.HasText("Agents send it work as web/perf.") })
	r.Fill("What it's for", "Finds what's slow")
	r.Fill("Instructions", "Measure first.")
	r.Click("Add and start")
	r.Until("it", func() bool { return r.App.View.Peek().Agent == "web/perf" })
	r.Called("SaveSubagent web/perf true", "Open web/perf")
	r.Daemon.Update(func(m *coretest.Mesh) {
		want := config.SubagentFields{Description: "Finds what's slow", Instructions: "Measure first."}
		if got := m.Subs["web/perf"]; got != want {
			t.Errorf("saved %+v", got)
		}
	})
	if r.App.AddSubagent.Peek() != "" {
		t.Error("the form is still asked for")
	}
	// A subagent has none of its own.
	if slices.ContainsFunc(r.App.AgentMenu("web/perf"), func(i kit.MenuItem) bool { return strings.Contains(i.Text, "subagent") }) {
		t.Error("a subagent can be given one")
	}
}

func TestASubagentsSettings(t *testing.T) {
	r := withSubs(t)
	r.Go("web/review")
	r.ChooseAgent("web/review", "Settings…")
	r.Until("its settings", func() bool { return r.HasText("What it's for") })
	r.Shots("subagents-settings")
	r.Hasnt("Isolation & login")
	r.Fill("What it's for", "Reviews twice")
	r.Click("Save")
	r.Until("it's saved", func() bool { return r.Daemon.Called("SaveSubagent web/review false") })
	r.Daemon.Update(func(m *coretest.Mesh) {
		got := m.Subs["web/review"]
		if got.Description != "Reviews twice" || got.Instructions != "Be strict." || got.Harness == "" {
			t.Errorf("saved %+v", got)
		}
	})
	r.Until("the note", func() bool { return r.HasText("It takes effect on its next start.") })
	if r.App.AgentSettings.Peek() != nil {
		t.Error("the settings are still asked for")
	}
	// The same key closes it, with nothing changed.
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web/tests"})
	r.Until("its settings", func() bool { return r.HasText("web/tests") && r.HasText("Instructions") })
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if r.App.AgentSettings.Peek() != nil {
		t.Error("Escape left it open")
	}
}

func TestRemovingASubagent(t *testing.T) {
	r := withSubs(t)
	r.Go("web/review")
	r.ChooseAgent("web/review", "Remove from agentyard…")
	r.Until("the question", func() bool { return r.HasText("Remove web/review?") })
	r.Shots("subagents-remove")
	r.Click("Remove")
	r.Called("Remove web/review")
	r.Until("its agent", func() bool { return r.App.View.Peek().Agent == "web" })
	wantTabs(t, r, "w-web", "w-web", "sub:web/tests", "sh-web")
}

// What a whole agent has leaves subagents out.
func TestSubagentsAreLeftOut(t *testing.T) {
	r := withSubs(t)
	r.Show(app.Peers)
	r.Shots("subagents-peers")
	texts := strings.Join(r.Texts(), "\n")
	if n := strings.Count(texts, "web/review"); n != 1 { // the sidebar's
		t.Errorf("Peers has a subagent: %s", texts)
	}
	r.Show(app.Home)
	r.Has("5 of 8 running · ")
}

// Closing a tab before the one on screen leaves that on screen, whether it goes
// or the user keeps it: the tabs' control takes it for gone at once.
func TestClosingATabBeforeTheOneShown(t *testing.T) {
	for _, what := range []string{"Close tests", "Close review", "Close npm run dev"} {
		r := withSubs(t, Options{Width: 1900, Height: 840}) // every tab shows, in any font
		r.Sys.Answer = func(q native.Question) int { return 1 }
		r.App.ShowPane("web", app.Browser)
		r.Settle()
		r.Click(what)
		r.Settle()
		if v, o := r.App.View.Peek(), r.App.PeekTabs("web"); v.Agent != "web" || o.Pane != app.Browser {
			t.Errorf("%s: %v %q is on screen", what, v, o.Pane)
		}
		r.Tester.Close()
	}
}

// How long an agent's subagents stay, and how many run at once, are among its
// own settings.
func TestSubagentSettings(t *testing.T) {
	r := withSubs(t, Options{Width: 1320, Height: 1000})
	open := func() {
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
		r.Settle()
		r.ScrollTo("Running at once")
	}
	open()
	r.Has("Its subagents")
	r.Shots("subagents-settings")
	r.Fill("Stop after", "soon")
	r.Settle()
	r.Has("A duration such as 45m or 2h.")
	r.Fill("Stop after", "off")
	r.Fill("Running at once", "0")
	r.Settle()
	r.Has("A whole number, such as 3.")
	r.Fill("Running at once", "5")
	r.Click("Save")
	r.Called("SaveSettings web")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if st := m.Settings["web"]; st.SubagentIdle == nil || *st.SubagentIdle != "off" || *st.SubagentsUp != "5" {
			t.Errorf("saved %+v", st)
		}
	})
	// A machine whose agentyard is from before them.
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["web"]
		st.SubagentIdle, st.SubagentsUp, st.ShellStart = nil, nil, nil
		m.Settings["web"], m.NoShellStart = st, true
	})
	open()
	r.Has("to set this.")
	r.Click("Cancel")
	// Not where each task gets a fresh VM: such an agent has none.
	r.Daemon.Update(func(m *coretest.Mesh) {
		st := m.Settings["web"]
		st.Lifecycle = "ephemeral"
		m.Settings["web"] = st
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Settle()
	r.Hasnt("Its subagents")
}

func withInstances(t *testing.T, o ...Options) *Rig {
	t.Helper()
	var opt Options
	if len(o) > 0 {
		opt = o[0]
	}
	opt.Mesh = coretest.Sample()
	opt.Mesh.AddInstances(3)
	return New(t, opt)
}

// A subagent that works on several tasks at once is one row, which says how many
// are at it, and each that runs has a tab.
func TestInstances(t *testing.T) {
	r := withInstances(t)
	r.Go("web")
	all := []string{"w-web", "sub:web/report", "sub:web/report#2", "sh-web"}
	wantTabs(t, r, "w-web", all...)
	r.Shots("instances-main")
	if got := r.Row("web/report").Description; !strings.HasSuffix(got, "\n2 of 3 working") {
		t.Errorf("its row is %q", got)
	}
	if got := r.Row("web").Description; !strings.HasSuffix(got, "\nwaiting for 2") || !strings.Contains(got, "Waiting for 2 subagents") {
		t.Errorf("web is %q", got)
	}
	r.Has("waiting for 2 subagents") // its heading
	for _, x := range r.AccessAll() {
		if x.Role == ui.RoleButton && x.Name == "web/report#2" {
			t.Error("the second has a row")
		}
	}
	r.Show(app.Home)
	r.Has("5 of 8 running · ")

	// A click goes to the one that's on screen, and it's its row.
	r.Go("web/report#2")
	wantTabs(t, r, "sub:web/report#2", all...)
	r.Until("its terminal", func() bool { return terminalOf(r) == "web/report#2 w-web/report#2" })
	r.Shots("instances-second")
	r.ClickAgent("web/report")
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "web/report#2" {
		t.Errorf("on %+v", v)
	}
	r.Press(keys.NextAgent)
	r.Settle()
	if v := r.App.View.Peek(); app.MainOf(v.Agent) == "web" {
		t.Errorf("on %+v", v)
	}
	// The second needs the user: the row says so, and the key goes to it.
	r.Daemon.SetState("web/report#2", state.Blocked, "permission prompt")
	r.Refresh()
	if got := r.Row("web/report").Description; !strings.HasSuffix(got, "\nblocked") || !strings.Contains(got, "web/report#2: ") {
		t.Errorf("its row is %q", got)
	}
	if need := app.NeedYou(r.App.Snap.Peek()); !slices.ContainsFunc(need, func(x core.Agent) bool { return x.Address == "web/report#2" }) {
		t.Error("it isn't among those that need the user")
	}
}

// Closing a tab stops that one, and stopping the subagent stops them all.
func TestStoppingInstances(t *testing.T) {
	r := withInstances(t)
	var asked native.Question
	r.Sys.Answer = func(q native.Question) int { asked = q; return 0 }
	r.Go("web/report#2")
	r.Click("Close report")
	r.Called("Stop web/report#1")
	if !strings.Contains(asked.Message+asked.Detail, "The others go on") {
		t.Errorf("asked %+v", asked)
	}
	wantTabs(t, r, "sub:web/report#2", "w-web", "sub:web/report#2", "sh-web")
	// The first is stopped: its row goes to the one that runs.
	r.Go("billing")
	r.ClickAgent("web/report")
	r.Until("the second", func() bool { return r.App.View.Peek().Agent == "web/report#2" })
	r.ChooseAgent("web/report", "Stop all its instances")
	r.Called("Stop web/report")
	r.Until("its page", func() bool { return r.App.View.Peek().Agent == "web/report" && r.HasText("Start report") })
}

func TestInstancesInTheSettings(t *testing.T) {
	r := withInstances(t, Options{Width: 1320, Height: 1000})
	r.Go("web/report#2")
	r.ChooseAgent("web/report", "Settings…")
	r.Until("its settings", func() bool {
		return r.HasText("Each task begins a new conversation, so it has to say all there is to know. They share the folder: have each write files of its own.")
	})
	r.Shots("instances-settings")
	for _, bad := range []string{"0", "17", "some"} {
		r.Fill("Instances", bad)
		r.Settle()
		r.Has("A whole number, from 1 to 16.")
		if !r.Off("Save") {
			t.Errorf("%q can be saved", bad)
		}
	}
	save := func(n string, want int) {
		t.Helper()
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web/report"})
		r.Settle()
		r.Fill("Instances", n)
		r.Click("Save")
		r.Until("it's saved", func() bool { return r.App.AgentSettings.Peek() == nil })
		r.Daemon.Update(func(m *coretest.Mesh) {
			if got := m.Subs["web/report"]; got.Instances != want || got.Description != "Writes the weekly reports" {
				t.Errorf("%s: saved %+v", n, got)
			}
		})
	}
	save("5", 5)
	save("1", 0)
	save("2", 2)
	save("", 0)
}
