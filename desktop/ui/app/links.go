package app

// Links and paths, wherever they show. core.Follow says what opens where;
// here is what the user sees of it.

import (
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/links"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// OpenLink opens a page in the user's browser: for links of our own.
func (a *App) OpenLink(url string) { a.Follow(core.Link{Text: url}, core.Click) }

// Follow does what a click on a link or path does, or a menu's item for it:
// it opens, or a word says why not.
func (a *App) Follow(l core.Link, how core.How) { a.follow(l, how, false, func() {}) }

// slowOpen is how long a click may take before it says that it's at work, as
// when a large file comes from another machine.
const slowOpen = 2 * time.Second

// follow is Follow; asked: the user has seen the link whole and said yes. done
// runs at the end, on the main thread.
func (a *App) follow(l core.Link, how core.How, asked bool, done func()) {
	const working = "link-working"
	slow := time.AfterFunc(slowOpen, func() {
		a.Post(func() { a.Toast(ui.Toast{ID: working, Title: "Opening it…", Description: l.Text, Timeout: -1}) })
	})
	Go(a, func() (core.Followed, error) { return a.Core.Follow(l, how) }, func(o core.Followed, err error) {
		if !slow.Stop() {
			a.CloseToast(working)
		}
		switch {
		case err != nil:
			a.Fail("Opening the link", err)
		case o.Ask != "" && !asked:
			a.askLink("Open this link in another app?", o.Ask, func(yes bool) {
				if yes {
					a.Act("Opening the link", func() error { return a.Core.OpenAsked(o.Ask) })
				}
				done()
			})
			return
		case o.Ask != "":
			a.Act("Opening the link", func() error { return a.Core.OpenAsked(o.Ask) })
		case o.Edit != nil:
			a.edit(*o.Edit)
		case o.Note != "":
			a.Hint(o.Note, o.Detail)
		}
		done()
	})
}

// edit shows a place in a file of a project in its editor.
func (a *App) edit(at core.EditAt) {
	if !CanEdit(a.PeekAgent(at.Agent)) {
		a.Hint("The editor can't open that", at.Path+" is in "+at.Agent+"'s project, which has no editor here.")
		return
	}
	agent := MainOf(at.Agent)
	a.ShowPane(agent, Editor)
	in := a.PeekPlace(agent)
	if in.Look != at.Look { // the folder, or what was looked at before
		in = Place{Agent: agent}
	}
	a.OpenFile.Set(&OpenFile{Agent: agent, In: in, Path: at.Path, Line: at.Line})
}

// askLink shows a link whole, in the system's dialog: nothing that an agent
// made can draw over that.
func (a *App) askLink(ask, link string, then func(yes bool)) {
	Go(a, func() (int, error) {
		return a.Sys.Ask(native.Question{Message: ask, Detail: link, Buttons: []string{"Open", "Cancel"}, Cancel: 1, Destructive: -1})
	}, func(i int, err error) {
		if err != nil {
			a.Fail("Opening the link", err)
		}
		then(err == nil && i == 0)
	})
}

// PageLink follows a link that was clicked on a page that agent made, in a web
// view. What the page shows of it may be anything, so it's asked about first;
// the page can't put up a second question while asking is true. Any goroutine.
func (a *App) PageLink(agent, raw string, asking *atomic.Bool) {
	if !asking.CompareAndSwap(false, true) {
		return
	}
	a.Post(func() {
		done := func() { asking.Store(false) }
		l, show := core.Link{Agent: agent, Text: raw}, raw
		switch {
		case len(raw) > 2048:
			a.Hint("That link isn't opened", "It's too long to show you whole first.")
			done()
			return
		case core.WebLink(raw) != "" || strings.HasPrefix(strings.ToLower(raw), "mailto:"):
			if u, err := url.Parse(raw); err == nil {
				l.Text = u.String() // what isn't plain ASCII shows escaped
				show = l.Text
			}
		case !core.IsPath(raw):
			a.follow(l, core.Click, false, done) // it asks, or says why not
			return
		}
		a.askLink("Open this link?", show, func(yes bool) {
			if !yes {
				done()
				return
			}
			a.follow(l, core.Click, true, done)
		})
	})
}

// Markdown completes o for a text that from.Agent wrote, in the folder
// from.Dir: what its links do, those of o.OnLink aside (true: it took one), and
// their menu, unless o has one. A path in its code is a link too. A page can
// also be opened in the browser of the first of from.Agent and others that has
// one.
func (a *App) Markdown(o *markdown.Options, from core.Link, others ...string) *markdown.Options {
	at := func(link string) core.Link { l := from; l.Text = link; return l }
	own := o.OnLink
	o.OnLink = func(link string) bool {
		if own != nil && own(link) {
			return true
		}
		if strings.HasPrefix(link, "#") {
			return false // a heading or a footnote of its own
		}
		a.Follow(at(link), core.Click)
		return true
	}
	if o.LinkMenu == nil {
		o.LinkMenu = a.LinkMenu(from, others...)
	}
	o.CodeLink = links.Code
	return o
}

// LinkMenu is the menu of a link in a text as Markdown has it.
func (a *App) LinkMenu(from core.Link, others ...string) func(*ui.Menu, string) {
	return func(m *ui.Menu, link string) {
		l := from
		l.Text = link
		kit.Menu(func() []kit.MenuItem { return a.linkItems(l, others...) })(m)
	}
}

// linkItems is what the menu of a link or a path has: everything it can be
// opened with.
func (a *App) linkItems(l core.Link, others ...string) []kit.MenuItem {
	item := func(text string, how core.How) kit.MenuItem {
		return kit.MenuItem{Text: text, Run: func() { a.Follow(l, how) }}
	}
	if web := core.WebLink(l.Text); web != "" {
		out := []kit.MenuItem{item("Open in your browser", core.Click)}
		agents := append([]string{l.Agent}, others...)
		if i := slices.IndexFunc(agents, a.CanBrowse); i >= 0 {
			out = append(out, kit.MenuItem{Text: BrowseLabel, Run: func() { a.Browse(agents[i], web) }})
		}
		return append(out, kit.MenuItem{Text: "Copy the link", Run: func() { a.Copy(web) }})
	}
	switch {
	case l.Text == "" || strings.HasPrefix(l.Text, "#"):
		return nil
	case !core.IsPath(l.Text):
		return []kit.MenuItem{item("Open the link", core.Click), {Text: "Copy the link", Run: func() { a.Copy(l.Text) }}}
	}
	out := []kit.MenuItem{item("Open in its default app", core.InApp)}
	x := a.PeekAgent(l.Agent)
	if CanEdit(x) && a.Core.InProject(l) {
		out = append(out, item("Open in the editor", core.InEditor))
	}
	if x == nil || Host(x.Card) == "" {
		out = append(out, item("Show in its folder", core.InFolder))
	}
	return append(out, kit.MenuItem{Text: "Copy the path", Run: func() { a.Copy(l.Text) }})
}
