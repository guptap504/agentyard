package uitest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shell"
	"github.com/guptap504/agentyard/internal/state"
	uib "github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

var mac, other = keys.Map{Mac: true}, keys.Map{}

func rect(t *testing.T, r *Rig, label string) ui.Rect {
	t.Helper()
	x, ok := r.Find(label)
	if !ok {
		t.Fatalf("no %q on screen: %s", label, strings.Join(r.Texts(), " | "))
	}
	return x
}

func TestSidebarListsAgentsByMachine(t *testing.T) {
	r := New(t)
	r.Has("agentyard", "This computer", "devbox", "lead", "web", "api", "docs", "billing", "mobile", "infra", "etl", "need you", "daemon running")
	if this, that := rect(t, r, "api").Y, rect(t, r, "infra").Y; this > that {
		t.Errorf("api (this computer) at %v is under infra (devbox) at %v", this, that)
	}
	r.Shots("home")
	r.Click("api")
	if v := r.App.View.Peek(); v != (app.View{Kind: app.Agent, Agent: "api"}) {
		t.Fatalf("a click on api showed %+v", v)
	}
	r.Shots("agent")
}

func TestSidebarHidesAndRemembers(t *testing.T) {
	dir := t.TempDir()
	r := New(t, Options{StateDir: dir})
	r.Press(keys.ToggleSidebar)
	r.Advance(time.Second)
	if b := rect(t, r, "Show the sidebar"); b.X < MacBar.Left {
		t.Errorf("the toggle at %v is under the window's buttons", b.X)
	}
	r.Shots("no-sidebar")
	if again := New(t, Options{StateDir: dir}); again.App.Sidebar.Peek() {
		t.Error("the sidebar is back after a restart")
	}
}

// The window may change its size while the sidebar slides.
func TestSidebarSlidesThroughAResize(t *testing.T) {
	for _, on := range []bool{false, true} {
		r := New(t)
		if on {
			r.Press(keys.ToggleSidebar)
			r.Advance(time.Second)
		}
		r.Tester.Click(map[bool]string{false: "Hide the sidebar", true: "Show the sidebar"}[on])
		r.Frame()
		r.Frame()
		r.Resize(900, 600)
		r.Advance(time.Second)
		line := ""
		for _, x := range r.Texts() { // what's done today is none, just after midnight
			if strings.HasPrefix(x, "5 of 8 running") {
				line = x
			}
		}
		at := rect(t, r, line).X
		r.Resize(900, 601) // laid out anew, at rest
		if want := rect(t, r, line).X; at != want {
			t.Errorf("sidebar %v: what's beside it is at %v, not %v", on, at, want)
		}
	}
}

// The window's own buttons cover nothing, on either side.
func TestTitleBarRoom(t *testing.T) {
	for name, bar := range map[string]ui.TitleBar{"mac": MacBar, "windows": WindowsBar} {
		w := float32(760)
		if name == "windows" {
			w = 900
		}
		r := New(t, Options{TitleBar: bar, Width: w, Height: 460})
		r.Go("web")
		if m := rect(t, r, "Menu"); m.X+m.W > w-bar.Right {
			t.Errorf("%s: Menu ends at %v, under the window's buttons", name, m.X+m.W)
		}
		if m := rect(t, r, "Agent actions"); m.X+m.W > w-bar.Right || m.W < 20 {
			t.Errorf("%s: Agent actions at %+v", name, m)
		}
		if name == "mac" {
			if a := rect(t, r, "agentyard"); a.X < bar.Left {
				t.Errorf("the title at %v is under the window's buttons", a.X)
			}
		}
		if !r.DragRegionAt(ui.Point{X: 230, Y: 3}) {
			t.Errorf("%s: the sidebar's top doesn't move the window", name)
		}
		if m := rect(t, r, "Windows"); m.W < 72 {
			t.Errorf("%s: %v for the tabs", name, m.W)
		}
		r.Shots("small-" + name)
	}
}

func TestTabs(t *testing.T) {
	r := New(t)
	r.Go("web")
	if len(r.Terms) != 1 {
		t.Fatalf("%d terminals, want the agent's own window's alone", len(r.Terms))
	}
	own := r.Showing()
	r.Press(keys.WindowAt(1))
	sh := r.Showing()
	if sh == own || own.Closed {
		t.Fatal("the second window didn't get a terminal of its own")
	}
	r.Press(keys.WindowAt(0))
	if r.Showing() != own || len(r.Terms) != 2 {
		t.Fatal("going back made another terminal")
	}
	r.Press(keys.NewShell)
	if len(r.Terms) != 3 {
		t.Fatalf("%d terminals after a new shell", len(r.Terms))
	}
	third := r.Showing()
	r.Shots("tabs")
	r.Press(keys.CloseWindow)
	if !third.Closed {
		t.Error("closing the shell kept its terminal")
	}
	// Its own window doesn't close.
	r.Press(keys.WindowAt(0))
	r.Press(keys.CloseWindow)
	r.Has("That's the agent's own window")
	if own.Closed {
		t.Error("the agent's own window was closed")
	}
	// An agent's terminals stay while another agent shows.
	r.Go("api")
	if own.Closed || sh.Closed {
		t.Error("going to another agent closed web's terminals")
	}
}

func TestPanesOpenAsTabs(t *testing.T) {
	r := New(t)
	r.Go("web")
	command := func(title string) {
		r.Press(keys.Palette)
		r.Type(title)
		r.Settle()
		r.Key(0, ui.KeyEnter)
		r.Settle()
	}
	command("Canvas: show")
	r.Has("Close Canvas")
	command("Canvas: hide")
	r.Hasnt("Close Canvas")

	// A middle click closes a tab, as in a browser.
	command("Canvas: show")
	tab := rect(t, r, "Close Canvas")
	at := ui.Point{X: tab.X - 12, Y: tab.Y + tab.H/2}
	r.PressButton(at, 2, 1)
	r.ReleaseButton(at, 2)
	r.Settle()
	r.Hasnt("Close Canvas")
	command("Editor: show")
	r.Has("Open a file from the folder on the right.", "README.md", "Changes")
	r.Click("Close Editor")
	r.Hasnt("Open a file from the folder on the right.")
}

