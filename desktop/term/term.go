// Package term is the desktop app's terminal: one window of an agent's Rex
// session, drawn by Ghostty's terminal library through MyGo's terminal
// plugin (third_party/mygo, with our patches).
//
//	t, err := term.New(term.Options{
//		Target: func(ctx context.Context) (term.Target, error) { … }, // where the window is now
//		Dark:   true,
//		AppKey: func(mods ui.Modifiers, key ui.Key) bool { … },        // the app's shortcuts first
//		OnLink: func(url string) { … },                               // a link was ⌘-clicked
//	})
//	…
//	t.View().Focus() // in a view function: fills its box
//	…
//	t.Close()
//
// It attaches once its first view knows its size (internal/rexattach), and
// attaches again by itself, with a growing wait, when the connection
// drops: Rex sends the whole terminal then, its scrollback, images and
// modes with it, and until then what it showed stays. Once the window's
// program exits or the window closes it is over (Ended); showing it again,
// or Retry, tries once more.
//
// Only a terminal on screen holds its window and gives it its size: Rex
// keeps one size for all who look, and who holds the window is how the
// daemon knows you're at it. A view on screen does that by itself
// (SetShown). Off screen a terminal goes on following its program.
//
// Methods are safe from any goroutine but View and Focus, which are the
// main thread's. AppKey, OnLink, OnPath, OnFind, OnCopy, OnZoom and ContextMenu are
// called on the main thread; OnTitle, OnState, OnBell and OnNotify one at a
// time from a goroutine of the terminal: change signals there with
// ui.Context.Post.
//
// The library, libghostty-vt, comes from `go run ./term/natives` in the
// desktop folder, or beside the packaged app; New fails without it.
package term

import (
	"context"
	"errors"
	"io"
	"runtime"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/rexattach"
)

// Target is a window of a Rex session: the server's address, the session
// by ID (or by label, Session, without one), and the window's ID or label.
type Target struct {
	Addr, SessionID, Session, Window string
	// Asks: its program may be asking something, so what was typed before the
	// window showed isn't typed into it, only told (OnUnsent).
	Asks bool
}

// State is how the terminal is connected to its window.
type State int

const (
	Connecting State = iota // the first attach, or one after Ended
	Live                    // the window shows
	Retrying                // the connection dropped, or can't be made: it tries again
	Ended                   // the program exited or the window closed
)

// Find is how a search goes: match Active of Count, 1 the newest (0: none
// yet), and whether more of the history is still to be searched.
type Find struct {
	Query         string
	Active, Count int
	Searching     bool
}

// Options are a terminal's. Target is required.
type Options struct {
	// Target says where the window is, before each attach: an agent that
	// started again has another session, a machine another address.
	Target  func(ctx context.Context) (Target, error)
	Version string // agentyard's, shown to Rex

	Dark     bool    // the dark colors (SetTheme)
	FontSize float32 // 0: 13

	// AppKey sees each key press first and says whether it was the app's:
	// the program never gets those.
	AppKey func(mods ui.Modifiers, key ui.Key) bool
	// OnLink gets a web or mail link (http, https, mailto) that was
	// ⌘-clicked (Ctrl elsewhere), for the app to open, or to ask first.
	// Nil opens it in the browser. Any other scheme is never opened.
	OnLink func(url string)
	// OnPath gets a file path that was ⌘-clicked, as printed (a :line:col
	// suffix too), and the program's folder ("" if unknown). The path is
	// one of the program's machine, which a sandboxed or remote agent does
	// not share: never open it on this one.
	OnPath func(path, dir string)
	// OnTitle gets the program's title each time it changes.
	OnTitle func(title string)
	// OnState gets the connection's changes, with why for people when it
	// is Retrying or Ended.
	OnState func(s State, reason string)
	OnFind  func(f Find)
	OnBell  func()
	// OnUnsent tells, once the window shows (again), that keys typed before
	// didn't get to it, and again when it's too late to Resend them.
	OnUnsent func(Unsent)
	// OnNotify gets a desktop notification a program asks for.
	OnNotify func(title, body string)
	// OnCopy tells that a program put text on the clipboard (OSC 52), as
	// only the terminal on screen can. Reads are never answered.
	OnCopy func()
	// OnHover gets the link under the pointer while one is, "" then: a
	// program can give a link a text that says another place.
	OnHover func(link string)
	// OnZoom gets the wheel with ⌘ (Ctrl elsewhere): steps up or down, for
	// the app to change every terminal's size (SetFontSize).
	OnZoom func(steps int)
	// ContextMenu adds items after the terminal's own; link is the web link
	// that was clicked, or "".
	ContextMenu func(m *ui.Menu, link string)
	// Typed sees what's typed into the window (rexattach.Typing.Keys).
	Typed func(b []byte)

	// Attach stands for rexattach.Attach in tests.
	Attach func(ctx context.Context, o rexattach.Options) (rexattach.Result, error)
}

