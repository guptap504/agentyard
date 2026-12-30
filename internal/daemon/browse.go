package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/browseproxy"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

// Agents' browsers are in the app (control.MethodBrowse): the one the user
// used last of those open on this machine, or else one on a computer that
// links to this one. The daemon that the app talks to runs the proxy each
// agent's pages go through.

// browseWait is how long a call may take: more than the app gives itself.
const browseWait = 100 * time.Second

// appBack is how long after its start a daemon believes that an app which was
// open is only on its way back: an app follows a daemon that was replaced
// within seconds, and one on another computer once its link is up.
const appBack = 20 * time.Second

type browseHub struct {
	mu      sync.Mutex
	apps    []*browseApp // the newest last
	last    int
	calls   map[string]browseCall // by id
	proxies map[string]*agentProxy
	at      map[string]string // which computer has an agent's pages
}

type browseApp struct {
	send func(control.BrowseNews) error
}

type browseCall struct {
	app    *browseApp
	answer chan wire.BrowseAnswer
}

// agentProxy is an agent's proxy, and what it may reach as its last call said.
type agentProxy struct {
	*browseproxy.Proxy
	mu   sync.Mutex
	rule browseproxy.Rule
}

var _ control.Browser = (*Daemon)(nil)

// BrowseIn has an app do agents' browsing until stop.
func (d *Daemon) BrowseIn(send func(control.BrowseNews) error) (stop func()) {
	h := &d.browse
	a := &browseApp{send: send}
	h.mu.Lock()
	h.apps = append(h.apps, a)
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i, x := range h.apps {
			if x == a {
				h.apps = append(h.apps[:i:i], h.apps[i+1:]...)
				break
			}
		}
		for id, c := range h.calls {
			if c.app == a {
				delete(h.calls, id)
				c.answer <- wire.BrowseAnswer{Error: "the agentyard app was closed, and the browser with it"}
			}
		}
	}
}

// Browsed takes an app's answer to a call.
func (d *Daemon) Browsed(a wire.BrowseAnswer) error {
	h := &d.browse
	h.mu.Lock()
	defer h.mu.Unlock()
	if c, ok := h.calls[a.ID]; ok {
		delete(h.calls, a.ID)
		c.answer <- a
	}
	return nil
}

// doBrowse is broker.Config.Browse: a call of one of this machine's agents.
func (d *Daemon) doBrowse(ctx context.Context, c wire.BrowseCall) (wire.BrowseAnswer, error) {
	ctx, cancel := context.WithTimeout(ctx, browseWait)
	defer cancel()
	a, err := d.browseAnywhere(ctx, c)
	for errors.Is(err, link.ErrNoApp) && time.Since(d.started) < appBack && ctx.Err() == nil { // nobody did it, so it can be asked again
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
		a, err = d.browseAnywhere(ctx, c)
	}
	switch {
	case errors.Is(err, link.ErrNoApp):
		return a, errors.New("no agentyard app with a browser is open on the user's computer, and your browser is in it: ask the user to open it")
	case errors.Is(err, context.DeadlineExceeded):
		return a, errors.New("the browser didn't answer in time. browser_read shows the page as it is")
	case err != nil:
		return a, err
	case a.Error != "":
		return a, errors.New(a.Error)
	}
	return a, nil
}

// browseAnywhere has an app on this machine do a call, or else one on a
// computer that links to it.
func (d *Daemon) browseAnywhere(ctx context.Context, c wire.BrowseCall) (wire.BrowseAnswer, error) {
	a, err := d.browseHere(ctx, c)
	if errors.Is(err, link.ErrNoApp) {
		if mgr := d.links.Load(); mgr != nil {
			h := &d.browse
			h.mu.Lock()
			first := h.at[c.Agent]
			h.mu.Unlock()
			var from string
			if a, from, err = mgr.Browse(ctx, first, c); err == nil {
				h.mu.Lock()
				if h.at == nil {
					h.at = map[string]string{}
				}
				h.at[c.Agent] = from
				h.mu.Unlock()
			}
		}
	}
	return a, err
}

