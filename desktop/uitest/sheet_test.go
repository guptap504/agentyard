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

// A sheet is beside what's on screen, which stays in use: another agent's
// button has it be of that one, and what isn't saved is asked about.
func TestSheetFollowsTheAgent(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
	r.Until("its settings", func() bool { return r.HasText("Description") })
	if kit.DialogOpen() || ui.Untrack(r.App.Modal) {
		t.Error("the window is taken over, and blurred")
	}
	r.Shots("sheet")
	r.Click("api")
	r.Settle()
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
	r.Click("docs")
	r.Settle()
	if v := r.App.View.Peek(); asked != 1 || v.Agent != "docs" || sheetOf(r) != "api" {
		t.Fatalf("asked %d times, on %+v with the settings of %q", asked, v, sheetOf(r))
	}
	r.Click("web")
	r.Settle()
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
	r.Click("docs")
	r.Settle()
	if asked != 2 || sheetOf(r) != "docs" {
		t.Errorf("asked %d times, with the settings of %q", asked, sheetOf(r))
	}
	// A page has no agent: it closes.
	r.Click("Home")
	r.Settle()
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
