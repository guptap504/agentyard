// Package uitest runs the whole app without a window: MyGo's headless
// tester, a fake daemon with a lifelike mesh (core/coretest) and a fake
// system (native/nativetest). Nothing real opens: no dialog, notification,
// browser, terminal or shortcut.
//
//	r := uitest.New(t)
//	r.Go("api")                       // as a click in the sidebar
//	r.Click("Restart")
//	r.Daemon.Called("Restart api")
//	r.Press(keys.Palette)             // the app's shortcut on this platform
//	r.Shots("restart")                // light and dark, with AGENTYARD_SHOTS
package uitest

import (
	"cmp"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/features"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shell"
)

// Rig is an app under test.
type Rig struct {
	*ui.Tester
	T      testing.TB
	App    *app.App
	Core   *core.Core
	Shell  *shell.Shell
	Daemon *coretest.Fake
	Sys    *nativetest.Fake
	Terms  []*Term // every terminal made
	Webs   []*Web  // every web page made
	Engine *Engine // the browser's, with every page it made
	Fronts int     // how often the window was brought to the front
	Quits  int
}

// Options change what New makes.
type Options struct {
	// Core, unless nil, is used in place of one on a fake mesh: a real one
	// (core.NewHost), for a test against a real daemon. Nothing of Daemon
	// and Sys applies then.
	Core          *core.Core
	Mesh          *coretest.Mesh // coretest.Sample's by default
	Width, Height float32        // 1320×840 by default, as the window
	Keys          keys.Map       // this platform's by default
	TitleBar      ui.TitleBar    // macOS's by default
	Empty         bool           // don't wait for the first snapshot
	StateDir      string         // where preferences are kept; none by default
	Version       string         // the app's, 1.0.0 by default
	CLIPath       string         // the agentyard command: "agentyard", which isn't there, by default
	NoWebView     bool           // the computer has none
	NoBrowser     error          // why the browser has no engine: app.ErrNoEngine, app.ErrNoBrowser
	// Terminal makes the terminals, unless nil, in place of the fake ones
	// (which Terms and Showing are).
	Terminal func(app.TerminalOptions) app.Terminal
	// Features changes the app's.
	Features func(a *app.App, all []app.Feature) []app.Feature
	// CatchBugs has the app go on after a panic, as it does for its user
	// (with bugs.log in StateDir); without it a panic fails the test.
	CatchBugs bool
	// Before changes the fakes before the app starts.
	Before func(*Rig)
}

// MacBar and WindowsBar are the room the window's buttons take.
var (
	MacBar     = ui.TitleBar{Height: 44, Left: 78, Bottom: 44}
	WindowsBar = ui.TitleBar{Height: 44, Right: 138, Bottom: 44}
)

// New is a running app with its first snapshot on screen.
func New(t testing.TB, opts ...Options) *Rig {
	t.Helper()
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.Mesh == nil {
		o.Mesh = coretest.Sample()
	}
	if o.Width == 0 {
		o.Width, o.Height = 1320, 840
	}
	if o.TitleBar == (ui.TitleBar{}) {
		o.TitleBar = MacBar
	}
	if o.Version == "" {
		o.Version = "1.0.0"
	}
	kit.RegisterFonts()
	r := &Rig{T: t, Daemon: coretest.Of(o.Mesh), Sys: &nativetest.Fake{}, Engine: &Engine{Missing: o.NoBrowser}}
	if o.Before != nil {
		o.Before(r)
	}
	// Core quits from a goroutine of its own.
	quit := func() { r.App.Post(func() { r.Quits++ }) }
	if r.Core = o.Core; r.Core == nil {
		r.Core = core.New(core.Options{Backend: r.Daemon, Sessions: r.Daemon, System: r.Sys, CLIPath: cmp.Or(o.CLIPath, "agentyard"), CLIBuild: "app", Version: o.Version, StateDir: o.StateDir, Quit: quit})
	}
	broken := func(part string, p *ui.PanicError) { t.Errorf("%s broke: %v\n%s", part, p, p.Stack) }
	if o.CatchBugs {
		broken = nil
	}
	r.App = app.New(app.Options{Core: r.Core, Keys: o.Keys, Quit: quit, OnBroken: broken, Bugs: bugs.Open(o.StateDir, o.Version), Recovery: recovery.Open(o.StateDir), ToFront: func() { r.Fronts++ }, Engine: r.Engine,
		Terminal: func(to app.TerminalOptions) app.Terminal {
			if o.Terminal != nil {
				return o.Terminal(to)
			}
			x := &Term{Options: to, Theme: ui.NewSignal(kit.Terminal(to.Dark)), Size: to.Size, Text: "$ "}
			r.Terms = append(r.Terms, x)
			return x
		},
		Web: func(wo app.WebOptions) (app.Web, error) {
			if o.NoWebView {
				return nil, app.ErrNoWebView
			}
			x := &Web{Options: wo}
			r.Webs = append(r.Webs, x)
			return x, nil
		}})
	r.Engine.post = r.App.Post
	r.App.Features = features.All(r.App)
	if o.Features != nil {
		r.App.Features = o.Features(r.App, r.App.Features)
	}
	r.Shell = shell.New(r.App)
	r.Core.SetFront(true)
	r.App.Start()
	r.Core.Run()
	r.Tester = ui.NewTester(r.Shell.View, o.Width, o.Height)
	r.SetTitleBar(o.TitleBar)
	t.Cleanup(func() {
		// What MyGo only logs: a signal read where nothing follows it, or
		// written while a view is made.
		for _, x := range slices.Concat(r.Untracked(), r.OwnedWrites(), r.StoreWrites()) {
			t.Error(x)
		}
		r.Core.Close()
		r.App.Close()
		r.Shell.Close()
		r.Tester.Close()
	})
	if o.CatchBugs {
		r.App.CatchBugs()
	}
	if !o.Empty {
		r.Until("the first snapshot", r.App.Loaded.Peek)
	}
	return r
}

