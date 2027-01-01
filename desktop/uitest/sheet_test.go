package uitest

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

func sheetOf(r *Rig) string {
	if at := r.App.AgentSettings.Peek(); at != nil {
		return at.Agent
	}
	return ""
}

// A sheet is beside what's on screen, which stays in use. As the keys go to
// another agent it's of that one, and what isn't saved is asked about.
func TestSheetFollowsTheAgent(t *testing.T) {
	to := func(r *Rig, agent string) {
		r.App.ShowAgent(agent)
		r.Settle()
	}
	r := New(t)
	r.Go("web")
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Until("its settings", func() bool { return r.HasText("Description") })
	if kit.DialogOpen() || ui.Untrack(r.App.Modal) {
		t.Error("the window is taken over, and blurred")
	}
	r.Shots("sheet")
	to(r, "api")
	if v := r.App.View.Peek(); v.Agent != "api" || sheetOf(r) != "api" {
		t.Fatalf("on %+v with the settings of %q", v, sheetOf(r))
	}
	r.Until("its settings", func() bool { return r.HasText("Description") })

	// Unsaved, and kept.
	asked := 0
	answer := 1
	r.Sys.Answer = func(q native.Question) int {
		if strings.Contains(q.Message, "api") {
			asked++
		}
		return answer
	}
	r.Fill("Description", "Another one")
	to(r, "docs")
	if v := r.App.View.Peek(); asked != 1 || v.Agent != "docs" || sheetOf(r) != "api" {
		t.Fatalf("asked %d times, on %+v with the settings of %q", asked, v, sheetOf(r))
	}
	to(r, "web")
	if asked != 1 || sheetOf(r) != "api" {
		t.Errorf("asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	r.Click("Cancel")
	r.Settle()
	if sheetOf(r) != "" {
		t.Error("Cancel didn't close it")
	}

	// Unsaved, and let go.
	answer = 0
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "api"})
	r.Until("its settings", func() bool { return r.HasText("Description") })
	r.Fill("Description", "Another one")
	to(r, "docs")
	if asked != 2 || sheetOf(r) != "docs" {
		t.Errorf("asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	// A page has no agent: it closes.
	r.Show(app.Home)
	if sheetOf(r) != "" {
		t.Errorf("on Home with the settings of %q", sheetOf(r))
	}
}

// Escape closes a sheet, and so does the key that closes a tab while it has
// the keyboard: the tab beside it stays.
func TestSheetsKeys(t *testing.T) {
	r := New(t)
	r.Show(app.Machines)
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if r.App.HostSheet.Peek() != "" {
		t.Error("Escape left it open")
	}
	r.Go("web")
	n := len(r.App.PeekTabs("web").Tabs())
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Until("its settings", func() bool { return r.HasText("Description") })
	r.Press(keys.CloseWindow)
	r.Settle()
	if sheetOf(r) != "" || len(r.App.PeekTabs("web").Tabs()) != n+1 {
		t.Errorf("the settings of %q are open, and %d tabs", sheetOf(r), len(r.App.PeekTabs("web").Tabs()))
	}
	r.Press(keys.CloseWindow)
	r.Settle()
	if got := len(r.App.PeekTabs("web").Tabs()); got != n {
		t.Errorf("%d tabs, not %d", got, n)
	}
	// A list over it has the keyboard, and gives it back.
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Until("its settings", func() bool { return r.HasText("Description") })
	r.Press(keys.Palette)
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if r.App.Palette.Peek() || sheetOf(r) != "web" {
		t.Errorf("the palette is open: %v; the settings are of %q", r.App.Palette.Peek(), sheetOf(r))
	}
}

// A click beside a sheet closes it and does what it does; only what isn't
// saved is asked about, once.
func TestClickBesideASheet(t *testing.T) {
	r := New(t)
	settings := func() {
		r.T.Helper()
		r.Go("web")
		r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
		r.Until("its settings", func() bool { return r.HasText("Description") })
	}
	asked, answer := 0, 1
	r.Sys.Answer = func(q native.Question) int { asked++; return answer }
	settings()
	r.ClickAgent("api")
	if v := r.App.View.Peek(); v.Agent != "api" || sheetOf(r) != "" {
		t.Errorf("on %+v with the settings of %q", v, sheetOf(r))
	}
	// The terminal, where nothing else happens.
	settings()
	at := ui.Point{X: 500, Y: 400}
	r.ClickAt(at)
	r.Settle()
	if sheetOf(r) != "" {
		t.Error("a click on the terminal left it open")
	}
	// In it, in a list of it, and a drag from it to beside it: not beside it.
	settings()
	r.ClickAt(center(r, "Description"))
	r.Settle()
	in := center(r, "Description")
	r.Tester.Press(in, 0)
	r.Tester.Release(at)
	r.Settle()
	// Nor is a drag there, or a right click.
	r.Tester.Press(at, 0)
	r.Tester.Release(ui.Point{X: at.X + 60, Y: at.Y})
	r.Settle()
	r.RightClickAt(at)
	r.Settle()
	// The palette over it isn't beside it either.
	r.Press(keys.Palette)
	r.Settle()
	r.ClickAt(ui.Point{X: 10, Y: 300})
	r.Settle()
	if r.App.Palette.Peek() || sheetOf(r) != "web" {
		t.Fatalf("the palette is open: %v; the settings are of %q", r.App.Palette.Peek(), sheetOf(r))
	}
	if asked != 0 {
		t.Errorf("asked %d times with nothing to save", asked)
	}

	// Unsaved: asked once, also by a click on another agent. Cancel keeps it.
	r.Fill("Description", "Another one")
	r.ClickAgent("docs")
	if v := r.App.View.Peek(); asked != 1 || v.Agent != "docs" || sheetOf(r) != "web" || !r.HasText("Another one") {
		t.Fatalf("asked %d times, on %+v with the settings of %q", asked, v, sheetOf(r))
	}
	r.ClickAt(at)
	r.Settle()
	if asked != 2 || sheetOf(r) != "web" {
		t.Errorf("asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	r.ClickAt(center(r, "Description"))
	r.Key(0, ui.KeyEscape) // asks too
	r.Settle()
	if asked != 3 || sheetOf(r) != "web" {
		t.Errorf("Escape: asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	answer = 0
	r.ClickAgent("api")
	if asked != 4 || sheetOf(r) != "" {
		t.Errorf("asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	// It opens again as it was saved, and Cancel asks nothing.
	settings()
	r.Hasnt("Another one")
	r.Fill("Description", "Another one")
	r.Click("Cancel")
	r.Settle()
	if asked != 4 || sheetOf(r) != "" {
		t.Errorf("Cancel: asked %d times, with the settings of %q", asked, sheetOf(r))
	}
}

// Another one of the list a sheet belongs to has it be of that; the same one
// closes it.
func TestClickInASheetsList(t *testing.T) {
	r := New(t, Options{Width: 1500, Height: 900})
	r.Show(app.Machines)
	r.Settle()
	row := func(name string) ui.Point {
		t.Helper()
		return center(r, "Details of "+name)
	}
	r.ClickAt(row("devbox"))
	r.Settle()
	if r.App.HostSheet.Peek() != "devbox" {
		t.Fatalf("it's of %q", r.App.HostSheet.Peek())
	}
	r.ClickAt(row("This computer"))
	r.Settle()
	if r.App.HostSheet.Peek() != app.ThisComputer {
		t.Fatalf("it's of %q", r.App.HostSheet.Peek())
	}
	r.ClickAt(row("This computer"))
	r.Settle()
	if got := r.App.HostSheet.Peek(); got != "" {
		t.Errorf("the same row left that of %q", got)
	}
}

func center(r *Rig, name string) ui.Point {
	r.T.Helper()
	at, ok := r.Find(name)
	if !ok {
		r.T.Fatalf("no %q", name)
	}
	return at.Center()
}
