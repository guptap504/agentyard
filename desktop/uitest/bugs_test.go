package uitest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// buggy is a feature that breaks where the test says: in the canvas's place
// it has a pane, in the peers' a screen, and one of everything else.
type buggy struct {
	r    *Rig
	dir  string
	at   *ui.Signal[string]
	runs map[string]int
	open *ui.Signal[bool]
	text *ui.Signal[string]
}

// is panics when the test wants it there. In a binding it follows that.
func (b *buggy) is(where string) {
	if b.at.Get() == where {
		b.runs[where]++
		panic("broken at " + where)
	}
}

func (b *buggy) peek(where string) { ui.Untrack(func() struct{} { b.is(where); return struct{}{} }) }

// part draws a part with one of each kind of code in it.
func (b *buggy) part(name string) {
	b.peek(name + ": making")
	ui.Text(func() string { b.is(name + ": binding"); return name + " is fine" })
	ui.Row().Style(s.Size(20, 4)).Draw(func(p *ui.Painter, r ui.Rect) { b.peek(name + ": draw") })
	ui.Row().Style(s.Dynamic(func() s.Attr {
		return s.PaddingLeft(map[bool]float32{true: 1}[b.at.Get() == name+": measure"])
	})).Measure(func(w, h float32) (float32, float32) { b.peek(name + ": measure"); return 10, 4 })
	ui.Show(func() bool { return b.at.Get() == name+": later" }, func() { b.peek(name + ": later") })
	ui.AfterFrame(func() { b.peek(name + ": after frame") })
}

func (b *buggy) feature(a *app.App) app.Feature {
	of := func(name string) func(string) { return func(string) { b.part(name) } }
	return app.Feature{
		Name:    "peers",
		Screens: map[app.Kind]app.Screen{app.Peers: {Title: "Peers", Header: func() { b.part("header") }, Body: func() { b.part("screen") }}},
		Panes: map[app.Pane]app.PaneOf{app.Canvas: {Title: "Canvas", View: func(string) {
			b.part("pane")
			kit.TextField(b.text, "Pane field", "")
		}}},
		AgentPage: nil, AgentStrip: of("strip"), AgentTools: of("tools"), AgentOver: of("over"),
		AgentMenu: func(string) []kit.MenuItem {
			b.peek("menu")
			return []kit.MenuItem{{Text: "Buggy item", Run: func() { b.peek("menu item") }}}
		},
		SidebarFoot: func() { b.part("foot") },
		Overlay: func() {
			b.peek("overlay: making")
			kit.Dialog{Title: "Buggy dialog", Body: func() {
				b.part("dialog")
				kit.TextField(b.text, "Dialog field", "")
			}}.Show(a.StopAgentyard)
		},
		Settings: func() { b.part("settings") },
		Commands: func() []app.Command {
			b.peek("commands")
			return []app.Command{{ID: "buggy", Group: "agentyard", Title: "Buggy command", Run: func() { b.peek("command") }}}
		},
		Keys: map[keys.Action]func() bool{keys.Find: func() bool { b.peek("shortcut"); return true }},
	}
}

func newBuggy(t *testing.T) (*Rig, *buggy) {
	b := &buggy{dir: t.TempDir(), at: ui.NewSignal(""), runs: map[string]int{}, open: ui.NewSignal(false), text: ui.NewSignal("")}
	b.r = New(t, Options{CatchBugs: true, StateDir: b.dir, Features: func(a *app.App, all []app.Feature) []app.Feature {
		all = slices.DeleteFunc(all, func(f app.Feature) bool { return f.Name == "peers" || f.Name == "canvas" || f.Name == "system" })
		x := b.feature(a)
		dialogs := app.Feature{Name: "system", Overlay: x.Overlay}
		x.Overlay = nil
		return append([]app.Feature{x, dialogs}, all...)
	}})
	return b.r, b
}

// redraw lays everything out and paints it again.
func (r *Rig) redraw() {
	r.Resize(1300, 830)
	r.Frame()
	r.Resize(1320, 840)
	r.Frame()
}

func (r *Rig) toasts() (n int) {
	for _, x := range r.AccessAll() {
		if x.Name == "Dismiss" {
			n++
		}
	}
	return n
}

func (r *Rig) dismiss() {
	for r.toasts() > 0 {
		r.Click("Dismiss")
		r.Advance(time.Second)
	}
}

func (b *buggy) breaks(where string) {
	b.at.Set(where)
	b.r.redraw()
	for range 6 {
		b.r.Frame()
	}
	b.r.Settle()
}

func (b *buggy) log(t *testing.T) string {
	b.r.T.Helper()
	x, _ := os.ReadFile(filepath.Join(b.dir, "bugs.log"))
	return string(x)
}

