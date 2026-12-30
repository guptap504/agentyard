package monkey

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
)

// keyboard is what has it.
func keyboard(r *uitest.Rig) string {
	v := look(r.Tester)
	for i, b := range v.boxes {
		if b.Focused {
			return v.where(i)
		}
	}
	return "nothing"
}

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

// A page ends above the toasts at any size, and gets its room back.
func TestToastsLeaveThePage(t *testing.T) {
	for _, z := range sizes {
		r := rig(t, z[0], z[1], nil)
		r.Go("web")
		r.App.ShowPane("web", app.Editor)
		r.Settle()
		box := func() ui.Rect { b, _ := r.Find("No file open"); return b }
		was := box()
		r.App.Toast(ui.Toast{ID: "x", Type: "error", Title: "It failed", Description: "The reason why", Timeout: -1, Action: "Settings"})
		r.Settle()
		r.Advance(time.Second)
		at, ok := r.Find("It failed")
		if b := box(); !ok || b.Y+b.H > at.Y {
			t.Errorf("at %v the page is under the toast: %v, %v", z, b, at)
		}
		clean(t, r, "the page")
		r.App.CloseToast("x")
		r.Settle()
		r.Advance(time.Second)
		if b := box(); b != was {
			t.Errorf("at %v the page stays short: %v, was %v", z, b, was)
		}
	}
}

