package machineterm_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/machineterm"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
)

// page is the view this test shows it in, as the machines' feature does.
const page app.Kind = "machine-terminal"

const far = "devbox"

type rig struct {
	*uitest.Rig
	host *ui.Signal[string]
}

func start(t *testing.T, host string, o uitest.Options) *rig {
	t.Helper()
	r := &rig{host: ui.NewSignal(host)}
	o.Features = func(a *app.App, all []app.Feature) []app.Feature {
		v := machineterm.New(a)
		return append(all, app.Feature{Name: "machineterm", Screens: map[app.Kind]app.Screen{page: {Title: "Terminal", Body: func() { v.Page(r.host.Get) }}}})
	}
	r.Rig = uitest.New(t, o)
	return r
}

// live are the terminals that aren't closed; on is the one on screen.
func (r *rig) live() (out []*uitest.Term) {
	for _, x := range r.Terms {
		if !x.Closed {
			out = append(out, x)
		}
	}
	return out
}

func (r *rig) on() *uitest.Term {
	r.T.Helper()
	var on *uitest.Term
	for _, x := range r.live() {
		if x.Shown {
			if on != nil {
				r.T.Fatal("two terminals are on screen")
			}
			on = x
		}
	}
	return on
}

func (r *rig) window() string {
	r.T.Helper()
	x := r.on()
	if x == nil {
		return ""
	}
	at, err := x.Options.Attach()
	if err != nil {
		r.T.Fatal(err)
	}
	return at.Window
}

func (r *rig) shells(host string) (out []string) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		for _, x := range m.OwnShells[host] {
			out = append(out, x.Window)
		}
	})
	return out
}

func (r *rig) want(at string, n int) {
	r.T.Helper()
	if got := r.window(); got != at {
		r.T.Errorf("on screen is %q, want %q", got, at)
	}
	if got := len(r.shells(r.host.Peek())); got != n {
		r.T.Errorf("%d shells, want %d", got, n)
	}
}

func TestTabs(t *testing.T) {
	r := start(t, far, uitest.Options{})
	if len(r.shells(far)) != 0 || r.Daemon.Called("MachineShells open "+far) {
		t.Fatal("a shell was opened with nobody on the page")
	}
	r.Show(page)
	r.Called("MachineShells open " + far)
	r.want("ms-1", 1)
	r.Has("shell")
	r.Shots("machineterm-one")
	r.Key(0, ui.KeyA) // it has the keyboard
	if k := r.on().Keys; len(k) != 1 {
		t.Errorf("keys %v", k)
	}
	r.Click("New shell on " + far)
	r.Press(keys.NewShell)
	r.want("ms-3", 3)
	r.Has("shell 2", "shell 3")
	r.Press(keys.WindowAt(0))
	r.want("ms-1", 3)
	r.Press(keys.PrevWindow)
	r.want("ms-3", 3)
	r.Press(keys.NextWindow)
	r.want("ms-1", 3)
	r.Press(keys.WindowAt(6))
	r.Has("There's no tab 7 here")
	r.Click("shell 2")
	r.want("ms-2", 3)
	r.Key(0, ui.KeyB)
	if k := r.on().Keys; len(k) != 1 {
		t.Errorf("a click on a tab doesn't give it the keyboard: %v", k)
	}
	r.Press(keys.CloseWindow) // the one in its place
	r.want("ms-3", 2)
	r.Click("Close shell")
	r.want("ms-3", 1)
	r.Press(keys.CloseWindow) // the last: no other opens by itself
	r.want("", 0)
	r.Has("No shell is open")
	r.Shots("machineterm-none")
	r.Click("New shell")
	r.want("ms-4", 1)
	if n := len(r.live()); n != 1 {
		t.Errorf("%d terminals are left", n)
	}
}

// They go on with the page closed, and the one that was on screen is again.
func TestComingBack(t *testing.T) {
	r := start(t, "", uitest.Options{})
	r.Show(page)
	r.Press(keys.NewShell)
	r.Press(keys.NewShell)
	r.Press(keys.WindowAt(1))
	r.want("ms-2", 3)
	r.Show(app.Home)
	if n := len(r.live()); n != 0 {
		t.Errorf("%d terminals are left with the page away", n)
	}
	r.Press(keys.NewShell) // not this page's any more
	r.Show(page)
	r.want("ms-2", 3)
	// Another machine's are its own.
	r.host.Set(far)
	r.Settle()
	r.want("ms-4", 1)
	r.host.Set("")
	r.Settle()
	r.want("ms-2", 3)
	// The window made anew.
	r.Show(app.Home)
	r.Show(page)
	r.want("ms-2", 3)
}

