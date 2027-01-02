package app

import (
	"errors"
	"io/fs"
	"net/http"
)

// Web is a page in a web view (desktop/web makes them): the canvas, and the
// pages agents publish. Everything else is native, and works on a machine
// with no web view. Its methods run on the main thread.
type Web interface {
	// View shows the page, filling its parent. Call it once.
	View()
	Focus()
	// Send tells the page something small, which hears it with
	// mygo.on("app", ({name, value}) => …).
	Send(name string, value any)
	// Close frees the page and its processes.
	Close()
}

// WebOptions is what a page is made with. The page is taken for hostile: it
// can do nothing but ask Files and Handle.
type WebOptions struct {
	Files fs.FS  // the page and what it loads
	Page  string // its path in Files
	// Policy is its Content-Security-Policy.
	Policy string
	// Script runs before the page's own scripts: what it has to know.
	Script string
	// Background shows until the page paints.
	Background string
	// Handle answers its POST requests, on goroutines of their own. The page
	// can't say which page it is: each has its own Handle.
	Handle http.Handler
	// Within: a link the user clicks to another of Files is followed.
	Within bool
	// OnLink: the user clicked a link to somewhere else, which the page
	// doesn't follow. Any goroutine.
	OnLink func(url string)
	// OnGone: the page didn't load, or its process ended. Any goroutine.
	OnGone func(why string)
}

// ErrNoWebView: this machine has no web view (WebView2 or WebKitGTK is
// missing).
var ErrNoWebView = errors.New("there's no web view on this computer")

// NewWeb makes a page in the main window, or fails with ErrNoWebView.
func (a *App) NewWeb(o WebOptions) (Web, error) {
	if a.opts.Web == nil {
		return nil, ErrNoWebView
	}
	return a.opts.Web(o)
}
