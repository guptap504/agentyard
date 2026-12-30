//go:build darwin || windows || linux

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// place is where the user's pages have their cookies, sign-ins and storage, on
// the disk: the one that all agents' browsers share, "", or an agent's own.
// Chromium takes a moment to open one, and the ad blocker to come up in it:
// what the app says of its pages waits until then.
type place struct {
	name  string
	at    c.P  // Chromium's context, 0 for the shared one
	there bool // Chromium opened it
	up    bool // pages may open in it

	held  []wire.Command
	waits map[int]bool // the pages that these are of

	ads adsIn
}

// adsPage is the number of the first page of the ad blocker's. The app's are
// above 0.
const adsPage = -2

// place is the one with a name, which is made if it wasn't yet.
func (e *engine) place(name string) *place {
	if x := e.places[name]; x != nil {
		return x
	}
	x := &place{name: name, waits: map[int]bool{}}
	x.ads = adsIn{place: x, page: adsPage - len(e.places)}
	e.places[name] = x
	if name == "" {
		x.there = true
		return x // up, unless the app told of an ad blocker
	}
	h := c.Handler(c.SizeofCefRequestContextHandler)
	c.On(h, c.CefRequestContextHandler_OnRequestContextInitialized, func(_, context c.P) uintptr {
		c.Release(context)
		e.post(func() { e.arrived(x) })
		return 0
	})
	s := c.New(c.SizeofCefRequestContextSettings)
	c.SetString(s, c.CefRequestContextSettings_CachePath, filepath.Join(e.profile, wire.Own+name)) // Chromium wants it right in its root
	c.Set(s, c.CefRequestContextSettings_PersistSessionCookies, int32(1))
	x.at = c.Fn("cef_request_context_create_context", s, h)
	c.Free(s)
	if x.at == 0 {
		fmt.Fprintln(os.Stderr, "agentyard-browser: a profile couldn't be made")
		e.ready(x) // its pages say so
		return x
	}
	time.AfterFunc(20*time.Second, func() { e.post(func() { e.ready(x) }) })
	return x
}

// arrived is when Chromium opened it.
func (e *engine) arrived(x *place) {
	if x.there || e.quitting {
		return
	}
	if x.there = true; e.ads.dir != "" {
		e.adsIn(x)
		return
	}
	e.ready(x)
}

// ready does what waited for it.
func (e *engine) ready(x *place) {
	if x.up {
		return
	}
	x.up = true
	held := x.held
	x.held, x.waits = nil, map[int]bool{}
	for _, k := range held {
		e.do(k)
	}
}

// holds keeps what the app says of pages in a place that isn't up.
func (e *engine) holds(k wire.Command) bool {
	if k.Do == wire.Quit || k.Do == wire.Allow {
		return false
	}
	var x *place
	switch {
	case k.Do == wire.Open && k.Own == "" && !e.quitting:
		x = e.place(k.Profile)
	case k.Page != 0:
		for _, o := range e.places {
			if o.waits[k.Page] {
				x = o
			}
		}
	}
	if x == nil || x.up || x.name == "" && !x.ads.open {
		return false
	}
	x.held, x.waits[k.Page] = append(x.held, k), true
	return true
}

// leave lets go of the places as the program ends, so that Chromium writes
// what they have.
func (e *engine) leave() {
	for _, x := range e.places {
		if x.at != 0 {
			c.Release(x.at)
			x.at = 0
		}
	}
}
