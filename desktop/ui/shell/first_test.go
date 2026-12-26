package shell_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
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

// It's left there once: what the user gives the keyboard next keeps it, frame
// after frame, and what's typed into the search isn't the program's.
func TestClickGivesTheKeyboardOnce(t *testing.T) {
	for _, label := range []string{"web", "npm run dev"} {
		r := uitest.New(t)
		r.Go("web")
		for range 2 { // the second is on what's shown
			r.Click(label)
			r.Settle()
		}
		if err := r.Focus("Peers"); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			r.Frame()
		}
		r.Settle()
		if !r.Focused("Peers") {
			t.Errorf("after a click on %q the terminal takes the keyboard back", label)
		}
		r.Press(keys.Find)
		for range 5 {
			r.Frame()
		}
		r.Type("abc")
		r.Settle()
		term := r.Showing()
		if f := term.Finds; len(f) == 0 || f[len(f)-1] != "abc" {
			t.Errorf("after a click on %q the search got %q, not what was typed", label, f)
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
