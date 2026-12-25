package shell_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The editor and the canvas are a click away, in sight, until they're open.
func TestPanesInSight(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Shots("panes-in-sight")
	n := uitest.New(t, uitest.Options{Width: 760, Height: 460})
	n.Go("web")
	n.Shots("panes-narrow")
	r.Click("Open the canvas: a whiteboard you and the agent draw on")
	if p := r.App.PeekTabs("web").Pane; p != app.Canvas {
		t.Errorf("on %q", p)
	}
	if r.Off("Open the editor: its files, what changed, and commits") {
		t.Error("the editor is off")
	}
	if _, ok := r.Find("Open the canvas: a whiteboard you and the agent draw on"); ok {
		t.Error("the canvas is open and offered")
	}
}

// A click on the agent, or the tab, that's on screen already leaves the
// keyboard with its terminal.
func TestClickOnWhatsShown(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	for _, label := range []string{"web", "npm run dev", "npm run dev"} {
		r.Click(label)
		r.Settle()
		if !r.Focused("Terminal") {
			t.Errorf("after a click on %q the keyboard isn't the terminal's", label)
		}
	}
}

// The app opens on the agent it was left on, if it's still there.
func TestOpensWhereItWasLeft(t *testing.T) {
	dir := t.TempDir()
	left := func(want app.View, go_ func(*uitest.Rig)) {
		t.Helper()
		r := uitest.New(t, uitest.Options{StateDir: dir})
		if v := r.App.View.Peek(); v != want {
			t.Errorf("opened on %+v, want %+v", v, want)
		}
		go_(r)
		r.Settle()
	}
	home, web := app.View{Kind: app.Home}, app.View{Kind: app.Agent, Agent: "web"}
	left(home, func(r *uitest.Rig) { r.Go("web") })
	left(web, func(r *uitest.Rig) { r.App.Show(home) })
	left(home, func(*uitest.Rig) {})
}
