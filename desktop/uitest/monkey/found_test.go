package monkey

// What the monkey found, kept.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

var long = strings.Repeat("W", 300)

func rig(t *testing.T, w, h float32, change func(m *coretest.Mesh)) *uitest.Rig {
	m := coretest.Sample()
	m.Snap.Tasks = nil // no toasts over what's looked at
	if change != nil {
		change(m)
	}
	return uitest.New(t, uitest.Options{Mesh: m, Width: w, Height: h})
}

// clean fails if anything on screen is cut off, or over something else.
func clean(t *testing.T, r *uitest.Rig, when string) {
	t.Helper()
	r.Settle()
	r.Advance(time.Second)
	for _, p := range look(r.Tester).problems() {
		t.Errorf("%s: %s", when, p)
	}
}

// The smallest window has room for each page's header.
func TestHeadersFitNarrowWindows(t *testing.T) {
	for _, width := range []float32{920, 900, 860, 800, 760} { // Linux's and Windows' may be made narrower
		r := rig(t, width, 460, func(m *coretest.Mesh) { *m = *meshes["many"](); m.Snap.Tasks = nil })
		r.Click("Activity")
		clean(t, r, "Activity")
		r.Click("Agent")
		r.Click("a-very-long-name-of-forty-characters-100")
		clean(t, r, "Activity of one")
		for _, agent := range []string{"web", "infra@devbox", "agent-10", "a-very-long-name-of-forty-characters-100"} {
			r.Go(agent)
			clean(t, r, agent)
		}
	}
}

// A page with nothing on it scrolls in a low window.
func TestEmptyPagesInALowWindow(t *testing.T) {
	for _, mesh := range []string{"none", "one"} {
		r := rig(t, 900, 460, func(m *coretest.Mesh) { *m = *meshes[mesh](); m.Snap.Tasks = nil })
		for _, page := range []string{"Messages", "Activity", "Peers", "Machines"} {
			r.Click(page)
			clean(t, r, page)
		}
	}
}

// A machine's error has any length and no space to break at.
func TestLongMachineError(t *testing.T) {
	r := rig(t, 900, 840, nil)
	r.Daemon.Fail("Machine", errors.New(long))
	r.Daemon.Fail("MacPermissions", errors.New(long))
	r.App.Show(app.View{Kind: app.Machines})
	clean(t, r, "Machines")
}

// So has a host given to an agent, and its button to remove it stays.
func TestLongChip(t *testing.T) {
	r := rig(t, 900, 840, nil)
	r.Click("Add a project")
	r.Click("Access")
	host := strings.Repeat(strings.Repeat("w", 61)+".", 4) + "com" // as long as one may be: a longer one is refused
	r.Fill("Allowed hosts", host)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	x, ok := r.Find("Remove " + host)
	if !ok || x.X+x.W > 900 {
		t.Errorf("the button to remove it is at %v", x)
	}
	clean(t, r, "Access")
}

// What changed since an agent started stays a few lines.
func TestLongChanges(t *testing.T) {
	r := rig(t, 900, 460, func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "web" {
				c.Stale, c.Changes, c.NewVM = new(true), []string{strings.Repeat(long+" ", 8)}, strings.Repeat(long+" ", 8)
			}
		}
	})
	r.Go("web")
	clean(t, r, "the agent")
}

// A list longer than its drop-down scrolls: every choice can be reached.
func TestLongSelectScrolls(t *testing.T) {
	r := rig(t, 900, 460, func(m *coretest.Mesh) { *m = *meshes["states"]() })
	r.Click("Activity")
	r.Click("Agent")
	r.Key(0, ui.KeyEnd)
	r.Advance(time.Second)
	for _, b := range look(r.Tester).boxes {
		if b.Role == ui.RoleOption && b.Focused && b.Shown.H < b.Rect.H-1 {
			t.Errorf("the last choice, %s, shows %v of %v", b.Name, b.Shown, b.Rect)
		}
	}
}

