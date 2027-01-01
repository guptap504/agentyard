package app

import (
	"context"
	"errors"
	"net/url"
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Engine shows web pages for the browser pane (desktop/browser): Chromium,
// in processes of its own. It runs while it has a page, and ends soon after
// its last one closed. Its methods run on the main thread, but for Install.
type Engine interface {
	// Ready says whether pages can be opened now: nil, ErrNoEngine until it's
	// installed, or why this computer can't have it (ErrNoBrowser). It doesn't
	// block.
	Ready() error
	// Install downloads the engine and checks that it works here, which takes
	// a minute or so; say gets each step in plain words. It blocks.
	Install(ctx context.Context, say func(step string)) error
	// NewPage opens a page, starting the engine first if it doesn't run. It
	// returns at once: what comes of it is told to o.
	NewPage(o PageOptions) (Page, error)
	// SetDark tells the open pages which look the user prefers now.
	SetDark(on bool)
	// Restart ends the engine if it runs, as what it starts with changed: the
	// next page starts another.
	Restart()
	// KeepProfiles says which profiles (PageOptions.Profile) are still
	// somebody's: the others are deleted, once no page is open in them.
	KeepProfiles(names []string)
	// AllowAds has the ad blocker leave alone sites, and no others; done is
	// told once it does, or at once when none runs.
	AllowAds(sites []string, done func(error))
	// Close ends the engine with its pages.
	Close()
}

var (
	// ErrNoEngine: the engine isn't installed yet.
	ErrNoEngine = errors.New("the browser isn't installed yet")
	// ErrNoBrowser: there's no engine for this kind of computer.
	ErrNoBrowser = errors.New("the browser pane isn't on this kind of computer yet")
)

// Page is a loaded page. Its methods run on the main thread and don't block.
type Page interface {
	// View shows the page, filling its parent. Only one element shows it at a
	// time, but it may leave the window and come back: it keeps its state.
	View()
	Focus()
	// Slide says that what's beside the page begins to slide, and the page
	// ends up wider by so much, or narrower: it lays itself out once for it.
	Slide(by int)

	Load(url string)
	Back()
	Forward()
	Reload(ignoreCache bool)
	Stop()
	// Edit does one of Undo, Redo, Cut, Copy, Paste, PastePlain, SelectAll.
	Edit(what PageEdit)
	// Find marks text in the page and goes to the next match, or the one
	// before; "" ends it. OnFind tells how it goes.
	Find(text string, back bool)
	// Zoom sets the page's size: 1 is as made.
	Zoom(factor float64)
	// DevTools shows Chromium's developer tools, in a window of their own.
	DevTools()
	// Call makes a call of the DevTools protocol, of a page with Own: params
	// and the result are its JSON. done runs once, on the main thread.
	Call(method string, params []byte, done func(result []byte, err error))
	// Awake has the page paint, and so take part, though it isn't on screen.
	Awake(on bool)
	// Close frees the page and its processes. Nothing is told after it.
	Close()
}

// PageEdit is an editing command.
type PageEdit string

const (
	Undo       PageEdit = "undo"
	Redo       PageEdit = "redo"
	Cut        PageEdit = "cut"
	Copy       PageEdit = "copy"
	Paste      PageEdit = "paste"
	PastePlain PageEdit = "paste_plain"
	SelectAll  PageEdit = "select_all"
)

// PageState is what a page is at.
type PageState struct {
	URL, Title    string
	Loading       bool
	Back, Forward bool // there's a page to go to
	// Audible: it plays sound. Edited: the user typed in a form of it that
	// wasn't sent. Such a page isn't unloaded.
	Audible, Edited bool
	// InText: a text field of it has the keyboard.
	InText bool
	// Error is why URL didn't load, in plain words; "" while it's fine.
	Error string
	// Secure: it came over HTTPS with a good certificate.
	Secure bool
}

// PageOptions is what a page is made with. The functions run on the main
// thread; nil ones are for what isn't wanted.
type PageOptions struct {
	URL  string // http, https or about:blank
	Dark bool   // what the page is told the user prefers
	// Own names the agent whose page it is, "" for the user's: it shares its
	// cookies with that agent's others alone, and gets everything through
	// Proxy (name:secret@host:port).
	Own, Proxy string
	// Profile is where a page of the user's has its cookies and sign-ins, if
	// not with the others (App.BrowserProfile).
	Profile string

	OnState func(PageState) // each time something of it changed
	OnIcon  func(png []byte)
	// OnHover gets the link under the pointer, "" once there is none.
	OnHover func(url string)
	OnFind  func(TermFind)
	// OnZoom: Ctrl and the wheel ask for a larger page (1) or a smaller (-1).
	OnZoom func(steps int)
	// OnOpen gets a page this one opened: a link for a new tab or a window
	// from a script. It's made already and must be shown or closed; behind is
	// for one that opens without coming on screen (⌘-click). The caller takes
	// it with adopt, which gives it its own options.
	OnOpen func(url string, behind bool, adopt func(PageOptions) Page)
	// OnGone: its process ended (it crashed, or ran out of memory). Loading
	// it again takes a new Page.
	OnGone func(why string)
	// OnClose: a script closed the page (window.close). Close it. One that's
	// gone with the engine is OnGone's.
	OnClose func()
	// OnDownload tells how a download goes, again and again until it's Done
	// or has an Err.
	OnDownload func(Download)

	// Ask is a question of the page's (alert, confirm, prompt, leaving with
	// something unsaved, a server that wants a name and password). answer is
	// called once, from any goroutine.
	Ask func(q PageQuestion, answer func(ok bool, text, secret string))
	// Files picks files to upload; nil to answer cancels.
	Files func(title string, multiple, folder bool, answer func(paths []string))
	// Menu is the menu of a right click.
	Menu func(PageClick) []kit.MenuItem
	// Key sees each key first: true means the app took it (App.Key).
	Key func(mods ui.Modifiers, key ui.Key) bool
}

// PageQuestion is a question a page asks.
type PageQuestion struct {
	Kind  string // "alert", "confirm", "prompt", "leave", "login", "allow"
	From  string // the site that asks
	Text  string // of "allow", what the site wants to do: "read what you copied"
	First string // a prompt's first answer
}

// PageClick is what was right-clicked.
type PageClick struct {
	Link, Image                                 string // their addresses, or ""
	Selection                                   string
	Editable                                    bool
	CanUndo, CanRedo, CanCut, CanCopy, CanPaste bool
}

// Download is a file a page downloads, into the user's Downloads folder.
type Download struct {
	ID       int
	Name     string
	Path     string // once it's known
	Got, All int64  // bytes; All is 0 when it isn't known
	Done     bool
	Err      string
	Cancel   func()
}

// Engine is the browser's engine; ErrNoBrowser's stand-in where there's none.
func (a *App) Engine() Engine {
	if a.opts.Engine == nil {
		return noEngine{}
	}
	return a.opts.Engine
}

// OpenPage is an address to open in an agent's browser.
type OpenPage struct{ Agent, URL string }

// CanBrowse says whether an agent can have a browser pane here.
func (a *App) CanBrowse(agent string) bool {
	x := a.PeekAgent(agent)
	return x != nil && x.Kind != "worker" && !errors.Is(a.Engine().Ready(), ErrNoBrowser)
}

// BrowseLabel is what a menu calls Browse, beside the user's own browser.
const BrowseLabel = "Open in agentyard's browser"

// Browse opens an address in a new tab of an agent's browser: http and https
// only, as OpenLink.
func (a *App) Browse(agent, url string) {
	agent = MainOf(agent)
	a.ShowPane(agent, Browser)
	a.OpenPage.Set(&OpenPage{agent, url})
}

// linkItems is what the menu of a link to a page has. Its page goes to the
// browser of the first of agents that can have one.
func (a *App) linkItems(link string, agents ...string) []kit.MenuItem {
	if u, err := url.Parse(link); err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	out := []kit.MenuItem{{Text: "Open in your browser", Run: func() { a.OpenLink(link) }}}
	if i := slices.IndexFunc(agents, a.CanBrowse); i >= 0 {
		out = append(out, kit.MenuItem{Text: BrowseLabel, Run: func() { a.Browse(agents[i], link) }})
	}
	return append(out, kit.MenuItem{Text: "Copy the link", Run: func() { a.Copy(link) }})
}

// LinkMenu is the menu of a link in Markdown (markdown.Options.LinkMenu) that
// has to do with agents. A link that's no page's keeps the text's own menu.
func (a *App) LinkMenu(agents ...string) func(*ui.Menu, string) {
	return func(m *ui.Menu, link string) {
		kit.Menu(func() []kit.MenuItem { return a.linkItems(link, agents...) })(m)
	}
}

type noEngine struct{}

func (noEngine) Ready() error                                { return ErrNoBrowser }
func (noEngine) Install(context.Context, func(string)) error { return ErrNoBrowser }
func (noEngine) NewPage(PageOptions) (Page, error)           { return nil, ErrNoBrowser }
func (noEngine) SetDark(bool)                                {}
func (noEngine) Restart()                                    {}
func (noEngine) AllowAds(_ []string, done func(error))       { done(nil) }
func (noEngine) KeepProfiles([]string)                       {}
func (noEngine) Close()                                      {}