// The number keys count every tab, in the order of the bar, from whichever is
// on screen, and each tab says its own.
func TestNumbersCountEveryTab(t *testing.T) {
	r := New(t)
	r.Go("web")
	n := len(r.App.PeekTabs("web").Named())
	r.App.ShowPane("web", app.Canvas)
	r.App.ShowPane("web", app.Editor)
	r.App.ShowPane("web", app.Browser)
	r.Settle()
	try := func() {
		t.Helper()
		tabs := r.App.PeekTabs("web").Named()
		if len(tabs) != n+3 {
			t.Fatalf("%d tabs, want %d", len(tabs), n+3)
		}
		for from := range tabs {
			for to := range tabs {
				r.App.ShowTab("web", tabs[from])
				r.Settle()
				r.Press(keys.WindowAt(to))
				r.Settle()
				if got := r.App.PeekTabs("web").Shown(); got != tabs[to].ID {
					t.Errorf("on %q, the key of %q shows %q", tabs[from].ID, tabs[to].ID, got)
				}
			}
		}
		for i := range tabs {
			r.Has(r.App.Keys.Label(keys.WindowAt(i)))
		}
		r.Hasnt(r.App.Keys.Label(keys.WindowAt(len(tabs))))
	}
	try()
	r.App.MoveTab("web", n+2, 0) // the browser first: the numbers follow the bar
	r.Settle()
	try()
	r.Press(keys.WindowAt(8))
	r.Has("web has no tab 9")
}

// The page of an agent that isn't running has no tab of its own, and takes
// no place among those there are: the right one is checked, chosen and
// closed.
func TestPaneTabsWithoutWindows(t *testing.T) {
	r := New(t)
	r.Go("billing")
	r.App.ShowPane("billing", app.Canvas)
	r.App.ShowPane("billing", app.Editor)
	r.Settle()
	checked := func(want string) {
		t.Helper()
		for _, x := range []string{"Canvas", "Editor"} {
			if on := r.Checked(x); on != (x == want) {
				t.Errorf("with %q on screen, %s is checked: %v", want, x, on)
			}
		}
	}
	checked("Editor")
	r.Click("Canvas")
	checked("Canvas")
	if got := r.App.PeekTabs("billing").Pane; got != app.Canvas {
		t.Errorf("Canvas shows %q", got)
	}
	r.App.ShowTab("billing", app.Tab{})
	r.Settle()
	checked("")
	r.App.MoveTab("billing", 0, 1)
	r.Settle()
	r.Click("Close Editor")
	checked("")
	r.Has("Close Canvas")
	r.Hasnt("Close Editor")
}

