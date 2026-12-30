package uitest

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Engine is a browser engine whose pages load nothing. A page is as the test
// says (Page.Set); Load, Back, Forward and Reload change its state as a real
// one would, which the app hears a little later.
type Engine struct {
	Missing error                                             // what Ready says
	Refuse  error                                             // what NewPage says, when it can't
	Slow    bool                                              // pages stay loading until Page.Loaded
	Titles  map[string]string                                 // by address; else "Page <address>"
	Setup   func(ctx context.Context, say func(string)) error // what Install does; nil: it works
	Pages   []*Page                                           // every page made
	Closed  bool
	Dark    bool

	Restarts int
	Allowed  []string // the sites of the last AllowAds
	Kept     []string // the profiles of the last KeepProfiles
	Deaf     error    // what comes of AllowAds

	Installs int

	mu   sync.Mutex
	post func(func())
}

func (e *Engine) Ready() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.Missing
}

func (e *Engine) Install(ctx context.Context, say func(string)) error {
	e.mu.Lock()
	e.Installs++
	e.mu.Unlock()
	if e.Setup != nil {
		if err := e.Setup(ctx, say); err != nil {
			return err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Missing = nil
	return nil
}

func (e *Engine) NewPage(o app.PageOptions) (app.Page, error) {
	if e.Missing != nil {
		return nil, e.Missing
	}
	if e.Refuse != nil {
		return nil, e.Refuse
	}
	p := e.page(o)
	p.Load(o.URL)
	return p, nil
}

func (e *Engine) page(o app.PageOptions) *Page {
	p := &Page{Options: o, engine: e, at: -1, Zoomed: 1}
	e.Pages = append(e.Pages, p)
	return p
}

func (e *Engine) SetDark(on bool) { e.Dark = on }

// Restart ends what's still open, as a page that downloads.
func (e *Engine) Restart() {
	e.Restarts++
	for _, p := range e.Live() {
		e.post(func() { p.Crash("The browser stopped.") })
	}
}

func (e *Engine) AllowAds(sites []string, done func(error)) {
	e.Allowed = sites
	e.post(func() { done(e.Deaf) })
}

func (e *Engine) KeepProfiles(names []string) { e.Kept = slices.Clone(names) }

func (e *Engine) Close() {
	e.Closed = true
	for _, p := range e.Live() {
		p.Close()
	}
}

// Live are the pages that aren't closed.
func (e *Engine) Live() []*Page {
	return slices.DeleteFunc(slices.Clone(e.Pages), func(p *Page) bool { return p.Closed })
}

// Page is one of its pages.
type Page struct {
	Options app.PageOptions
	State   app.PageState
	Did     []string // what the app had it do: "load <url>", "reload", "find <text>", "edit copy"…
	Zoomed  float64
	Focuses int
	Closed  bool
	Hangs   bool                                                 // Call gets no answer
	Woken   bool                                                 // Awake
	Calls   func(method, params string) (result []byte, e error) // what Call gets

	engine *Engine
	past   []string // where it was, and may go again
	at     int
	view   ui.TestWebView
	el     ui.Element
}

func (p *Page) View() {
	if p.Closed {
		panic("uitest: a closed page is shown")
	}
	p.el = ui.WebView(&p.view).Style(s.Grow(1), kit.Wide, s.MinHeight(0)).Label("Web page")
	ui.OnCleanup(func() { p.el = ui.Element{} })
}

func (p *Page) Focus() {
	p.Focuses++
	if p.el != (ui.Element{}) {
		p.el.Focus()
	}
}

func (p *Page) did(what string) {
	if p.Closed {
		panic("uitest: a closed page is told to " + what)
	}
	p.Did = append(p.Did, what)
}

// Set changes the page's state, and tells the app.
func (p *Page) Set(fn func(*app.PageState)) {
	fn(&p.State)
	p.tell()
}

func (p *Page) tell() {
	at := p.State
	p.engine.post(func() {
		if !p.Closed {
			p.Options.OnState(at)
		}
	})
}

func (p *Page) visit(url string) {
	p.State = app.PageState{URL: url, Loading: true, Back: p.at > 0, Forward: p.at+1 < len(p.past)}
	if !p.engine.Slow {
		p.arrive()
	}
}

func (p *Page) arrive() {
	p.State.Loading = false
	p.State.Secure = strings.HasPrefix(p.State.URL, "https:")
	if p.State.Title = p.engine.Titles[p.State.URL]; p.State.Title == "" {
		p.State.Title = "Page " + p.State.URL
	}
}

// Loaded ends its load.
func (p *Page) Loaded() { p.Set(func(*app.PageState) { p.arrive() }) }

func (p *Page) Load(url string) {
	p.did("load " + url)
	p.past = append(p.past[:p.at+1:p.at+1], url)
	p.at++
	p.visit(url)
	p.tell()
}

func (p *Page) step(by int) {
	if i := p.at + by; i >= 0 && i < len(p.past) {
		p.at = i
		p.visit(p.past[i])
		p.tell()
	}
}
func (p *Page) Back()        { p.did("back"); p.step(-1) }
func (p *Page) Forward()     { p.did("forward"); p.step(1) }
func (p *Page) Slide(by int) { p.did("slide " + strconv.Itoa(by)) }
func (p *Page) Stop()        { p.did("stop"); p.Loaded() }
func (p *Page) Reload(all bool) {
	p.did(map[bool]string{true: "reload all", false: "reload"}[all])
	p.visit(p.State.URL)
	p.tell()
}

func (p *Page) Edit(what app.PageEdit) { p.did("edit " + string(what)) }
func (p *Page) Find(text string, back bool) {
	p.did(map[bool]string{true: "find back ", false: "find "}[back] + text)
}
func (p *Page) Zoom(factor float64) { p.did("zoom"); p.Zoomed = factor }
func (p *Page) DevTools()           { p.did("devtools") }

// Call answers a DevTools call as Calls says, or with nothing.
func (p *Page) Call(method string, params []byte, done func([]byte, error)) {
	if p.Hangs {
		return
	}
	b, err := []byte("{}"), error(nil)
	if p.Calls != nil {
		b, err = p.Calls(method, string(params))
	}
	p.engine.post(func() { done(b, err) })
}

func (p *Page) Awake(on bool) { p.Woken = on }

// Close lets go of the page's view, and with it of the window it was in.
func (p *Page) Close() { p.did("close"); p.Closed, p.el = true, ui.Element{} }

// Crash ends the page's process.
func (p *Page) Crash(why string) { p.Options.OnGone(why) }

// Open has the page open another in a tab; nil when the app didn't take it.
func (p *Page) Open(url string, behind bool) *Page {
	var made *Page
	p.Options.OnOpen(url, behind, func(o app.PageOptions) app.Page {
		made = p.engine.page(o)
		made.Load(url)
		return made
	})
	return made
}

// Answer is what the app said to a question.
type Answer struct {
	Said, OK     bool
	Text, Secret string
}

// Ask has the page ask something.
func (p *Page) Ask(q app.PageQuestion) *Answer {
	a := &Answer{}
	p.Options.Ask(q, func(ok bool, text, secret string) {
		if a.Said {
			panic("uitest: a question was answered twice")
		}
		*a = Answer{true, ok, text, secret}
	})
	return a
}

// Key presses a key in the page, which keeps it unless the app takes it.
func (p *Page) Key(mods ui.Modifiers, key ui.Key) (taken bool) { return p.Options.Key(mods, key) }
