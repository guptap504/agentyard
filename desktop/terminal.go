package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// newTerminal makes the shell's terminals. Package term, being built on its
// own branch, goes here: an adapter from app.TerminalOptions to term.Options,
// with Theme, Focus, Find and Close to the same.
func newTerminal(o app.TerminalOptions) app.Terminal {
	return &placeholder{o: o, theme: ui.NewSignal(o.Theme)}
}

type placeholder struct {
	o     app.TerminalOptions
	theme *ui.Signal[kit.TermColors]
	el    ui.Element
}

func (t *placeholder) View() {
	t.el = ui.Column().Label("Terminal").Focusable().Style(kit.Fill, s.Padding(12), s.Dynamic(func() s.Attr { return s.Background(t.theme.Get().Background) })).
		OnKey(func(e ui.KeyEvent) bool { return t.o.Key(e.Mods, e.Key) }).Children(func() {
		ui.Text("The terminal goes here once desktop/term is merged.").Style(kit.Mono, s.FontSize(t.o.Size), s.Dynamic(func() s.Attr { return s.TextColor(t.theme.Get().Foreground) }))
	})
}

func (t *placeholder) Focus()                    { t.el.Focus() }
func (t *placeholder) Find()                     {}
func (t *placeholder) SetTheme(c kit.TermColors) { t.theme.Set(c) }
func (t *placeholder) Close()                    {}
