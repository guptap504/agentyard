package browser

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/browser/drive"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/wire"
)

// What an agent does in its browser: the browser_* tools, which come here
// from the daemon. Its pages are tabs like the user's, in a folder of their
// own, but with cookies of their own, and what they load comes through the
// daemon's proxy. An agent gets at those alone, never at the user's.
//
// Its pages stay loaded longer than the user's, as it may think for minutes
// between two looks, and work without being on screen.
const (
	keepOwn  = 3
	ownFor   = 10 * time.Minute
	awakeFor = 20 * time.Second // after each use, as what it started goes on
	maxOwn   = 30               // tabs

)

var ( // tests shorten them
	loadWait = 20 * time.Second
	stepWait = 45 * time.Second // of a whole call
	stuckFor = 3 * time.Second  // without a word, after one took too long
)

const ownFolder = "Opened by the agent"

// visit is one call.
type visit struct {
	b     *browser
	call  wire.BrowseCall
	t     *tab     // the page it's about
	notes []string // the main thread's: what else happened
	late  bool     // it took too long
}

// own says whether a page is its agent's, not the user's.
func (x *page) own() bool { return x.proxy != "" }

// serve does a call of an agent's, after those before it. It runs in a
// goroutine.
func (b *browser) serve(ctx context.Context, c wire.BrowseCall) (a wire.BrowseAnswer) {
	ctx, stop := context.WithTimeout(ctx, stepWait)
	defer stop()
	turn := make(chan struct{}, 1)
	if one, ok := b.turns.LoadOrStore(c.Agent, turn); ok {
		turn = one.(chan struct{})
	}
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return wire.BrowseAnswer{Error: "another call was still under way"}
	}
	v := &visit{b: b, call: c}
	text, picture, err := v.do(ctx)
	tell, end := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer end()
	_ = v.main(tell, func() error {
		v.late = errors.Is(err, context.DeadlineExceeded)
		a.Text = v.answer(text)
		if err != nil {
			a.Error = strings.TrimSuffix(why(err), ".")
			if n := v.said(); n != "" {
				a.Error += ". " + strings.TrimSuffix(n, ".")
			}
			a.Text = ""
		}
		v.leave()
		return nil
	})
	if a.Error == "" {
		a.Picture = picture
	}
	return a
}

func why(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "it took too long: the page may be busy. browser_read shows it as it is now"
	}
	return err.Error()
}

