package app

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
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
	// MachinePages are the entries of a machine's page that it draws, of the
	// machine host ("" this computer).
	MachinePages map[Entry]func(host string)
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

	// AgentFirst is a part of the same menu that comes before them all: what
	// can be done about something that waits right now.
	AgentFirst func(agent string) []kit.MenuItem

	// AppMenu is a part of the app's menu (App.AppMenu), after the views.
	AppMenu func() []kit.MenuItem

	// Problems and News are its parts of Home (App.Problems, App.News).
	Problems, News func() []Note

	// SidebarFoot draws at the sidebar's foot.
	SidebarFoot func()
	// Overlay makes its dialogs and sheets, once per window; each opens
	// itself on a request signal (App.AddProject and so on).
	Overlay func()
	// Asks are what else its dialogs open on: signals of its own, which
	// outlive the window as the App's requests do. A dialog that breaks
	// closes them with those (App.Overlay); one left out stays asked for,
	// and its dialog comes back over whichever is open next.
	Asks []Request

	// Commands are its commands in the palette now; it runs each time the
	// palette opens or an agent changes.
	Commands func() []Command
	// Keys do an app shortcut; false leaves it to the shell. A pane's Do
	// comes first while the pane is on screen.
	Keys map[keys.Action]func() bool
	// Sheet adds its keys to the shortcuts sheet.
	Sheet func() []keys.Group
	// General adds a section to the settings' first page.
	General func()

	// Unsaved names the files with changes that aren't saved, by agent;
	// quitting asks about them (App.MayQuit).
	Unsaved func() map[string][]string
	// Discard forgets them for an agent, once the user said they may go.
	Discard func(agent string)
	// Ended runs once an agent stopped, or was started anew. asked: the user
	// had it do so here.
	Ended func(agent string, asked bool)
	// Profiles runs once an agent's browser has other sign-ins than before
	// (App.SetOwnBrowser), or those of one were dropped.
	Profiles func()
	// Quit runs as the app quits, after MayQuit. ending: nobody was asked, as
	// the system shuts down.
	Quit func(ending bool)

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
	// Missing says that this computer can't have the pane: then it isn't
	// offered, and one that's open says why. Nil: it can.
	Missing func() bool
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
	first := a.menu(nil, func(f *Feature) []kit.MenuItem {
		if f.AgentFirst == nil {
			return nil
		}
		return f.AgentFirst(agent)
	})
	return a.menu(first, func(f *Feature) []kit.MenuItem {
		if f.AgentMenu == nil {
			return nil
		}
		return f.AgentMenu(agent)
	})
}

// AppView is one of the app-wide views, in the order they're listed.
type AppView struct {
	Kind  Kind
	Title string
	Key   keys.Action // "" for none
	Icon  *ui.SVG     // in the settings' list
	Words string      // what else finds it in the palette
}

// AppViews are they.
var AppViews = []AppView{{Kind: Home, Title: "Home", Key: keys.ViewHome}, {Kind: Results, Title: "Results", Key: keys.ViewResults}, {Kind: Messages, Title: "Messages", Key: keys.ViewMessages}, {Kind: Scheduled, Title: "Scheduled"}, {Kind: Activity, Title: "Activity"}, {Kind: Machines, Title: "Machines"}}

// SettingViews are the sections of the settings, which are the app's own. Each
// is a view of its own, beside a list of them all.
var SettingViews = []AppView{
	{General, "General", "", icon.SlidersHorizontal, "appearance theme awake launcher browser chromium ad blocker path backup"},
	{Peers, "Peers", "", icon.Peers, "who may message whom links"},
	{Updates, "Updates", "", icon.Update, "version new install"},
	{Background, "Background process", "", icon.Power, "daemon restart pause delivery stop"},
}

// MachineView is an entry of a machine's page.
type MachineView struct {
	Entry Entry
	Title string
	Icon  *ui.SVG
	Words string // what else finds it in the palette
}

// MachineViews are they, in the order of the list beside them.
var MachineViews = []MachineView{
	{Overview, "Overview", icon.SlidersHorizontal, "host state isolation logins update remove"},
	{CodingAgents, "Coding agents", icon.Harness, "harness versions install add update cli model login"},
	{Connectors, "Connectors", icon.Plug, "services mail gmail github issues sign in mcp tools integrations accounts"},
	{Programs, "Programs", icon.Isolation, "smolvm gvisor rex dev containers versions"},
	{Shells, "Terminal", icon.SquareTerminal, "shell command line ssh"},
}