// A tab takes the keyboard as it comes on screen, and never back from where
// the user puts it next.
func TestFocusStaysWhereTheUserPutsIt(t *testing.T) {
	r := New(t)
	r.Go("web")
	if !r.Focused("Terminal") {
		t.Fatal("the terminal didn't get the keyboard")
	}
	if err := r.Focus("Menu"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	if !r.Focused("Menu") {
		t.Error("the terminal took the keyboard back")
	}
}

// The app's keys come before a terminal's program, on each platform; the
// program gets the rest.
func TestShortcutsWinOverATerminal(t *testing.T) {
	for name, m := range map[string]keys.Map{"mac": mac, "other": other} {
		t.Run(name, func(t *testing.T) {
			r := New(t, Options{Keys: m})
			r.Go("web")
			if !r.Focused("Terminal") {
				t.Fatal("the terminal didn't get the keyboard")
			}
			term := r.Showing()
			r.Key(ui.Ctrl, ui.KeyC)
			r.Key(ui.Ctrl, ui.KeyW)
			if !term.Got(ui.Ctrl, ui.KeyC) || !term.Got(ui.Ctrl, ui.KeyW) {
				t.Errorf("the program lost Ctrl+C or Ctrl+W: got %v", term.Keys)
			}
			n := len(term.Keys)
			r.Press(keys.Palette)
			if !r.App.Palette.Peek() {
				t.Error("the palette's key did nothing")
			}
			r.Press(keys.Agents)
			if r.App.Palette.Peek() || !r.App.Switcher.Peek() {
				t.Error("the switcher's key didn't take over from the palette")
			}
			r.Key(0, ui.KeyEscape)
			r.Settle()
			if len(term.Keys) != n {
				t.Errorf("the program got the app's keys: %v", term.Keys[n:])
			}
			if !r.Focused("Terminal") {
				t.Error("the terminal didn't get the keyboard back")
			}
		})
	}
}

// focused is the name of what has the keyboard, "" for nothing.
func focused(r *Rig) string {
	boxes, _ := r.Boxes()
	for _, b := range boxes {
		if b.Focused {
			return b.Name
		}
	}
	return ""
}

// A terminal keeps Tab for its program. One key takes the keyboard out, to
// the sidebar's button, from where Tab goes through the sidebar and the
// header; from there the key gives it back. With the sidebar hidden too.
func TestKeyboardLeavesATerminal(t *testing.T) {
	for name, m := range map[string]keys.Map{"mac": mac, "other": other} {
		t.Run(name, func(t *testing.T) {
			r := New(t, Options{Keys: m})
			r.Go("web")
			term := r.Showing()
			r.Key(0, ui.KeyTab)
			r.Key(ui.Shift, ui.KeyTab)
			if !r.Focused("Terminal") || !term.Got(0, ui.KeyTab) || !term.Got(ui.Shift, ui.KeyTab) {
				t.Fatalf("Tab isn't the program's: the keyboard is at %q, and it got %v", focused(r), term.Keys)
			}
			n := len(term.Keys)
			r.Press(keys.Controls)
			if got := focused(r); got != "Hide the sidebar" {
				t.Fatalf("the key leaves the keyboard at %q", got)
			}
			var stops []string
			for range 60 {
				r.Key(0, ui.KeyTab)
				if stops = append(stops, focused(r)); focused(r) == "Terminal" {
					break
				}
			}
			for _, want := range []string{"Home", "This computer: actions", "lead", "New shell, where web runs", "Agent actions", "Menu", "Terminal"} {
				if !slices.Contains(stops, want) {
					t.Errorf("Tab from there doesn't stop at %q: %q", want, stops)
				}
			}
			if len(term.Keys) != n {
				t.Errorf("the program got %v meanwhile", term.Keys[n:])
			}
			// There and back.
			r.Press(keys.Controls)
			r.Key(0, ui.KeyTab)
			if got := focused(r); got == "Terminal" || got == "" {
				t.Fatalf("after the key and Tab the keyboard is at %q", got)
			}
			r.Press(keys.Controls)
			if !r.Focused("Terminal") {
				t.Errorf("the key again leaves the keyboard at %q, not the terminal", focused(r))
			}
			r.Press(keys.ToggleSidebar)
			r.Advance(time.Second)
			r.Press(keys.Controls)
			if got := focused(r); got != "Show the sidebar" {
				t.Errorf("with the sidebar hidden the key leaves the keyboard at %q", got)
			}
			r.Key(0, ui.KeyTab)
			if got := focused(r); got != "web" { // its first tab
				t.Errorf("and Tab from there at %q, not the header", got)
			}
		})
	}
}

// It's among the shortcuts, with the others that work from a terminal, and
// among the commands.
func TestKeyboardKeyIsListed(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.Press(keys.Shortcuts)
	r.Has(r.App.Keys.Label(keys.Controls), r.App.Keys.Label(keys.Notices))
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Press(keys.Palette)
	r.Type("keyboard to")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Advance(time.Second)
	if got := focused(r); got != "Hide the sidebar" {
		t.Errorf("the command leaves the keyboard at %q", got)
	}
}

func TestPalette(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.Press(keys.Palette)
	r.Has("Restart web", "Canvas: show", "Keyboard shortcuts", "Theme: follow the system (current)")
	r.Shots("palette")
	r.Type("theme dark")
	r.Settle()
	r.Hasnt("Restart web")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.App.Palette.Peek() || r.App.Theme.Peek() != "dark" {
		t.Errorf("open %v, theme %q", r.App.Palette.Peek(), r.App.Theme.Peek())
	}
	// It starts empty again.
	r.Press(keys.Palette)
	r.Has("Restart web", "Theme: dark (current)")
}

func TestSwitcher(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.Press(keys.Agents)
	r.Has("Needs you", "Running", "Not running", "here", "approve?")
	r.Shots("switcher")
	r.Type("bill")
	r.Settle()
	r.Hasnt("Needs you")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "billing" {
		t.Errorf("went to %+v", v)
	}
	// Down and Up move through the list while the field has the keyboard.
	r.Press(keys.Agents)
	first := app.NeedYou(r.App.Snap.Peek())
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyUp)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if v := r.App.View.Peek(); len(first) == 0 || v.Agent == "billing" {
		t.Errorf("Enter on the first row stayed on %+v", v)
	}
	// A held task goes to Messages.
	r.Press(keys.Agents)
	r.Type("t-15")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if v := r.App.View.Peek(); v.Kind != app.Messages {
		t.Errorf("a task went to %+v", v)
	}
	r.Has("t-15 · tr-5") // opened there
}

func TestAttention(t *testing.T) {
	r := New(t)
	r.Press(keys.Attention)
	v := r.App.View.Peek()
	if x := r.App.PeekAgent(v.Agent); x == nil || x.Attention == "" {
		t.Fatalf("went to %+v", v)
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Tasks = nil
		for i := range m.Snap.Cards {
			m.Snap.Cards[i].Inbox = nil
		}
	})
	for _, x := range app.NeedYou(r.App.Snap.Peek()) {
		r.Daemon.SetState(x.Address, state.Idle, "")
	}
	r.Refresh()
	if n := app.NeedYou(r.App.Snap.Peek()); len(n) > 0 {
		t.Fatalf("still need the user: %v", n)
	}
	r.Press(keys.Attention)
	r.Has("Nobody needs you right now")
}

func ids(ns []native.Notification) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.ID)
	}
	return out
}

// Only what needs the user is told: in front as a toast, behind as a
// notification, which goes once that's settled.
func TestNotifications(t *testing.T) {
	r := New(t)
	r.Go("lead")
	r.Daemon.SetState("web", state.Blocked, "")
	r.Refresh()
	r.Has("web needs you")
	if n := r.Sys.Notifications(); len(n) > 0 {
		t.Fatalf("a notification with the app in front: %v", n)
	}
	r.Shots("toast")
	r.Core.SetFront(false)
	r.Daemon.SetState("docs", state.Error, "")
	r.Refresh()
	if got := ids(r.Sys.Notifications()); !slices.Contains(got, "agent:docs") {
		t.Fatalf("notifications %v, want docs'", got)
	}
	r.Hasnt("docs failed")
	r.Daemon.SetState("docs", state.Working, "")
	r.Refresh()
	if got := ids(r.Sys.Notifications()); slices.Contains(got, "agent:docs") {
		t.Error("docs' notification stays once it works again")
	}
	if to := shell.TargetOf("task:t-15"); to.Task != "t-15" {
		t.Errorf("a task's click goes to %+v", to)
	}
}

