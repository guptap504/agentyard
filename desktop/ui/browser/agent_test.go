package browser_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/browser"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// asAgent has web's agent call a browser tool, and gives what it's told.
func (r *rig) asAgent(method string, p wire.BrowseParams) wire.BrowseAnswer {
	r.T.Helper()
	return r.wait(r.calls(context.Background(), "web", method, p))
}

func (r *rig) calls(ctx context.Context, agent, method string, p wire.BrowseParams) chan wire.BrowseAnswer {
	r.T.Helper()
	r.Until("the app takes agents' calls", func() bool { return r.Daemon.Do() != nil })
	out := make(chan wire.BrowseAnswer, 1)
	go func() {
		out <- r.Daemon.Do()(ctx, wire.BrowseCall{ID: "1", Agent: agent, Method: method, Params: p, Proxy: "agent:s@127.0.0.1:9"})
	}()
	return out
}

func (r *rig) wait(c chan wire.BrowseAnswer) (a wire.BrowseAnswer) {
	r.T.Helper()
	r.Until("the call is answered", func() bool {
		select {
		case a = <-c:
			return true
		default:
			return false
		}
	})
	return a
}

// tree answers the page's calls with one button, and keeps what was called.
func tree(p *uitest.Page, called *[]string) {
	p.Calls = func(method, params string) ([]byte, error) {
		*called = append(*called, method)
		switch method {
		case "Accessibility.getFullAXTree":
			v := func(s string) map[string]any { return map[string]any{"value": s} }
			b, _ := json.Marshal(map[string]any{"nodes": []any{
				map[string]any{"nodeId": "1", "childIds": []string{"2"}, "role": v("RootWebArea"), "name": v("x"), "backendDOMNodeId": 1},
				map[string]any{"nodeId": "2", "parentId": "1", "role": v("button"), "name": v("Buy"), "backendDOMNodeId": 7},
			}})
			return b, nil
		case "Runtime.evaluate":
			return []byte(`{"result":{"type":"number","value":42}}`), nil
		case "agentyard.console":
			return []byte(`{"Lines":["error: no such file"],"Lost":5,"Wrong":2}`), nil
		case "DOM.focus":
			return nil, errors.New("Element is not focusable")
		}
		return []byte("{}"), nil
	}
}