// MachinePage is an entry of a machine's page, by the feature that draws it.
func (a *App) MachinePage(p Entry) (feature string, view func(host string)) {
	for _, f := range a.Features {
		if fn := f.MachinePages[p]; fn != nil {
			return f.Name, fn
		}
	}
	return "", func(string) {}
}

// Setting says whether it's one of the settings' sections.
func (k Kind) Setting() bool {
	return slices.ContainsFunc(SettingViews, func(v AppView) bool { return v.Kind == k })
}

// MenuItem is a menu's item of an app shortcut, which it shows.
func (a *App) MenuItem(text string, act keys.Action) kit.MenuItem {
	mods, key := a.Keys.Of(act)
	return kit.MenuItem{Text: text, Mods: mods, Key: key, Run: func() { a.Do(act) }}
}

// AppMenu is everything of the app's in one menu: its views, what can be
// added, and the features' parts.
func (a *App) AppMenu() []kit.MenuItem {
	var out []kit.MenuItem
	at := a.View.Peek().Kind
	for _, v := range AppViews {
		if v.Kind == Home { // the sidebar has it
			continue
		}
		it := a.MenuItem(v.Title, v.Key)
		it.Checked = v.Kind == at
		if n := len(Held(a.Snap.Peek())); v.Kind == Messages && n > 0 {
			it.Text += fmt.Sprintf(" (%d waiting for you)", n)
		}
		if n := ui.Untrack(a.NewResults); v.Kind == Results && n > 0 {
			it.Text += fmt.Sprintf(" (%d new)", n)
		}
		it.Run = func() { a.Show(View{Kind: v.Kind}) } // not Do, which leaves the one that's on screen
		out = append(out, it)
	}
	out = append(out, kit.MenuItem{}, kit.MenuItem{Text: "Add", Items: []kit.MenuItem{
		a.MenuItem("Agent…", keys.AddProject), {Text: "Machine…", Run: func() { a.AddMachine.Set(&AddMachine{}) }}}})
	return a.menu(out, func(f *Feature) []kit.MenuItem {
		if f.AppMenu == nil {
			return nil
		}
		return f.AppMenu()
	})
}

