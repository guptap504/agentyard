package monkey

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// A toast's button opens nothing over an open dialog: it waits, says so, and
// goes on once the dialog closes.
func TestToastWaitsForTheDialog(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	did := 0
	x := ui.Toast{ID: "x", Title: "It's done", Action: "Show it", Timeout: -1, OnAction: func() { did++; r.App.AddMachine.Set(&app.AddMachine{}) }}
	r.App.ToastGo(x)
	r.App.Settings.Set(true)
	r.Settle()
	r.Click("Show it")
	r.Settle()
	if n := look(r.Tester).modals(); n != 1 || did != 0 {
		t.Fatalf("%d dialogs, did %d", n, did)
	}
	r.Has("Next, once you close what's open here.")
	clean(t, r, "waiting")
	r.App.Settings.Set(false)
	r.Settle()
	if n := look(r.Tester).modals(); n != 1 || did != 1 {
		t.Fatalf("closed: %d dialogs, did %d", n, did)
	}
	r.Hasnt("Next, once you close")
	r.App.AddMachine.Set(nil)
	r.Settle()

	// Closed, it's forgotten.
	r.App.Settings.Set(true)
	r.App.ToastGo(x)
	r.Settle()
	r.Click("Show it")
	r.Settle()
	r.App.CloseToast("x")
	r.Settle()
	r.App.Settings.Set(false)
	r.Settle()
	if did != 1 {
		t.Error("it did what was dismissed")
	}
	// With nothing open it doesn't wait.
	r.App.ToastGo(x)
	r.Settle()
	r.Click("Show it")
	r.Settle()
	if did != 2 {
		t.Error("it waits for nothing")
	}
}

// A shortcut with nothing to act on says so.
func TestShortcutsSayWhyNot(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	r.Settle()
	for _, act := range []keys.Action{keys.NewShell, keys.CloseWindow, keys.Find, keys.NextWindow, keys.PrevWindow, keys.WindowAt(0), keys.WindowAt(8), keys.Back} {
		r.App.CloseToast("hint")
		r.Settle()
		r.Advance(time.Second)
		before := strings.Join(r.Texts(), "|")
		r.Press(act)
		if strings.Join(r.Texts(), "|") == before {
			t.Errorf("%s says nothing at home", act)
		}
	}
}

// A dialog that broke opens again on its toast's Try again, but not over one
// that's open.
func TestBrokenDialogWaits(t *testing.T) {
	bug := ui.NewSignal(false)
	r := uitest.New(t, uitest.Options{Width: 1600, Height: 900, CatchBugs: true, StateDir: t.TempDir(), Features: func(_ *app.App, all []app.Feature) []app.Feature {
		for i := range all {
			if fn := all[i].Overlay; fn != nil && all[i].Name == "machines" {
				all[i].Overlay = func() {
					ui.Watch(func() bool {
						if bug.Get() {
							panic(planted)
						}
						return true
					}, func(_, _ bool) {})
					fn()
				}
			}
		}
		return all
	}})
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	bug.Set(true)
	r.Settle()
	bug.Set(false)
	r.Has("hit a bug and closed")
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Click("Try again")
	r.Settle()
	if n := look(r.Tester).modals(); n != 1 {
		t.Fatalf("%d dialogs", n)
	}
	r.App.AddProject.Set(nil)
	r.Settle()
	r.Has("Another computer for agents")
}