// Terminal is a terminal on a Rex window. Close it when it's done with.
type Terminal struct {
	o    Options
	term *terminal.Terminal
	el   ui.Element // the view (main thread)

	cancel  context.CancelFunc
	done    chan struct{}
	sized   chan struct{} // closed once the view told its size
	resized chan struct{}
	retry   chan struct{}
	own     chan bool
	retheme chan *rexattach.Theme

	mu         sync.Mutex
	shown      bool
	views      int
	hidden     bool // SetShown said so: a view alone doesn't show it
	behind     bool // SetFront said so
	theme      *rexattach.Theme
	size       gridSize
	settle     *time.Timer
	state      State
	in         func([]byte) // types into the window; nil while none shows
	typist     io.Writer    // the last one it was, for typeEarly
	unsent     unsent
	title      string
	holding    bool // the view waits for a resize's redraw (hold)
	holdCap    *time.Timer
	holdQuiet  *time.Timer
	closed     bool
	attachedOK bool      // this attach showed its screen
	liveAt     time.Time // when it did
	early      early
}

type gridSize struct{ cols, rows, cellW, cellH int }

// New makes a terminal. It fails only without its library.
func New(o Options) (*Terminal, error) {
	if o.Target == nil {
		return nil, errors.New("term: no target")
	}
	if o.Attach == nil {
		o.Attach = rexattach.Attach
	}
	registerFonts()
	t := &Terminal{
		o: o, done: make(chan struct{}), sized: make(chan struct{}), resized: make(chan struct{}, 1),
		retry: make(chan struct{}, 1), own: make(chan bool, 1), retheme: make(chan *rexattach.Theme, 1),
		theme: rexTheme(o.Dark),
	}
	opts := terminal.Options{
		Conn: newConn(t), ResizeByConn: true, NoReplies: true, NoExitMessage: true,
		Font: font(o.FontSize), Theme: viewTheme(o.Dark), MinimumContrast: contrast(o.Dark),
		Padding: terminal.Padding{X: 8, Y: 5}, Scrollback: scrollback, OptionAsAlt: true,
		NoDefaultKeybinds: true, Keybinds: keybinds(runtime.GOOS), OnKey: t.key,
		NoClipboardWrite: true, // until it shows: OSC 52 is the terminal on screen's alone
		OpenLink:         t.open, ContextMenu: t.menu,
		OnTitle: t.setTitle, OnBell: o.OnBell, OnNotify: o.OnNotify,
		OnZoom: func(z terminal.Zoom) bool {
			if o.OnZoom != nil && z.Steps != 0 {
				o.OnZoom(z.Steps)
			}
			return true
		},
	}
	if o.OnHover != nil {
		opts.OnHoverLink = func(link string, _ bool, _ ui.Rect) { o.OnHover(link) }
	}
	if o.OnCopy != nil {
		opts.OnCopy = func(_ string, by terminal.CopySource) {
			if by == terminal.CopyProgram {
				o.OnCopy()
			}
		}
	}
	if o.OnFind != nil {
		opts.OnSearch = func(s terminal.SearchStatus) {
			o.OnFind(Find{Query: s.Text, Active: s.Selected, Count: s.Total, Searching: s.Searching})
		}
	}
	term, err := terminal.New(opts)
	if err != nil {
		return nil, err
	}
	t.term = term
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	go func() {
		if !crash.Run(func() { t.run(ctx) }) {
			t.setState(Ended, "agentyard hit a bug")
		}
	}()
	return t, nil
}

// scrollback is the history's bytes: rexattach.History lines of 250 cells.
const scrollback = 20 << 20

// View shows the terminal, filling its box: in one view at a time. While
// it's there the terminal is on screen (SetShown).
func (t *Terminal) View() ui.Element {
	el := terminal.View(t.term).Style(style.Width(style.Fill), style.Height(style.Fill)).Ref(&t.el)
	t.viewed(1)
	ui.OnCleanup(func() { t.viewed(-1) })
	return el
}

func (t *Terminal) viewed(n int) {
	t.mu.Lock()
	t.views += n
	on := t.views > 0 && !t.hidden
	t.mu.Unlock()
	t.show(on)
}

// Focus gives the terminal's view the keyboard.
func (t *Terminal) Focus() { t.el.Focus() }