// menu is the features' parts of a menu, after out.
func (a *App) menu(out []kit.MenuItem, part func(f *Feature) []kit.MenuItem) []kit.MenuItem {
	for i := range a.Features {
		if items := Guard(func() []kit.MenuItem { return part(&a.Features[i]) }); len(items) > 0 {
			if len(out) > 0 {
				out = append(out, kit.MenuItem{})
			}
			out = append(out, items...)
		}
	}
	return out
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

// pick opens one of the lists over the window in the others' place, or
// closes it if it's the one open.
func (a *App) pick(list *ui.Signal[bool]) {
	for _, l := range []*ui.Signal[bool]{a.Palette, a.Switcher, a.Files, a.FindInFiles} {
		l.Set(l == list && !l.Peek())
	}
}

// Do does an action, as its key does.
func (a *App) Do(act keys.Action) {
	if q := a.SignIn.Peek(); act == keys.CloseWindow && q != nil && q.Run.Peek() != nil {
		q.Again()
		return
	}
	if act == keys.CloseWindow && kit.CloseSheet() {
		return // it had the keyboard, not the tab beside it
	}
	v := a.View.Peek()
	if p := a.PeekTabs(v.Agent).Pane; v.Kind == Agent && p != "" {
		if f := a.pane(p); f != nil && f.Do != nil && f.Do(v.Agent, act) {
			return
		}
	}
	if a.pageDoes(act) {
		return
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
	case keys.TextLarger:
		a.ZoomTerm(1)
	case keys.TextSmaller:
		a.ZoomTerm(-1)
	case keys.TextUsual:
		a.ZoomTerm(0)
	case keys.Palette, keys.Agents:
		a.pick(map[keys.Action]*ui.Signal[bool]{keys.Palette: a.Palette, keys.Agents: a.Switcher}[act])
	case keys.GoFile, keys.FindInFiles:
		list := map[keys.Action]*ui.Signal[bool]{keys.GoFile: a.Files, keys.FindInFiles: a.FindInFiles}[act]
		switch x := a.PeekAgent(v.Agent); {
		case list.Peek():
			list.Set(false)
		case v.Kind != Agent || x == nil:
			a.Hint(noAgent, "Files are found in the project of the one on screen.")
		case !CanEdit(x):
			a.Hint(v.Agent+" has no project folder", "")
		default:
			a.pick(list)
		}
	case keys.Shortcuts:
		a.Shortcuts.Set(true)
	case keys.Settings:
		if !v.Kind.Setting() {
			a.ShowSettings()
		} else if !a.Back() { // its key again goes back
			a.Show(View{Kind: Home})
		}
	case keys.Attention:
		if len(NeedYou(a.Snap.Peek())) == 0 {
			a.Hint("Nobody needs you right now", "")
		}
		a.Attention()
	case keys.Notices:
		if at := kit.AtToast(); kit.FocusToast() {
			return
		} else if at {
			a.ToView()
		} else {
			a.Hint("There are no messages in the corner", "")
		}
	case keys.Controls:
		a.ToControls()
	case keys.NextAgent, keys.PrevAgent:
		by := map[bool]int{true: 1, false: -1}[act == keys.NextAgent]
		switch list := a.Rows(); {
		case len(list) == 0:
			a.Hint("There are no agents yet", "")
		case len(list) == 1 && list[0].Address == v.Agent:
			a.Hint("There's no other agent", "")
		default:
			a.Step(by)
		}
	case keys.NextWindow, keys.PrevWindow:
		by := map[bool]int{true: 1, false: -1}[act == keys.NextWindow]
		if v.Kind != Agent {
			a.Hint(noAgent, "The keys for tabs go through an agent's.")
		} else if !a.StepTab(by) {
			a.Hint(v.Agent+" has no other tab", "")
		}
	case keys.NewShell:
		main := MainOf(v.Agent)
		switch x := a.PeekAgent(main); {
		case x == nil:
			a.Hint(noAgent, a.Keys.Label(act)+" opens a shell where the agent on screen runs.")
		case x.Kind == "worker":
			a.Hint("A worker has no shells of its own", "Open one in its project's agent.")
		case main != v.Agent:
			a.Hint("A subagent has no shells of its own", "Open one in "+main+", whose folder it works in.")
		case x.Running:
			a.NewShell(v.Agent)
		default:
			a.Hint(main+" isn't running", "Start it first (Enter, or Start on its page), then "+a.Keys.Label(act)+" opens a shell.")
		}
	case keys.CloseWindow:
		bar := a.PeekBar(v.Agent)
		tabs, i := bar.Tabs, bar.At
		switch {
		case v.Kind != Agent || i < 0:
			a.Hint("There's no tab to close here", "")
		case tabs[i].Window != nil && tabs[i].Window.Agent, tabs[i].Sub != "" && len(tabs) == 1:
			a.Hint("That's the agent's own window", "Closing it would stop the agent: use Stop in its menu.")
		default:
			a.CloseTab(v.Agent, tabs[i])
		}
	case keys.Find:
		a.Hint("There's nothing to search here", a.Keys.Label(act)+" searches a terminal or a file.")
	case keys.Back:
		if !a.Back() {
			a.Hint("There's nowhere to go back to", "")
		}
	case keys.ToggleSidebar:
		a.ToggleSidebar()
	case keys.AddProject:
		a.AddProject.Set(&AddProject{})
	case keys.ViewHome:
		if v.Kind != Home || !a.Back() { // its key again goes back
			a.Show(View{Kind: Home})
		}
	case keys.ViewResults:
		view(Results)
	case keys.ViewMessages:
		view(Messages)
	default:
		if i := act.Place(); i < 0 || a.TabAt(i) {
			return
		}
		if v.Kind != Agent {
			a.Hint(noAgent, a.Keys.Label(act)+" goes to a tab of the one on screen.")
		} else {
			a.Hint(v.Agent+" has no tab "+strconv.Itoa(act.Place()+1), "")
		}
	}
}

const noAgent = "No agent is on screen"

// ToggleSidebar shows or hides the sidebar, and remembers it.
func (a *App) ToggleSidebar() {
	on := !a.Sidebar.Peek()
	a.Sidebar.Set(on)
	core.SetPref(a.Core, "sidebar", on)
}

// KeepSidebarWidth remembers the one chosen.
func (a *App) KeepSidebarWidth() { core.SetPref(a.Core, "sidebar-width", a.SidebarWidth.Peek()) }

// SidebarLimits are the sidebar's and what's beside it, whose header has the
// window's buttons too where they're on the right. Read it in a binding.
func (a *App) SidebarLimits() ui.SplitLimits {
	return ui.SplitLimits{FirstMin: SidebarMin, FirstMax: SidebarMax, SecondMin: besideSidebar + a.ctx.TitleBar().Get().Right}
}

// SidebarAt is how wide the sidebar is while it shows: as the user chose, or
// less in a window without the room. Read it in a binding.
func (a *App) SidebarAt() float32 {
	room := a.ctx.Size().Get().Width - 1 - a.SidebarLimits().SecondMin
	return max(SidebarMin, min(a.SidebarWidth.Get(), room))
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