// What agents did together still fails its checks: that's told, and the click
// goes to the task that says so.
func TestNotifiesFailedChecks(t *testing.T) {
	r := New(t)
	r.Core.SetFront(false)
	for _, check := range []string{"fixing", "failed"} {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Snap.Tasks = append(slices.DeleteFunc(m.Snap.Tasks, func(x wire.Task) bool { return x.TaskID == "t-77" }),
				wire.Task{TaskID: "t-77", From: wire.CheckSender, To: "web", Status: "completed", Check: check, CheckNote: "api: go test passed\nweb: npm test failed (exit 1)"})
		})
		r.Refresh()
	}
	for _, n := range r.Sys.Notifications() {
		if n.ID == "task:t-77" {
			if n.Title != "The checks of web's work still fail" || n.Body != "web: npm test failed (exit 1)" {
				t.Errorf("%+v", n)
			}
			return
		}
	}
	t.Errorf("not told: %v", r.Sys.Notifications())
}

// An agent can't bury the user in notices.
func TestNotificationFlood(t *testing.T) {
	r := New(t)
	r.Core.SetFront(false)
	was := len(r.Sys.Notifications())
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range 300 {
			x := m.Snap.Tasks[0]
			x.TaskID, x.Status, x.Held, x.Message = fmt.Sprint("t-", 1000+i), "awaiting_approval", "approval", "again \u202e"+fmt.Sprint(i)
			m.Snap.Tasks = append(m.Snap.Tasks, x)
		}
	})
	r.Refresh()
	got := r.Sys.Notifications()
	if n := len(got) - was; n > 6 || !slices.Contains(ids(got), "tasks:many") {
		t.Errorf("%d notifications for 300 tasks: %v", n, ids(got))
	}
	for _, n := range got {
		if strings.Contains(n.Body, "\u202e") {
			t.Errorf("a notification hides something: %q", n.Body)
		}
	}
	if !shell.TargetOf("tasks:many").Messages {
		t.Error("its click doesn't go to Messages")
	}
	shown := 0
	for range 20 {
		r.Daemon.SetState("web", state.Blocked, "")
		r.Refresh()
		if slices.Contains(ids(r.Sys.Notifications()), "agent:web") {
			shown++
		}
		r.Daemon.SetState("web", state.Working, "")
		r.Refresh()
	}
	if shown == 0 || shown > 4 {
		t.Errorf("web was announced %d times in a moment", shown)
	}
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Tasks = m.Snap.Tasks[:1] })
	r.Refresh()
	if slices.Contains(ids(r.Sys.Notifications()), "tasks:many") {
		t.Error("the note stays once they're settled")
	}
}

// Where the system shows none (denied, or not packaged), the toast does.
func TestNotificationDenied(t *testing.T) {
	r := New(t, Options{Before: func(r *Rig) { r.Sys.NotifyErr = native.ErrDenied }})
	r.Core.SetFront(false)
	r.Daemon.SetState("web", state.Blocked, "")
	r.Refresh()
	r.Has("web needs you")
}

// A toast that asks has all of the request, with its two answers, and a press
// of its text opens it in Messages. (Home asks the same itself.)
func TestHeldToast(t *testing.T) {
	held := func(message string, before func(*Rig)) *Rig {
		m := coretest.Sample()
		m.Snap.Tasks = m.Snap.Tasks[:1]
		m.Snap.Tasks[0].Message = message
		r := New(t, Options{Mesh: m, Before: before})
		r.Show(app.Activity)
		r.Settle()
		return r
	}
	// As the broker writes an orchestrator's.
	lead := "Approve: add the project shop, in ~/code/shop, with Claude Code.\n\nWhy, says lead: the shop's checkout needs an agent of its own, " +
		"so that the front end and the payments can be worked on at the same time.\n\nIt waits for you because it's a new agent."
	for name, message := range map[string]string{"lead": lead, "short": "Roll it out.", "long": strings.Repeat("Check it. ", 100) + "Then delete it.", "hidden": "Delete \u202eit."} {
		r := held(message, nil)
		r.Has("Approve", "Deny")
		r.Hasnt("Read it")
		all := strings.Join(r.Texts(), " ")
		for _, want := range map[string][]string{"lead": {"add the project shop", "at the same time.", "because it's a new agent."}, "short": {"Roll it out."}, "long": {"Then delete it."}, "hidden": {"it."}}[name] {
			if !strings.Contains(all, want) {
				t.Errorf("%s: %q isn't in %q", name, want, all)
			}
		}
		if strings.Contains(all, "\u202e") {
			t.Errorf("%s: what turns the text around isn't shown", name)
		}
		r.Shots("ask-" + name)
		r.Click("Approve")
		r.Called("Approve t-15")

		r = held(message, nil)
		text := "Open it: api → infra@devbox: approve this task?"
		if name == "long" { // it scrolls: its middle is out of sight
			text = "api → infra@devbox: approve this task?"
		}
		r.Click(text)
		r.Settle()
		if v := r.App.View.Peek(); v.Kind != app.Messages || r.Daemon.Called("Approve t-15") {
			t.Errorf("%s: went to %+v", name, v)
		}
		r.Has("t-15 · tr-5")
	}
	// Longer than any toast: it says so.
	r := held(strings.Repeat("Check it. ", 400)+"Then delete it.", nil)
	r.Has("Approve", "Deny")
	if all := strings.Join(r.Texts(), " "); !strings.Contains(all, "There's more, 2515 characters") {
		t.Errorf("nothing says that there's more: %q", all)
	}
	// With only its start known, it's read first.
	r = held("Fine.", func(r *Rig) { r.Daemon.Fail("Task", errors.New("busy")) })
	r.Has("Read it", "Deny")
	r.Hasnt("Approve")
}

