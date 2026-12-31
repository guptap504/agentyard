package app

import (
	"net/url"
	"os"
	pathpkg "path"
	"regexp"
	"strconv"
	"strings"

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
	// OnLink gets a link and OnPath a file's path, as printed and with the
	// program's folder ("" unknown), that was ⌘-clicked (Ctrl elsewhere).
	OnLink func(url string)
	OnPath func(path, dir string)
	// OnCopy tells that a program put text on the clipboard.
	OnCopy func()
	// OnHover gets the link under the pointer, "" once there is none.
	OnHover func(link string)
	OnZoom  func(steps int)
	// Menu is what the app adds to its context menu, for the link that was
	// clicked ("" none); nil adds nothing.
	Menu func(link string) []kit.MenuItem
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
	t := &Term{Agent: agent, Window: window, Status: ui.NewSignal(TermStatus{}), Found: ui.NewSignal(TermFind{}), Copies: ui.NewSignal(0), Link: ui.NewSignal(""), Unsent: ui.NewSignal(TermUnsent{})}
	t.Terminal = a.opts.Terminal(TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.Attach(agent, window) },
		Dark:   a.TermIsDark(), Size: a.TermSize.Peek(),
		Key: a.Key,
		OnState: func(s TermStatus) {
			a.Post(func() {
				t.Shown = t.Shown || s.State == TermLive
				t.Status.Set(s)
				if s.State == TermEnded {
					a.Ended(agent, window)
				}
			})
		},
		OnFind:   t.Found.Set,
		OnUnsent: func(u TermUnsent) { a.Post(func() { t.Unsent.Set(u) }) },
		OnLink:   a.OpenLink,
		OnPath:   func(path, dir string) { a.openPath(agent, path, dir) },
		OnCopy:   func() { t.Copies.Set(t.Copies.Peek() + 1) },
		OnHover:  t.Link.Set,
		OnZoom:   a.ZoomTerm,
		Menu:     func(link string) []kit.MenuItem { return a.termMenu(agent, window, link) },
	})
	t.SetFront(a.Core.Front())
	return t
}

// SignInTerminal makes the terminal of a harness's sign-in. No agent has it:
// it's in no list of windows, and what's typed there is told to nobody.
func (a *App) SignInTerminal(run core.SignInRun) *Term {
	t := &Term{Window: run.Window, Status: ui.NewSignal(TermStatus{}), Found: ui.NewSignal(TermFind{}), Copies: ui.NewSignal(0), Link: ui.NewSignal(""), Unsent: ui.NewSignal(TermUnsent{})}
	t.Terminal = a.opts.Terminal(TerminalOptions{
		Attach: func() (core.Attach, error) { return a.Core.SignInAttach(run) },
		Dark:   a.TermIsDark(), Size: a.TermSize.Peek(),
		// Every key is the sign-in's, Esc too, but the one that leaves it.
		Key: func(mods ui.Modifiers, key ui.Key) bool {
			return a.Keys.ActionOf(mods, key) == keys.CloseWindow && a.Key(mods, key)
		},
		OnState: func(s TermStatus) {
			a.Post(func() {
				t.Shown = t.Shown || s.State == TermLive
				t.Status.Set(s)
			})
		},
		OnFind:   t.Found.Set,
		OnUnsent: func(u TermUnsent) { a.Post(func() { t.Unsent.Set(u) }) },
		OnLink:   a.OpenLink,
		OnPath:   func(string, string) {},
		OnCopy:   func() { t.Copies.Set(t.Copies.Peek() + 1) },
		OnHover:  t.Link.Set,
		OnZoom:   a.ZoomTerm,
	})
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

// termMenu is what a terminal's context menu has after Copy, Paste, Select
// All and Clear.
// link is the one that was clicked, or "".
func (a *App) termMenu(agent, window, link string) []kit.MenuItem {
	item := func(text string, act keys.Action) kit.MenuItem {
		mods, key := a.Keys.Of(act)
		return kit.MenuItem{Text: text, Mods: mods, Key: key, Run: func() { a.Do(act) }}
	}
	usual := item("Usual", keys.TextUsual)
	usual.Disabled = a.TermSize.Peek() == TermSize
	var out []kit.MenuItem
	if u, err := url.Parse(link); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		out = append(out, kit.MenuItem{}, kit.MenuItem{Text: "Open in your browser", Run: func() { a.OpenLink(link) }})
		if a.CanBrowse(agent) {
			out = append(out, kit.MenuItem{Text: BrowseLabel, Run: func() { a.Browse(agent, link) }})
		}
	}
	out = append(out, []kit.MenuItem{{}, item("Find…", keys.Find),
		{Text: "Text Size", Items: []kit.MenuItem{
			item("Larger", keys.TextLarger), item("Smaller", keys.TextSmaller), usual,
		}}, {}}...)
	if x := a.PeekAgent(agent); x != nil && x.Kind != "worker" {
		out = append(out, item("New Shell", keys.NewShell))
	}
	for _, t := range a.PeekTabs(agent).Tabs() {
		if t.ID == window && t.Window != nil && !t.Window.Agent {
			out = append(out, item("Close Shell", keys.CloseWindow))
		}
	}
	return out
}

