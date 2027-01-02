package monkey

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

func count(r *uitest.Rig, method string) (n int) {
	for _, c := range r.Daemon.Calls() {
		if c == method || strings.HasPrefix(c, method+" ") {
			n++
		}
	}
	return n
}

// Setting the computer up again: pressed over and over it's one, a failure
// says why, and it can be tried again.
func TestCheckAgain(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: meshes["steps"](), Width: 1320, Height: 1500})
	free := r.Daemon.Hold("Recheck")
	press := func(label string) { // without waiting for the answer
		_ = r.Tester.Click(label)
		r.App.Drain()
		r.Frame()
	}
	for range 4 {
		press("Check again")
	}
	for _, k := range []app.Kind{app.Machines, app.Home} { // what goes on isn't this view's
		r.App.Show(app.View{Kind: k})
		r.App.Drain()
		r.Frame()
	}
	free()
	r.Settle()
	if n := count(r, "Recheck"); n != 1 {
		t.Errorf("asked %d times", n)
	}
	clean(t, r, "checked")
	r.Daemon.Fail("Recheck", errors.New("the disk is full"))
	r.Click("Check again")
	r.Settle()
	r.Has("the disk is full")
	clean(t, r, "failed")
	r.Daemon.Fail("Recheck", nil)
	r.Click("Check again")
	r.Settle()
	r.Hasnt("the disk is full")
}

// What the folder's files call for: a failure says why.
func TestToolchains(t *testing.T) {
	r := rig(t, 1320, 1500, nil)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Daemon.Fail("Toolchains", errors.New("go.mod is a folder"))
	r.Sys.Folder = "/Users/me/code/new"
	r.Click("Choose…")
	r.Until("the reason", func() bool { return r.HasText("go.mod is a folder") })
	clean(t, r, "Add a project")
}

// Forwarding a login both ways, failing, and while it's under way.
func TestForwardLogin(t *testing.T) {
	r := rig(t, 1320, 1200, nil)
	r.App.ShowMachine("devbox", app.Overview)
	r.Settle()
	forward := "Use " + here(r) + "'s logins"
	r.ScrollTo(forward)
	free := r.Daemon.Hold("ForwardLogin")
	if err := r.Tester.Click(forward); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"", "devbox"} { // closed while it goes on
		r.App.ShowMachine(host, app.Overview)
		r.App.Drain()
		r.Frame()
	}
	free()
	r.Settle()
	r.Called("ForwardLogin devbox true")
	clean(t, r, "the sheet")
	r.Daemon.Fail("Machine", errors.New("the link is down"))
	r.ScrollTo("Log in on that machine")
	r.Click("Log in on that machine")
	r.Settle()
	r.Called("ForwardLogin devbox false")
	r.Has("the link is down") // what it offers now isn't known
	clean(t, r, "the sheet")
}

func here(r *uitest.Rig) string {
	for _, x := range r.Texts() {
		if at, ok := strings.CutSuffix(x, "'s logins"); ok && strings.HasPrefix(at, "Use ") {
			return strings.TrimPrefix(at, "Use ")
		}
	}
	return "this computer"
}

// Unlinking that fails says so, and the link stays; one way that went while the
// other failed shows as it is.
func TestUnpeer(t *testing.T) {
	r := rig(t, 1320, 900, nil)
	r.Show(app.Peers)
	r.Settle()
	const both = "web and api may send each other tasks"
	choose := func(item string) {
		t.Helper()
		if err := r.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	r.Daemon.Fail("Unpeer", errors.New("mesh.yaml is read-only"))
	r.Click(both)
	choose("Unlink")
	r.Has("mesh.yaml is read-only")
	if _, ok := r.AccessNamed(both); !ok {
		t.Error("the link is gone, and the mesh has it")
	}
	clean(t, r, "Peers")
	r.Daemon.Fail("Unpeer", nil)
	r.Click(both)
	choose("Unlink")
	r.Called("Unpeer web api", "Unpeer api web")
	r.Until("no link", func() bool { _, ok := r.AccessNamed(both); return !ok })
	clean(t, r, "Peers")
}

// The next version's daemon runs already: the app asks to be started again,
// and restarts no daemon.
func TestNewerDaemon(t *testing.T) {
	w := open(Start{Mesh: "updated", Seed: 1, Width: 1320, Height: 840}, t.TempDir())
	defer w.end()
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	w.T = t
	w.Has("Restart the app to finish updating")
	if !w.App.Snap.Peek().Relaunch {
		t.Error("the daemon isn't known to be the next version's")
	}
	w.Hasnt("Restart the daemon to")
	if _, err := w.Core.RestartDaemon(); !errors.Is(err, core.ErrRelaunch) {
		t.Errorf("restarting it: %v", err)
	}
	w.Click("Restart the app to finish updating")
	if w.Sys.Relaunched() != 1 {
		t.Errorf("started again %d times", w.Sys.Relaunched())
	}
}

// The question before a start: no, and nothing starts; yes, once, and what
// was allowed is what was shown.
func TestAskBeforeAStart(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: meshes["asks"](), Width: 1320, Height: 840})
	r.Go("billing")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("Allow and start")
	r.Key(0, ui.KeyEnter) // Cancel has the keyboard
	r.Settle()
	r.Go("web")
	r.App.Look("web")
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if c := r.Daemon.Calls(); slices.ContainsFunc(c, func(x string) bool { return strings.HasPrefix(x, "RepoAnswer") || strings.HasPrefix(x, "Open billing") }) {
		t.Errorf("no started or allowed something: %q", c)
	}
	// A yes that fails says why, and stays; then it's allowed, and started, once.
	r.Go("billing")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Daemon.Fail("RepoAnswer", errors.New("the state file is read-only"))
	r.Click("Allow and start")
	r.Settle()
	r.Has("the state file is read-only", "Allow and start")
	r.Daemon.Fail("RepoAnswer", nil)
	r.Click("Allow and start")
	r.Settle()
	r.Hasnt("Allow and start")
	if n := count(r, "RepoAnswer"); n != 2 { // the one that failed too
		t.Errorf("%d answers: %q", n, r.Daemon.Calls())
	}
	clean(t, r, "started")
}
