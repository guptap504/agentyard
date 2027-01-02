package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Terminal is one window of an agent on screen: main makes them with
// desktop/term, tests with uitest. Its methods run on the main thread.
type Terminal interface {
	// View makes the terminal in the view, filling its parent. It's called
	// again if the main window is made anew.
	View()
	Focus()
	// SetShown says whether it's the tab on screen: only that one holds its
	// window and gives it its size, which is also how the daemon knows that
	// the user is at it.
	SetShown(on bool)
	// SetFront says whether the app is in front; behind, programs in it don't
	// write the clipboard.
	SetFront(on bool)
	SetDark(on bool)
	SetSize(size float32)
	// Find highlights a text in the history and the screen, the newest match
	// first ("" ends it), and OnFind says how it goes. FindNext goes to older
	// output, FindPrevious to newer.
	Find(query string)
	FindNext()
	FindPrevious()
	// Retry attaches again now, if it isn't attached.
	Retry()
	// Resend types what OnUnsent told of into the window, or with again false
	// forgets it.
	Resend(again bool)
	// Close lets go of the window, which runs on.
	Close()
}

// TermState is how a terminal is connected to its window.
type TermState int

const (
	TermConnecting TermState = iota
	TermLive
	TermRetrying // the connection dropped, or can't be made: it tries again by itself
	TermEnded    // the program exited or the window closed
)

// TermStatus is its state, with why for people when it retries or ended.
type TermStatus struct {
	State TermState
	Why   string
}

// TermFind is how a search goes: match Active of Count, 1 the newest.
type TermFind struct {
	Query         string
	Active, Count int
	Searching     bool // more of the history is still to be searched
}

// TermUnsent is what was typed and didn't get to the window: Keys of them, the
// first of which may have. Again says that they can be typed again now.
type TermUnsent struct {
	Keys  int
	Again bool
}

// TerminalOptions is what a terminal is made with. The functions run on the
// main thread, but for Attach, OnTitle, OnState and OnUnsent.
type TerminalOptions struct {
	// Attach says where the window is, before each attach. Its Typing gets
	// what's typed until the next one, and is closed with the terminal.
	Attach func() (core.Attach, error)
	Dark   bool
	Size   float32
	// Key sees each key first: true means the app took it (App.Key).
	Key     func(mods ui.Modifiers, key ui.Key) bool
	OnTitle func(title string)
	OnState func(TermStatus)
	OnFind  func(TermFind)
	// OnUnsent tells, once the window shows, that keys typed before got lost.
	OnUnsent func(TermUnsent)
	// OnLink gets a link or a path that was ⌘-clicked (Ctrl elsewhere), as
	// printed and with the program's folder; whose it is the app knows.
	OnLink func(core.Link)
	// OnCopy tells that a program put text on the clipboard.
	OnCopy func()
	// OnHover gets the link under the pointer, "" once there is none.
	OnHover func(link string)
	OnZoom  func(steps int)
	// Menu is what the app adds to its context menu, for the link that was
	// clicked (Text "" none); nil adds nothing.
	Menu func(core.Link) []kit.MenuItem
}

// Term is a terminal with what the app knows of it.
type Term struct {
	Terminal
	Agent, Window string
	Status        *ui.Signal[TermStatus]
	Shown         bool // its window has been on screen, if it isn't now
	Found         *ui.Signal[TermFind]
	Link          *ui.Signal[string] // the one under the pointer
	Copies        *ui.Signal[int]    // how often a program in it wrote the clipboard
	Unsent        *ui.Signal[TermUnsent]
}

// NewTerminal makes the terminal of an agent's window.
func (a *App) NewTerminal(agent, window string) *Term {
	return a.terminal(&Term{Agent: agent, Window: window}, TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.Attach(agent, window) },
		Key:    a.Key,
		OnLink: func(l core.Link) { l.Agent = agent; a.Follow(l, core.Click) },
		Menu:   func(l core.Link) []kit.MenuItem { l.Agent = agent; return a.termMenu(window, l) },
	}, func() { a.Ended(agent, window) })
}

// SignInTerminal makes the terminal of a harness's sign-in. No agent has it:
// it's in no list of windows, and what's typed there is told to nobody.
func (a *App) SignInTerminal(run core.SignInRun) *Term {
	return a.terminal(&Term{Window: run.Window}, TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.SignInAttach(run) },
		// Every key is the sign-in's, Esc too, but the one that leaves it.
		Key: func(mods ui.Modifiers, key ui.Key) bool {
			return a.Keys.ActionOf(mods, key) == keys.CloseWindow && a.Key(mods, key)
		},
		OnLink: a.linkOn(run.Host),
	}, nil)
}

