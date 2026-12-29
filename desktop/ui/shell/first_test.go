package shell_test

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The agent's menu opens and closes the editor and the canvas; the header has
// no buttons of theirs besides.
func TestPanesInTheMenu(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	pick := func(item string) {
		t.Helper()
		r.Click("Agent actions")
		if err := r.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	boxes, _ := r.Boxes()
	for _, b := range boxes {
		if strings.HasPrefix(b.Name, "Open the ") {
			t.Errorf("a button %q", b.Name)
		}
	}
	r.Shots("header")
	pick("Open canvas")
	if p := r.App.PeekTabs("web").Pane; p != app.Canvas {
		t.Errorf("on %q", p)
	}
	pick("Open editor")
	if p := r.App.PeekTabs("web").Pane; p != app.Editor {
		t.Errorf("on %q", p)
	}
	pick("Close canvas")
	if ps := r.App.PeekTabs("web").Panes; len(ps) != 1 || ps[0] != app.Editor {
		t.Errorf("open: %q", ps)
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