// Settle runs what's under way until nothing is, and draws. Calls held with
// Daemon.Hold don't end: use Frame or Until with those.
func (r *Rig) Settle() {
	r.T.Helper()
	quiet := 0
	for end := time.Now().Add(5 * time.Second); quiet < 3; {
		if time.Now().After(end) {
			r.T.Fatalf("still %d calls under way after 5 s", r.App.Pending())
		}
		if r.App.Pending() == 0 {
			quiet++
		} else {
			quiet = 0
			time.Sleep(time.Millisecond)
		}
		r.App.Drain()
		r.Frame()
	}
}

// Until draws until ok.
func (r *Rig) Until(what string, ok func() bool) {
	r.T.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			r.T.Fatalf("waited 5 s for %s; on screen: %s", what, strings.Join(r.Texts(), " | "))
		}
		r.App.Drain()
		r.Frame()
	}
	r.Settle()
}

// Refresh has the app read the mesh again, as after Daemon.Update.
func (r *Rig) Refresh() {
	r.T.Helper()
	got := false
	off := core.On(r.Core, func(core.SnapshotChanged) { r.App.Post(func() { got = true }) })
	defer off()
	r.Core.Wake()
	r.Until("a new snapshot", func() bool { return got })
}

// Click clicks what has the text or label, and settles.
func (r *Rig) Click(label string) {
	r.T.Helper()
	if err := r.Tester.Click(label); err != nil {
		r.T.Fatalf("%v; on screen: %s", err, strings.Join(r.Texts(), " | "))
	}
	r.Settle()
}

// ScrollTo scrolls the page until what has the label is well inside it: not
// under a toast, and not below the window where rows are higher.
func (r *Rig) ScrollTo(label string) {
	r.T.Helper()
	for range 40 {
		r.Settle()
		for _, x := range r.AccessAll() {
			if x.Name != label || x.Role == ui.RoleText {
				continue
			}
			y := x.Bounds.Y + x.Bounds.H/2
			if y >= 120 && y <= 500 {
				return
			}
			r.Scroll(ui.Point{X: x.Bounds.X + 5, Y: 400}, 0, min(300, max(-300, y-300)))
			break
		}
	}
}

// Fill clicks a text field by its label and replaces what's in it. A field
// may share its label with the row it's in.
func (r *Rig) Fill(label, text string) {
	r.T.Helper()
	in, ok := r.AccessByRole(ui.RoleTextField, label)
	if !ok {
		in, ok = r.AccessByRole(ui.RoleComboBox, label)
	}
	if !ok {
		r.T.Fatalf("no text field %q; on screen: %s", label, strings.Join(r.Texts(), " | "))
	}
	r.ClickAt(ui.Point{X: in.Bounds.X + in.Bounds.W/2, Y: in.Bounds.Y + in.Bounds.H/2})
	r.Key(0, ui.KeyEnd)
	for range in.Value {
		r.Key(0, ui.KeyBackspace)
	}
	r.Type(text)
	r.Settle()
}

// Off says that a button is there and can't be clicked.
func (r *Rig) Off(label string) bool {
	b, ok := r.AccessByRole(ui.RoleButton, label)
	return ok && b.Disabled
}

