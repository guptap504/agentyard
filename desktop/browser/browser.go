// Package browser is the app's side of the browser pane's pages: it runs the
// engine (browser/engine), a program of its own with Chromium in it, and
// shows what it paints in views of the window. It's an app.Engine.
//
// The engine starts with the first page and ends a little after the last one
// closed, so that a browser nobody has open takes no memory.
package browser

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// Options is what the engine needs of the app.
type Options struct {
	// Program finds agentyard-browser.
	Program func() (string, error)
	// Framework is where Chromium is installed; false while it isn't.
	Framework func() (dir string, ok bool)
	// Ads is the ad blocker to start with, "" for none, and the sites it leaves
	// alone.
	Ads func() (dir string, allowed []string)
	// Install gets it (app.Engine.Install).
	Install func(ctx context.Context, say func(string)) error
	// Data is where the profile is kept: cookies, sign-ins, caches.
	Data string
	// Post runs a function on the main thread, soon (App.Post).
	Post func(func())
	// Window is the main one, for menus.
	Window func() *mygo.Window
}

var ( // tests shorten them
	// linger is how long the engine stays with no page open, as one is often
	// opened right after.
	linger = 10 * time.Second
	// leave is how long one that was told to end may take.
	leave = 8 * time.Second
	// longest is the longest line that it may say: twice wire.MaxTold, and some.
	longest = 64 << 20
)

// events are how many of an engine's events may wait for the main thread
// before its reader waits too.
const events = 1024

func command(do string, page int) wire.Command { return wire.Command{Do: do, Page: page} }