func TestNames(t *testing.T) {
	r := start(t, far, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.OwnShells = map[string][]control.MachineShell{far: {
			{Window: "a", Label: "shell", Program: "top", Dir: "/var/log"}, {Window: "b", Label: "shell 2", Dir: "/var/log/"}, {Window: "c", Label: "shell 3", Dir: `C:\src\web`},
			{Window: "d", Label: "shell 4", Dir: "/"}, {Window: "e", Label: "shell 5", Program: "\u202eevil"}}}
	}})
	r.Show(page)
	r.Has("top", "log", "web", "/")
	r.Hasnt("shell 2", "\u202eevil")
	r.want("a", 5)
	r.Shots("machineterm-names")
	r.Daemon.Update(func(m *coretest.Mesh) { m.OwnShells[far][0].Program = "htop" })
	r.Key(0, ui.KeyEnter)
	r.Advance(time.Second)
	r.Settle()
	r.Has("htop")
	r.Daemon.Update(func(m *coretest.Mesh) { m.OwnShells[far][0].Program = "vim" })
	r.on().Options.OnTitle("vim")
	r.Settle()
	r.Advance(time.Second)
	r.Settle()
	r.Has("vim")
}

func TestShellExits(t *testing.T) {
	r := start(t, "", uitest.Options{})
	r.Show(page)
	r.Press(keys.NewShell)
	x := r.on()
	r.Daemon.Update(func(m *coretest.Mesh) { m.OwnShells[""] = m.OwnShells[""][:1] })
	x.Options.OnState(app.TermStatus{State: app.TermEnded, Why: "the program exited (code 0)"})
	r.Settle()
	r.want("ms-1", 1)
	// The last one, as soon as it began: none opens by itself, again and again.
	x = r.on()
	r.Daemon.Update(func(m *coretest.Mesh) { m.OwnShells[""] = nil })
	x.Options.OnState(app.TermStatus{State: app.TermEnded, Why: "the program exited (code 3)"})
	r.Settle()
	r.want("", 0)
	r.Has("No shell is open", "The last one ended as soon as it began: the program exited (code 3). See that your account's login shell works there.")
}

func TestErrors(t *testing.T) {
	r := start(t, far, uitest.Options{})
	old := "devbox's agentyard is older than this one and opens no terminal from here: update it on its page"
	r.Daemon.Fail("MachineShells", errors.New(old))
	r.Show(page)
	r.Has("The terminal can't open", old)
	r.Shots("machineterm-old")
	r.Daemon.Fail("MachineShells", nil)
	r.Click("Try again")
	r.want("ms-1", 1)
	// One that can't be opened or closed says so above those there are.
	r.Daemon.Fail("MachineShells", errors.New("no room"))
	r.Press(keys.NewShell)
	r.Has("no room")
	r.want("ms-1", 1)
	r.Press(keys.CloseWindow)
	r.Has("no room")
	r.Daemon.Fail("MachineShells", nil)
	r.Click("Try again")
	r.Settle()
	r.want("ms-1", 1)
	r.Hasnt("no room")
}

// A machine that's away says so, and its terminal opens by itself.
func TestAway(t *testing.T) {
	set := func(up bool) func(m *coretest.Mesh) {
		return func(m *coretest.Mesh) {
			for i := range m.Snap.Links {
				if m.Snap.Links[i].Host == far {
					m.Snap.Links[i].Up = up
				}
			}
		}
	}
	mesh := coretest.Sample()
	set(false)(mesh)
	r := start(t, far, uitest.Options{Mesh: mesh})
	r.Daemon.Fail("MachineShells", errors.New("the link to devbox is down; agentyard keeps trying to connect"))
	r.Show(page)
	r.Has("devbox isn't connected")
	r.Hasnt("The terminal can't open")
	r.Shots("machineterm-away")
	r.Daemon.Fail("MachineShells", nil)
	r.Daemon.Update(set(true))
	r.Refresh()
	r.Until("a shell", func() bool { return r.on() != nil })
	r.want("ms-1", 1)
	// Lost in the middle: the tab stays, and is tried at once as it's back.
	x := r.on()
	x.Options.OnState(app.TermStatus{State: app.TermLive})
	r.Settle()
	r.Daemon.Fail("MachineShells", errors.New("the link to devbox is down"))
	x.Options.OnState(app.TermStatus{State: app.TermRetrying, Why: "the link is down"})
	r.Daemon.Update(set(false))
	r.Refresh()
	r.Advance(5 * time.Second)
	r.Settle()
	r.Has("shell", "Lost the connection to this window. Trying again…")
	r.Shots("machineterm-lost")
	r.Daemon.Fail("MachineShells", nil)
	r.Daemon.Update(set(true))
	r.Refresh()
	r.Until("a retry", func() bool { return x.Retries > 0 })
	r.Until("a look at the way there", func() bool { return r.Daemon.Called("CheckWay shells") })
	r.want("ms-1", 1)
}

