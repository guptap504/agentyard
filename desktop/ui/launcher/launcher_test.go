package launcher_test

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

const keys = "Alt+Shift+Space"

type panel struct {
	*ui.Tester
	r *uitest.Rig
	p *nativetest.Panel
}

// show presses the shortcut and draws the panel.
func show(t *testing.T, r *uitest.Rig) panel {
	t.Helper()
	if !r.Sys.Press(keys) {
		t.Fatalf("no %s among %v", keys, r.Sys.Shortcuts())
	}
	p := panel{r: r, p: r.Sys.Panels()[0]}
	p.Tester = ui.NewTester(p.p.Options.View, float32(p.p.Options.Width), float32(p.p.Options.Height))
	t.Cleanup(func() {
		for _, x := range slices.Concat(p.Untracked(), p.OwnedWrites()) {
			t.Error(x)
		}
		p.Close()
	})
	p.settle()
	return p
}

func (p panel) settle() { p.Frame(); p.r.Settle(); p.Frame() }

func (p panel) key(k ui.Key) { p.Key(0, k); p.settle() }

func (p panel) y(t *testing.T, text string) float32 {
	t.Helper()
	at, ok := p.Find(text)
	if !ok {
		t.Fatalf("no %q in %q", text, p.Texts())
	}
	return at.Y
}

func TestPanel(t *testing.T) {
	r := uitest.New(t)
	if len(r.Sys.Panels()) != 0 {
		t.Fatal("there's a panel before the shortcut was pressed")
	}
	p := show(t, r)
	if !p.Focused("Agents") {
		t.Error("the search hasn't the keyboard")
	}
	if a, b := p.y(t, "Needs you"), p.y(t, "Running"); a > b {
		t.Errorf("Needs you at %v, under Running at %v", a, b)
	}
	(&uitest.Rig{Tester: p.Tester, T: t}).Shots("launcher")
	full := p.p.Height

	// Escape clears the search, then hides.
	p.Type("bill")
	p.settle()
	if p.HasText("Needs you") || !p.HasText("billing") {
		t.Errorf("found %q", p.Texts())
	}
	if h := p.p.Height; full < 300 || full > 420 || h < 100 || h > 250 {
		t.Errorf("%d high with everything, %d with one agent", full, h)
	}
	(&uitest.Rig{Tester: p.Tester, T: t}).Shots("launcher-one")
	p.key(ui.KeyEscape)
	if p.p.Height != full {
		t.Errorf("%d high again, was %d", p.p.Height, full)
	}
	if !p.p.Visible() || !p.HasText("Needs you") {
		t.Fatal("Escape didn't just clear the search")
	}
	p.key(ui.KeyEscape)
	if p.p.Visible() {
		t.Fatal("a second Escape didn't hide it")
	}

	// Enter hides it and goes there, with the window in front.
	r.Sys.Press(keys)
	p.settle()
	p.Type("bill")
	p.settle()
	p.key(ui.KeyEnter)
	if p.p.Visible() || r.Fronts != 1 || r.App.View.Peek().Agent != "billing" {
		t.Errorf("visible %v, %d to front, on %+v", p.p.Visible(), r.Fronts, r.App.View.Peek())
	}
	if n := len(r.Sys.Panels()); n != 1 {
		t.Errorf("%d panels made", n)
	}

	// The shortcut again hides it.
	r.Sys.Press(keys)
	r.Sys.Press(keys)
	if p.p.Visible() {
		t.Error("the shortcut didn't hide it")
	}
}

func TestWindowsAndHeldTasks(t *testing.T) {
	r := uitest.New(t)
	r.Go("web") // its session is open, so its windows are known
	p := show(t, r)
	p.Type("npm run")
	p.settle()
	p.key(ui.KeyEnter)
	if o := r.App.PeekTabs("web"); o.Shown() != "sh-web" {
		t.Errorf("on %q", o.Shown())
	}
	r.Sys.Press(keys)
	p.settle()
	p.Type("t-15")
	p.settle()
	p.key(ui.KeyEnter)
	r.Settle()
	if r.App.View.Peek().Kind != app.Messages {
		t.Errorf("a held task went to %+v", r.App.View.Peek())
	}
	if r.Daemon.Called("Approve t-15") {
		t.Error("the panel approved a task")
	}
}

// Hidden, it does no work as the mesh changes.
func TestHiddenCostsNothing(t *testing.T) {
	r := uitest.New(t)
	p := show(t, r)
	p.p.Hide() // the user went elsewhere
	p.settle()
	if p.HasText("Needs you") {
		t.Error("the hidden panel keeps its contents")
	}
	p.Advance(10 * time.Second) // a tooltip's or caret's last timer
	before := p.Stats()
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Tasks = nil })
	r.Refresh()
	p.Frame()
	if after := p.Stats(); after.Made != before.Made || after.Frames != before.Frames || p.Timers() > 0 {
		t.Errorf("a change of the mesh cost the hidden panel %+v, was %+v; %d timers", after, before, p.Timers())
	}
}

func TestShortcutChanges(t *testing.T) {
	r := uitest.New(t)
	held := func(want ...string) {
		t.Helper()
		r.Settle()
		if got := r.Sys.Shortcuts(); !slices.Equal(got, want) {
			t.Fatalf("holds %v, want %v", got, want)
		}
	}
	held(keys)
	r.App.SetLauncher(app.LauncherPrefs{Keys: keys})
	held()
	r.App.SetLauncher(app.LauncherPrefs{On: true, Keys: keys})
	held(keys)

	// One that's taken: the old one stays, and it says so.
	r.Sys.Taken = []string{"Ctrl+Alt+P"}
	r.App.SetLauncher(app.LauncherPrefs{On: true, Keys: "Ctrl+Alt+P"})
	held(keys)
	if e := r.App.LauncherError.Peek(); e == "" || r.App.Launcher.Peek().Keys != keys {
		t.Errorf("error %q, preferences %+v", e, r.App.Launcher.Peek())
	}
	r.App.SetLauncher(app.LauncherPrefs{On: true, Keys: "Ctrl+Alt+O"})
	held("Ctrl+Alt+O")
	if e := r.App.LauncherError.Peek(); e != "" {
		t.Errorf("still says %q", e)
	}

	// Recording holds none; a taken one recorded gives the old one back.
	r.App.Recording.Set(true)
	held()
	r.App.SetLauncher(app.LauncherPrefs{On: true, Keys: "Ctrl+Alt+P"})
	r.App.Recording.Set(false)
	held("Ctrl+Alt+O")
	if r.App.LauncherError.Peek() == "" {
		t.Error("doesn't say that it's taken")
	}

	r.Sys.Bind("")
	if r.App.LauncherError.Peek() == "" {
		t.Error("doesn't say that the desktop gave no keys")
	}
}

func TestTakenAtTheStart(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) { r.Sys.Taken = []string{keys} }})
	r.Has("The launcher has no shortcut")
	r.Click("Settings")
	r.Has("Record another")
	r.Shots("launcher-taken")
}
