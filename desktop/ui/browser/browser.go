// Package browser is an agent's browser tab: the web, on Chromium, beside its
// terminals. Its pages have tabs of their own, in a list at the right that
// can be searched, sorted into folders and put away, as people open dozens;
// they stay for the next start.
//
// A loaded page takes hundreds of megabytes, so few are: the one on screen,
// and for a while the ones before it (memory.go). The others are a line in
// the list, and load again when they're chosen.
//
// The engine is behind app.Engine. An agent opens pages here too, with its
// browser_* tools (agent.go), and has no way to the user's.
package browser

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return with(a, clock{time.Now, func(d time.Duration, fn func()) func() { t := time.AfterFunc(d, fn); return func() { t.Stop() } }})
}

// clock is the time, which tests move.
type clock struct {
	now   func() time.Time
	after func(d time.Duration, fn func()) (stop func())
}

func with(a *app.App, c clock) app.Feature {
	b := &browser{a: a, clock: c, files: openFiles(a.Core.BrowserDir()), all: map[string]*tabs{}, been: map[string]*history{}, views: map[string]int{},
		ready: ui.NewSignal(""), install: a.NewCall(), step: ui.NewSignal(""), asking: ui.NewSignal[*question](nil), downs: ui.NewSignalFunc[[]*download](nil, nil), naming: ui.NewSignal[*naming](nil)}
	return app.Feature{
		Name: "browser",
		Panes: map[app.Pane]app.PaneOf{app.Browser: {
			Title: "Browser", Words: "web internet page chromium chrome url site tabs", Icon: icon.Globe,
			View: b.view, Focus: b.focus, Do: b.do, MayClose: b.mayClose,
			Missing: func() bool { return errors.Is(a.Engine().Ready(), app.ErrNoBrowser) },
		}},
		Overlay:  b.dialogs,
		Screens:  map[app.Kind]app.Screen{app.Browsing: {Title: "Browser", Body: b.settings}},
		Asks:     []app.Request{app.Asked(b.asking), app.Asked(b.naming)},
		Commands: b.commands,
		Sheet:    b.sheet,
		Start: func() {
			b.look()
			b.profiles()
			app.On(a, func(core.PrefsChanged) { b.profiles() })
			if b.ready.Peek() != noBrowser {
				a.Core.Browse(b.serve)
			}
			app.On(a, func(e core.SnapshotChanged) { b.dropGone(e.Snapshot) })
		},
		Ended: b.agentEnded,
		Discard: func(agent string) {
			b.of(agent).clear()
			a.ForgetBrowser(agent)
		},
		Profiles: b.profiles,
		Quit:     func(bool) { b.quit() },
	}
}

// browser is every agent's. All of it is the main thread's.
type browser struct {
	a     *app.App
	clock clock
	files *files
	all   map[string]*tabs
	views map[string]int      // the views of each agent's pane there are in the window
	been  map[string]*history // by profile, read when it's needed: past()
	ids   int

	pages []*page // those loaded
	on    *tab    // the one on screen
	timer func()  // stops the wait for the next page to let go of; nil: there's none

	ready   *ui.Signal[string] // why no page can be loaded, "" when they can (noEngine, noBrowser or a text)
	install *app.Call
	step    *ui.Signal[string]
	cancel  context.CancelFunc

	asking  *ui.Signal[*question]
	naming  *ui.Signal[*naming]
	downs   *ui.Signal[[]*download] // of this run of the app, the newest first
	getting bool                    // the ad blocker is downloaded (ads.go)
	turns   sync.Map                // of each agent's calls: one at a time (chan struct{})
	ended   bool
	swept   bool // the files of agents removed while the app was closed are gone
}

// of is an agent's tabs.
func (b *browser) of(agent string) *tabs {
	s := b.all[agent]
	if s == nil {
		s = newTabs(b, agent)
		b.all[agent] = s
	}
	return s
}

const noEngine, noBrowser = "\x00engine", "\x00browser"

// look asks whether pages can be loaded.
func (b *browser) look() {
	switch err := b.a.Engine().Ready(); {
	case err == nil:
		b.ready.Set("")
	case errors.Is(err, app.ErrNoEngine):
		b.ready.Set(noEngine)
	case errors.Is(err, app.ErrNoBrowser):
		b.ready.Set(noBrowser)
	default:
		b.ready.Set(err.Error())
	}
}

// onScreen are the tabs of the agent whose pane shows, or nil.
func (b *browser) onScreen() *tabs {
	v := b.a.View.Peek()
	if v.Kind != app.Agent || b.a.PeekTabs(v.Agent).Pane != app.Browser || b.views[v.Agent] == 0 {
		return nil
	}
	return b.of(v.Agent)
}