func TestUpdateLineAndNote(t *testing.T) {
	r := New(t)
	r.Hasnt("is available")
	r.Sys.FindUpdate("1.1.0", time.Now())
	r.Settle()
	r.Has("agentyard 1.1.0 is available")
	r.Shots("sidebar-update")
	r.Click("agentyard 1.1.0 is available")
	if r.Sys.UpdateChecks() != 1 {
		t.Errorf("the updater's window opened %d times", r.Sys.UpdateChecks())
	}
	// Installed, with the updater's window closed or behind.
	r.Sys.InstallUpdate()
	r.Until("the line", func() bool { return r.HasText("Restart the app to finish updating") })
	r.Hasnt("is available")
	r.Shots("sidebar-update-installed")
}

func TestSettingsAndAwake(t *testing.T) {
	r := New(t)
	r.Hasnt("Keeping this computer awake")
	r.Press(keys.Settings)
	r.Has("Appearance", "Keep this computer awake", "Launcher", "Backup")
	r.Has("Command line", "Add agentyard to PATH")
	r.Click("Add agentyard to PATH")
	r.Until("the answer", func() bool { return r.HasText("isn't installed") }) // a test's app
	r.Hasnt("closing the lid", "Also with the lid closed")                     // it isn't kept awake at all
	r.Shots("settings")
	r.Press(keys.Settings) // back
	r.Settle()
	r.Core.SetKeepAwake(core.AwakeAlways)
	r.Settle()
	r.Has("Keeping this computer awake")
	if len(r.Sys.Holds()) != 1 {
		t.Errorf("holds %v", r.Sys.Holds())
	}
	r.Shots("awake")
	r.Core.SetKeepAwake(core.AwakeWorking) // of the sample's agents one works and one is blocked
	r.Core.Snapshot()
	r.Settle()
	r.Has("Keeping this computer awake")
	if h := r.Sys.Holds(); len(h) != 1 || h[0] != "agentyard: 1 agent working, 1 waiting for you" {
		t.Errorf("holds %q", h)
	}
	r.Core.SetKeepAwake(core.AwakeAlways)
	r.Settle()
	// It only says why: the setting is in Settings.
	r.Hasnt("The screen stays on too.")
	r.Click("Keeping this computer awake")
	r.Has("The screen stays on too.")
	r.Shots("awake-why")
	if r.App.View.Peek().Kind.Setting() {
		t.Error("the icon opened the settings")
	}
	r.Key(0, ui.KeyEscape)
	r.Hasnt("The screen stays on too.")
	r.Press(keys.Settings)
	r.Shots("settings-awake")
	r.Click("Also with the lid closed")
	if !r.Core.KeepAwakeClosed() || r.Sys.LidHolds() != 1 {
		t.Errorf("chosen: %v, the lid is held %d times", r.Core.KeepAwakeClosed(), r.Sys.LidHolds())
	}
	r.Click("Also with the lid closed")
	if r.Sys.LidHolds() != 0 {
		t.Error("the lid is still held")
	}
}

// A computer with no lid, or on which it can't be held, isn't offered it.
func TestSettingsNoLid(t *testing.T) {
	r := New(t)
	r.Sys.NoLid = true
	r.Core.SetKeepAwake(core.AwakeAlways)
	r.Press(keys.Settings)
	r.Has("The screen stays on too", "Closing the lid can still put the computer to sleep")
	r.Hasnt("Also with the lid closed")
}

func TestShortcutsSheet(t *testing.T) {
	for name, m := range map[string]keys.Map{"mac": mac, "other": other} {
		t.Run(name, func(t *testing.T) { shortcutsSheet(t, m) })
	}
}

func shortcutsSheet(t *testing.T, m keys.Map) {
	r := New(t, Options{Keys: m})
	r.Press(keys.Shortcuts)
	r.Has("Keyboard shortcuts", "They work in a terminal too")
	r.Shots("shortcuts")
	if !r.Focused("Search shortcuts") {
		t.Errorf("the keyboard is at %q, not the search", focused(r))
	}
	r.Advance(time.Second) // it has opened
	at := rect(t, r, "Search shortcuts")
	// The editor's are folded while it isn't on screen, and a search opens them.
	r.Has("Essentials", "Editor: edit", "Editor: folding")
	r.Hasnt("Save the file", "Fold")
	r.ScrollTo("Editor: edit") // the list is longer without a Mac's keys
	r.Click("Editor: edit")
	r.Has("Save the file")
	r.Click("Editor: edit")
	r.Fill("Search shortcuts", "comment line")
	r.Settle()
	r.Has("Comment the line")
	r.Fill("Search shortcuts", "next prev")
	r.Has("Next, previous tab", "Next, previous agent")
	r.Hasnt("Save the file", "Show or hide the sidebar")
	if now := rect(t, r, "Search shortcuts"); now.Y != at.Y {
		t.Errorf("the search moved from %v to %v as the list got shorter", at.Y, now.Y)
	}
	r.Shots("shortcuts-search")
	r.Type(" zebra")
	r.Settle()
	r.Has("No shortcut found for “next prev zebra”.")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Press(keys.Shortcuts)
	r.Has("Show or hide the sidebar") // it starts anew
}

func TestErrorsShow(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.Daemon.Fail("Stop", errors.New("the daemon is busy"))
	r.Choose("web", "Stop")
	r.Has("the daemon is busy")
}

// The window can close and open again: the terminals go on.
func TestWindowAgain(t *testing.T) {
	r := New(t)
	r.Go("web")
	term := r.Showing()
	r.Tester.Close()
	r.Core.SetFront(false)
	if r.App.Window() != nil {
		t.Fatal("the app still has a window")
	}
	r.App.Go(app.Target{Agent: "api"})
	if r.Fronts == 0 {
		t.Error("Go didn't ask for the window")
	}
	r.Tester = ui.NewTester(r.Shell.View, 1320, 840)
	r.Settle()
	if term.Closed || r.App.View.Peek().Agent != "api" {
		t.Errorf("closed %v, on %+v", term.Closed, r.App.View.Peek())
	}
	r.Go("web")
	if r.Showing() != term {
		t.Error("web's window has another terminal")
	}
}

