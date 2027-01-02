package shell

import (
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Host is the app's window and menus on MyGo, all this package has that a
// test can't draw. main makes one, before the app's state, which needs its
// Wake and ToFront.
type Host struct {
	a       *app.App
	sh      *Shell
	win     atomic.Pointer[mygo.Window]
	opening bool // a window is being made; the main thread's
	// Quiet never takes the keyboard from the app the user is in: for the
	// end-to-end tests' build.
	Quiet bool
}

// Window is the main window, nil while it's closed.
func (h *Host) Window() *mygo.Window { return h.win.Load() }

// Reopen makes the window again if it was closed (a click on the Dock icon).
func (h *Host) Reopen() {
	if h.a != nil && h.win.Load() == nil {
		h.open()
	}
}

// Wake runs what was posted to the app, on the main thread.
func (h *Host) Wake() {
	if w := h.win.Load(); w != nil {
		w.Update(h.a.Drain)
		return
	}
	go mygo.RunOnMain(func() {
		if h.a != nil { // else Ready's window runs it
			h.a.Drain()
		}
	})
}

// ToFront shows the main window in front, making it again if it was closed.
// The app started again calls it on a goroutine, maybe before Ready: there is
// none to show then, and Ready opens one.
func (h *Host) ToFront() { mygo.RunOnMain(h.toFront) }

func (h *Host) toFront() {
	if h.a == nil {
		return
	}
	w := h.win.Load()
	if w == nil {
		h.open()
		return
	}
	if h.Quiet {
		return
	}
	if w.IsMinimized() {
		w.Restore()
	}
	w.Show()
	w.Focus()
}

// Ready puts up the menus and the window; call it from App.WhenReady.
func (h *Host) Ready(a *app.App, sh *Shell) {
	h.a, h.sh = a, sh
	kit.RegisterFonts()
	h.theme(a.Theme.Peek())
	mygo.App.SetMenu(h.menu())
	dock := func() { mygo.App.Dock.SetMenu(h.dock()) } // built as the agents change (macOS)
	if runtime.GOOS == "darwin" {
		dock()
		last := ""
		app.On(a, func(e core.SnapshotChanged) {
			var key strings.Builder
			for _, x := range app.NeedYou(e.Snapshot) {
				key.WriteString(x.Address + "\x00" + x.Attention + "\x00")
			}
			for _, x := range app.Listed(e.Snapshot) {
				if x.Running {
					key.WriteString(x.Address + "\x00")
				}
			}
			if key.String() != last {
				last = key.String()
				dock()
			}
		})
	}
	h.open()
}

// theme has the whole app, title bars and menus included, follow a choice.
func (h *Host) theme(t string) {
	switch t {
	case "light":
		mygo.Theme.SetSource(mygo.ThemeLight)
	case "dark":
		mygo.Theme.SetSource(mygo.ThemeDark)
	default:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	}
}

// firstSize is a new window's, within what the screen has left beside its
// taskbar: a laptop at 125% or 150% has less than the size we'd like, and
// Windows would put the title bar above its top.
func firstSize(area mygo.Rectangle) (width, height int) {
	width, height = 1320, 840
	if area.Width > 0 && area.Height > 0 {
		width, height = min(width, area.Width), min(height, area.Height)
	}
	return width, height
}

func (h *Host) open() {
	if h.opening || h.win.Load() != nil {
		return
	}
	h.opening = true // making a window may run what waits for the main thread
	defer func() { h.opening = false }()
	least := 760
	if runtime.GOOS != "darwin" {
		least = 900 // the header has the window's buttons beside its own
	}
	width, height := firstSize(mygo.Screen.PrimaryDisplay().WorkArea)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "agentyard", Width: width, Height: height, MinWidth: least, MinHeight: 460, StateKey: "main", Hidden: h.Quiet, DisableFocus: h.Quiet,
		TitleBarStyle: mygo.TitleBarHiddenInset, TitleBarHeight: barHeight, Vibrancy: mygo.VibrancySidebar, BackgroundColor: "light-dark(#ffffff, #0b0b0e)", // until the first frame

		Content: ui.View(func() {
			ui.Watch(h.a.Theme.Get, func(t, _ string) { h.theme(t) })
			h.sh.View()
		}),
	})
	h.win.Store(w)
	w.OnReadyToShow(h.a.CatchBugs)
	if h.Quiet {
		w.ShowInactive()
	}
	front := func() { h.sh.SetFront(focused(w) && w.IsVisible()) }
	// A window may open behind the others, or while the screen is locked:
	// Windows gives the front to few programs that start, and tells the ones
	// that didn't get it nothing, or that they did. Until the app knew, it
	// showed in itself what the system's notifications are for.
	look := func() {
		if !h.Quiet { // the tests' build is never in front, and shows it all
			time.AfterFunc(time.Second, func() {
				mygo.RunOnMain(func() {
					if h.win.Load() == w {
						front()
					}
				})
			})
		}
	}
	look()
	w.OnFocus(func() { h.sh.SetFront(true); look() })
	w.OnBlur(func() { h.sh.SetFront(false) })
	w.OnHide(front)
	w.OnMinimize(front)
	if runtime.GOOS != "darwin" { // closing it quits
		w.OnClose(func(e *mygo.CloseEvent) {
			if !e.Quitting && !h.a.MayQuit(mygo.App.Quit) {
				e.PreventDefault()
			}
		})
	}
	w.OnClosed(func() {
		h.win.CompareAndSwap(w, nil)
		h.sh.SetFront(false)
	})
}