// update follows what's on screen: its page is loaded, others are let go of,
// and what it asks shows.
func (b *browser) update() {
	if b.ended {
		return
	}
	var on *tab
	if s := b.onScreen(); s != nil {
		on = s.shown.Peek()
	}
	if on != b.on {
		if b.on != nil {
			b.on.leave()
		}
		b.on = on
	}
	b.look()
	if on != nil && b.ready.Peek() == "" {
		b.load(on)
	}
	b.ask()
	b.tidy()
}

// ---- the pane

// do does the app's shortcuts that mean the page on screen, as from the menu
// bar too.
func (b *browser) do(agent string, act keys.Action) bool {
	switch act {
	case keys.Find:
		act = keys.PageFind
	case keys.TextLarger:
		act = keys.PageLarger
	case keys.TextSmaller:
		act = keys.PageSmaller
	case keys.TextUsual:
		act = keys.PageUsual
	default:
		return false
	}
	return b.of(agent).do(act)
}

// do does one of the pane's keys; false leaves it to the app.
func (s *tabs) do(act keys.Action) bool {
	t := s.shown.Peek()
	x := (*page)(nil)
	if t != nil {
		x = t.live.Peek()
	}
	switch act {
	case keys.PageNew:
		s.open("", nil)
		s.focus(toAddress)
	case keys.PageClose:
		// With no tab left it's the pane's turn; an empty one alone is none.
		all := s.all.Peek()
		if len(all) == 1 && all[0].empty() {
			s.close(all[0])
			all = nil
		}
		if len(all) == 0 {
			s.b.a.CloseTab(s.agent, app.Tab{Pane: app.Browser})
			return true
		}
		if t == nil {
			s.b.a.Hint("No tab is on screen", "Choose one in the list first.")
			return true
		}
		s.close(t)
		s.focus(toPage)
	case keys.PageReopen:
		s.reopen()
	case keys.PageNext:
		s.step(1)
	case keys.PagePrev:
		s.step(-1)
	case keys.PageAddress:
		s.focus(toAddress)
	case keys.PageReload, keys.PageReloadAll:
		s.reload(t, act == keys.PageReloadAll)
	case keys.PageBack:
		if x != nil && t.at.Peek().Back {
			x.Back()
		}
	case keys.PageForward:
		if x != nil && t.at.Peek().Forward {
			x.Forward()
		}
	case keys.PageFind:
		if x == nil {
			s.b.a.Hint("There's no page to search", "")
		} else if s.finding.Peek() {
			s.again.Set(s.again.Peek() + 1)
		} else {
			s.finding.Set(true)
		}
	case keys.PageLarger:
		s.zoom(t, 1)
	case keys.PageSmaller:
		s.zoom(t, -1)
	case keys.PageUsual:
		s.zoom(t, 0)
	case keys.PageTools:
		if x == nil {
			s.b.a.Hint("There's no page to look into", "")
		} else {
			x.DevTools()
		}
	default:
		return false
	}
	return true
}

// key sees each key pressed in a page first. The arrows with ⌘ and ⌘⌫ are the
// page's while it has the keyboard in a text field, as in the app's own.
func (s *tabs) key(mods ui.Modifiers, key ui.Key) bool {
	k := s.b.a.Keys
	if act := k.PageActionOf(mods, key); act != "" {
		return s.do(act)
	}
	if keys.TextKeeps(k.ActionOf(mods, key)) {
		if t := s.shown.Peek(); t != nil && t.at.Peek().InText {
			return false
		}
	}
	return s.b.a.Key(mods, key)
}

// goTo opens an address in the tab on screen, or a new one with none.
func (s *tabs) goTo(url string) {
	t := s.shown.Peek()
	if t == nil {
		s.open(url, nil)
		s.focus(toPage)
		return
	}
	s.stopFind()
	t.gone.Set("")
	if x := t.live.Peek(); x != nil {
		x.fresh = true
		x.Load(url)
	} else {
		at := t.at.Peek()
		if site(at.URL) != site(url) {
			t.picture(nil)
		}
		t.at.Set(app.PageState{URL: url})
	}
	s.save()
	s.b.update()
	s.focus(toPage)
}

func (s *tabs) reload(t *tab, all bool) {
	if t == nil || t.empty() {
		return
	}
	t.gone.Set("")
	if x := t.live.Peek(); x != nil {
		x.quiet, x.asked = false, 0
		x.Reload(all)
		return
	}
	s.b.update()
}