// What a mesh change puts on screen under a dialog leaves the keyboard in
// the dialog, wherever that is in it.
func TestKeyboardStaysInADialog(t *testing.T) {
	for _, press := range []string{"", "Review"} {
		r := rig(t, 1320, 840, nil)
		r.Go("web")
		r.Click("Add a project")
		if press != "" {
			r.Click(press)
		}
		for _, st := range []state.State{state.Stopped, state.Idle, state.Stopped} {
			r.Daemon.SetState("web", st, "")
			r.Refresh()
			r.Settle()
			if p := look(r.Tester).focus(); p != "" {
				t.Errorf("web %s, after %q: %s", st, press, p)
			}
		}
	}
}

// Toasts stay off the message box, whose Send they would take the press of.
func TestToastsLeaveSend(t *testing.T) {
	for _, z := range sizes {
		r := uitest.New(t, uitest.Options{Width: z[0], Height: z[1]})
		r.App.Toast(ui.Toast{Type: "error", Title: strings.Repeat("a\n", 100), Description: long, Timeout: -1})
		r.Click("Messages")
		r.Fill("New message", "hello")
		r.Settle()
		r.Advance(time.Second)
		r.Click("Send") // fails under something else
		r.Settle()
		if !slices.ContainsFunc(r.Daemon.Calls(), func(c string) bool { return strings.HasPrefix(c, "Send ") }) {
			t.Errorf("at %v nothing was sent: %v", z, r.Daemon.Calls())
		}
		clean(t, r, "Messages")
		r.Click("Agents")
		r.Settle()
		r.Has("lead → docs: accept this task?")
	}
}

// A state a newer daemon has, wider than its place.
func TestLongStateInTheHeader(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 900, Height: 460, TitleBar: uitest.WindowsBar})
	r.Go("web")
	r.Daemon.SetState("web", "of a newer version", "")
	r.Refresh()
	clean(t, r, "the agent")
}

// An agent's description has any length and no space to break at.
func TestLongDescription(t *testing.T) {
	r := rig(t, 900, 840, func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "billing" {
				c.Description, c.Path = ptr(strings.Repeat(long, 5)), ptr("/"+long)
			}
		}
	})
	r.Go("billing")
	clean(t, r, "the agent")
}

// A diff's buttons are on screen in the smallest window.
func TestDiffButtonsInANarrowWindow(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Changes")
	for _, f := range []string{"src/App.tsx, modified", "src/login/Login.tsx, added"} { // one to stage, one to unstage
		r.Click(f)
		clean(t, r, "the diff of "+f)
		r.Click("Close the diff")
	}
}

// The editor with no file open scrolls, too, under a strip of changes.
func TestEditorWithoutAFileInALowWindow(t *testing.T) {
	r := rig(t, 760, 460, func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "web" {
				c.Stale, c.Changes, c.NewVM = new(true), []string{strings.Repeat(long+" ", 8)}, long
			}
		}
	})
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	clean(t, r, "the editor")
}

// Why an agent needs you is cut short in the list of agents.
func TestLongReasonInTheSwitcher(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.Daemon.SetState("web", state.Blocked, strings.Repeat("long words that wrap ", 400))
	r.Refresh()
	r.Press(keys.Agents)
	clean(t, r, "the agents")
}

// The tooltip of what the pointer rests on doesn't come up over a palette
// opened by its keys, while the palette is being made.
func TestTooltipUnderThePalette(t *testing.T) {
	steps := []Step{{Do: "double", What: "WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW…"}, {Do: "press", What: "Add a project on devbox"}, {Do: "press", What: "Next agent that needs you"}, {Do: "key", N: 4}}
	if _, err := play(startOf(110137), t.TempDir(), steps, nil); err != nil {
		t.Error(err)
	}
}

// Three toasts that say much are taller than a low window: they scroll, and
// the newest is in sight.
func TestToastsInALowWindow(t *testing.T) {
	for _, on := range []string{"Agents", "Messages"} {
		r := rig(t, 760, 460, nil)
		r.Click(on)
		for _, x := range []string{"first", "second", "third"} {
			r.App.Toast(ui.Toast{ID: x, Type: "error", Title: x + " went wrong", Description: strings.Repeat("the reason, at length, ", 30), Timeout: -1, Action: "Do " + x})
			r.Settle()
			r.Advance(time.Second)
			clean(t, r, on)
			r.Click("Do " + x) // on screen
			r.App.Toast(ui.Toast{ID: x, Type: "error", Title: x + " went wrong", Description: strings.Repeat("the reason, at length, ", 30), Timeout: -1, Action: "Do " + x})
			r.Settle()
			r.Advance(time.Second)
		}
		clean(t, r, on)
	}
}