func TestIdleDrawsNothing(t *testing.T) {
	r := New(t)
	r.Go("api")
	r.Advance(time.Second)
	if r.Animating() {
		t.Error("the app draws while nothing happens")
	}
}

// The shell gives a terminal the keyboard once: what the user focuses then
// keeps it, frame after frame.
func TestTerminalLeavesFocus(t *testing.T) {
	r := New(t)
	r.Go("api")
	r.Press(keys.Find)
	for range 5 {
		r.Frame()
	}
	r.Type("abc")
	r.Settle()
	if f := r.Showing().Finds; len(f) == 0 || f[len(f)-1] != "abc" {
		t.Errorf("searched %q", f)
	}
}

// Only the terminal on screen holds its window, and at most eight are kept.
func TestTerminalsKept(t *testing.T) {
	r := New(t)
	r.Go("api")
	for range 11 {
		r.Press(keys.NewShell)
	}
	open, shown := 0, 0
	for _, x := range r.Terms {
		if !x.Closed {
			open++
			if x.Shown {
				shown++
			}
		}
	}
	if len(r.Terms) != 12 || open != 8 || shown != 1 || !r.Showing().Shown {
		t.Errorf("%d made, %d open, %d shown", len(r.Terms), open, shown)
	}
}

func TestTextZoom(t *testing.T) {
	dir := t.TempDir()
	r := New(t, Options{StateDir: dir})
	r.Go("api")
	r.App.ZoomTerm(2)
	r.Settle()
	if n := r.Showing().Size; n != app.TermSize+2 {
		t.Errorf("size %v", n)
	}
	r.App.ZoomTerm(-100)
	if n := r.App.TermSize.Peek(); n != 7 {
		t.Errorf("the smallest is %v", n)
	}
	if again := New(t, Options{StateDir: dir}); again.App.TermSize.Peek() != 7 {
		t.Error("the size is forgotten")
	}
	r.App.ZoomTerm(0)
	if n := r.App.TermSize.Peek(); n != app.TermSize {
		t.Errorf("the usual is %v", n)
	}
}

// What toasts ask is never over the buttons of an open dialog or sheet, and
// comes back as it closes.
func TestToastsLeaveADialogsButtons(t *testing.T) {
	for _, width := range []float32{1320, 1000, 760} {
		r := New(t, Options{Width: width, Height: 840})
		r.Show(app.Activity) // Home asks the same itself
		r.Settle()
		r.Has("api → infra@devbox: approve this task?")
		for what, open := range map[string]func(on bool){
			"dialog": func(on bool) {
				if r.App.AddProject.Set(nil); on {
					r.App.AddProject.Set(&app.AddProject{})
				}
			},
			"sheet": func(on bool) {
				if r.App.AgentSettings.Set(nil); on {
					r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
				}
			},
		} {
			open(true)
			r.Settle()
			r.Advance(time.Second)
			if what == "dialog" {
				r.Shots(fmt.Sprintf("toasts-%.0f", width))
			}
			room := width == 1320 || width == 1000 && what == "sheet"
			cancel, ok := r.AccessByRole(ui.RoleButton, "Cancel")
			if !ok {
				t.Fatalf("%s: no Cancel", what)
			}
			if _, asks := r.AccessNamed("Approve"); asks != room {
				t.Errorf("%v wide, %s: the question shows: %v", width, what, asks)
			}
			for _, x := range r.AccessAll() {
				if x.Name == "Dismiss" && x.Bounds.Y+x.Bounds.H > cancel.Bounds.Y-60 && x.Bounds.X+x.Bounds.W > cancel.Bounds.X {
					t.Errorf("%v wide, %s: a toast is over the buttons", width, what)
				}
			}
			open(false)
			r.Settle()
			r.Advance(time.Second)
		}
		r.Has("lead → docs: accept this task?")
	}
}

// The first start after an update says so, and one after an update that
// didn't start says that it was undone.
func TestUpdateNote(t *testing.T) {
	dir := t.TempDir()
	New(t, Options{StateDir: dir, Version: "1.0.0"}).Hasnt("agentyard is now 1.0.0")
	r := New(t, Options{StateDir: dir, Version: "1.1.0"})
	r.Has("agentyard is now 1.1.0", "Updated from 1.0.0.")
	New(t, Options{StateDir: dir, Version: "1.1.0"}).Hasnt("agentyard is now 1.1.0")
	r = New(t, Options{StateDir: dir, Version: "1.1.0", Before: func(r *Rig) { r.Sys.Undone = "1.2.0" }})
	r.Has("agentyard 1.2.0 didn't start", "It was undone: this is 1.1.0 again.")
	r.Shots("update-undone")
}

func TestAbout(t *testing.T) {
	r := New(t)
	shell.About(r.App)
	r.Settle()
	if q := r.Sys.Asked(); len(q) != 1 || !strings.Contains(q[0].Detail, "MIT License") {
		t.Errorf("asked %v", q)
	}
}

// The agent was started again behind the app's back (Rex restarted): its new
// window takes the old one's place, with no page asking to open it.
func TestAgentHasANewWindow(t *testing.T) {
	r := New(t)
	r.Go("api")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Windows["api"] = []uib.Window{{ID: "w-new", Label: "api"}} })
	r.Click("New shell, where api runs")
	r.Until("the new window", func() bool {
		ws := r.App.PeekTabs("api").Windows
		return len(ws) == 2 && ws[0].ID == "w-new" && ws[0].Agent
	})
}