// SetShown says whether the terminal is on screen, for an app that hides
// its view without taking it away; a view made while it's hidden doesn't
// show it. On screen it holds its window, sizes
// it, and lets programs write the clipboard (OSC 52); one that Ended or is
// waiting to try again does so now.
func (t *Terminal) SetShown(on bool) {
	t.mu.Lock()
	t.hidden = !on
	t.mu.Unlock()
	t.show(on)
}

// SetFront says whether the app is the one in front (it is, until this says
// otherwise). Behind, programs don't write the clipboard: the user copied
// something elsewhere, and doesn't see the note that it's gone.
func (t *Terminal) SetFront(on bool) {
	t.mu.Lock()
	t.behind = !on
	copies := on && t.shown
	t.mu.Unlock()
	t.term.SetNoClipboardWrite(!copies)
}

func (t *Terminal) show(on bool) {
	t.mu.Lock()
	if t.shown == on || t.closed {
		t.mu.Unlock()
		return
	}
	t.shown = on
	latest(t.own, on)
	t.term.Rest(!on)
	copies := on && !t.behind
	t.mu.Unlock()
	t.term.SetNoClipboardWrite(!copies)
	if on {
		t.Retry()
	}
}

// Retry attaches again now, if the terminal isn't attached.
func (t *Terminal) Retry() {
	t.mu.Lock()
	idle := t.state == Retrying || t.state == Ended
	t.mu.Unlock()
	if idle {
		latest(t.retry, struct{}{})
	}
}

// latest puts v in c, a channel of one, in place of what's there.
func latest[T any](c chan T, v T) {
	for {
		select {
		case c <- v:
			return
		default:
		}
		select {
		case <-c:
		default:
		}
	}
}

// SetTheme draws the terminal in the dark or the light colors, and has Rex
// answer programs' color queries from them.
func (t *Terminal) SetTheme(dark bool) {
	t.term.SetTheme(viewTheme(dark), nil)
	t.term.SetMinimumContrast(contrast(dark))
	th := rexTheme(dark)
	t.mu.Lock()
	t.theme = th
	latest(t.retheme, th)
	t.mu.Unlock()
}

// SetFontSize changes the text's size, in DIPs (0: 13).
func (t *Terminal) SetFontSize(size float32) { t.term.SetFont(font(size)) }

// Find highlights query's matches in the history and the screen, the
// newest first, whatever the case of ASCII letters; OnFind tells how it
// goes. "" ends it.
func (t *Terminal) Find(query string) { t.term.Search(query) }

// FindNext goes to the next match toward older output, FindPrevious to
// the one before, each wrapping around.
func (t *Terminal) FindNext()     { t.term.SearchNext() }
func (t *Terminal) FindPrevious() { t.term.SearchPrevious() }

// EndFind ends the search and its highlights.
func (t *Terminal) EndFind() { t.term.EndSearch() }

// Paste pastes text, bracketed when the program asks for that.
func (t *Terminal) Paste(text string) { t.term.Paste(text) }

// Selection is the selected text, "" without one.
func (t *Terminal) Selection() string { return t.term.Selection().Text }

// EditMenu adds Copy, Paste and Select All for this terminal to a menu.
func (t *Terminal) EditMenu(m *ui.Menu) { t.term.EditMenu(m) }

// Title is the program's title, Text the history and the screen as text.
func (t *Terminal) Title() string { return t.term.Title() }
func (t *Terminal) Text() string  { return t.term.Text() }

// State is how the terminal is connected now.
func (t *Terminal) State() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

// Close lets go of the window, which runs on in Rex, and frees the
// terminal. Done says when the attach has ended.
func (t *Terminal) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	for _, tm := range []*time.Timer{t.settle, t.holdCap, t.holdQuiet} {
		if tm != nil {
			tm.Stop()
		}
	}
	t.mu.Unlock()
	t.cancel()
	t.term.Close()
}

// Done is closed once the terminal was closed and its attach ended.
func (t *Terminal) Done() <-chan struct{} { return t.done }

func (t *Terminal) setTitle(s string) {
	t.mu.Lock()
	changed := s != t.title && !t.closed
	t.title = s
	t.mu.Unlock()
	if changed && t.o.OnTitle != nil {
		t.o.OnTitle(s)
	}
}

func (t *Terminal) setState(s State, reason string) {
	t.mu.Lock()
	changed := s != t.state || s == Retrying
	t.state = s
	if s == Ended {
		t.unsent = unsent{} // there's nothing to type into
	}
	closed := t.closed
	t.mu.Unlock()
	if changed && !closed && t.o.OnState != nil {
		t.o.OnState(s, reason)
	}
}