// MachineTerminal makes the terminal of one of a machine's own shells, which
// no agent has either. ended runs once its window is gone, and changed as
// something else may have come to run in it: both on the main thread.
func (a *App) MachineTerminal(host, window string, ended, changed func()) *Term {
	return a.terminal(&Term{Window: window}, TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.MachineShellAttach(host, window) },
		Key: func(mods ui.Modifiers, key ui.Key) bool {
			if a.Key(mods, key) {
				return true
			}
			changed()
			return false
		},
		OnTitle: func(string) { a.Post(changed) },
		OnLink:  a.linkOn(host),
		Menu: func(l core.Link) []kit.MenuItem {
			if host != "" && core.IsPath(l.Text) { // this computer's file of that name is another
				l = core.Link{}
			}
			return append(a.textMenu(l), a.MenuItem("New Shell", keys.NewShell), a.MenuItem("Close Shell", keys.CloseWindow))
		},
	}, ended)
}

// linkOn follows a link in a terminal that's no agent's, on host.
func (a *App) linkOn(host string) func(core.Link) {
	return func(l core.Link) {
		if host != "" && core.IsPath(l.Text) {
			a.Hint("That's on "+host, "It can't be opened from here: "+l.Text)
			return
		}
		a.Follow(l, core.Click)
	}
}

// terminal makes t with o and what every one has.
func (a *App) terminal(t *Term, o TerminalOptions, ended func()) *Term {
	t.Status, t.Found, t.Copies = ui.NewSignal(TermStatus{}), ui.NewSignal(TermFind{}), ui.NewSignal(0)
	t.Link, t.Unsent = ui.NewSignal(""), ui.NewSignal(TermUnsent{})
	o.Dark, o.Size = a.TermIsDark(), a.TermSize.Peek()
	o.OnState = func(s TermStatus) {
		a.Post(func() {
			t.Shown = t.Shown || s.State == TermLive
			t.Status.Set(s)
			if s.State == TermEnded && ended != nil {
				ended()
			}
		})
	}
	o.OnFind = t.Found.Set
	o.OnUnsent = func(u TermUnsent) { a.Post(func() { t.Unsent.Set(u) }) }
	o.OnCopy = func() { t.Copies.Set(t.Copies.Peek() + 1) }
	o.OnHover = t.Link.Set
	o.OnZoom = a.ZoomTerm
	t.Terminal = a.opts.Terminal(o)
	t.SetFront(a.Core.Front())
	return t
}

// TermIsDark says whether terminals are dark now.
func (a *App) TermIsDark() bool { return a.Dark.Peek() || a.TermDark.Peek() }

// TermSize is the terminals' text size unless the user changed it. Code's
// follows it (code.FontAt).
const TermSize float32 = 13

// MinTermSize and MaxTermSize are how small and how large it gets.
const MinTermSize, MaxTermSize float32 = 7, 32

// ZoomTerm makes every terminal's text, and the code's in the editor and in
// what changed, larger or smaller by steps, or with 0 the usual size again,
// and remembers it.
func (a *App) ZoomTerm(steps int) {
	n := TermSize
	if steps != 0 {
		n = min(MaxTermSize, max(MinTermSize, a.TermSize.Peek()+float32(steps)))
	}
	if n != a.TermSize.Peek() {
		core.SetPref(a.Core, "terminal-size", n)
		a.TermSize.Set(n)
	}
}

// textMenu is what every terminal's context menu has after Copy, Paste,
// Select All and Clear. link is the one that was clicked.
func (a *App) textMenu(link core.Link) []kit.MenuItem {
	usual := a.MenuItem("Usual", keys.TextUsual)
	usual.Disabled = a.TermSize.Peek() == TermSize
	var out []kit.MenuItem
	if l := a.linkItems(link); len(l) > 0 {
		out = append(append(out, kit.MenuItem{}), l...)
	}
	return append(out, []kit.MenuItem{{}, a.MenuItem("Find…", keys.Find),
		{Text: "Text Size", Items: []kit.MenuItem{
			a.MenuItem("Larger", keys.TextLarger), a.MenuItem("Smaller", keys.TextSmaller), usual,
		}}, {}}...)
}

// termMenu is that of an agent's terminal, whose link it is.
func (a *App) termMenu(window string, link core.Link) []kit.MenuItem {
	agent, out := link.Agent, a.textMenu(link)
	if x := a.PeekAgent(agent); x != nil && x.Kind != "worker" && MainOf(agent) == agent { // a subagent has none of its own
		out = append(out, a.MenuItem("New Shell", keys.NewShell))
	}
	for _, t := range a.PeekTabs(agent).Tabs() {
		if t.ID == window && t.Window != nil && !t.Window.Agent {
			out = append(out, a.MenuItem("Close Shell", keys.CloseWindow))
		}
	}
	return out
}