// An agent shown some other way than by its row has its row in sight.
func TestSidebarFollows(t *testing.T) {
	r := New(t, Options{Width: 1000, Height: 360})
	foot := rect(t, r, "daemon running · up 3 h").Y
	row := func(name string) float32 {
		x, ok := r.AccessByRole(ui.RoleButton, name)
		if !ok {
			t.Fatalf("no row for %s", name)
		}
		return x.Bounds.Y
	}
	if y := row("etl"); y < foot {
		t.Fatalf("etl at %v is in sight already (the foot is at %v)", y, foot)
	}
	r.App.ShowAgent("etl@devbox")
	r.Settle()
	if y := row("etl"); y >= foot {
		t.Errorf("etl's row at %v is under the foot at %v", y, foot)
	}
	r.App.ShowAgent("lead")
	r.Settle()
	if y := row("lead"); y < 40 {
		t.Errorf("lead's row at %v is above the list", y)
	}
}

// A double click on Restart restarts once, with no error about the second.
func TestRestartTwice(t *testing.T) {
	r := New(t)
	r.App.ShowAgent("web")
	r.Settle()
	release := r.Daemon.Hold("Restart")
	r.App.Restart("web")
	r.App.Restart("web")
	r.Frame()
	release()
	r.Settle()
	r.App.Restart("web") // once it's done, it may again
	r.Settle()
	n := 0
	for _, c := range r.Daemon.Calls() {
		if c == "Restart web" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("restarted %d times", n)
	}
	r.Hasnt("failed")
}

// With the page of an agent that isn't running on screen, its panes' tabs
// each open their own pane, and none looks chosen.
func TestPanesOfAStoppedAgent(t *testing.T) {
	r := New(t)
	var agent string
	for _, x := range r.App.Snap.Peek().Agents {
		if !x.Running && app.CanEdit(&x) {
			agent = x.Address
		}
	}
	r.Go(agent)
	r.App.ShowPane(agent, app.Canvas)
	r.App.ShowPane(agent, app.Editor)
	shown := func() string { return r.App.PeekTabs(agent).Shown() }
	for _, c := range []struct{ click, want string }{{"Canvas", "pane:canvas"}, {"Editor", "pane:editor"}} {
		r.App.ShowTab(agent, app.Tab{}) // the page
		r.Settle()
		r.Click(c.click)
		r.Settle()
		if shown() != c.want {
			t.Errorf("a click on %s showed %q", c.click, shown())
		}
	}
	r.App.MoveTab(agent, 0, 1)
	r.Settle()
	if ts := r.App.PeekTabs(agent).Tabs(); ts[0].Pane != app.Editor || ts[1].Pane != app.Canvas {
		t.Errorf("moved: %+v", ts)
	}
}

// A pane that's opened has the keyboard, not the button that opened it: a
// real page's element has the focus while the page has the keyboard, and so
// has the rig's.
func TestOpenedCanvasHasTheKeyboard(t *testing.T) {
	r := New(t)
	r.Go("web")
	r.Click("Agent actions")
	if err := r.ChooseMenuItem("Open canvas"); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	if got := focused(r); got != "Web page" {
		t.Errorf("the keyboard is on %q with the canvas just opened", got)
	}
	if n := r.Webs[len(r.Webs)-1].Focuses; n != 1 {
		t.Errorf("the page was given the keyboard %d times", n)
	}
}

// An agent whose own window went is opened again by itself. Where that
// fails, its page says why; but the page is under a shell's terminal when
// the session has one, as it is under the editor or the canvas, and then
// nothing said so. A message does, and goes once the agent opens.
func TestCantOpenIsSaidOverAShell(t *testing.T) {
	r := New(t)
	r.Go("web")
	own := r.App.PeekTabs("web").Active
	gone := func(on bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for k, ws := range m.Windows {
				if !slices.ContainsFunc(ws, func(w uib.Window) bool { return w.ID == "sh-web" }) {
					continue
				}
				ws = slices.DeleteFunc(slices.Clone(ws), func(w uib.Window) bool { return w.ID == own })
				if !on {
					ws = append([]uib.Window{{ID: own, Label: "web", Active: true}}, ws...)
				}
				m.Windows[k] = ws
			}
		})
	}
	gone(true)
	r.Daemon.Fail("OpenRunning", errors.New("the daemon is away"))
	r.App.Ended("web", own) // its terminal ended
	r.Settle()
	if o := r.App.PeekTabs("web"); len(o.Windows) != 1 || o.Shown() != "sh-web" {
		t.Fatalf("not the shell alone: %+v, %q on screen", o.Windows, o.Shown())
	}
	r.Has("Opening web failed", "the daemon is away")
	// It's back, and the next look opens it.
	gone(false)
	r.Daemon.Fail("OpenRunning", nil)
	r.App.Ended("web", "sh-web")
	r.Settle()
	r.Hasnt("Opening web failed", "the daemon is away")
	if o := r.App.PeekTabs("web"); len(o.Windows) != 2 {
		t.Errorf("after it came back: %+v", o.Windows)
	}
	// Gone again, and this time opened: the message of a try that failed
	// goes with the one that didn't.
	gone(true)
	r.Daemon.Fail("OpenRunning", errors.New("the daemon is away"))
	r.App.Ended("web", own)
	r.Settle()
	r.Has("Opening web failed")
	r.Daemon.Fail("OpenRunning", nil)
	r.App.Ended("web", "sh-web")
	r.Settle()
	r.Hasnt("Opening web failed", "the daemon is away")
	if o := r.App.PeekTabs("web"); o.Error != "" || o.Opening {
		t.Errorf("after it opened: error %q, opening %v", o.Error, o.Opening)
	}
}