// A toast gives way to neither the terminal's size nor its keyboard; a
// shortcut goes to it, to the one before, and back.
func TestKeyboardToToasts(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	r.Go("web")
	r.Settle()
	r.Advance(time.Second) // its note that it connects is there
	here := keyboard(r)
	did := ""
	for _, x := range []string{"one", "two"} {
		r.App.Toast(ui.Toast{ID: x, Title: x + " is done", Action: "Do " + x, Timeout: -1, OnAction: func() { did += x }})
	}
	r.Settle()
	want := func(s string) {
		t.Helper()
		r.Settle()
		if f := keyboard(r); !strings.Contains(f, s) {
			t.Fatalf("the keyboard is at %s, not %s", f, s)
		}
	}
	want(here)
	r.Press(keys.Notices)
	want("Do two")
	r.Press(keys.Notices)
	want("Do one")
	r.Press(keys.Notices)
	want(here)
	r.Press(keys.Notices)
	want("Do two")
	r.Key(0, ui.KeyEnter)
	r.Advance(time.Second)
	want(here)
	if did != "two" {
		t.Errorf("did %q", did)
	}
	r.Press(keys.Notices)
	r.Key(0, ui.KeyEscape)
	r.Advance(time.Second)
	want(here)
	r.Hasnt("one is done")

	// The mouse leaves the keyboard where it was.
	r.App.Toast(ui.Toast{ID: "x", Title: "x is done", Timeout: -1})
	r.Settle()
	r.Click("Dismiss")
	r.Advance(time.Second)
	want(here)
	r.Press(keys.Notices)
	r.Settle()
	r.Has("There are no messages in the corner")
	want(here)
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

// breaking is an app of which a feature's dialogs break while the signal is
// true.
func breaking(t *testing.T, feature string) (*uitest.Rig, *ui.Signal[bool]) {
	bug := ui.NewSignal(false)
	r := uitest.New(t, uitest.Options{Width: 1600, Height: 900, CatchBugs: true, StateDir: t.TempDir(), Features: func(_ *app.App, all []app.Feature) []app.Feature {
		for i := range all {
			if fn := all[i].Overlay; fn != nil && all[i].Name == feature {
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
	return r, bug
}

// A dialog that broke opens again on its toast's Try again, but not over one
// that's open.
func TestBrokenDialogWaits(t *testing.T) {
	r, bug := breaking(t, "machines")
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

// The question before an agent is removed is asked by a signal of the
// agent's own, not one of the App's: a dialog that broke left it asked for,
// and the window made again (or the agent's next dialog) showed it over
// whichever dialog was open by then.
func TestBrokenRemoveIsntAskedStill(t *testing.T) {
	r, bug := breaking(t, "agent")
	bug.Set(true)
	r.Choose("docs", "Remove from agentyard…")
	r.Settle()
	bug.Set(false)
	r.Settle()
	r.Has("hit a bug and closed")
	r.Hasnt("Remove docs?")
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Tester.Close() // as on macOS, where the app outlives its window
	r.Tester = ui.NewTester(r.Shell.View, 1600, 900)
	r.Settle()
	r.Hasnt("Remove docs?")
	if n := look(r.Tester).modals(); n != 1 {
		t.Fatalf("%d dialogs in the window made again", n)
	}
	r.Has("Another computer for agents")
	// Its toast went with the window; asked again, it's there, alone.
	r.App.AddMachine.Set(nil)
	r.Settle()
	r.Choose("docs", "Remove from agentyard…")
	r.Settle()
	r.Has("Remove docs?")
	if n := look(r.Tester).modals(); n != 1 {
		t.Errorf("%d dialogs", n)
	}
}

// A dialog that broke twice, asked for another kind of agent: Try again opens
// it at that.
func TestTwoBrokenDialogs(t *testing.T) {
	r, bug := breaking(t, "add")
	bug.Set(true)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	bug.Set(false)
	r.Click("Try again")
	r.Settle()
	if n := look(r.Tester).modals(); n != 1 || !r.HasText("Add an orchestrator") {
		t.Errorf("%d dialogs, asked for %+v", n, r.App.AddProject.Peek())
	}
}

// To look at.
func TestShotsOfToasts(t *testing.T) {
	r := rig(t, 1000, 700, nil)
	r.App.Toast(ui.Toast{ID: "a", Type: "error", Title: "Couldn't save the settings", Description: "The disk is full.", Timeout: -1, Action: "Settings"})
	r.App.Toast(ui.Toast{ID: "b", Type: "success", Title: "Added and started docs", Timeout: -1, Action: "Show"})
	r.Click("Messages")
	r.Advance(time.Second)
	r.Shots("toasts-messages")
	r.Resize(800, 480)
	r.Advance(time.Second)
	r.Shots("toasts-low")
}

// So does an editor's command.
func TestEditorCommandsSayWhyNot(t *testing.T) {
	r := rig(t, 1280, 800, func(m *coretest.Mesh) { m.Files["web"]["one.txt"] = "one line\n" })
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "one.txt", Line: 1})
	r.Settle()
	choose := func(item ...string) {
		t.Helper()
		r.Click("Editor commands")
		if err := r.ChooseMenuItem(item...); err != nil {
			t.Fatal(err)
		}
		r.Advance(time.Second)
	}
	r.Click("Editor commands")
	if err := r.ChooseMenuItem("Edit", "Undo"); err == nil {
		t.Error("there's nothing to undo, and Undo can be chosen")
	}
	r.CloseMenu()
	choose("Folding", "Fold")
	r.Advance(time.Second)
	r.Has("Fold: nothing to do here")
	r.App.CloseToast("hint")
	choose("Lines", "Copy the line down")
	r.Advance(time.Second)
	r.Hasnt("nothing to do here")
	choose("Edit", "Undo")
}

// Two buttons that wait open their dialogs one after the other.
func TestTwoToastsWait(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	r.App.Settings.Set(true)
	r.App.ToastGo(ui.Toast{ID: "x", Title: "One", Action: "Show one", Timeout: -1, OnAction: func() {
		r.App.Post(func() { r.App.AddMachine.Set(&app.AddMachine{}) }) // as one that is made anew
	}})
	r.App.ToastGo(ui.Toast{ID: "y", Title: "Two", Action: "Show two", Timeout: -1, OnAction: func() { r.App.AddProject.Set(&app.AddProject{}) }})
	r.Settle()
	r.Click("Show one")
	r.Click("Show two")
	r.Settle()
	r.App.Settings.Set(false)
	one := func(what string, open func() bool) {
		t.Helper()
		r.Until(what, open)
		r.Advance(time.Second)
		r.Settle()
		if n := look(r.Tester).modals(); n != 1 {
			t.Errorf("%s: %d dialogs", what, n)
		}
	}
	one("the first", func() bool { return r.App.AddMachine.Peek() != nil })
	r.App.AddMachine.Set(nil)
	one("the second", func() bool { return r.App.AddProject.Peek() != nil })
}

// Toasts beside a sheet are whole in a low window, and the page under it isn't
// squeezed for them.
func TestSheetInALowWindow(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: meshes["hostile"](), Width: 900, Height: 460})
	r.Go("api") // with a strip of long changes over its editor
	r.App.ShowPane("api", app.Editor)
	for i := range 4 {
		r.App.Toast(ui.Toast{ID: fmt.Sprint(i), Title: "Something", Description: strings.Repeat("happened ", 20), Timeout: -1})
	}
	r.App.HostSheet.Set("devbox")
	r.Settle()
	clean(t, r, "the sheet")
	if n := ui.Untrack(kit.ToastRoom); n != 0 {
		t.Errorf("the page leaves %.0f to them", n)
	}
}

// What a slow check before a start asks doesn't open over a dialog the user
// is in by then: it waits, says so, and comes once that closes. Dismissed, the
// agent isn't started, and can be.
func TestQuestionWaitsForTheDialog(t *testing.T) {
	for _, c := range []struct{ name, method, waits, asks string }{
		{"what it asks for", "RepoSpec", "billing asks for what you haven't allowed", "Start billing with what it asks for?"},
		{"its login", "SignIn", "billing needs a login to start", "is set to reuse that login"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := rig(t, 1280, 800, func(m *coretest.Mesh) {
				if c.method == "RepoSpec" {
					m.Asks = map[string][]spec.RepoChange{"billing": {{Key: "egress", Name: "Host it may reach", New: "db.example.com", Widens: true}}}
				} else {
					m.Needs = map[string]*signin.Need{"billing": need("billing", 0)}
				}
			})
			late := func() {
				release := r.Daemon.Hold(c.method)
				r.App.Open("billing")
				r.Frame()
				r.App.Settings.Set(true)
				r.Frame()
				release()
				r.Until("its answer", func() bool { return r.HasText(c.waits) || r.HasText(c.asks) })
				r.Settle()
				if n := look(r.Tester).modals(); n != 1 || r.HasText(c.asks) {
					t.Fatalf("%d dialogs over the window", n)
				}
				r.Has(c.waits, "Next, once you close what's open here.")
			}
			late()
			clean(t, r, "waiting")
			r.App.Settings.Set(false)
			r.Settle()
			if n := look(r.Tester).modals(); n != 1 || !r.HasText(c.asks) {
				t.Fatalf("closed: %d dialogs", n)
			}
			r.Hasnt(c.waits)
			r.Key(0, ui.KeyEscape)
			r.Settle()

			late()
			for _, id := range []string{"ask:billing", "signin:billing"} {
				r.App.CloseToast(id)
			}
			r.Settle()
			r.App.Settings.Set(false)
			r.Settle()
			r.Hasnt(c.asks)
			if r.Daemon.Called("Open") {
				t.Error("it started")
			}
			r.App.Open("billing")
			r.Settle()
			r.Has(c.asks)
		})
	}
}

// A sign-in asked for in a form does open over it.
func TestSignInOverItsForm(t *testing.T) {
	r := rig(t, 1280, 800, nil)
	r.App.Settings.Set(true)
	r.Settle()
	r.App.SignInAgain("claude", "", func() {})
	r.Settle()
	if n := look(r.Tester).modals(); n != 2 || r.App.SignIn.Peek() == nil {
		t.Errorf("%d dialogs", n)
	}
}

// What lies on a terminal is made again after a bug, the find bar with it: that
// leaves the keyboard to a dialog the user is in by then, and has it after.
func TestFindUnderADialog(t *testing.T) {
	remade := ui.NewSignal(0)
	r := uitest.New(t, uitest.Options{Width: 1280, Height: 800, Features: func(_ *app.App, all []app.Feature) []app.Feature {
		for i := range all {
			if fn := all[i].AgentOver; fn != nil {
				all[i].AgentOver = func(agent string) { ui.DynamicOn(remade.Get, func(int) { fn(agent) }) }
			}
		}
		return all
	}})
	r.Go("web")
	r.Settle()
	r.Press(keys.Find)
	r.Settle()
	if k := keyboard(r); !strings.Contains(k, "Find in the terminal") {
		t.Fatalf("the keyboard is on %s", k)
	}
	r.App.Settings.Set(true)
	r.Settle()
	remade.Set(1)
	r.Settle()
	if p := look(r.Tester).focus(); p != "" {
		t.Error(p)
	}
	r.App.Settings.Set(false)
	r.Settle()
	if k := keyboard(r); !strings.Contains(k, "Find in the terminal") {
		t.Errorf("closed, the keyboard is on %s", k)
	}
}