// zooms are the sizes a page can have, as other browsers'.
var zooms = []float64{0.25, 0.33, 0.5, 0.67, 0.75, 0.8, 0.9, 1, 1.1, 1.25, 1.5, 1.75, 2, 2.5, 3, 4, 5}

func (s *tabs) zoom(t *tab, by int) {
	if t == nil || t.empty() {
		s.b.a.Hint("There's no page to make larger or smaller", "")
		return
	}
	z := 1.0
	if by != 0 {
		i := slices.Index(zooms, t.zoom.Peek()) + by
		z = zooms[min(len(zooms)-1, max(0, i))]
	}
	t.zoom.Set(z)
	if x := t.live.Peek(); x != nil {
		x.Zoom(z)
	}
}

func (s *tabs) stopFind() {
	if !s.finding.Peek() {
		return
	}
	s.finding.Set(false)
	s.found.Set(app.TermFind{})
	if t := s.shown.Peek(); t != nil && t.live.Peek() != nil {
		t.live.Peek().Find("", false)
	}
}

// mayClose lets go of the pane's pages; the list of them stays.
func (b *browser) mayClose(agent string, done func()) {
	s := b.of(agent)
	end := func() {
		done()
		for _, t := range s.all.Peek() {
			b.free(t)
		}
		s.stopFind()
		b.update()
	}
	typed := slices.DeleteFunc(slices.Clone(s.all.Peek()), func(t *tab) bool { return !t.at.Peek().Edited || t.proxy != "" })
	if len(typed) == 0 {
		end()
		return
	}
	b.a.Confirm(app.Confirm{Title: "Close the browser?", Body: unsent(typed) + ", which is lost. The tabs themselves stay for the next time.", Action: "Close", Danger: true, Run: end})
}

// agentEnded closes the browser of an agent that stopped, or began again: its
// own pages for good, as what they were for is over, and the pane, whose tabs
// of the user's are back when it's opened again. One that stopped by itself
// leaves the user the page they're looking at.
func (b *browser) agentEnded(agent string, asked bool) {
	s := b.all[agent]
	if s == nil && !slices.Contains(b.a.PeekTabs(agent).Panes, app.Browser) {
		return
	}
	s = b.of(agent)
	s.close(s.owned()...)
	if on := s.shown.Peek(); asked || b.onScreen() != s || on == nil || on.empty() {
		b.a.CloseTab(agent, app.Tab{Pane: app.Browser})
	}
}

// unsent names tabs with text in them that wasn't sent.
func unsent(ts []*tab) string {
	var names []string
	for _, t := range ts[:min(3, len(ts))] {
		names = append(names, "“"+cut(title(t.at.Peek()), 80)+"”")
	}
	if n := len(ts) - 3; n > 0 {
		names = append(names, kit.Plural(n, "more tab"))
	}
	if len(ts) == 1 {
		return names[0] + " has text you typed and didn't send"
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last] + " have text you typed and didn't send"
}

func (b *browser) commands() []app.Command {
	v := b.a.View.Peek()
	if v.Kind != app.Agent || !b.a.CanBrowse(v.Agent) {
		return nil
	}
	v.Agent = app.MainOf(v.Agent)
	s := func() *tabs { b.a.ShowPane(v.Agent, app.Browser); return b.of(v.Agent) }
	out := []app.Command{{ID: "browser-new", Group: v.Agent, Title: "Browser: new tab", Words: "web page open internet url address", Icon: icon.Globe,
		Run: func() { s().do(keys.PageNew) }}}
	if len(b.of(v.Agent).all.Peek()) > 0 {
		out = append(out, app.Command{ID: "browser-find", Group: v.Agent, Title: "Browser: find a tab…", Words: "web page search list", Icon: icon.Search, Run: func() {
			x := s()
			x.hide(false)
			x.focus(toSearch)
		}})
	}
	return out
}

func (b *browser) sheet() []keys.Group {
	if errors.Is(b.a.Engine().Ready(), app.ErrNoBrowser) {
		return nil
	}
	k := func(as ...keys.Action) (out []string) {
		for _, a := range as {
			out = append(out, b.a.Keys.PageLabel(a))
		}
		return out
	}
	v := b.a.View.Peek()
	on := v.Kind == app.Agent && b.a.PeekTabs(v.Agent).Pane == app.Browser
	return []keys.Group{{Title: "Browser", Folded: !on, Items: []keys.Item{
		{Text: "While an agent's browser is on screen"},
		{Keys: k(keys.PageNew, keys.PageClose, keys.PageReopen), Text: "New tab, close it, open the closed one again"},
		{Keys: k(keys.PageNext, keys.PagePrev), Text: "Next, previous tab"},
		{Keys: k(keys.PageAddress), Text: "The address: type one, or what to search for (↑ ↓ choose a suggestion, Tab completes, Shift+Delete forgets a page)"},
		{Keys: k(keys.PageReload, keys.PageReloadAll), Text: "Load the page again; with nothing kept from before"},
		{Keys: k(keys.PageBack, keys.PageForward), Text: "Back, forward"},
		{Keys: k(keys.PageFind), Text: "Find on the page"},
		{Keys: k(keys.PageLarger, keys.PageSmaller, keys.PageUsual), Text: "Larger, smaller, the usual size"},
		{Keys: k(keys.PageTools), Text: "Developer tools"},
		{Keys: []string{"↑", "↓", "Enter"}, Text: "In the list of tabs: choose one and show it (← → fold and unfold a folder, Delete closes a tab, F2 renames a folder)"},
	}}}
}

