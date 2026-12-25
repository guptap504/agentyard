// Package canvas is an agent's canvas tab: a whiteboard it and the user both
// draw on. It's Excalidraw, the app's only web page (page/, built into
// built/ by `make canvas`), made as the tab opens and freed as it closes.
//
// The agent writes what the page shows, so the page is taken for hostile:
// package web shuts it in, and the four requests below are all it can ask,
// about its own agent only.
package canvas

import (
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
)

//go:embed all:built
var embedded embed.FS

// Files is the page as built. It has only .gitignore when `make canvas`
// didn't run.
func Files() fs.FS {
	sub, _ := fs.Sub(embedded, "built")
	return sub
}

// Policy is the page's Content-Security-Policy: its own files, and pictures
// it made itself. Excalidraw needs styles in the page. A drawing copied as an
// SVG has its fonts whole, not only the letters used: cutting them down is
// wasm that needs eval.
const Policy = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'; webrtc 'block'"

const (
	page = "canvas.html"
	// maxBody bounds a save: the daemon refuses a canvas past 8 MB anyway.
	maxBody = 16 << 20
	// An agent's changes come in bursts.
	pullAfter = 150 * time.Millisecond
	// How long a closed canvas may take to save what's left.
	flushWithin = 2 * time.Second
)

// New is the feature.
func New(a *app.App) app.Feature {
	c := &canvases{a: a, open: map[string]*canvas{}}
	return app.Feature{
		Name: "canvas",
		Panes: map[app.Pane]app.PaneOf{app.Canvas: {
			Title: "Canvas", About: "a whiteboard you and the agent draw on", Words: "whiteboard draw diagram excalidraw", Icon: icon.PenTool, View: c.view,
			Focus: func(agent string) {
				if x := c.open[agent]; x != nil && x.web != nil {
					x.web.Focus()
				}
			},
		}},
		Start: func() { app.On(a, c.progress) },
	}
}

type canvases struct {
	a    *app.App
	open map[string]*canvas // by agent; main thread
}

// canvas is an open one. Its fields are the main thread's, but the page's
// requests come on goroutines of their own.
type canvas struct {
	a      *app.App
	agent  string
	web    app.Web
	err    *ui.Signal[string]
	gone   *ui.Signal[string] // why the page ended
	notes  *ui.Signal[string] // what was left out to keep the app safe
	seen   atomic.Int64       // the file's version the page has
	pull   *time.Timer
	asking atomic.Bool // about a link
	closed bool
	done   chan struct{} // closed once a closing page saved
	ended  atomic.Bool
}

func (c *canvases) view(agent string) {
	again := ui.NewSignal(0)
	ui.DynamicOn(again.Get, func(int) {
		x := &canvas{a: c.a, agent: agent, err: ui.NewSignal(""), gone: ui.NewSignal(""), notes: ui.NewSignal(""), done: make(chan struct{})}
		if _, err := fs.Stat(Files(), page); err != nil {
			kit.Empty("", "This build has no canvas", "Its page wasn't built. Run “make canvas”, then build the app again.")
			return
		}
		dark := c.a.Dark.Peek()
		web, err := c.a.NewWeb(app.WebOptions{
			Files: Files(), Page: page, Policy: Policy, Script: script(c.a.Keys, dark), Background: background(dark), Handle: x.handler(),
			OnLink: x.link,
			OnGone: func(why string) { c.a.Post(func() { x.gone.Set(why) }) },
		})
		switch {
		case errors.Is(err, app.ErrNoWebView):
			missing(c.a, OS)
			return
		case err != nil:
			kit.Empty("", "The canvas didn't open", err.Error(), func() { retry(again) })
			return
		}
		x.web = web
		c.open[agent] = x
		ui.OnCleanup(func() {
			if c.open[agent] == x {
				delete(c.open, agent)
			}
			x.close()
		})
		ui.Watch(c.a.Dark.Get, func(on, _ bool) { web.Send("theme", theme(on)) })
		ui.Column().Style(kit.Fill, s.Dynamic(func() s.Attr { return s.Background(s.Hex(background(c.a.Dark.Get()))) })).Children(func() {
			ui.DynamicOn(func() [2]string { return [2]string{x.err.Get(), x.notes.Get()} }, func(at [2]string) {
				switch {
				case at[0] != "":
					kit.Strip(kit.Warn, func() {
						ui.Text("The canvas: " + at[0]).Role(ui.RoleAlert).Style(kit.Grow).Selectable()
						kit.Button(kit.Outline, kit.XS, icon.RefreshCw, "Try again", func() {
							x.err.Set("")
							web.Send("changed", nil)
						})
					})
				case at[1] != "":
					kit.Strip(kit.Warn, func() { ui.Text("Left out to keep the app safe: " + at[1] + ".").Style(kit.Grow).Selectable() })
				}
			})
			ui.DynamicOn(x.gone.Get, func(why string) {
				if why != "" {
					kit.Empty("", "The canvas stopped", "Its page ended ("+why+"). The drawing is safe in its file.", func() { retry(again) })
					return
				}
				web.View()
			})
		})
	})
}

