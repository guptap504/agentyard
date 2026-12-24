package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Feature is what a package under desktop/ui adds to the app; its New
// returns one, which main hands to the shell. Every field may be left out.
// All of it runs on the main thread, and the views again when the window is
// made anew.
type Feature struct {
	Name string

	// Screens are the views it draws, but for an agent's.
	Screens map[Kind]Screen
	// Panes are the tabs it adds to an agent.
	Panes map[Pane]PaneOf

	// The agent view's parts (package agent's). Page is shown for an agent
	// with no session open here, Strip under the header (nothing when it has
	// nothing to say), Tools at the header's right, and Over over the
	// terminal (its find bar).
	AgentPage, AgentStrip, AgentTools, AgentOver func(agent string)
	// AgentMenu is a part of an agent's menu, on a right click in the
	// sidebar and behind the header's ⋯; features' parts follow each other
	// with a separator between.
	AgentMenu func(agent string) []kit.MenuItem

	// SidebarFoot draws at the sidebar's foot.
	SidebarFoot func()
	// Overlay makes its dialogs and sheets, once per window; each opens
	// itself on a request signal (App.AddProject and so on).
	Overlay func()

	// Commands are its commands in the palette now; it runs each time the
	// palette opens or an agent changes.
	Commands func() []Command
	// Keys do an app shortcut; false leaves it to the shell. A pane's Do
	// comes first while the pane is on screen.
	Keys map[keys.Action]func() bool
	// Sheet adds its keys to the shortcuts sheet.
	Sheet func() []keys.Group
	// Settings adds a section to the app's settings.
	Settings func()

	// Unsaved names the files with changes that aren't saved, by agent;
	// quitting asks about them (App.MayQuit).
	Unsaved func() map[string][]string

	// Start runs once, as the app starts, window or not.
	Start func()
}

// Screen is a view: its header's content, to the left of the views'
// buttons, and what's under it.
type Screen struct {
	Title  string
	Header func() // nil: the title
	Body   func()
}

// PaneOf is an agent's tab that isn't a window. View is made as the pane is
// first shown, and stays, hidden, while other tabs show, until it's closed.
type PaneOf struct {
	Title string // "Canvas"
	Words string // others that find it in the palette
	Icon  *ui.SVG
	View  func(agent string)
	// Focus gives the pane the keyboard as its tab comes on screen.
	Focus func(agent string)
	// Do does an app shortcut (Find, CloseWindow) while the pane is on
	// screen; false leaves it to the shell.
	Do func(agent string, act keys.Action) bool
	// MayClose closes the pane by calling close, now or after asking. Nil
	// closes it.
	MayClose func(agent string, close func())
}

// Command is an entry of the palette.
type Command struct {
	ID     string // stable: "messages", "restart:web"
	Group  string // "agentyard" or an agent's address
	Title  string
	Words  string // others that find it
	Icon   *ui.SVG
	Action keys.Action // its shortcut, to show
	Run    func()
}

func (a *App) pane(p Pane) *PaneOf {
	for _, f := range a.Features {
		if x, ok := f.Panes[p]; ok {
			return &x
		}
	}
	return nil
}

// PaneOf is the pane a feature draws, or nil.
func (a *App) PaneOf(p Pane) *PaneOf { return a.pane(p) }

// AgentMenu is an agent's whole menu.
func (a *App) AgentMenu(agent string) []kit.MenuItem {
	var out []kit.MenuItem
	for _, f := range a.Features {
		if f.AgentMenu == nil {
			continue
		}
		if items := f.AgentMenu(agent); len(items) > 0 {
			if len(out) > 0 {
				out = append(out, kit.MenuItem{})
			}
			out = append(out, items...)
		}
	}
	return out
}

// Terminal is one window of an agent on screen (desktop/term makes them).
// Its methods run on the main thread.
type Terminal interface {
	// View makes the terminal in the view, filling its parent. It's called
	// again if the main window is made anew.
	View()
	Focus()
	// Find opens the terminal's own find; Find it isn't while a feature's
	// AgentOver draws one.
	Find()
	SetTheme(kit.TermColors)
	Close()
}

// TerminalOptions is what a terminal is made with.
type TerminalOptions struct {
	Attach func() (core.Attach, error) // off the main thread; again to reattach
	Theme  kit.TermColors
	Font   string
	Size   float32
	// Key sees each key first: true means the app took it (App.Key).
	Key func(mods ui.Modifiers, key ui.Key) bool
	// OnTitle, OnLink and OnEnd may come from any goroutine.
	OnTitle func(title string)
	OnLink  func(url string)
	OnEnd   func(err error)
}