// The keys of the text's size, on each platform: every terminal's text, to
// its limits, kept for the next time; the program in the terminal gets none
// of them, and keeps the keys beside them.
func TestTextSizeKeys(t *testing.T) {
	for name, m := range map[string]keys.Map{"mac": mac, "other": other} {
		t.Run(name, func(t *testing.T) {
			// An app made with no keys has this platform's.
			defer func(was keys.Map) { keys.Here = was }(keys.Here)
			keys.Here = m
			dir := t.TempDir()
			r := New(t, Options{Keys: m, StateDir: dir})
			r.Go("web")
			if !r.Focused("Terminal") {
				t.Fatal("the terminal didn't get the keyboard")
			}
			term := r.Showing()
			size := func(want float32) {
				t.Helper()
				r.Settle()
				if term.Size != want || r.App.TermSize.Peek() != want {
					t.Fatalf("the size is %v on screen and %v in the app, want %v", term.Size, r.App.TermSize.Peek(), want)
				}
				for _, x := range r.Terms {
					if x.Size != want {
						t.Fatalf("a terminal that isn't on screen has %v, want %v", x.Size, want)
					}
				}
			}
			larger, smaller, usual := ui.Ctrl|ui.Shift, ui.Ctrl|ui.Shift, ui.Ctrl|ui.Shift
			if m.Mac {
				larger, smaller, usual = ui.Super, ui.Super, ui.Super
			}
			r.Key(larger, ui.KeyEqual)
			size(app.TermSize + 1)
			r.Press(keys.TextLarger)
			size(app.TermSize + 2)
			if m.Mac { // ⌘+ as it's written, with Shift
				r.Key(ui.Super|ui.Shift, ui.KeyEqual)
				size(app.TermSize + 3)
				r.Key(smaller, ui.KeyMinus)
			}
			r.Key(smaller, ui.KeyMinus)
			size(app.TermSize + 1)
			r.Key(usual, ui.Key0)
			size(app.TermSize)
			r.Key(usual, ui.Key0) // already
			size(app.TermSize)
			for range 40 {
				r.Key(larger, ui.KeyEqual)
			}
			size(32)
			for range 40 {
				r.Key(smaller, ui.KeyMinus)
			}
			size(7)
			r.Key(smaller, ui.KeyMinus)
			size(7)
			if len(term.Keys) != 0 {
				t.Errorf("the program got the app's keys: %v", term.Keys)
			}
			if !r.Focused("Terminal") {
				t.Errorf("the keyboard went to %q", focused(r))
			}
			// What's beside them stays the program's.
			its := []ui.KeyShortcut{{Mods: ui.Ctrl, Key: ui.KeyMinus}, {Mods: ui.Ctrl, Key: ui.KeySlash}, {Mods: ui.Alt, Key: ui.KeyMinus}, {Mods: 0, Key: ui.KeyEqual}, {Mods: ui.Shift, Key: ui.KeyEqual}, {Mods: 0, Key: ui.Key0}}
			if !m.Mac {
				its = append(its, ui.KeyShortcut{Mods: ui.Ctrl, Key: ui.KeyEqual}, ui.KeyShortcut{Mods: ui.Ctrl, Key: ui.Key0})
			}
			for _, k := range its {
				r.Key(k.Mods, k.Key)
				if !term.Got(k.Mods, k.Key) {
					t.Errorf("the program lost %s", ui.ShortcutText(k.Mods, k.Key))
				}
			}
			size(7)
			// The size is there the next time, in terminals made then.
			r.Key(larger, ui.KeyEqual)
			size(8)
			again := New(t, Options{Keys: m, StateDir: dir})
			again.Go("web")
			if n := again.Showing().Size; n != 8 || again.App.TermSize.Peek() != 8 {
				t.Errorf("the next time the size is %v", n)
			}
			// From another page, where no terminal has the keyboard, and from
			// the palette, which shows the keys.
			r.App.Show(app.View{Kind: app.Messages})
			r.Settle()
			r.Press(keys.TextLarger)
			size(9)
			r.Press(keys.Palette)
			r.Type("text larger")
			r.Settle()
			r.Has("Text: larger", m.Label(keys.TextLarger))
			r.Key(0, ui.KeyEnter)
			size(10)
			r.Press(keys.TextUsual)
			size(app.TermSize)
			// A size out of bounds, from a file of settings written by hand
			// or by a version to come, is brought within them.
			for stored, want := range map[float32]float32{500: app.MaxTermSize, -3: app.MinTermSize, 0: app.MinTermSize, 20.5: 20.5} {
				core.SetPref(r.Core, "terminal-size", stored)
				if got := New(t, Options{Keys: m, StateDir: dir}).App.TermSize.Peek(); got != want {
					t.Errorf("stored as %v, the size is %v", stored, got)
				}
			}
		})
	}
}

// A machine in the sidebar is green while it can be used and red while it
// can't, and its tooltip says why.
func TestMachinesColour(t *testing.T) {
	r := New(t)
	r.Settle()
	is := func(host string, colour s.Color, says string) {
		t.Helper()
		if c, how := app.HostStatus(r.App.Snap.Peek(), host, time.Now()); c != colour || !strings.Contains(how, says) {
			t.Errorf("%q is %v, %q; not %v, %q", host, c, how, colour, says)
		}
	}
	is("", kit.Green, "daemon running")
	is("devbox", kit.Green, "linked")
	r.Shots("machines-up")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Links[0].Up, m.Snap.Links[0].LastError = false, "connection refused"
	})
	r.Refresh()
	is("devbox", kit.Red, "not linked")
	b := rect(t, r, "devbox: actions")
	r.MoveTo(ui.Point{X: 40, Y: b.Y + b.H/2}) // its name, in that row
	r.Advance(2 * time.Second)
	if all := strings.Join(r.Texts(), " | "); !strings.Contains(all, "devbox: not linked") || !strings.Contains(all, "connection refused") {
		t.Errorf("no tooltip says why: %q", all)
	}
	r.Shots("machines-down")
}