// openPath shows a file that a program printed in the agent's editor, if
// it's one of the project's.
func (a *App) openPath(agent, path, dir string) {
	x := a.PeekAgent(agent)
	if !CanEdit(x) {
		return
	}
	home := ""
	if Host(x.Card) == "" {
		home, _ = os.UserHomeDir()
	}
	rel, line := projectFile(path, dir, *x.Path, home)
	if rel == "" {
		a.Toast(ui.Toast{ID: "hint", Title: "That file isn't in " + agent + "'s project", Description: path})
		return
	}
	agent = MainOf(agent)
	a.ShowPane(agent, Editor)
	a.OpenFile.Set(&OpenFile{Agent: agent, Path: rel, Line: line})
}

var lineSuffix = regexp.MustCompile(`^(.*?):(\d+)(?::\d+)?:?$`)

// homes are the usual places of a home folder.
var homes = regexp.MustCompile(`^(?:/home/[^/]+|/Users/[^/]+|/root|[A-Za-z]:/Users/[^/]+)/`)

// projectFile is a printed path, with a :line:column suffix or not, as one
// relative to the project's folder, or "" when it's outside it. dir is the
// program's folder ("" unknown: the project's), project the folder on its
// machine (~ for the home folder, whose path is home, "" when unknown); in a
// sandbox it's /workspace.
func projectFile(p, dir, project, home string) (rel string, line int) {
	if m := lineSuffix.FindStringSubmatch(p); m != nil {
		p = m[1]
		line, _ = strconv.Atoi(m[2])
	}
	slash := func(p string) string { return strings.ReplaceAll(p, `\`, "/") }
	windows := strings.Contains(project, `\`) || len(project) > 1 && project[1] == ':'
	if windows || strings.Contains(home, `\`) {
		p, dir, project, home = slash(p), slash(dir), slash(project), slash(home)
	}
	abs := func(p string) bool {
		return strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") || len(p) > 2 && p[1] == ':' && p[2] == '/'
	}
	if !abs(p) {
		if dir == "" || !abs(dir) {
			dir = "/workspace"
		}
		p = dir + "/" + p
	}
	p, project = pathpkg.Clean(p), pathpkg.Clean(project)
	roots := []string{"/workspace", project}
	if rest, ok := strings.CutPrefix(project, "~/"); ok {
		if home != "" {
			roots = append(roots, pathpkg.Join(home, rest))
		} else { // another machine: the home folder is one of the usual ones
			if h := homes.FindString(p); h != "" && strings.HasPrefix(p[len(h):]+"/", rest+"/") {
				roots = append(roots, h+rest)
			}
		}
	}
	for _, r := range roots {
		if rest, ok := strings.CutPrefix(p, strings.TrimSuffix(r, "/")+"/"); ok {
			return rest, line
		}
	}
	return "", 0
}