// An agent opens pages in tabs of its own: marked, with their own cookies and
// proxy, out of the user's way and never kept for the next start.
func TestAnAgentsPages(t *testing.T) {
	r := browse(t, uitest.Options{StateDir: t.TempDir()})
	mine := r.visit("https://mine.test/")
	if a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{}); !strings.Contains(a.Error, "no page open") {
		t.Errorf("the agent read the user's page: %+v", a)
	}
	a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://shop.test/"})
	if a.Error != "" || !strings.HasPrefix(a.Text, "Tab ") || !strings.Contains(a.Text, `"Page https://shop.test/" https://shop.test/`) {
		t.Fatalf("opened: %+v", a)
	}
	p := r.Engine.Pages[len(r.Engine.Pages)-1]
	if p.Options.Own != "web" || p.Options.Proxy == "" || mine.Options.Own != "" || mine.Options.Proxy != "" {
		t.Errorf("whose: %+v, the user's: %+v", p.Options.Own, mine.Options.Own)
	}
	if !p.Woken {
		t.Error("it sleeps, though nobody sees it")
	}
	r.Has("Opened by the agent")
	if at := r.address(); at != "https://mine.test/" {
		t.Errorf("it took the user's screen: %s", at)
	}
	var called []string
	tree(p, &called)
	told := ""
	if a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{}); !strings.Contains(a.Text, "[7]") || !strings.Contains(a.Text, "Buy") {
		t.Errorf("read: %+v", a)
	} else {
		told += a.Text
	}
	if a := r.asAgent(wire.MethodBrowserRun, wire.BrowseParams{Script: "6*7"}); !strings.HasSuffix(a.Text, "\n\n42") {
		t.Errorf("run: %+v", a)
	} else {
		told += a.Text
	}
	if a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{As: "console"}); !strings.Contains(a.Text, "… 5 lines before these\nerror: no such file") {
		t.Errorf("console: %+v", a)
	}
	if n := strings.Count(told, "2 new errors in the page's console"); n != 1 {
		t.Errorf("told %d times of the errors", n)
	}
	for _, bad := range []struct {
		method string
		p      wire.BrowseParams
		want   string
	}{
		{wire.MethodBrowserOpen, wire.BrowseParams{URL: "file:///etc/passwd"}, "only web addresses"},
		{wire.MethodBrowserRead, wire.BrowseParams{Tab: 9999}, "you have no tab 9999, only"},
		{wire.MethodBrowserRead, wire.BrowseParams{As: "video"}, "outline, text, picture or console"},
		{wire.MethodBrowserRun, wire.BrowseParams{}, "script is empty"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "dance"}, "do is one of click"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "click"}, "click needs on"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "fill", Text: "x"}, "fill needs on"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "press"}, "press needs text"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "press", On: 7, Text: "Enter"}, "not focusable"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "scroll", Text: "sideways"}, "scroll needs"},
		{wire.MethodBrowserAct, wire.BrowseParams{Do: "back"}, "no page to go back to"},
		{"browser_fly", wire.BrowseParams{}, "older than browser_fly"},
	} {
		if a := r.asAgent(bad.method, bad.p); !strings.Contains(a.Error, bad.want) || a.Text != "" {
			t.Errorf("%s %+v: %+v", bad.method, bad.p, a)
		}
	}
	// A page it opens is the agent's too.
	pop := p.Open("https://shop.test/pop", false)
	r.Settle()
	if pop == nil || pop.Options.Own != "web" {
		t.Errorf("a page's own page: %+v", pop)
	}
	// Nothing of it is written, and the folder goes with the last one.
	r.Pass(browser.SaveAfter)
	var text string
	r.Until("the tabs are written", func() bool {
		b, _ := os.ReadFile(filepath.Join(r.Core.StateDir(), "browser", "tabs-web.json"))
		text = string(b)
		return text != ""
	})
	if !strings.Contains(text, "mine.test") || strings.Contains(text, "shop.test") || strings.Contains(text, "Opened by the agent") {
		t.Errorf("kept: %s", text)
	}
	a = r.asAgent(wire.MethodBrowserAct, wire.BrowseParams{Do: "close"})
	if !strings.HasPrefix(a.Text, "Closed tab ") || !strings.Contains(a.Text, "Your other tabs: ") || !p.Closed {
		t.Errorf("closed: %+v", a)
	}
	if a = r.asAgent(wire.MethodBrowserAct, wire.BrowseParams{Do: "close"}); a.Error != "" || strings.Contains(a.Text, "other tabs") {
		t.Errorf("closed the last: %+v", a)
	}
	r.Hasnt("Opened by the agent")
}

// What a page asks while its agent uses it is answered, and told.
func TestAnAgentsPageAsks(t *testing.T) {
	r := browse(t)
	r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://shop.test/"})
	p := r.Engine.Pages[0]
	var answers []*uitest.Answer
	first := true // a download told of again is stopped already
	p.Calls = func(method, _ string) ([]byte, error) {
		if method == "Input.insertText" {
			for _, q := range []app.PageQuestion{{Kind: "alert", Text: "Saved"}, {Kind: "confirm", Text: "Delete it?"}, {Kind: "login", From: "shop.test"}, {Kind: "allow", Text: "read what you copied"}} {
				answers = append(answers, p.Ask(q))
			}
			stopped := false
			p.Options.OnDownload(app.Download{ID: 3, Name: "setup.exe", Cancel: func() { stopped = true }})
			p.Options.OnDownload(app.Download{ID: 3, Name: "setup.exe", Err: "stopped"})
			if !stopped && first {
				t.Error("a download went on")
			}
			first = false
			p.Options.Files("Choose", false, false, func(paths []string) {
				if paths != nil {
					t.Errorf("files: %v", paths)
				}
			})
		}
		return []byte("{}"), nil
	}
	a := r.asAgent(wire.MethodBrowserAct, wire.BrowseParams{Do: "type", Text: "x"})
	for _, want := range []string{`The page said "Saved".`, `asked "Delete it?", and got a no`, "name and password", "read what you copied, which it may not", `download "setup.exe", which was stopped`, "file to upload"} {
		if !strings.Contains(a.Text, want) {
			t.Errorf("no %q in %s", want, a.Text)
		}
	}
	for i, ok := range []bool{true, false, false, false} {
		if !answers[i].Said || answers[i].OK != ok {
			t.Errorf("answer %d: %+v", i, answers[i])
		}
	}
	answers = nil
	if a = r.asAgent(wire.MethodBrowserAct, wire.BrowseParams{Do: "type", Text: "x", Accept: true}); !answers[1].OK || !strings.Contains(a.Text, "got a yes") {
		t.Errorf("accepted: %+v, %s", answers[1], a.Text)
	}
	// Asked with the user there and no call: it's the user's to answer. What
	// nobody answered gets a no at the next call.
	q := p.Ask(app.PageQuestion{Kind: "confirm", Text: "Still there?"})
	r.Settle()
	if q.Said {
		t.Error("answered for the user")
	}
	r.Has("Still there?")
	if a = r.asAgent(wire.MethodBrowserAct, wire.BrowseParams{Do: "wait"}); !q.Said || q.OK || !strings.Contains(a.Text, "Still there?") {
		t.Errorf("left: %+v, %s", q, a.Text)
	}
	r.Hasnt("Still there?")
}