// Any text can be pasted into a search.
func TestLongSearchInMessages(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 900, Height: 460, TitleBar: uitest.WindowsBar})
	r.Click("Messages")
	r.Focus("Search messages")
	r.Type(strings.Repeat("no such text ", 500))
	r.Advance(time.Second)
	clean(t, r, "Messages")
}

// What broke among the buttons of an agent's header leaves the others there.
func TestBrokenToolsInANarrowHeader(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 760, Height: 460, TitleBar: uitest.MacBar, CatchBugs: true, StateDir: t.TempDir(), Features: func(_ *app.App, all []app.Feature) []app.Feature {
		for i := range all {
			if all[i].AgentTools != nil {
				all[i].AgentTools = func(string) { panic(planted) }
			}
		}
		return all
	}})
	r.Go("web")
	r.Settle()
	r.Has("Try again")
	clean(t, r, "the header")
}

// An editor's foot in a narrow window, far into a file with
// characters that hide.
func TestEditorFootInANarrowWindow(t *testing.T) {
	r := rig(t, 760, 460, func(m *coretest.Mesh) {
		m.Files["web"]["src/"+strings.Repeat("name", 30)+".md"] = strings.Repeat("some\u202e text in it\n", 20000)
	})
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "src/" + strings.Repeat("name", 30) + ".md", Line: 19999})
	r.Settle()
	m, k := selectAll()
	r.Key(m, k)
	r.Settle()
	r.Has("Ln 20001, Col 1 · 340000 selected")
	clean(t, r, "the editor")
}

// A project's folder has any length and no space to break at.
func TestLongFolderInReview(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.Click("Add a project")
	r.Fill("Folder", "/tmp/"+strings.Repeat("W", 200))
	r.Settle()
	r.Click("Review")
	r.Settle()
	r.Has("Isolation")
	clean(t, r, "what it writes")
}

// Restoring one of several files leaves the keyboard in the dialog, not in
// the file under it, which would get what's typed.
func TestRestoreLeavesTheKeyboard(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "mine\n", "README.md", "src/App.tsx")
	r := uitest.New(t, uitest.Options{StateDir: dir})
	r.Settle()
	r.Has("Restore unsaved changes?")
	r.Click("Restore")
	r.Settle()
	r.Advance(time.Second)
	r.Has("Restore unsaved changes?") // the other
	clean(t, r, "the dialog")
	if p := look(r.Tester).focus(); p != "" {
		t.Error(p)
	}
	r.Click("Restore")
	r.Settle()
	r.Advance(time.Second)
	r.Hasnt("Restore unsaved changes?")
	clean(t, r, "the editor")
	if v := look(r.Tester); !slices.ContainsFunc(v.boxes, func(b ui.TestBox) bool { return b.Focused && b.Field }) {
		t.Error("no file has the keyboard")
	}
}

// left puts copies of unsaved text where the last run would have.
func left(dir, agent, text string, paths ...string) {
	st := recovery.Open(dir)
	for _, p := range paths {
		d := st.Draft()
		d.Put(func() recovery.Copy {
			return recovery.Copy{Agent: agent, Path: p, Base: recovery.Hash(""), Text: []byte(text)}
		})
		d.Flush()
	}
}

// A copy's agent may have any name: it may be from another mesh.
func TestLongAgentInRestore(t *testing.T) {
	dir := t.TempDir()
	left(dir, long, "mine\n", "README.md")
	r := uitest.New(t, uitest.Options{StateDir: dir, Width: 760, Height: 460})
	r.Settle()
	r.Has("Restore unsaved changes?")
	clean(t, r, "the dialog")
}