// focused is whether a window is the one in front, by the system's word.
var focused = (*mygo.Window).IsFocused

// do has a menu's item do an action, in the window.
func (h *Host) do(act keys.Action) func(*mygo.MenuItem, *mygo.Window) {
	return h.run(func() { h.a.Do(act) })
}

func (h *Host) run(fn func()) func(*mygo.MenuItem, *mygo.Window) {
	return func(*mygo.MenuItem, *mygo.Window) {
		if h.win.Load() == nil {
			h.open()
		}
		h.a.Post(fn)
	}
}

// menu is the app's menu bar (behind Alt or F10 on Windows and Linux, where
// the title bar takes its place).
func (h *Host) menu() *mygo.Menu {
	a, mac := h.a, runtime.GOOS == "darwin"
	item := func(label string, act keys.Action) *mygo.MenuItem {
		it := &mygo.MenuItem{Label: label, Accelerator: a.Keys.Accelerator(act), Click: h.do(act)}
		if it.Accelerator == "" {
			it.Badge = a.Keys.Label(act) // the window takes the key itself, after a text field
		}
		return it
	}
	view := func(label string, k app.Kind) *mygo.MenuItem {
		return &mygo.MenuItem{Label: label, Click: h.run(func() { a.Show(app.View{Kind: k}) })}
	}
	sep := mygo.Separator
	stop := &mygo.MenuItem{Label: "Stop agentyard…", Click: h.run(func() { a.StopAgentyard.Set(true) })}
	settings := item("Settings…", keys.Settings)

	modes := make([]*mygo.MenuItem, len(AwakeModes))
	for i, m := range AwakeModes {
		modes[i] = &mygo.MenuItem{Label: upper(m.Name), Type: mygo.MenuItemRadio, Checked: a.Awake.Peek().Mode == m.Mode,
			Click: func(*mygo.MenuItem, *mygo.Window) { a.Core.SetKeepAwake(m.Mode) }}
	}
	app.On(a, func(e core.AwakeChanged) {
		for i, m := range AwakeModes {
			modes[i].SetChecked(e.Mode == m.Mode)
		}
	})
	awake := &mygo.MenuItem{Label: "Keep This Computer Awake", Submenu: modes}

	var first *mygo.MenuItem
	if mac {
		first = &mygo.MenuItem{Label: "agentyard", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, native.UpdateMenuItem(), sep(), settings, awake, sep(), {Role: mygo.RoleServices}, sep(),
			{Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers}, {Role: mygo.RoleUnhide}, sep(), stop, {Role: mygo.RoleQuit}}}
	} else {
		first = &mygo.MenuItem{Label: "File", Submenu: []*mygo.MenuItem{settings, awake, sep(), stop, sep(),
			// Not the Quit role, whose Ctrl+Q a shell would lose.
			{Label: "Quit (agents keep running)", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }}}}
	}
	window := &mygo.MenuItem{Role: mygo.RoleWindowMenu}
	help := []*mygo.MenuItem{item("Keyboard Shortcuts", keys.Shortcuts), {Label: "Report a Problem…", Click: h.run(func() { a.ReportProblem(nil) })}}
	if !mac {
		// The stock Window menu binds Ctrl+W, which deletes a word in every
		// shell: this one binds nothing.
		window = &mygo.MenuItem{Label: "Window", Submenu: []*mygo.MenuItem{{Role: mygo.RoleMinimize}, {Role: mygo.RoleZoom}}}
		help = append(help, native.UpdateMenuItem(), sep(), &mygo.MenuItem{Label: "About agentyard", Click: h.run(func() { About(a) })})
	}
	settingsMenu := &mygo.MenuItem{Label: "Settings"}
	for _, v := range app.SettingViews {
		settingsMenu.Submenu = append(settingsMenu.Submenu, view(v.Title, v.Kind))
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		first,
		{Role: mygo.RoleEditMenu},
		{Label: "View", Submenu: []*mygo.MenuItem{
			item("Show or Hide the Sidebar", keys.ToggleSidebar), sep(),
			item("Larger Text", keys.TextLarger), item("Smaller Text", keys.TextSmaller), item("Text of the Usual Size", keys.TextUsual), sep(), {Role: mygo.RoleToggleFullScreen}}},
		{Label: "Go", Submenu: []*mygo.MenuItem{
			item("Go to Agent…", keys.Agents), item("Find a File…", keys.GoFile), item("Find in Files…", keys.FindInFiles), item("Commands…", keys.Palette), item("Next Agent Needing You", keys.Attention), item("Messages in the Corner", keys.Notices), item("Keyboard to the Sidebar and Header", keys.Controls), sep(),
			item("Next Agent", keys.NextAgent), item("Previous Agent", keys.PrevAgent), item("Next Window", keys.NextWindow), item("Previous Window", keys.PrevWindow), item("Back", keys.Back), sep(),
			item("New Shell", keys.NewShell), item("Close Tab", keys.CloseWindow), item("Find", keys.Find), item("Add an Agent…", keys.AddProject), sep(),
			item("Home", keys.ViewHome), item("Results", keys.ViewResults), item("Messages", keys.ViewMessages), view("Scheduled", app.Scheduled), view("Activity", app.Activity), view("Machines", app.Machines), sep(), settingsMenu}},
		window,
		helpMenu(mac, help),
	})
}