func retry(again *ui.Signal[int]) {
	kit.Button(kit.Outline, kit.SM, icon.RefreshCw, "Open it again", func() { again.Set(again.Peek() + 1) })
}

func theme(dark bool) string {
	if dark {
		return "dark"
	}
	return "light"
}

// background is Excalidraw's, before it paints and around it.
func background(dark bool) string {
	if dark {
		return "#121212"
	}
	return "#ffffff"
}

// progress has the page read the canvas again as its agent draws. An agent
// on another machine doesn't say which version it made.
func (c *canvases) progress(e core.Progress) {
	x := c.open[e.Agent]
	if e.Op != progress.OpCanvas || x == nil {
		return
	}
	if v, ok := number(e.Detail["version"]); ok && v == x.seen.Load() {
		return
	}
	if x.pull != nil {
		x.pull.Stop()
	}
	x.pull = time.AfterFunc(pullAfter, func() {
		c.a.Post(func() {
			if !x.closed {
				x.web.Send("changed", nil)
			}
		})
	})
}

func number(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// close frees the page once it saved what the last change left, or after a
// while.
func (x *canvas) close() {
	x.closed = true
	if x.pull != nil {
		x.pull.Stop()
	}
	if x.gone.Peek() != "" {
		x.web.Close()
		return
	}
	x.web.Send("flush", nil)
	app.Go(x.a, func() (struct{}, error) {
		t := time.NewTimer(flushWithin)
		defer t.Stop()
		select {
		case <-x.done:
		case <-t.C:
		}
		return struct{}{}, nil
	}, func(struct{}, error) { x.web.Close() })
}

// ---- what the page asks

// scene is the canvas for the page.
type scene struct {
	Scene   json.RawMessage `json:"scene"`
	Version int64           `json:"version"`
}

func (x *canvas) handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("/load", func(w http.ResponseWriter, r *http.Request) {
		sc, err := x.a.Core.CanvasLoad(x.agent)
		x.answer(w, sc, err)
	})
	m.HandleFunc("/save", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Elements json.RawMessage            `json:"elements"`
			Files    map[string]json.RawMessage `json:"files"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&q); err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				err = errors.New("the drawing is too large to save: take out a picture")
			}
			x.answer(w, control.CanvasScene{}, err)
			return
		}
		files := ""
		if len(q.Files) > 0 {
			b, err := json.Marshal(q.Files)
			if err != nil {
				x.answer(w, control.CanvasScene{}, err)
				return
			}
			files = string(b)
		}
		sc, err := x.a.Core.CanvasSave(x.agent, string(q.Elements), files)
		x.answer(w, sc, err)
	})
	m.HandleFunc("/link", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			URL string `json:"url"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&q) == nil {
			x.link(q.URL)
		}
	})
	m.HandleFunc("/flushed", func(http.ResponseWriter, *http.Request) {
		if x.ended.CompareAndSwap(false, true) {
			close(x.done)
		}
	})
	return m
}

// answer gives the page the canvas as the file has it now, or says why not,
// here too.
func (x *canvas) answer(w http.ResponseWriter, sc control.CanvasScene, err error) {
	if err != nil {
		text := err.Error()
		x.a.Post(func() {
			x.err.Set(text)
			if x.closed { // its last save: nowhere else says so
				x.a.Fail("Saving "+x.agent+"'s canvas", err)
			}
		})
		http.Error(w, text, http.StatusInternalServerError)
		return
	}
	x.seen.Store(sc.Version)
	notes := strings.Join(sc.Notes, ", ")
	x.a.Post(func() {
		x.err.Set("")
		x.notes.Set(notes)
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(scene{sc.Scene, sc.Version}) // fails only once the page is gone
}

// link asks before opening one: the agent may have written it. The system's
// dialog shows it whole; the page can't draw over that, nor put up a second.
func (x *canvas) link(raw string) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || !x.asking.CompareAndSwap(false, true) {
		return
	}
	link := u.String() // what isn't plain ASCII shows escaped
	x.a.Post(func() {
		if u.Scheme != "http" && u.Scheme != "https" {
			x.asking.Store(false)
			x.a.OpenLink(link) // which says why it doesn't
			return
		}
		app.Go(x.a, func() (int, error) {
			return x.a.Sys.Ask(native.Question{Message: "Open this link?", Detail: link, Buttons: []string{"Open in browser", "Cancel"}, Cancel: 1, Destructive: -1})
		}, func(i int, err error) {
			x.asking.Store(false)
			if err != nil {
				x.a.Fail("Opening the link", err)
			} else if i == 0 {
				x.a.OpenLink(link)
			}
		})
	})
}