// Every place a feature draws in breaks alone, however it breaks, and Try
// again has it back.
func TestPartsBreakAlone(t *testing.T) {
	places := map[string]struct {
		show func(*Rig)
		say  string
	}{
		"pane":   {func(r *Rig) { r.Go("api"); r.App.ShowPane("api", app.Canvas) }, "The canvas hit a bug and stopped."},
		"screen": {func(r *Rig) { r.App.Show(app.View{Kind: app.Peers}) }, "The peers view hit a bug and stopped."},
		"header": {func(r *Rig) { r.App.Show(app.View{Kind: app.Peers}) }, "The peers view hit a bug"},
		"strip":  {func(r *Rig) { r.Go("api") }, "The peers view hit a bug"},
		"tools":  {func(r *Rig) { r.Go("api") }, "The peers view hit a bug"},
		"over":   {func(r *Rig) { r.Go("api") }, "The peers view hit a bug"},
		"foot":   {func(*Rig) {}, "The peers view hit a bug"},
		"settings": {func(r *Rig) {
			r.App.Settings.Set(true)
			r.Settle()
			r.Scroll(ui.Point{X: 660, Y: 420}, 0, 5000) // the features' own are the last
		}, "This section hit a bug and stopped."},
	}
	for name, p := range places {
		for _, how := range []string{"binding", "draw", "measure", "later", "after frame", "making"} {
			t.Run(name+" "+how, func(t *testing.T) {
				r, b := newBuggy(t)
				where := name + ": " + how
				if where == "foot: making" {
					t.Skip("it's made with the window")
				}
				if how == "making" {
					b.at.Set(where)
				}
				p.show(r)
				r.Settle()
				before := r.toasts()
				if how != "making" {
					r.Has(name + " is fine")
					b.breaks(where)
				}
				r.Has(p.say, "This computer")
				r.Hasnt(name + " is fine")
				if n := b.runs[where]; n > 3 {
					t.Errorf("it ran %d times", n)
				}
				if name == "pane" && how != "after frame" { // whose first two said so
					if x := r.toasts(); x != before {
						t.Errorf("%d toasts, %d before", x, before)
					}
				}
				if s := b.log(t); strings.Count(s, "\npanic(") != 1 || !strings.Contains(s, "broken at "+where) {
					t.Errorf("log:\n%s", s)
				}
				if how == "draw" {
					r.Shots("bug-" + name)
				}
				r.App.Settings.Set(false)
				r.App.Palette.Set(true) // the rest works
				r.Settle()
				r.Has("Buggy command")
				r.App.Palette.Set(false)
				p.show(r)
				r.Settle()
				r.Click("Copy details")
				if s := r.Clipboard(); !strings.Contains(s, "broken at "+where) || !strings.Contains(s, "agentyard 1.0.0") {
					t.Errorf("copied %q", s)
				}
				b.at.Set("")
				r.Frame()
				if how == "binding" || how == "later" { // what it follows changed
					r.Hasnt("Try again")
				} else {
					r.Click("Try again")
				}
				r.Has(name + " is fine")
				r.Hasnt(p.say)
			})
		}
	}
}

// A pane that broke gives up the keyboard, and the app's keys work.
func TestBrokenPaneKeyboard(t *testing.T) {
	r, b := newBuggy(t)
	r.Go("api")
	r.App.ShowPane("api", app.Canvas)
	r.Settle()
	r.Fill("Pane field", "typed")
	b.breaks("pane: draw")
	r.Type("lost")
	if b.text.Peek() != "typed" {
		t.Errorf("it still takes keys: %q", b.text.Peek())
	}
	r.Press(keys.Palette)
	r.Has("Buggy command")
	r.Press(keys.Palette)
	r.Shots("bug-pane")
}

// A dialog that breaks closes, the window under it works, and its toast opens
// it again.
func TestBrokenDialog(t *testing.T) {
	for _, how := range []string{"dialog: binding", "dialog: draw", "dialog: measure", "dialog: later", "dialog: making", "overlay: making"} {
		t.Run(how, func(t *testing.T) {
			r, b := newBuggy(t)
			r.Go("api")
			if how == "dialog: making" {
				b.at.Set(how)
			}
			r.App.StopAgentyard.Set(true)
			r.Settle()
			if how == "overlay: making" {
				b.at.Set("dialog: draw")
				b.r.redraw()
				r.Frame()
				b.at.Set(how) // made again, it breaks at once: not for ever
			} else if how != "dialog: making" {
				r.Fill("Dialog field", "x")
				b.breaks(how)
			}
			r.Settle()
			r.Advance(time.Second)
			r.Hasnt("Buggy dialog", "dialog is fine")
			r.Has("A dialog hit a bug and closed")
			if r.App.StopAgentyard.Peek() {
				t.Error("it's still asked for")
			}
			if n := b.runs[how]; n > 3 {
				t.Errorf("it broke %d times", n)
			}
			r.Shots("bug-dialog-" + strings.ReplaceAll(how, ": ", "-"))
			// Nothing holds the window: a click and a key reach it.
			r.Press(keys.Palette)
			r.Has("Buggy command")
			r.Press(keys.Palette)
			r.Press(keys.ViewMessages)
			if r.App.View.Peek().Kind != app.Messages {
				t.Error("the click went nowhere")
			}
			b.at.Set("")
			r.Click("Try again")
			r.Has("dialog is fine")
			r.Fill("Dialog field", "y")
			if b.text.Peek() != "y" {
				t.Errorf("the field has %q", b.text.Peek())
			}
		})
	}
}