// helpMenu has the Help role, with macOS's search field, only there: MyGo
// leaves an item of a macOS role out of the other menu bars, which took the
// updates and About with it.
func helpMenu(mac bool, items []*mygo.MenuItem) *mygo.MenuItem {
	m := &mygo.MenuItem{Label: "Help", Submenu: items}
	if mac {
		m.Role = mygo.RoleHelp
	}
	return m
}

// About is the About box of Windows and Linux; macOS has its own panel.
func About(a *app.App) {
	q := native.Question{Message: "agentyard " + a.Core.Info().Version, Buttons: []string{"OK"}, Destructive: -1, Detail: "Coding agents in their own sandboxes, working together.\n\n" +
		"© 2026 Prashant Gupta · MIT License\nhttps://prashgu.pt/agentyard"}
	app.Go(a, func() (int, error) { return a.Sys.Ask(q) }, func(int, error) {})
}

func upper(s string) string { return string(s[0]-'a'+'A') + s[1:] }

// dock is the Dock icon's menu: who needs the user, then who runs.
func (h *Host) dock() *mygo.Menu {
	s := h.a.Snap.Peek()
	var items []*mygo.MenuItem
	add := func(x core.Agent, note string) {
		items = append(items, &mygo.MenuItem{Label: x.Address + note, Click: func(*mygo.MenuItem, *mygo.Window) {
			h.a.Post(func() { h.a.Go(app.Target{Agent: x.Address}) })
		}})
	}
	for _, x := range app.NeedYou(s) {
		add(x, ": "+x.Attention)
	}
	if len(items) > 0 {
		items = append(items, mygo.Separator())
	}
	for _, x := range app.Listed(s) {
		if x.Running && x.Attention == "" {
			add(x, "")
		}
	}
	return mygo.NewMenu(items)
}
