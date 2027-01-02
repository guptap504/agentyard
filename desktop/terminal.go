package main

import (
	"context"
	"errors"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/term"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/rexattach"
)

// newTerminal makes the shell's terminals: package term's, on an agent's Rex
// window.
func newTerminal(o app.TerminalOptions) app.Terminal { return attachTerminal(o, nil) }

// attachTerminal is newTerminal with another attach than Rex's, for tests.
func attachTerminal(o app.TerminalOptions, attach func(context.Context, rexattach.Options) (rexattach.Result, error)) app.Terminal {
	w := &window{}
	opts := term.Options{
		Target: func(context.Context) (term.Target, error) {
			at, err := o.Attach()
			if err != nil {
				return term.Target{}, err
			}
			if !w.types(at.Typing) {
				return term.Target{}, errors.New("the terminal is closed")
			}
			return term.Target{Addr: at.Addr, SessionID: at.SessionID, Session: at.Session, Window: at.Window, Asks: at.Asks}, nil
		},
		Version: cli.Version, Dark: o.Dark, FontSize: o.Size, Typed: w.typed,
		AppKey: o.Key, OnTitle: o.OnTitle, OnCopy: o.OnCopy, OnHover: o.OnHover, OnZoom: o.OnZoom,
		OnState: func(s term.State, why string) {
			if o.OnState != nil {
				o.OnState(app.TermStatus{State: states[s], Why: why})
			}
		},
		OnUnsent: func(u term.Unsent) {
			if o.OnUnsent != nil {
				o.OnUnsent(app.TermUnsent(u))
			}
		},
		OnFind: func(f term.Find) {
			if o.OnFind != nil {
				o.OnFind(app.TermFind(f))
			}
		},
		Attach: attach,
	}
	link := func(l term.Link) core.Link { return core.Link{Text: l.Text, Or: l.Or, Dir: l.Dir} }
	if o.OnLink != nil {
		opts.OnLink = func(l term.Link) { o.OnLink(link(l)) }
	}
	if o.Menu != nil {
		opts.ContextMenu = func(m *ui.Menu, l term.Link) { kit.Menu(func() []kit.MenuItem { return o.Menu(link(l)) })(m) }
	}
	t, err := term.New(opts)
	if err != nil {
		return &noTerminal{err: err}
	}
	w.Terminal = t
	return w
}

var states = map[term.State]app.TermState{
	term.Connecting: app.TermConnecting, term.Live: app.TermLive, term.Retrying: app.TermRetrying, term.Ended: app.TermEnded,
}

// window is a terminal, and who hears what's typed in it.
type window struct {
	*term.Terminal

	mu     sync.Mutex
	typing *rexattach.Typing // nil for a shell's
	closed bool
}

// types has t hear the keys from now on, in place of the attach before's;
// false once the terminal is closed.
func (w *window) types(t *rexattach.Typing) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.typing != nil {
		w.typing.Close()
	}
	w.typing = t
	if w.closed && t != nil {
		t.Close()
	}
	return !w.closed
}

func (w *window) typed(b []byte) {
	w.mu.Lock()
	t := w.typing
	w.mu.Unlock()
	if t != nil {
		t.Keys(b)
	}
}

func (w *window) View()                { w.Terminal.View() }
func (w *window) SetDark(on bool)      { w.SetTheme(on) }
func (w *window) SetSize(size float32) { w.SetFontSize(size) }

func (w *window) Close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.types(nil)
	w.Terminal.Close()
}

// noTerminal stands where a terminal can't be made: its library is missing.
type noTerminal struct {
	err error
	el  ui.Element
}

func (t *noTerminal) View() {
	t.el = ui.Column().Focusable().Style(kit.Fill, s.Padding(24)).Children(func() {
		kit.Note(kit.Bad, icon.TriangleAlert, "The terminal can't start", t.err.Error()+". The agent runs on: agentyard open shows it in a terminal of yours. Installing agentyard again brings the missing part back.")
	})
}
func (t *noTerminal) Focus()          { t.el.Focus() }
func (t *noTerminal) SetShown(bool)   {}
func (t *noTerminal) SetFront(bool)   {}
func (t *noTerminal) SetDark(bool)    {}
func (t *noTerminal) SetSize(float32) {}
func (t *noTerminal) Find(string)     {}
func (t *noTerminal) FindNext()       {}
func (t *noTerminal) FindPrevious()   {}
func (t *noTerminal) Retry()          {}
func (t *noTerminal) Resend(bool)     {}
func (t *noTerminal) Close()          {}