// Find takes what's selected, which in a file needn't be text.
func TestFindWhatIsNoText(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "\xed\xa0\x80", "README.md")
	r := uitest.New(t, uitest.Options{StateDir: dir})
	r.Settle()
	r.Click("Restore")
	r.Settle()
	r.Advance(time.Second)
	m, k := selectAll()
	r.Key(m, k)
	r.Press(keys.Find)
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
}

// The lists of agents and commands end above a low window's edge.
func TestPalettesInALowWindow(t *testing.T) {
	for _, height := range []float32{460, 528, 540} {
		r := rig(t, 1320, height, func(m *coretest.Mesh) { *m = *meshes["many"](); m.Snap.Tasks = nil })
		for _, act := range []keys.Action{keys.Agents, keys.Palette} {
			r.Press(act)
			clean(t, r, string(act))
			r.Key(0, ui.KeyEscape)
			r.Settle()
		}
	}
}

// A daemon that can't be read says why, however long, over the messages and
// what's written to an agent.
func TestLongErrorInMessages(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 760, Height: 460, TitleBar: uitest.MacBar})
	r.Daemon.Fail("Snapshot", errors.New(strings.Repeat("a very long reason ", 60)))
	r.Refresh()
	r.Click("Messages")
	clean(t, r, "Messages")
}

// The tooltip of a text cut short is cut short too, where the window ends.
func TestLongTooltip(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.App.Toast(ui.Toast{Type: "error", Title: "It failed", Description: strings.Repeat("a very long reason ", 100), Timeout: -1})
	r.Settle()
	r.Advance(time.Second)
	if err := r.Hover(strings.Repeat("a very long reason ", 100)); err != nil {
		t.Fatal(err)
	}
	r.Advance(2 * time.Second)
	if v := look(r.Tester); len(v.layers) < 2 {
		t.Fatal("no tooltip shows")
	}
	clean(t, r, "the tooltip")
}

// Files scrolled out of the editor's list don't show over its tabs.
func TestManyFiles(t *testing.T) {
	r := rig(t, 900, 460, func(m *coretest.Mesh) {
		for i := range 300 {
			m.Files["web"][fmt.Sprintf("f%03d.txt", i)] = "x\n"
		}
	})
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	at, _ := r.Find("f003.txt")
	r.Scroll(ui.Point{X: at.X + 20, Y: at.Y}, 0, 110)
	clean(t, r, "the files")
}

// The merge's words and buttons leave room for the two texts.
func TestMergeInALowWindow(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "mine \u202e\n", "README.md")
	r := uitest.New(t, uitest.Options{StateDir: dir, Width: 900, Height: 460, Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["README.md"] = "theirs \u202e\n" })
	}})
	r.Settle()
	r.Click("Restore")
	r.Settle()
	r.Has("Save the merge")
	clean(t, r, "at 900×460")
	at, _ := r.Find("theirs: on disk now")
	if room := 460 - at.Y - at.H; room < 150 {
		t.Errorf("%.0f left for the texts", room)
	}
	r.Resize(760, 460)
	clean(t, r, "at 760×460")
}

// A machine set up says so, with its buttons, whatever its name's length.
func TestLongMachineSetUp(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Fill("SSH host", strings.ToLower(long))
	r.Click("Set it up")
	r.Settle()
	r.Has("Done")
	clean(t, r, "set up")
	r.Click("Done")
	r.Hasnt("Done")
}

// Why a machine isn't linked is as long as ssh makes it: the tooltip that says
// so stays in the window.
func TestLongReasonInTooltip(t *testing.T) {
	for _, why := range []string{strings.Repeat("long words that wrap ", 400), long, strings.Repeat("a\n", 500)} {
		r := rig(t, 900, 460, func(m *coretest.Mesh) { m.Snap.Links[0].Up, m.Snap.Links[0].LastError = false, why })
		r.App.AddProject.Set(&app.AddProject{})
		r.Settle()
		if err := r.Hover("devbox"); err != nil {
			t.Fatal(err)
		}
		r.Advance(2 * time.Second)
		if !r.HasText("devbox isn't linked: " + why[:1]) {
			t.Fatalf("no tooltip: %q", r.Texts())
		}
		clean(t, r, "the tooltip")
	}
}