// An agent's pages stay a while for it, awake only as it uses them.
func TestAnAgentsPagesRest(t *testing.T) {
	r := browse(t)
	for i := range 6 {
		r.Pass(time.Second)
		if a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: fmt.Sprintf("https://%d.test/", i)}); a.Error != "" {
			t.Fatal(a.Error)
		}
	}
	first, last := r.Engine.Pages[0], r.Engine.Pages[5]
	if n := len(r.Engine.Live()); n != 4 || !first.Closed { // the one on screen, and three
		t.Errorf("%d are loaded", n)
	}
	r.Pass(30 * time.Second)
	if last.Woken || last.Closed {
		t.Errorf("after a while: awake %v, closed %v", last.Woken, last.Closed)
	}
	r.App.CloseTab("web", app.Tab{Pane: app.Browser})
	r.Settle()
	if n := len(r.Engine.Live()); n != 0 {
		t.Errorf("%d are loaded with the pane closed", n)
	}
	// It goes on where it was, in a pane that's there again.
	a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{})
	if a.Error != "" || !strings.Contains(a.Text, "https://5.test/") || !strings.Contains(a.Text, "loaded again") {
		t.Errorf("read again: %+v", a)
	}
	live := r.Engine.Live()
	live[0].Crash("it ran out of memory")
	r.Settle()
	if a = r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{}); a.Error != "" || !strings.Contains(a.Text, "loaded again") {
		t.Errorf("after a crash: %+v", a)
	}
}

// Calls end: given up by who asked, with a page that never loads, and one
// after another.
func TestAnAgentsCallsEnd(t *testing.T) {
	r := browse(t)
	r.Engine.Slow = true
	ctx, stop := context.WithCancel(context.Background())
	first := r.calls(ctx, "web", wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://slow.test/"})
	r.Until("it opens", func() bool { return len(r.Engine.Pages) == 1 })
	second := r.calls(context.Background(), "web", wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://next.test/"})
	r.Settle()
	if n := len(r.Engine.Pages); n != 1 {
		t.Errorf("both at once: %d", n)
	}
	stop()
	if a := r.wait(first); a.Error == "" {
		t.Errorf("given up: %+v", a)
	}
	r.Until("the next one", func() bool { return len(r.Engine.Pages) == 2 })
	r.Engine.Pages[1].Crash("it crashed")
	if a := r.wait(second); !strings.Contains(a.Error, "it crashed") && !strings.Contains(a.Error, "closed") {
		t.Errorf("crashed as it loaded: %+v", a)
	}
}

func TestAnAgentWithNoEngine(t *testing.T) {
	r := start(t)
	r.Engine.Missing = app.ErrNoEngine
	r.Go("web")
	if a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://x.test/"}); !strings.Contains(a.Error, "the user can do that with a click") {
		t.Errorf("%+v", a)
	}
}

// A page whose script never ends answers nothing: the next call loads it again.
func TestAnAgentsPageHangs(t *testing.T) {
	defer browser.Hurry(3*time.Second, 50*time.Millisecond)()
	r := browse(t)
	r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://busy.test/"})
	p := r.Engine.Pages[0]
	p.Hangs = true
	if a := r.asAgent(wire.MethodBrowserRun, wire.BrowseParams{Script: "for(;;);"}); !strings.Contains(a.Error, "took too long") {
		t.Errorf("%+v", a)
	}
	a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{})
	if a.Error != "" || !strings.Contains(a.Text, "didn't answer any more, so it was loaded again") || !p.Closed || len(r.Engine.Live()) != 1 {
		t.Errorf("%+v", a)
	}
	// One that only took long goes on as it is.
	p = r.Engine.Pages[1]
	p.Hangs = true
	r.asAgent(wire.MethodBrowserRun, wire.BrowseParams{Script: "new Promise(()=>{})"})
	p.Hangs = false
	if a := r.asAgent(wire.MethodBrowserRead, wire.BrowseParams{}); a.Error != "" || strings.Contains(a.Text, "again") || p.Closed {
		t.Errorf("%+v", a)
	}
}