// Dialogs that broke too often are off; what asks for one still gets an
// answer, and one that's mended opens, alone.
func TestDialogsOff(t *testing.T) {
	r, b := newBuggy(t)
	b.at.Set("dialog: making")
	for range 4 { // off, now
		r.App.StopAgentyard.Set(true)
		r.Settle()
	}
	n := b.runs["dialog: making"]
	r.dismiss()
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Has("A dialog hit a bug and closed")
	if r.App.StopAgentyard.Peek() {
		t.Error("it's still asked for, with nothing to show for it")
	}
	if got := b.runs["dialog: making"] - n; got != 1 {
		t.Errorf("it was tried %d times", got)
	}
	b.at.Set("")
	r.App.StopAgentyard.Set(true)
	r.Settle()
	r.Has("dialog is fine")
}

// What the app calls ends where it panics, with a toast.
func TestBrokenCalls(t *testing.T) {
	r, b := newBuggy(t)
	r.Go("api")
	says := func(where, title string) {
		t.Helper()
		r.Has(title)
		if !strings.Contains(b.log(t), "broken at "+where) {
			t.Errorf("%s isn't in the log", where)
		}
		b.at.Set("")
		r.dismiss()
	}
	b.at.Set("shortcut")
	r.Press(keys.Find)
	says("shortcut", " hit a bug")

	b.at.Set("command")
	r.Press(keys.Palette)
	r.Type("buggy")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	says("command", " hit a bug")

	b.at.Set("commands")
	r.Press(keys.Palette)
	r.Has("Keyboard shortcuts")
	r.Hasnt("Buggy command")
	r.Press(keys.Palette)
	says("commands", " hit a bug")

	b.at.Set("menu item")
	r.Choose("api", "Buggy item")
	says("menu item", " hit a bug")

	b.at.Set("menu")
	if err := r.RightClick("api"); err != nil {
		t.Fatal(err)
	}
	if err := r.ChooseMenuItem("Buggy item"); err == nil {
		t.Error("the item is there")
	}
	r.Settle()
	says("menu", " hit a bug")
	r.Key(0, ui.KeyEscape)

	// Posted, after a while, and the work of a call.
	n := 0
	r.App.Post(func() { panic("posted") })
	r.App.Post(func() { n++ })
	r.Settle()
	if n != 1 || !strings.Contains(b.log(t), "posted") {
		t.Error("the one posted next didn't run")
	}
	r.dismiss()
	toasts := r.toasts()
	r.App.Act("Doing it", func() error { panic(errors.New("in the work")) })
	r.Settle()
	r.Has("Doing it failed", "agentyard hit a bug: in the work")
	if x := r.toasts(); x != toasts+1 {
		t.Errorf("%d toasts", x)
	}
	call := r.App.NewCall()
	call.Run(func() error { panic("a form's") }, nil)
	r.Settle()
	if call.Busy.Peek() || !strings.Contains(call.Err.Peek(), "a form's") {
		t.Errorf("busy %v, %q", call.Busy.Peek(), call.Err.Peek())
	}
}

// Core's own work goes on after a panic in the daemon's client.
func TestBrokenCore(t *testing.T) {
	r, _ := newBuggy(t)
	r.Daemon.Fail("Snapshot", coretest.Panic("reading"))
	r.Core.Wake()
	r.Until("a toast", func() bool { return r.HasText("hit a bug") })
	r.Has("The app's work in the background hit a bug")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Tasks = nil })
	r.Core.Wake()
	end := time.Now().Add(5 * time.Second)
	for len(r.App.Snap.Peek().Tasks) > 0 {
		if time.Now().After(end) {
			t.Fatal("the mesh isn't read any more")
		}
		time.Sleep(10 * time.Millisecond)
		r.App.Drain()
	}
	r.Settle()
}

// As the app starts, before its window drew, a panic ends it.
func TestBrokenStart(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("it went on")
		}
	}()
	a := app.New(app.Options{Core: New(t).Core})
	ui.NewTester(func() { a.Whole(func() { panic("start") }) }, 100, 100)
}