// With less room still, as a banner and messages leave it, the merge scrolls:
// it isn't painted over the line below it.
func TestMergeWithLittleRoom(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "mine \u202e\n", "README.md")
	r := uitest.New(t, uitest.Options{StateDir: dir, Width: 900, Height: 460, Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["README.md"] = "theirs \u202e\n" })
	}})
	r.Settle()
	r.Click("Restore")
	r.Settle()
	for _, h := range []float32{360, 300, 260, 460} {
		r.Resize(900, h)
		clean(t, r, fmt.Sprintf("%v high", h))
	}
	r.Resize(900, 300)
	at, _ := r.Find("Keep theirs")
	r.Scroll(ui.Point{X: at.X, Y: at.Y}, 0, 500)
	r.Settle()
	r.Has("yours: what you'll save")
	r.Shots("merge-low")
}

// The editor's find bar and its go to line box are in the same place: the one
// that opens takes it from the other, with the keyboard.
func TestFindAndGoToLine(t *testing.T) {
	r := rig(t, 1320, 840, nil)
	r.App.ShowPane("web", app.Editor)
	r.Until("the files", func() bool { return r.HasText("README.md") })
	r.Click("README.md")
	r.Until("the file", func() bool { return r.HasText("Markdown") })
	r.Settle()
	r.Press(keys.Find)
	r.Settle()
	if k := keyboard(r); !strings.Contains(k, "Find") {
		t.Fatalf("the keyboard is on %s", k)
	}
	r.Click("Go to line")
	clean(t, r, "going to a line")
	if k := keyboard(r); !strings.Contains(k, "Go to line") {
		t.Errorf("going to a line, the keyboard is on %s", k)
	}
	r.Press(keys.Find)
	clean(t, r, "finding again")
	if k := keyboard(r); strings.Contains(k, "Go to line") || !strings.Contains(k, "Find") {
		t.Errorf("finding again, the keyboard is on %s", k)
	}
}

// Why a change matters stays in its dialog, however long its words are.
func TestLongReasonOfAChange(t *testing.T) {
	for _, widens := range []bool{true, false} {
		for _, size := range [][2]float32{{2560, 1440}, {900, 460}} {
			t.Run(fmt.Sprintf("%v, widens %v", size, widens), func(t *testing.T) {
				r := rig(t, size[0], size[1], func(m *coretest.Mesh) {
					m.Asks = map[string][]spec.RepoChange{"billing": {
						{Key: "egress", Name: "Host it may reach", New: "db.example.com", Widens: true, Why: "it can send anything there"},
						{Key: "model", Name: strings.Repeat("W", 300), Old: strings.Repeat("W", 300), New: strings.Repeat("M", 300), Widens: widens, Why: strings.Repeat("W", 300)},
					}}
				})
				r.App.Open("billing")
				r.Settle()
				r.Has("Start billing with what it asks for?")
				for range 6 { // all of it
					clean(t, r, "scrolled")
					at, _ := r.Find("Cancel")
					r.Scroll(ui.Point{X: size[0] / 2, Y: at.Y - 100}, 0, 200)
				}
			})
		}
	}
}

// scrolled is how far the first thing that ok takes is scrolled.
func scrolled(t *testing.T, r *uitest.Rig, ok func(ui.TestBox) bool) (ui.TestBox, float32) {
	t.Helper()
	boxes, _ := r.Boxes()
	for _, b := range boxes {
		if b.Scrolls && b.Shown.W > 0 && b.Shown.H > 0 && ok(b) {
			return b, b.ScrollX + b.ScrollY
		}
	}
	t.Fatal("nothing there scrolls")
	return ui.TestBox{}, 0
}

