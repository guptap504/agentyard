// Package web shows the canvas and agents' pages in web views, each shut in: it's
// served by the app under a scheme of its own, can load nothing else, and
// reaches the app only through its app.WebOptions.Handle.
package web

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/protocol"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

const scheme = "agentyard-page"

type message struct {
	Name  string `json:"name"`
	Value any    `json:"value,omitempty"`
}

var toPage = mygo.NewEvent[message]("app")

// Maker makes pages in the window that window returns. Call Maker before the
// first window opens: MyGo wants its schemes by then.
func Maker(window func() *mygo.Window) (func(app.WebOptions) (app.Web, error), error) {
	m := &maker{window: window, pages: map[*mygo.Page]app.WebOptions{}}
	if err := protocol.Handle(scheme, m); err != nil {
		return nil, err
	}
	return m.open, nil
}

type maker struct {
	window func() *mygo.Window
	mu     sync.Mutex
	pages  map[*mygo.Page]app.WebOptions
}

func (m *maker) open(o app.WebOptions) (app.Web, error) {
	if !mygo.WebViewAvailable() {
		return nil, app.ErrNoWebView
	}
	w := m.window()
	if w == nil {
		return nil, fmt.Errorf("the window is closed")
	}
	// The page asks for its files as soon as it's made: they wait here until
	// it's known.
	m.mu.Lock()
	defer m.mu.Unlock()
	v, err := w.NewWebView(mygo.WebViewOptions{
		URL:             scheme + "://localhost" + (&url.URL{Path: "/" + o.Page}).EscapedPath(),
		BackgroundColor: o.Background,
		Page: mygo.PageOptions{
			// No Go calls, permissions, downloads, or other origins.
			Untrusted: true,
			// Nothing kept, and nothing another agent's page could read.
			Session:       mygo.NewEphemeralSession(),
			PreloadScript: noPickers + o.Script,
		},
	})
	if err != nil {
		return nil, err
	}
	p := v.Page()
	m.pages[p] = o
	p.OnWillNavigate(func(e *mygo.NavigateEvent) {
		u, err := url.Parse(e.URL)
		if own := err == nil && u.Scheme == scheme && u.Host == "localhost"; own && o.Within {
			return
		} else if e.PreventDefault(); !own && e.UserInitiated && o.Within && o.OnLink != nil {
			o.OnLink(e.URL)
		}
	})
	p.SetWindowOpenHandler(func(r mygo.WindowOpenRequest) *mygo.WindowOptions {
		if r.UserInitiated && o.OnLink != nil {
			o.OnLink(r.URL)
		}
		return nil
	})
	p.OnDidFailLoad(func(e *mygo.LoadError) { o.OnGone(e.Error()) })
	p.OnRenderProcessGone(func(why string) { o.OnGone(why) })
	return &page{m: m, v: v}, nil
}

// noPickers takes away Chromium's own file dialogs, a way to files that no
// download or permission handler sees.
const noPickers = `for (const f of ["showOpenFilePicker", "showSaveFilePicker", "showDirectoryPicker"]) delete window[f];
`

// ServeHTTP answers a page's requests, from its own files and Handle.
func (m *maker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	o, ok := m.pages[mygo.CallerPage(r.Context())]
	m.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	Serve(o, w, r)
}

// types are the pages' files', not the system's: Windows takes .js for what
// its registry says.
var types = map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".woff2": "font/woff2",
	".htm": "text/html; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".json": "application/json", ".map": "application/json", ".wasm": "application/wasm",
	".txt": "text/plain; charset=utf-8", ".md": "text/plain; charset=utf-8", ".csv": "text/csv; charset=utf-8", ".tsv": "text/tab-separated-values; charset=utf-8", ".xml": "application/xml",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif", ".ico": "image/x-icon",
	".woff": "font/woff", ".ttf": "font/ttf", ".otf": "font/otf", ".mp4": "video/mp4", ".webm": "video/webm", ".mp3": "audio/mpeg", ".wav": "audio/wav", ".pdf": "application/pdf"}

// Serve answers one request of a page made with o.
func Serve(o app.WebOptions, w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", o.Policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), display-capture=(), usb=(), serial=(), hid=(), bluetooth=()")
	switch r.Method {
	case http.MethodPost:
		o.Handle.ServeHTTP(w, r)
	case http.MethodGet, http.MethodHead:
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		t, ok := types[strings.ToLower(path.Ext(name))]
		if !ok {
			http.NotFound(w, r)
			return
		}
		// Not http.ServeFileFS, which sends index.html to its folder.
		b, err := fs.ReadFile(o.Files, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", t)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(b))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// Of is the web view behind a page Maker made, for checks that run in a real
// one (ui/canvas/check).
func Of(w app.Web) *mygo.WebView { return w.(*page).v }

// page is an app.Web.
type page struct {
	m  *maker
	v  *mygo.WebView
	el ui.Element // that shows it; the main thread's
}

func (p *page) View() {
	el := ui.WebView(p.v).Style(s.Grow(1), kit.Wide, s.MinHeight(0))
	p.el = el
	ui.OnCleanup(func() {
		if p.el == el {
			p.el = ui.Element{}
		}
	})
}

// Focus moves the focus to the page's element, which gives the page the
// keyboard once it's on screen, and again after a dialog over it. An element
// that has the focus already moves nothing: the page may still have lost the
// keyboard.
func (p *page) Focus() {
	if p.el.Valid() {
		p.el.Focus(ui.FocusOptions{NoRing: true})
	}
	p.v.Focus()
}

// Send fails only for a page that's gone, which OnGone tells.
func (p *page) Send(name string, value any) { _ = toPage.EmitPage(p.v.Page(), message{name, value}) }

func (p *page) Close() {
	p.m.mu.Lock()
	delete(p.m.pages, p.v.Page())
	p.m.mu.Unlock()
	p.v.Destroy()
}