// main runs fn on the main thread and waits for it.
func (v *visit) main(ctx context.Context, fn func() error) error {
	done := make(chan error, 1)
	v.b.a.Post(func() {
		if ctx.Err() == nil {
			done <- fn()
		}
	})
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (v *visit) do(ctx context.Context) (text string, picture []byte, err error) {
	p := v.call.Params
	if err := v.main(ctx, v.start); err != nil {
		return "", nil, err
	}
	if err := v.unstick(ctx); err != nil {
		return "", nil, err
	}
	if err := v.settle(ctx, 0); err != nil {
		return "", nil, err
	}
	switch v.call.Method {
	case wire.MethodBrowserOpen:
		text, err = drive.Read(ctx, v, 0)
	case wire.MethodBrowserRead:
		switch p.As {
		case "", "outline":
			text, err = drive.Read(ctx, v, p.From)
		case "text":
			text, err = drive.Text(ctx, v, p.From)
		case "picture":
			picture, err = drive.Picture(ctx, v)
		case "console":
			text, _, err = drive.Console(ctx, v)
		default:
			err = errors.New("as is outline, text, picture or console")
		}
	case wire.MethodBrowserRun:
		if strings.TrimSpace(p.Script) == "" {
			return "", nil, errors.New("script is empty")
		}
		if text, err = drive.Run(ctx, v, p.Script); err == nil {
			err = v.settle(ctx, 50*time.Millisecond)
		}
	case wire.MethodBrowserAct:
		if err = v.act(ctx, p); err != nil || p.Do == wire.BrowseClose {
			return "", nil, err
		}
		if err = v.settle(ctx, 150*time.Millisecond); err == nil && p.Read {
			text, err = drive.Read(ctx, v, p.From)
		}
	default:
		err = errors.New("the app is older than " + v.call.Method)
	}
	if err == nil && p.As != "console" {
		err = v.errors(ctx)
	}
	return text, picture, err
}

// errors tells of new ones in the page's console.
func (v *visit) errors(ctx context.Context) error {
	_, n, err := drive.Console(ctx, v)
	if err != nil {
		return err
	}
	return v.main(ctx, func() error {
		x := v.t.live.Peek()
		if x == nil {
			return nil
		}
		if n > x.wrong {
			v.note(fmt.Sprintf("%s in the page's console: browser_read as console has them.", kit.Plural(n-x.wrong, "new error")))
		}
		x.wrong = n // fewer once it went to another page
		return nil
	})
}

// start finds the page, and has it be loaded and awake.
func (v *visit) start() error {
	b, p := v.b, v.call.Params
	b.look()
	switch b.ready.Peek() {
	case "":
	case noEngine:
		b.a.Beside(v.call.Agent, app.Browser)
		return errors.New("the browser isn't installed yet: the user can do that with a click, in your Browser tab in agentyard")
	case noBrowser:
		return errors.New("the user's computer can't have the browser yet")
	default:
		return errors.New(b.ready.Peek())
	}
	b.a.Beside(v.call.Agent, app.Browser)
	s := b.of(v.call.Agent)
	open := v.call.Method == wire.MethodBrowserOpen
	if open && !web(p.URL) {
		return errors.New("only web addresses can be opened")
	}
	mine := s.owned()
	switch i := slices.IndexFunc(mine, func(t *tab) bool { return t.id == p.Tab }); {
	case i >= 0:
		v.t = mine[i]
	case p.Tab != 0 && len(mine) > 0:
		return fmt.Errorf("you have no tab %d, only %s", p.Tab, names(mine))
	case p.Tab != 0 || !open && len(mine) == 0:
		return errors.New("you have no page open: open one with browser_open")
	case open:
		if len(mine) >= maxOwn {
			return fmt.Errorf("you have %d tabs open already: close some (browser_act close), or open this in one of them", len(mine))
		}
		v.t = s.newTab(app.PageState{URL: p.URL}, s.ownFolder())
		s.all.Set(append(slices.Clone(s.all.Peek()), v.t))
	case slices.Contains(mine, s.last):
		v.t = s.last
	default:
		v.t = mine[len(mine)-1]
	}
	t := v.t
	s.last, t.proxy = t, v.call.Proxy
	// The user sees what it does if they were looking at a page of its.
	if was := s.shown.Peek(); was == nil || was.proxy != "" {
		s.show(t)
	}
	x := t.live.Peek()
	if x != nil && x.proxy != t.proxy { // the daemon began again, and its proxy with it
		b.free(t)
		x = nil
	}
	switch {
	case open && p.Tab != 0 && x != nil:
		x.fresh = true
		x.Load(p.URL)
	case open && p.Tab != 0:
		t.at.Set(app.PageState{URL: p.URL})
	case !open && x == nil:
		v.note("The page had been put away, and was loaded again: what was typed in it is gone, and you may have to sign in again.")
	}
	return v.load()
}

// load has the page be loaded and awake, for this call.
func (v *visit) load() error {
	t := v.t
	x := t.live.Peek()
	if x == nil {
		t.gone.Set("")
		if v.b.load(t); t.live.Peek() == nil {
			return errors.New(cmp.Or(t.gone.Peek(), "the page couldn't be opened"))
		}
		x = t.live.Peek()
	}
	x.visit = v
	if x.doze != nil {
		x.doze()
		x.doze = nil
	}
	x.Awake(true)
	for _, q := range slices.Clone(x.questions) { // it asked while nobody was there
		v.asked(q.PageQuestion, func(ok bool, _, _ string) { q.answer(ok) })
	}
	return nil
}

// leave ends the visit. The page stays for a while.
func (v *visit) leave() {
	if v.t == nil {
		return
	}
	x := v.t.live.Peek()
	if x == nil || x.visit != v {
		return
	}
	x.stuck = v.late
	x.visit, x.left = nil, v.b.clock.now()
	x.doze = v.b.clock.after(awakeFor, func() {
		v.b.a.Post(func() {
			if x.visit == nil && !x.over {
				x.doze = nil
				x.Awake(false)
			}
		})
	})
	v.b.tidy()
}

// maxNotes keeps a page that asks again and again from filling the answer.
const maxNotes = 10

func (v *visit) note(text string) {
	switch n := len(v.notes); {
	case n < maxNotes:
		v.notes = append(v.notes, text)
	case n == maxNotes:
		v.notes = append(v.notes, "And more like that.")
	}
}

func (v *visit) said() string { return strings.Join(v.notes, " ") }

// asked answers a question of the page's, as nobody is there to.
func (v *visit) asked(q app.PageQuestion, reply func(ok bool, text, secret string)) {
	p := v.call.Params
	what := cut(kit.Calm(q.Text), 500)
	switch q.Kind {
	case "alert":
		v.note(fmt.Sprintf("The page said %q.", what))
		reply(true, "", "")
	case "leave":
		reply(true, "", "")
	case "confirm", "prompt":
		if p.Accept {
			v.note(fmt.Sprintf("The page asked %q, and got a yes.", what))
			reply(true, cmp.Or(p.Text, q.First), "")
			return
		}
		v.note(fmt.Sprintf("The page asked %q, and got a no: accept has it get a yes.", what))
		reply(false, "", "")
	case "login":
		v.note("The server asks for a name and password, which can't be given: put them in the address, as https://name:password@host/.")
		reply(false, "", "")
	default:
		v.note("The page wants to " + what + ", which it may not.")
		reply(false, "", "")
	}
}

// unstick loads the page again if it's busy for good, as with a script that
// never ends: it would answer no call any more.
func (v *visit) unstick(ctx context.Context) error {
	stuck := false
	if err := v.main(ctx, func() error {
		x := v.t.live.Peek()
		stuck = x != nil && x.stuck
		return nil
	}); err != nil || !stuck {
		return err
	}
	try, stop := context.WithTimeout(ctx, stuckFor)
	defer stop()
	if v.Call(try, "Runtime.evaluate", map[string]any{"expression": "1"}, nil) == nil {
		return nil
	}
	return v.main(ctx, func() error {
		v.b.free(v.t)
		v.note("The page didn't answer any more, so it was loaded again.")
		return v.load()
	})
}

// settle waits until the page doesn't load any more, for a while, having
// given what was just done a moment to start it.
func (v *visit) settle(ctx context.Context, first time.Duration) error {
	for end := time.Now().Add(loadWait); ; first = 50 * time.Millisecond {
		select {
		case <-time.After(first):
		case <-ctx.Done():
			return ctx.Err()
		}
		busy, wrong := false, false
		if err := v.main(ctx, func() error {
			x := v.t.live.Peek()
			if x == nil {
				return errors.New(cmp.Or(v.t.gone.Peek(), "the page was closed"))
			}
			at := v.t.at.Peek()
			busy, wrong = x.fresh || at.Loading, at.Error != ""
			return nil
		}); err != nil {
			return err
		}
		if busy && time.Now().Before(end) {
			continue
		}
		if !busy && !wrong {
			// Chromium ignores the mouse and keys until a page was painted.
			painted, stop := context.WithTimeout(ctx, 2*time.Second)
			_ = v.Call(painted, "Runtime.evaluate", map[string]any{"expression": "new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))", "awaitPromise": true}, nil)
			stop()
		}
		return ctx.Err()
	}
}

// Call is drive.Page's.
func (v *visit) Call(ctx context.Context, method string, params, result any) error {
	if params == nil {
		params = struct{}{}
	}
	b, err := json.Marshal(params)
	if err != nil {
		return err
	}
	type told struct {
		b   []byte
		err error
	}
	done := make(chan told, 1)
	if err := v.main(ctx, func() error {
		x := v.t.live.Peek()
		if x == nil {
			return errors.New(cmp.Or(v.t.gone.Peek(), "the page was closed"))
		}
		x.Page.Call(method, b, func(b []byte, err error) { done <- told{b, err} })
		return nil
	}); err != nil {
		return err
	}
	select {
	case r := <-done:
		if r.err != nil || result == nil {
			return r.err
		}
		return json.Unmarshal(r.b, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (v *visit) act(ctx context.Context, p wire.BrowseParams) error {
	needs := func(what string) error { return fmt.Errorf("%s needs %s", p.Do, what) }
	click := func(button string, times int) error {
		switch {
		case p.On != 0:
			return drive.Click(ctx, v, p.On, button, times)
		case p.X != nil && p.Y != nil:
			x, y, err := drive.Place(ctx, v, *p.X, *p.Y)
			if err != nil {
				return err
			}
			return drive.ClickAt(ctx, v, x, y, button, times)
		}
		return needs("on, the number of what to click, or x and y")
	}
	// keys has what on names get them.
	keys := func() error {
		if p.On == 0 {
			return nil
		}
		return v.Call(ctx, "DOM.focus", map[string]any{"backendNodeId": p.On}, nil)
	}
	switch p.Do {
	case wire.BrowseClick:
		return click("left", 1)
	case wire.BrowseDoubleClick:
		return click("left", 2)
	case wire.BrowseRightClick:
		return click("right", 1)
	case wire.BrowseHover:
		if p.On == 0 {
			return needs("on, the number of what to point at")
		}
		return drive.Hover(ctx, v, p.On)
	case wire.BrowseFill:
		if p.On == 0 {
			return needs("on, the number of the field")
		}
		return drive.Fill(ctx, v, p.On, p.Text)
	case wire.BrowseType, wire.BrowsePress:
		if p.Text == "" {
			return needs("text")
		}
		if err := keys(); err != nil {
			return err
		}
		if p.Do == wire.BrowsePress {
			return drive.Press(ctx, v, p.Text)
		}
		return drive.Type(ctx, v, p.Text)
	case wire.BrowseScroll:
		const by = 600
		to := map[string][2]float64{"down": {0, by}, "up": {0, -by}, "right": {by, 0}, "left": {-by, 0}}
		d, ok := to[p.Text]
		switch {
		case ok:
			return drive.Scroll(ctx, v, p.On, d[0], d[1])
		case p.On != 0 && p.Text == "":
			return drive.Hover(ctx, v, p.On)
		}
		return needs(`text "down", "up", "left" or "right", or on`)
	case wire.BrowseWait:
		most := time.Second
		if p.Text != "" {
			most = loadWait
		}
		return drive.Wait(ctx, v, p.Text, most)
	case wire.BrowseBack, wire.BrowseForward, wire.BrowseReload:
		return v.main(ctx, func() error {
			x, at := v.t.live.Peek(), v.t.at.Peek()
			switch {
			case x == nil:
				return errors.New("the page was closed")
			case p.Do == wire.BrowseReload:
				x.fresh = true
				x.Reload(false)
			case p.Do == wire.BrowseBack && at.Back:
				x.Back()
			case p.Do == wire.BrowseForward && at.Forward:
				x.Forward()
			default:
				return errors.New("there's no page to go " + p.Do + " to")
			}
			return nil
		})
	case wire.BrowseClose:
		return v.main(ctx, func() error { v.t.s.close(v.t); return nil })
	}
	return fmt.Errorf("do is one of %s", strings.Join(wire.BrowseActs, ", "))
}

// answer puts where the page is before what was read of it.
func (v *visit) answer(text string) string {
	if v.t == nil {
		return text
	}
	s := v.t.s
	var out []string
	others := slices.DeleteFunc(s.owned(), func(t *tab) bool { return t == v.t })
	if len(others) == len(s.owned()) {
		out = append(out, fmt.Sprintf("Closed tab %d.", v.t.id))
	} else {
		at := v.t.at.Peek()
		out = append(out, "Tab "+name(v.t)+" "+cut(at.URL, 2000))
		if at.Loading {
			out = append(out, "It's still loading.")
		}
		if at.Error != "" {
			out = append(out, at.Error)
		}
	}
	if len(others) > 0 {
		out = append(out, "Your other tabs: "+names(others))
	}
	if len(v.notes) > 0 {
		out = append(out, v.said())
	}
	if text != "" {
		out = append(out, "", text)
	}
	return strings.Join(out, "\n")
}

func name(t *tab) string { return fmt.Sprintf("%d %q", t.id, cut(title(t.at.Peek()), 80)) }

func names(ts []*tab) string {
	var out []string
	for _, t := range ts {
		out = append(out, name(t))
	}
	return strings.Join(out, ", ")
}

// owned are the agent's tabs.
func (s *tabs) owned() []*tab {
	return slices.DeleteFunc(slices.Clone(s.all.Peek()), func(t *tab) bool { return t.proxy == "" })
}

// ownFolder is the folder the agent's tabs open in, made when it's needed.
func (s *tabs) ownFolder() *folder {
	if !slices.Contains(s.folders.Peek(), s.mine) {
		s.mine = s.newFolder(ownFolder, true)
		s.folders.Set(append(slices.Clone(s.folders.Peek()), s.mine))
	}
	return s.mine
}

// noOwn takes the folder away with the last of them.
func (s *tabs) noOwn() {
	if s.mine != nil && !slices.ContainsFunc(s.all.Peek(), func(t *tab) bool { return t.folder.Peek() == s.mine }) {
		s.folders.Set(slices.DeleteFunc(slices.Clone(s.folders.Peek()), func(f *folder) bool { return f == s.mine }))
		s.mine = nil
	}
}