// A page that opens others without end gets only so many.
func TestAnAgentsPageFloods(t *testing.T) {
	r := browse(t)
	r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://pop.test/"})
	p, n := r.Engine.Pages[0], 0
	for i := range 50 {
		if p.Open(fmt.Sprintf("https://pop.test/%d", i), true) != nil {
			n++
		}
	}
	r.Settle()
	if n != 29 {
		t.Errorf("%d taken", n)
	}
	if a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://more.test/"}); !strings.Contains(a.Error, "30 tabs open already") {
		t.Errorf("%+v", a)
	}
}

// The browser of an agent that stopped or began again closes, with the pages
// the agent opened; the user's are there when it's opened again.
func TestItEndsWithItsAgent(t *testing.T) {
	open := func(r *rig) bool { return slices.Contains(r.App.PeekTabs("web").Panes, app.Browser) }
	for name, end := range map[string]func(r *rig){
		"stop": func(r *rig) {
			for _, c := range r.App.AgentMenu("web") {
				if c.Text == "Stop" {
					c.Run()
				}
			}
		},
		"restart": func(r *rig) { r.App.Restart("web") },
	} {
		t.Run(name, func(t *testing.T) {
			r := browse(t)
			r.visit("https://mine.test/")
			if a := r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://shop.test/"}); a.Error != "" {
				t.Fatal(a.Error)
			}
			end(r)
			r.Until("the browser closes", func() bool { return !open(r) })
			r.Settle()
			if n := len(r.Engine.Live()); n != 0 {
				t.Errorf("%d pages are still loaded", n)
			}
			r.App.ShowPane("web", app.Browser)
			r.Settle()
			r.listed("Page https://mine.test/")
			r.Hasnt("Opened by the agent")
		})
	}

	// By itself: the page the user looks at stays, the agent's go.
	r := browse(t)
	r.visit("https://mine.test/")
	r.asAgent(wire.MethodBrowserOpen, wire.BrowseParams{URL: "https://shop.test/"})
	r.Daemon.SetState("web", state.Stopped, "")
	r.Until("the agent's page closes", func() bool { return !r.HasText("Opened by the agent") })
	if !open(r) || r.address() != "https://mine.test/" {
		t.Error("the user's page was taken away")
	}
	// Seen from elsewhere it closes; one of another agent's doesn't.
	r = browse(t)
	r.visit("https://mine.test/")
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.Daemon.SetState("infra", state.Stopped, "")
	r.Settle()
	if !open(r) {
		t.Error("another agent's end closed it")
	}
	r.Daemon.SetState("web", state.Stopped, "")
	r.Until("the browser closes", func() bool { return !open(r) })

	// Text that wasn't sent is asked about.
	r = browse(t)
	p := r.visit("https://mine.test/")
	p.Set(func(s *app.PageState) { s.Edited = true })
	r.Settle()
	var asked atomic.Bool // it's asked off the window's thread
	r.Sys.Answer = func(q native.Question) int {
		asked.Store(strings.Contains(q.Detail, "has text you typed"))
		return 1
	}
	r.App.Restart("web")
	r.Until("it asks", asked.Load)
	if !open(r) {
		t.Error("it closed all the same")
	}
}