// The sidebar brings the agent on screen into sight once, as it's gone to:
// the list scrolls on from there, to the agents under it.
func TestSidebarScrollsAwayFromTheAgentOnScreen(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: meshes["many"](), Width: 1320, Height: 840})
	r.Go("agent-3")
	r.Settle()
	list := func(b ui.TestBox) bool { return b.MaxY > 600 && b.Shown.X < 200 }
	b, _ := scrolled(t, r, list)
	for range 3 {
		r.Scroll(b.Shown.Center(), 0, 400)
	}
	r.Settle()
	r.Advance(time.Second)
	if _, at := scrolled(t, r, list); at < 1000 {
		t.Errorf("the list is at %v after 1200 down: it went back to the agent on screen", at)
	}
	// One gone to out of sight is still brought in.
	r.Go("agent-3")
	r.Go("agent-58")
	r.Settle()
	r.Advance(time.Second)
	row, ok := r.Find("agent-58")
	if b, _ := scrolled(t, r, list); !ok || row.Y < b.Shown.Y-1 || row.Y+row.H > b.Shown.Y+b.Shown.H+1 {
		t.Errorf("agent-58, gone to, is at %v, out of the list's %v", row, b.Shown)
	}
}

// And the tabs bring the one that's shown into sight once.
func TestTabsScrollAwayFromTheOneShown(t *testing.T) {
	r := rig(t, 760, 460, nil)
	r.Go("api")
	for range 7 {
		r.Press(keys.NewShell)
		r.Settle()
	}
	tabs := func(b ui.TestBox) bool { return b.MaxX > 0 && b.Name == "Windows" }
	b, was := scrolled(t, r, tabs)
	if was == 0 {
		t.Fatalf("the newest tab, shown, isn't scrolled to: %v of %v", was, b.MaxX)
	}
	for range 3 {
		r.Scroll(b.Shown.Center(), -400, 0)
	}
	r.Settle()
	r.Advance(time.Second)
	if _, at := scrolled(t, r, tabs); at != 0 {
		t.Errorf("the tabs are at %v after scrolling to their start: they went back to the one shown", at)
	}
}

// MyGo's helpers that draw on several cores are the program's: started the
// first time a frame needs them, by whichever app draws it, and kept. They
// aren't left by an app that closed.
func TestDrawingHelpersArentTheApps(t *testing.T) {
	s := Start{Seed: 1, Mesh: "sample", Mac: true, Width: 2560, Height: 1440}
	_, err := play(s, t.TempDir(), nil, func(w *world, i int) (Step, bool) {
		if i > 0 {
			return Step{}, false
		}
		w.Image() // a large picture is drawn by all of them
		return Step{Do: "calm"}, true
	})
	if err != nil {
		t.Error(err)
	}
}