func TestNoDaemon(t *testing.T) {
	r := start(t, "", uitest.Options{})
	r.Daemon.Gone(true)
	r.Refresh()
	r.Daemon.Fail("MachineShells", errors.New("agentyard's background process isn't running"))
	r.Show(page)
	r.Has("agentyard's background process isn't running")
	r.Daemon.Fail("MachineShells", nil)
	r.Click("Start agentyard")
	r.Until("a shell", func() bool { return r.on() != nil })
	r.want("ms-1", 1)
}

// Twenty at once, closed again faster than the machine answers.
func TestMany(t *testing.T) {
	r := start(t, far, uitest.Options{})
	r.Show(page)
	for range 19 {
		r.App.Do(keys.NewShell)
	}
	r.Settle()
	r.want("ms-20", 20)
	if n := len(r.live()); n > 8 {
		t.Errorf("%d terminals are attached", n)
	}
	r.Shots("machineterm-many")
	for i := range 8 {
		r.Press(keys.WindowAt(i))
		r.want(fmt.Sprintf("ms-%d", i+1), 20)
	}
	release := r.Daemon.Hold("MachineShells")
	for range 20 {
		r.App.Do(keys.CloseWindow)
		r.Frame()
	}
	r.Has("No shell is open")
	release()
	r.Settle()
	r.want("", 0)
	r.Has("No shell is open")
}

// A link that's clicked opens as in other terminals, but for a path of
// another machine: this computer's file of that name is another.
func TestLinks(t *testing.T) {
	r := start(t, far, uitest.Options{})
	r.Show(page)
	r.on().Options.OnLink(core.Link{Text: "/etc/passwd"})
	r.Settle()
	r.Has("That's on devbox")
	if len(r.Sys.Opened()) != 0 {
		t.Errorf("opened %v", r.Sys.Opened())
	}
	r.on().Options.OnLink(core.Link{Text: "https://example.com"})
	r.Settle()
	if len(r.Sys.Opened()) != 1 {
		t.Errorf("opened %v", r.Sys.Opened())
	}
}

func TestFindAndLook(t *testing.T) {
	r := start(t, far, uitest.Options{})
	r.Show(page)
	r.Press(keys.Find)
	r.Type("abc")
	r.Settle()
	if f := r.on().Finds; len(f) == 0 || f[len(f)-1] != "abc" {
		t.Errorf("finds %q", f)
	}
	r.Shots("machineterm-find")
	r.Press(keys.TextLarger)
	if r.on().Size != app.TermSize+1 {
		t.Errorf("size %v", r.on().Size)
	}
	r.Shell.SetFront(false)
	if r.on().Front {
		t.Error("it may still write the clipboard")
	}
}

// Nothing is drawn nor asked for while nothing happens, and what the user
// gives the keyboard to keeps it.
func TestIdle(t *testing.T) {
	r := start(t, far, uitest.Options{})
	r.Show(page)
	r.on().Options.OnState(app.TermStatus{State: app.TermLive})
	r.Settle()
	r.Advance(time.Second)
	if r.Animating() {
		t.Error("it draws while nothing happens")
	}
	r.Daemon.Fail("MachineShells", errors.New("asked again"))
	r.Advance(time.Minute)
	r.Settle()
	r.Press(keys.Controls) // out of the terminal, and back
	r.Key(0, ui.KeyA)
	if k := r.on().Keys; len(k) != 0 {
		t.Errorf("the terminal took the keyboard back: %v", k)
	}
	r.Press(keys.Controls)
	r.Key(0, ui.KeyA)
	if k := r.on().Keys; len(k) != 1 {
		t.Errorf("there's no way back into it: %v", k)
	}
}

// The page left while a shell is on its way: no terminal comes of it, and the
// shell is there on the next visit.
func TestLeftMeanwhile(t *testing.T) {
	r := start(t, far, uitest.Options{})
	r.Show(page)
	release := r.Daemon.Hold("MachineShells")
	r.App.Do(keys.NewShell)
	r.Frame()
	r.App.Show(app.View{Kind: app.Home})
	r.Frame()
	release()
	r.Settle()
	if n := len(r.live()); n != 0 {
		t.Errorf("%d terminals with the page away", n)
	}
	r.Show(page)
	r.want("ms-2", 2)
}
