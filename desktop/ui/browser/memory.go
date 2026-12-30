package browser

import (
	"fmt"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// What's loaded. The page on screen is, and besides it the keepLast that were
// on screen last, for keepFor: going back to one of those is at once, and has
// it as it was. The rest are closed, and load again when they're chosen. A
// page isn't closed while it plays sound, has something typed in it that
// wasn't sent, waits for an answer or downloads a file.
//
// It's one rule for all agents' browsers; the pages that an agent opened
// itself have theirs (agent.go). A pane that isn't on screen has none
// there: its page is one of the last.
const (
	keepLast = 2
	keepFor  = 5 * time.Minute
)

// page is a loaded one.
type page struct {
	app.Page            // nil until it's made
	t         *tab      // nil once its tab was closed, while a download goes on
	left      time.Time // when it was last on screen, or made
	fresh     bool      // its first load isn't done: its title isn't known
	busy      bool      // it wasn't to be closed, when last looked at
	loads     int       // downloads under way
	questions []*question
	asked     int    // questions since the user last loaded it
	quiet     bool   // the user wants no more of them
	over      bool   // it ended, or was closed
	profile   string // that it was loaded with (App.BrowserProfile), but for an agent's own page

	// Of an agent's own (agent.go):
	proxy   string       // what it goes through
	visit   *visit       // the call under way
	doze    func()       // stops the wait to have it rest
	stuck   bool         // the last call took too long
	wrong   int          // errors in its console that the agent was told of
	refused map[int]bool // downloads
}

// load loads a tab's page, unless it is, or is empty, or ended on screen.
func (b *browser) load(t *tab) {
	if t.live.Peek() != nil || t.empty() || t.gone.Peek() != "" {
		return
	}
	x := &page{t: t, fresh: true, left: b.clock.now(), proxy: t.proxy}
	if !x.own() {
		x.profile = b.a.BrowserProfile(t.s.agent)
	}
	made, err := b.a.Engine().NewPage(b.options(x, t.at.Peek().URL))
	if err != nil {
		if b.look(); b.ready.Peek() == "" {
			t.gone.Set("It couldn't be opened: " + err.Error() + ".")
		}
		return
	}
	b.made(x, made)
}

// made takes a page the engine made.
func (b *browser) made(x *page, made app.Page) {
	x.Page = made
	if x.over { // it ended as it was made
		made.Close()
		return
	}
	b.pages = append(b.pages, x)
	x.t.live.Set(x)
	if z := x.t.zoom.Peek(); z != 1 {
		made.Zoom(z)
	}
}

// leave notes that a tab's page is off screen now.
func (t *tab) leave() {
	if x := t.live.Peek(); x != nil {
		x.left = t.s.b.clock.now()
	}
}

// holds says that a page isn't to be closed.
func (x *page) holds() bool {
	if x.own() {
		return x.visit != nil || x.loads > 0
	}
	at := x.t.at.Peek()
	return at.Audible || at.Edited || x.loads > 0 || len(x.questions) > 0
}

// tidy closes the pages that needn't be loaded, and comes back when the next
// one is due. With none to close it waits for nothing.
func (b *browser) tidy() {
	now := b.clock.now()
	var idle []*page
	for _, x := range b.pages {
		if x.t == nil || x.t == b.on {
			continue
		}
		if x.holds() {
			x.busy = true
			continue
		}
		if x.busy { // a song ended: the next may start
			x.busy, x.left = false, now
		}
		idle = append(idle, x)
	}
	slices.SortStableFunc(idle, func(x, y *page) int { return y.left.Compare(x.left) })
	var next time.Duration
	n, own := 0, 0
	for _, x := range idle {
		left := keepFor - now.Sub(x.left)
		if x.own() {
			left = ownFor - now.Sub(x.left)
		}
		if left <= 0 || !x.fresh && (x.own() && own >= keepOwn || !x.own() && n >= keepLast) {
			b.free(x.t)
			continue
		}
		switch { // the tabs opened behind each get to load once, for their titles
		case x.own():
			own++
		case !x.fresh:
			n++
		}
		if next == 0 || left < next {
			next = left
		}
	}
	if b.timer != nil {
		b.timer()
		b.timer = nil
	}
	if next > 0 {
		b.timer = b.clock.after(next, func() { b.a.Post(b.tidy) })
	}
}

// free closes a tab's page, if it's loaded: the tab stays as it is. A page
// that downloads a file goes on out of sight until that's done.
func (b *browser) free(t *tab) {
	x := t.live.Peek()
	if x == nil {
		t.gone.Set("")
		return
	}
	b.unhook(x)
	b.let(x)
}

// let closes a page that no tab has, once its downloads are done.
func (b *browser) let(x *page) {
	if x.loads > 0 {
		b.pages = append(b.pages, x)
		return
	}
	x.over = true
	if x.Page != nil {
		x.Close()
	}
}

// unhook parts a page from its tab, which shows what's known of it.
func (b *browser) unhook(x *page) {
	t := x.t
	x.t = nil
	b.pages = slices.DeleteFunc(b.pages, func(y *page) bool { return y == x })
	for _, q := range x.questions {
		q.answer(false)
	}
	x.questions = nil
	t.asks.Set(false)
	t.live.Set(nil)
	t.gone.Set("")
	at := t.at.Peek()
	t.at.Set(app.PageState{URL: at.URL, Title: at.Title})
	b.ask()
}

// options are what the engine tells of a page, and asks.
func (b *browser) options(x *page, url string) app.PageOptions {
	a := b.a
	own := ""
	if x.own() {
		own = x.t.s.agent
	}
	return app.PageOptions{
		URL: url, Dark: a.Dark.Peek(), Own: own, Proxy: x.proxy, Profile: x.profile,
		OnState: func(at app.PageState) { x.state(at) },
		OnIcon: func(png []byte) {
			if x.t != nil {
				x.t.picture(png)
				x.t.s.save()
			}
		},
		OnHover: func(url string) {
			if x.t != nil && x.t == x.t.s.shown.Peek() {
				x.t.s.link.Set(url)
			}
		},
		OnZoom: func(steps int) {
			if x.t != nil {
				x.t.s.zoom(x.t, steps)
			}
		},
		OnFind: func(f app.TermFind) {
			if x.t != nil && x.t == x.t.s.shown.Peek() && x.t.s.finding.Peek() {
				x.t.s.found.Set(f)
			}
		},
		OnOpen: func(url string, behind bool, adopt func(app.PageOptions) app.Page) { b.opened(x, url, behind, adopt) },
		OnGone: func(why string) {
			switch {
			case x.over:
			case x.t != nil:
				x.ended("Its page ended: " + why + ". What was typed in it is lost.")
			default: // it was closed, and downloaded something
				b.lost(x)
			}
		},
		OnClose: func() {
			switch {
			case x.over || b.ended:
			case x.t == nil:
				b.lost(x)
			case x.t.from != nil && x.Page != nil: // as after a sign-in in a window of its own
				x.t.s.close(x.t)
			default:
				x.ended("The page closed itself.")
			}
		},
		OnDownload: func(d app.Download) { b.download(x, d) },
		Ask:        func(q app.PageQuestion, answer func(bool, string, string)) { b.asks(x, q, answer) },
		Files: func(title string, multiple, folder bool, answer func([]string)) {
			if x.visit != nil {
				x.visit.note("The page asked for a file to upload, which can't be given here.")
				answer(nil)
				return
			}
			app.Go(a, func() ([]string, error) {
				if folder {
					dir, err := a.Sys.PickFolder(title, "")
					if dir == "" || err != nil {
						return nil, err
					}
					return []string{dir}, nil
				}
				return a.Sys.PickFiles(title, "", multiple)
			}, func(paths []string, err error) {
				answer(paths)
				if err != nil {
					a.Fail("Choosing a file", err)
				}
			})
		},
		Menu: func(c app.PageClick) []kit.MenuItem {
			if x.t == nil || x.Page == nil {
				return nil
			}
			return x.menu(c)
		},
		Key: func(mods ui.Modifiers, key ui.Key) bool { return x.t != nil && x.t.s.key(mods, key) },
	}
}

// ended is a page whose process went. On screen its place says so, and
// loading it again is up to the user, as it may end again; off screen it
// loads when it's chosen.
func (x *page) ended(why string) {
	t := x.t
	b := t.s.b
	b.unhook(x)
	b.let(x)
	if t == t.s.shown.Peek() {
		t.gone.Set(why)
	}
	b.tidy()
}

// state takes what a page is at.
func (x *page) state(at app.PageState) {
	t := x.t
	if t == nil {
		return
	}
	was := t.at.Peek()
	at.Title, at.Error = calm(at.Title), kit.Calm(cut(at.Error, 500))
	if at.URL == "" || at.URL == "about:blank" && was.URL != "" {
		at.URL = was.URL
	} else if at.URL == "about:blank" {
		at.URL = ""
	}
	if at.Title == "" && at.URL == was.URL {
		at.Title = was.Title // it's on its way
	}
	if site(at.URL) != site(was.URL) {
		t.picture(nil)
	}
	if !at.Loading {
		x.fresh = false
	}
	if at == was {
		return
	}
	t.at.Set(at)
	t.note(at)
	if at.URL != was.URL || at.Title != was.Title {
		t.s.save()
	}
	t.s.b.tidy()
}

// opened takes a tab that a page opened. It comes on screen if the page is.
func (b *browser) opened(x *page, url string, behind bool, adopt func(app.PageOptions) app.Page) {
	if x.t == nil || b.ended {
		return
	}
	s := x.t.s
	if x.own() && len(s.owned()) >= maxOwn {
		return
	}
	if !web(url) {
		url = ""
	}
	t := s.newTab(app.PageState{URL: url}, x.t.folder.Peek())
	t.proxy = x.proxy
	n := &page{t: t, fresh: true, left: b.clock.now(), proxy: x.proxy, profile: x.profile}
	made := adopt(b.options(n, url))
	if made == nil {
		return
	}
	s.insert(t, x.t)
	b.made(n, made)
	if x.visit != nil {
		x.visit.note(fmt.Sprintf("It opened a new tab, %d.", t.id))
	}
	if behind || b.on != x.t {
		s.save()
		b.tidy()
		return
	}
	s.choose(t)
}