// browseHere has an app that's open on this machine do a call. Its agent may
// be one of another machine's.
func (d *Daemon) browseHere(ctx context.Context, c wire.BrowseCall) (wire.BrowseAnswer, error) {
	h := &d.browse
	h.mu.Lock()
	if len(h.apps) == 0 {
		h.mu.Unlock()
		return wire.BrowseAnswer{}, link.ErrNoApp
	}
	h.mu.Unlock()
	px, err := d.browseProxy(c)
	if err != nil {
		return wire.BrowseAnswer{}, fmt.Errorf("the browser's proxy didn't start: %w", err)
	}
	px.Refused() // of a page left to itself: not this call's
	c.Proxy = px.Address()

	h.mu.Lock()
	if len(h.apps) == 0 {
		h.mu.Unlock()
		return wire.BrowseAnswer{}, link.ErrNoApp
	}
	app := h.apps[len(h.apps)-1]
	h.last++
	c.ID = fmt.Sprint(h.last)
	answer := make(chan wire.BrowseAnswer, 1)
	if h.calls == nil {
		h.calls = map[string]browseCall{}
	}
	h.calls[c.ID] = browseCall{app, answer}
	h.mu.Unlock()
	if err := app.send(control.BrowseNews{Call: &c}); err != nil {
		h.mu.Lock()
		delete(h.calls, c.ID)
		h.mu.Unlock()
		return wire.BrowseAnswer{}, link.ErrNoApp
	}
	select {
	case a := <-answer:
		if no := px.Refused(); len(no) > 0 {
			said := "Not reached: " + strings.Join(no, "; ") + "."
			if a.Error != "" {
				a.Error += ". " + said
			} else {
				a.Text += "\n\n" + said
			}
		}
		return a, nil
	case <-ctx.Done():
		h.mu.Lock()
		delete(h.calls, c.ID)
		h.mu.Unlock()
		_ = app.send(control.BrowseNews{Cancel: c.ID})
		return wire.BrowseAnswer{}, ctx.Err()
	}
}

// browseProxy is the proxy of a call's agent, with what it may reach now.
func (d *Daemon) browseProxy(c wire.BrowseCall) (*agentProxy, error) {
	h := &d.browse
	h.mu.Lock()
	defer h.mu.Unlock()
	x := h.proxies[c.Agent]
	if x == nil {
		x = &agentProxy{}
		var err error
		if x.Proxy, err = browseproxy.New(func() browseproxy.Rule {
			x.mu.Lock()
			defer x.mu.Unlock()
			return x.rule
		}); err != nil {
			return nil, err
		}
		if h.proxies == nil {
			h.proxies = map[string]*agentProxy{}
			context.AfterFunc(d.ctx, func() {
				h.mu.Lock()
				defer h.mu.Unlock()
				for _, p := range h.proxies {
					p.Close()
				}
			})
		}
		h.proxies[c.Agent] = x
	}
	far := strings.Contains(c.Agent, "@")
	r := browseproxy.Rule{Any: c.Any, Hosts: c.Hosts, Here: c.Any && !far, Far: far}
	switch {
	case r.Here:
		r.Own = func(ctx context.Context, port int) (net.Conn, error) {
			var n net.Dialer
			c, err := n.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				if c, err6 := n.DialContext(ctx, "tcp", fmt.Sprintf("[::1]:%d", port)); err6 == nil {
					return c, nil
				}
				return nil, errors.New("nothing listens there")
			}
			return c, nil
		}
	case far:
		r.Own = func(ctx context.Context, port int) (net.Conn, error) { return d.farPort(ctx, c.Agent, port) }
	default:
		r.Own = func(ctx context.Context, port int) (net.Conn, error) { return d.Broker.DialPort(ctx, c.Agent, port) }
	}
	x.mu.Lock()
	x.rule = r
	x.mu.Unlock()
	return x, nil
}

// farPort connects to a port of an agent on another machine, through this
// one's forward to it.
func (d *Daemon) farPort(ctx context.Context, agent string, port int) (net.Conn, error) {
	st, err := d.TabState(ctx, agent)
	if err != nil {
		return nil, err
	}
	for _, p := range st.Ports {
		if p.Port != port {
			continue
		}
		if p.URL == "" {
			return nil, errors.New("it isn't forwarded to the user's computer: they can do that in the agent's Ports")
		}
		u, err := url.Parse(p.URL)
		if err != nil {
			return nil, err
		}
		var n net.Dialer
		return n.DialContext(ctx, "tcp", u.Host)
	}
	return nil, errors.New("nothing listens there (a program that just started is seen within a few seconds)")
}

// Browse has this computer's app do a call of an agent on a host that this
// one dials (link.Local).
func (l *linkLocal) Browse(ctx context.Context, host string, c wire.BrowseCall) (wire.BrowseAnswer, error) {
	if a, err := config.ParseAddress(c.Agent); err != nil || a.Host != "" || !wire.IsBrowser(c.Method) {
		return wire.BrowseAnswer{}, link.Refused("%q can't browse", c.Agent)
	}
	c.Agent += "@" + host
	return l.d.browseHere(ctx, c)
}