// The editor's side has room for its header at its narrowest, however many
// changes the folder has and however long its name is: the folder's name is
// cut first, then "Changes", and never an icon, the count or a button.
func TestEditorSideFitsItsNarrowest(t *testing.T) {
	const long = "a-folder-with-a-long-name-of-its-own"
	for _, n := range []int{3, 29, 1234} {
		m := coretest.Sample()
		m.Snap.Tasks = nil // no toasts over what's looked at
		st := m.Git["web"]
		st.Files = nil
		for i := range n {
			st.Files = append(st.Files, vcs.File{Path: fmt.Sprintf("src/f%04d.go", i), Index: " ", Work: "M"})
		}
		m.Git["web"] = st
		folder := "web"
		if n == 29 {
			folder = long
			for i := range m.Snap.Cards {
				if m.Snap.Cards[i].Address == "web" {
					m.Snap.Cards[i].Path = ptr("/Users/me/code/" + long)
				}
			}
		}
		r := uitest.New(t, uitest.Options{Mesh: m})
		r.App.ShowPane("web", app.Editor)
		r.Until("the files", func() bool { return r.HasText("README.md") })
		r.Until("the count", func() bool { return r.HasExactText(fmt.Sprint(n)) })
		box := func(name, text string) ui.TestBox {
			t.Helper()
			boxes, _ := r.Tester.Boxes()
			for _, b := range boxes {
				if b.Name == name && b.Text == text && b.Rect.Y > 40 && b.Rect.Y < 80 { // in the side's header, under the window's
					return b
				}
			}
			t.Fatalf("%d changes: no %q %q", n, name, text)
			return ui.TestBox{}
		}
		// As wide as it starts, a long name is cut and "Changes" isn't.
		if b := box("", "Changes"); b.Ellipsis || b.Cut {
			t.Errorf("%d changes: \"Changes\" is cut in a side as wide as it starts, %.1f wide", n, b.Rect.W)
		}
		if b := box("", folder); b.Ellipsis != (folder == long) {
			t.Errorf("%d changes: the name %q is cut: %v", n, folder, b.Ellipsis)
		}
		was := box("List the folders again", "").Rect
		edge := ui.Point{X: was.X + was.W + 4 + 4, Y: was.Y + 200} // past the header's padding, in the handle
		r.Tester.Drag(edge, ui.Point{X: edge.X - 300, Y: edge.Y})
		r.Settle()
		if now := box("List the folders again", "").Rect; was.X-now.X < 40 {
			t.Fatalf("%d changes: the side wasn't dragged to its narrowest: its button was at %v and is at %v", n, was, now)
		}
		clean(t, r, fmt.Sprintf("%d changes", n))
		// Each tab keeps its icon, and the count, in it; the buttons are whole.
		files, changes, count := box(folder, ""), box("Changes", ""), box("", fmt.Sprint(n))
		if files.Rect.W < 12+14 || files.Rect.X+files.Rect.W > changes.Rect.X+0.5 {
			t.Errorf("%d changes: the folder's tab is %v, under the one for changes at %v", n, files.Rect, changes.Rect)
		}
		if count.Ellipsis || count.Cut || count.Rect.X+count.Rect.W > changes.Rect.X+changes.Rect.W+0.5 {
			t.Errorf("%d changes: the count is cut, or out of its tab: %v in %v", n, count.Rect, changes.Rect)
		}
		for _, label := range []string{"Go to a file by its name", "List the folders again"} {
			if b := box(label, ""); b.Shown.W < b.Rect.W-0.5 || b.Rect.W < 24 {
				t.Errorf("%d changes: %q is %.1f wide and shows %.1f", n, label, b.Rect.W, b.Shown.W)
			}
		}
	}
}

// A diff that couldn't be read says why in a few lines, the whole in a
// tooltip: a reason of a thousand letters ran out of the pane, over what
// was under it.
func TestDiffErrorFitsThePane(t *testing.T) {
	r := rig(t, 900, 560, nil)
	r.App.ShowPane("web", app.Editor)
	r.Until("the files", func() bool { return r.HasText("README.md") })
	r.Click("Changes")
	r.Settle()
	r.Click("src/App.tsx, modified")
	r.Until("the diff", func() bool { return r.HasText("unstaged change") && !r.HasText("comparing…") })
	clean(t, r, "a diff")
	why := strings.Repeat("a very long reason ", 60)
	r.Daemon.Fail("GitDiff", errors.New(why))
	r.Sys.FolderChanged()
	r.Until("the error", func() bool { return r.HasText("a very long reason") })
	clean(t, r, "a diff that couldn't be read")
	boxes, _ := r.Tester.Boxes()
	for _, b := range boxes {
		if strings.HasPrefix(b.Text, "a very long reason") && b.Layer == 0 {
			if !b.Ellipsis || b.Tip == "" || b.Rect.H > 160 {
				t.Errorf("the reason is %.0f high, cut %v, with the tooltip %.40q", b.Rect.H, b.Ellipsis, b.Tip)
			}
		}
	}
}