// ---- the files

// saveAfter is how long changes wait to be written, for others to come.
const saveAfter = time.Second

// save has the tabs written soon.
func (s *tabs) save() {
	if s.due || s.b.ended {
		return
	}
	s.due = true
	s.b.clock.after(saveAfter, func() { s.b.a.Post(func() { s.write(false) }) })
}

// write writes them, now if the app ends.
func (s *tabs) write(now bool) {
	if !s.due {
		return
	}
	s.due = false
	s.version++
	n, f, agent := s.version, s.b.files, s.agent
	v, any := s.saved()
	put := func() error {
		if any {
			return f.write(agent, n, v)
		}
		return f.remove(agent, n)
	}
	if now {
		_ = put() // nobody is left to tell
		return
	}
	s.b.a.Act("Keeping "+agent+"'s browser tabs", put)
}

// dropGone forgets the tabs of agents that were removed. One of a machine
// that can't be heard, or isn't listed any more, may be back.
func (b *browser) dropGone(sn core.Snapshot) {
	if sn.Error != "" || sn.Daemon == nil {
		return
	}
	known := func(agent string) bool {
		if sn.Agent(agent) != nil {
			return true
		}
		_, host, far := strings.Cut(agent, "@")
		return far && !slices.ContainsFunc(sn.Links, func(l control.LinkInfo) bool {
			return l.Host == host && l.Up && b.clock.now().Sub(l.Since) > time.Minute // it told of its agents by then
		})
	}
	if !b.swept {
		b.swept = true
		for _, agent := range b.files.agents() {
			if b.all[agent] == nil && !known(agent) {
				b.a.Act("Forgetting "+agent+"'s browser tabs", func() error { return b.files.remove(agent, 0) })
			}
		}
	}
	for agent, s := range b.all {
		if !known(agent) {
			s.clear()
		}
	}
	b.a.ForgetBrowsers(known)
}

// profiles follows which profile each agent's browser has: a page of another
// is loaded again, and what was kept for one that's nobody's is deleted.
func (b *browser) profiles() {
	if b.ended {
		return
	}
	keep := b.a.BrowserProfiles()
	for _, x := range slices.Clone(b.pages) {
		if x.t != nil && !x.own() && x.profile != b.a.BrowserProfile(x.t.s.agent) {
			b.free(x.t)
		}
	}
	for _, name := range b.files.histories() {
		if h := b.been[name]; h == nil && !slices.Contains(keep, name) {
			b.a.Act("Forgetting a browser's history", func() error { return b.files.keep(name, 0, savedHistory{}) })
		}
	}
	for name, h := range b.been {
		if name != "" && !slices.Contains(keep, name) {
			clear(h.pages)
			h.dirty = true
			h.write(false)
			delete(b.been, name)
		}
	}
	b.a.Engine().KeepProfiles(keep)
	b.update()
}

// clear is what's left once the agent is gone: nothing, and no file.
func (s *tabs) clear() {
	if len(s.all.Peek()) == 0 && len(s.folders.Peek()) == 0 && !s.hidden.Peek() && s.width.Peek() == usualWidth && len(s.closed) == 0 {
		return
	}
	for _, t := range s.all.Peek() {
		s.b.free(t)
	}
	s.stopFind()
	s.closed = nil
	s.shown.Set(nil)
	s.all.Set(nil)
	s.folders.Set(nil)
	s.hidden.Set(false)
	s.width.Set(usualWidth)
	s.search.Set("")
	s.due = true
	s.write(false)
	s.b.update()
}

// quit writes what isn't yet. The pages go with the engine.
func (b *browser) quit() {
	b.ended = true
	if b.timer != nil {
		b.timer()
	}
	for _, s := range b.all {
		s.write(true)
	}
	for _, h := range b.been {
		h.write(true)
	}
}