// Choose right-clicks what has the label and picks a menu item.
func (r *Rig) Choose(label string, item ...string) {
	r.T.Helper()
	if err := r.RightClick(label); err != nil {
		r.T.Fatal(err)
	}
	if err := r.ChooseMenuItem(item...); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

// Row is an agent's row in the sidebar, by its address: the button with its
// name under its machine's heading. Two machines may each have an agent of
// one name, and Click and Choose by the name find only the first.
func (r *Rig) Row(address string) ui.AccessInfo {
	r.T.Helper()
	name, host, _ := strings.Cut(address, "@")
	if host == "" {
		host = "This computer"
	}
	all := r.AccessAll()
	for _, g := range all {
		if g.Role != ui.RoleGroup || g.Name != host {
			continue
		}
		for _, b := range all {
			mid := b.Bounds.Center()
			if b.Role == ui.RoleButton && b.Name == name && b.Bounds.W > 0 && mid.Y >= g.Bounds.Y && mid.Y <= g.Bounds.Y+g.Bounds.H && mid.X >= g.Bounds.X && mid.X <= g.Bounds.X+g.Bounds.W {
				return b
			}
		}
	}
	r.T.Fatalf("no row of %s in the sidebar: %s", address, strings.Join(r.Texts(), " | "))
	return ui.AccessInfo{}
}

// ClickAgent clicks an agent's row in the sidebar (Row), and settles.
func (r *Rig) ClickAgent(address string) {
	r.T.Helper()
	r.ClickAt(r.Row(address).Bounds.Center())
	r.Settle()
}

// ChooseAgent picks an item of the menu of an agent's row in the sidebar.
func (r *Rig) ChooseAgent(address string, item ...string) {
	r.T.Helper()
	r.RightClickAt(r.Row(address).Bounds.Center())
	if err := r.ChooseMenuItem(item...); err != nil {
		r.T.Fatalf("%v; the menu: %q", err, r.Menu())
	}
	r.Settle()
}

// Press presses an action's shortcut.
func (r *Rig) Press(act keys.Action) {
	r.T.Helper()
	mods, key := r.App.Keys.Of(act)
	if key == ui.KeyUnknown {
		r.T.Fatalf("%s has no shortcut", act)
	}
	r.Key(mods, key)
	r.Settle()
}

// Go shows an agent.
func (r *Rig) Go(agent string) {
	r.T.Helper()
	r.App.ShowAgent(agent)
	r.Settle()
}

// Show shows an app-wide view.
func (r *Rig) Show(k app.Kind) {
	r.T.Helper()
	r.App.Show(app.View{Kind: k})
	r.Settle()
}

// Machine shows a machine's page ("" this computer's) at an entry of it.
func (r *Rig) Machine(host string, at app.Entry) {
	r.T.Helper()
	r.App.ShowMachine(host, at)
	r.Settle()
}

// MachineMenu chooses an entry of a machine's menu in the sidebar.
func (r *Rig) MachineMenu(host, entry string) {
	r.T.Helper()
	r.Click(cmp.Or(host, "This computer") + ": actions")
	if err := r.ChooseMenuItem(entry); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

// Has fails the test unless each text is on screen.
func (r *Rig) Has(texts ...string) {
	r.T.Helper()
	for _, x := range texts {
		if !r.HasText(x) {
			r.T.Errorf("no %q on screen: %s", x, strings.Join(r.Texts(), " | "))
		}
	}
}

// Hasnt fails the test if one of the texts is on screen.
func (r *Rig) Hasnt(texts ...string) {
	r.T.Helper()
	for _, x := range texts {
		if r.HasText(x) {
			r.T.Errorf("%q is on screen", x)
		}
	}
}

// Called fails the test unless the daemon was asked for each call.
func (r *Rig) Called(calls ...string) {
	r.T.Helper()
	for _, c := range calls {
		if !r.Daemon.Called(c) {
			r.T.Errorf("the daemon wasn't asked for %q, but for %q", c, r.Daemon.Calls())
		}
	}
}

// Shots writes the window as <name>-light.png and <name>-dark.png into
// $AGENTYARD_SHOTS, and does nothing without it. Look at them: a test can't
// tell that something looks wrong.
func (r *Rig) Shots(name string) {
	r.T.Helper()
	dir := os.Getenv("AGENTYARD_SHOTS")
	if dir == "" {
		return
	}
	r.SetScale(2)
	defer r.SetScale(1)
	for _, dark := range []bool{false, true} {
		r.SetDark(dark)
		r.Advance(400 * time.Millisecond) // transitions
		p := filepath.Join(dir, name+map[bool]string{false: "-light.png", true: "-dark.png"}[dark])
		f, err := os.Create(p)
		if err == nil {
			err = png.Encode(f, r.Image())
			f.Close()
		}
		if err != nil {
			r.T.Fatal(err)
		}
	}
	r.SetDark(false)
}

// Term is a terminal that shows Text and keeps what's done to it. It hands
// the app each key first, as the real one does, and keeps the others.
type Term struct {
	Options app.TerminalOptions
	Theme   *ui.Signal[kit.TermColors]
	Text    string
	Link    string           // the one a right click is on
	Keys    []ui.KeyShortcut // those the program got
	Size    float32
	Front   bool     // the app is in front
	Shown   bool     // it's the tab on screen
	Finds   []string // what was searched, and "next", "previous"
	Retries int
	Resends []bool // what was said of keys that got lost
	Closed  bool
	el      ui.Element
}

// Showing is the terminal on screen.
func (r *Rig) Showing() *Term {
	r.T.Helper()
	t := r.Shell.Term()
	if t == nil {
		r.T.Fatal("no terminal on screen")
	}
	return t.Terminal.(*Term)
}

func (t *Term) View() {
	t.el = ui.Column().Label("Terminal").Focusable().ContextMenu(kit.Menu(func() []kit.MenuItem {
		own := []kit.MenuItem{{Text: "Select All"}} // the real one's own come first
		if t.Options.Menu == nil {                  // a sign-in's
			return own
		}
		return append(own, t.Options.Menu(core.Link{Text: t.Link})...)
	})).Style(kit.Fill, s.Padding(12), s.Dynamic(func() s.Attr { return s.Background(t.Theme.Get().Background) })).
		OnKey(func(e ui.KeyEvent) bool {
			if !t.Options.Key(e.Mods, e.Key) {
				t.Keys = append(t.Keys, ui.KeyShortcut{Mods: e.Mods, Key: e.Key})
			}
			return true
		}).Children(func() {
		ui.Text(t.Text).Style(kit.Mono, s.FontSize(13), s.Dynamic(func() s.Attr { return s.TextColor(t.Theme.Get().Foreground) }))
	})
}

func (t *Term) Focus()               { t.el.Focus() }
func (t *Term) SetShown(on bool)     { t.Shown = on }
func (t *Term) SetFront(on bool)     { t.Front = on }
func (t *Term) SetDark(on bool)      { t.Theme.Set(kit.Terminal(on)) }
func (t *Term) SetSize(size float32) { t.Size = size }
func (t *Term) Find(q string)        { t.Finds = append(t.Finds, q) }
func (t *Term) FindNext()            { t.Finds = append(t.Finds, "next") }
func (t *Term) FindPrevious()        { t.Finds = append(t.Finds, "previous") }
func (t *Term) Retry()               { t.Retries++ }
func (t *Term) Resend(again bool)    { t.Resends = append(t.Resends, again) }

// Close lets go of the terminal's view, and with it of the window it was in:
// a Rig keeps every terminal there was.
func (t *Term) Close() { t.Closed, t.el = true, ui.Element{} }

// Got says whether the program in the terminal got a key.
func (t *Term) Got(mods ui.Modifiers, key ui.Key) bool {
	return slices.Contains(t.Keys, ui.KeyShortcut{Mods: mods, Key: key})
}

// Web is a web page that never runs: it keeps what the app sends it, and Post
// asks the app as its script would.
type Web struct {
	Options app.WebOptions
	Sent    []Sent
	Focuses int
	Closed  bool
	view    ui.TestWebView
	el      ui.Element
}

// Sent is a message the app sent a page.
type Sent struct {
	Name  string
	Value any
}

func (w *Web) View() {
	w.el = ui.WebView(&w.view).Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Label("Web page")
}

// Focus gives the page the keyboard, and its element the focus with it, as
// a real page's does: without that the focus stayed on what was clicked to
// open the page.
func (w *Web) Focus() {
	w.Focuses++
	w.el.Focus()
}
func (w *Web) Send(name string, value any) { w.Sent = append(w.Sent, Sent{name, value}) }

// Close lets go of the page's view, and with it of the window it was in.
func (w *Web) Close() { w.Closed, w.el = true, ui.Element{} }

// Post asks the app something as the page, and gives its answer.
func (w *Web) Post(path, body string) (status int, answer string) {
	rec := httptest.NewRecorder()
	w.Options.Handle.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec.Code, rec.Body.String()
}