// The header's editor and canvas buttons go, whole, where it has no room for
// them. One the keyboard was on kept it, out of sight, and Enter opened a
// pane from nowhere: the menu beside them, which has what they do, takes it.
func TestPaneButtonOutOfRoomHandsTheKeyboardOn(t *testing.T) {
	r := rig(t, 900, 460, nil)
	r.Go("api")
	r.Settle()
	on := func() (name string, shown bool) {
		boxes, _ := r.Tester.Boxes()
		for _, b := range boxes {
			if b.Focused {
				return b.Name, !b.Shown.Empty()
			}
		}
		return "", false
	}
	var at ui.Point
	boxes, _ := r.Tester.Boxes()
	for _, b := range boxes {
		if strings.HasPrefix(b.Name, "Open the editor") && !b.Shown.Empty() {
			at = ui.Point{X: b.Rect.X + b.Rect.W/2, Y: b.Rect.Y + b.Rect.H/2}
		}
	}
	if at == (ui.Point{}) {
		t.Fatal("no editor button in the header")
	}
	r.PressButton(at, 0, 1) // pressed, and let go elsewhere
	r.MoveTo(ui.Point{X: 5, Y: 5})
	r.ReleaseButton(ui.Point{X: 5, Y: 5}, 0)
	r.Settle()
	if name, shown := on(); !strings.HasPrefix(name, "Open the editor") || !shown {
		t.Fatalf("the keyboard is on %q, in sight %v", name, shown)
	}
	for w := float32(880); w >= 620; w -= 20 {
		r.Resize(w, 460)
		r.Settle()
		name, shown := on()
		if !shown {
			t.Fatalf("%v wide, the keyboard is on %q, out of sight", w, name)
		}
		if name == "Agent actions" {
			if r.App.PeekTabs("api").Pane != "" {
				t.Error("a pane opened")
			}
			return
		}
	}
	t.Error("the editor button never lost its room")
}

// longNames gives two of the sample's agents names as long as one may be,
// and a task between them that waits to be accepted.
func longNames(m *coretest.Mesh) {
	wide, lines := strings.Repeat("w", 40), "line-one-line-two-line-three-four"
	m.Snap.Cards = slices.Clone(m.Snap.Cards)
	for i := range m.Snap.Cards {
		switch c := &m.Snap.Cards[i]; c.Address {
		case "web":
			c.Address, c.Name = wide, wide
		case "api":
			c.Address, c.Name = lines, lines
		}
	}
	m.Snap.Tasks = []wire.Task{{TaskID: "t-900", Status: "submitted", Held: "accept", From: wide, To: wide, Message: "a task with words enough to fill what room there is in a row", Created: time.Now().UTC().Format(time.RFC3339)}}
}

// A row of the switcher kept its title whole whatever its length, and what
// came after it (what the agent waits for, the question of a task) went out
// of the row. The title is cut, after the detail gave way.
func TestSwitcherRowsFitLongNames(t *testing.T) {
	for _, width := range []float32{1280, 900, 760} {
		r := rig(t, width, 500, longNames)
		r.Settle()
		r.App.Switcher.Set(true)
		r.Settle()
		r.Has("accept?")
		clean(t, r, fmt.Sprintf("the switcher, %v wide", width))
	}
}

// Stop agentyard lists the agents it stops: a name wider than the dialog ran
// out of it.
func TestStopDialogFitsLongNames(t *testing.T) {
	r := rig(t, 900, 600, longNames)
	r.Settle()
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Has("Stopping:")
	clean(t, r, "Stop agentyard?")
}

// A message that wasn't sent says why under its field, where nothing
// scrolls: a long reason pushed itself and the Send button out of a short
// window. It has three lines, and all of it in its tooltip and its copy.
func TestUnsentMessageFitsAShortWindow(t *testing.T) {
	r := rig(t, 900, 460, nil)
	r.Click("Messages")
	r.Settle()
	r.Daemon.Fail("Send", errors.New(strings.Repeat("a very long reason ", 60)))
	r.Fill("New message", "hello")
	r.Settle()
	r.Click("Send")
	r.Settle()
	if !slices.ContainsFunc(r.Texts(), func(x string) bool { return strings.HasPrefix(x, "It wasn't sent") }) {
		t.Fatal("it doesn't say that it wasn't sent")
	}
	clean(t, r, "a message that wasn't sent")
}

// Home's row of an agent that needs you kept its name whole, and one of 40
// letters ran out of the row in a narrow window.
func TestHomeNeedsYouFitsLongNames(t *testing.T) {
	for _, width := range []float32{1280, 900, 760} {
		r := rig(t, width, 500, func(m *coretest.Mesh) {
			longNames(m)
			for i := range m.Snap.Cards {
				if c := &m.Snap.Cards[i]; len(c.Name) == 40 {
					c.State = state.Blocked
				}
			}
		})
		r.Settle()
		r.Has("Needs you")
		clean(t, r, fmt.Sprintf("Home, %v wide", width))
	}
}