// NewTerminal makes the terminal of an agent's window.
func (a *App) NewTerminal(agent, window string) Terminal {
	return a.opts.Terminal(TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.Attach(agent, window) },
		Theme:  kit.Terminal(a.TermIsDark()), Font: kit.MonoFamily, Size: 13,
		Key:    func(m ui.Modifiers, k ui.Key) bool { return a.Key(m, k) },
		OnLink: func(url string) { a.Post(func() { a.OpenLink(url) }) },
		OnEnd:  func(error) { a.Post(func() { a.Ended(agent, window) }) },
	})
}

// TermIsDark says whether terminals are dark now.
func (a *App) TermIsDark() bool { return a.Dark.Peek() || a.TermDark.Peek() }

// OpenLink opens a link from an agent's text in the browser: http and https
// only (core.OpenURL).
func (a *App) OpenLink(url string) {
	a.Act("Opening the link", func() error { return a.Core.OpenURL(url) })
}

// ---- shortcuts

// Key does the app shortcut a key press asks for; false when it isn't one.
// Everything that has the keyboard and takes keys (a terminal, an editor)
// hands it each key first.
func (a *App) Key(mods ui.Modifiers, key ui.Key) bool {
	act := a.Keys.ActionOf(mods, key)
	if act == "" {
		return false
	}
	a.Do(act)
	return true
}

// Do does an action, as its key does.
func (a *App) Do(act keys.Action) {
	v := a.View.Peek()
	if p := a.PeekTabs(v.Agent).Pane; v.Kind == Agent && p != "" {
		if f := a.pane(p); f != nil && f.Do != nil && f.Do(v.Agent, act) {
			return
		}
	}
	for _, f := range a.Features {
		if fn := f.Keys[act]; fn != nil && fn() {
			return
		}
	}
	view := func(k Kind) {
		if v.Kind == k { // its key again goes back
			k = Home
		}
		a.Show(View{Kind: k})
	}
	switch act {
	case keys.Palette:
		a.Switcher.Set(false)
		a.Palette.Set(!a.Palette.Peek())
	case keys.Agents:
		a.Palette.Set(false)
		a.Switcher.Set(!a.Switcher.Peek())
	case keys.Shortcuts:
		a.Shortcuts.Set(true)
	case keys.Settings:
		a.Settings.Set(true)
	case keys.Attention:
		if len(NeedYou(a.Snap.Peek())) == 0 {
			a.Toast(ui.Toast{ID: "hint", Title: "Nobody needs you right now"})
		}
		a.Attention()
	case keys.NextAgent:
		a.Step(1)
	case keys.PrevAgent:
		a.Step(-1)
	case keys.NextWindow:
		a.StepTab(1)
	case keys.PrevWindow:
		a.StepTab(-1)
	case keys.NewShell:
		switch x := a.PeekAgent(v.Agent); {
		case x == nil || x.Kind == "worker":
		case x.Running:
			a.NewShell(v.Agent)
		default:
			a.Toast(ui.Toast{ID: "hint", Title: v.Agent + " isn't running", Description: "Start it first (Enter, or Start on its page), then " + a.Keys.Label(act) + " opens a shell."})
		}
	case keys.CloseWindow:
		o := a.PeekTabs(v.Agent)
		for _, t := range o.Tabs() {
			if v.Kind != Agent || t.ID != o.Shown() {
				continue
			}
			if t.Window != nil && t.Window.Agent {
				a.Toast(ui.Toast{ID: "hint", Title: "That's the agent's own window", Description: "Closing it would stop the agent: use Stop in its menu."})
			}
			a.CloseTab(v.Agent, t)
		}
	case keys.Back:
		a.Back()
	case keys.ToggleSidebar:
		a.ToggleSidebar()
	case keys.AddProject:
		a.AddProject.Set(&AddProject{})
	case keys.ViewHome:
		a.Show(View{Kind: Home})
	case keys.ViewMessages:
		view(Messages)
	case keys.ViewActivity:
		view(Activity)
	case keys.ViewPeers:
		view(Peers)
	case keys.ViewMachines:
		view(Machines)
	default:
		if i := act.Place(); i >= 0 {
			a.WindowAt(i)
		}
	}
}

// ToggleSidebar shows or hides the sidebar, and remembers it.
func (a *App) ToggleSidebar() {
	on := !a.Sidebar.Peek()
	a.Sidebar.Set(on)
	core.SetPref(a.Core, "sidebar", on)
}

// SetTheme takes system, light or dark; SetTermDark keeps terminals dark in
// a light window.
func (a *App) SetTheme(t string) {
	a.Core.SetTheme(t)
	a.Theme.Set(a.Core.Theme())
}

func (a *App) SetTermDark(on bool) {
	core.SetPref(a.Core, "terminal-dark", on)
	a.TermDark.Set(on)
}
