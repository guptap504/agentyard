package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// A page's own process has no Go in it on Linux (start_linux.go), so watch.js
// gets there by the DevTools protocol, in a world apart from the page's, and
// speaks through its console, which the page doesn't see. The protocol has a
// way of its own for that, but only with Runtime.enable, which some sites tell
// by, and take the user for a robot. A frame from another site is in a process
// of its own, and is told as it comes (Target).

const byTools = true

// secret begins what watch.js says. A page that knew it could speak for it.
var secret = rand.Text() + " "

// arrival is of a page that has just been made. It has to be on an empty document
// first, whose process takes watch.js: else its first one's own scripts would be
// there before that, which is to hear of everything first.
type arrival struct {
	after int // the answer it waits for there, 0 for none
	goes  bool
	held  []wire.Command
}

const blank = "about:blank"

// watches has every document of a page watched.
func (e *engine) watches(p *page) {
	if p.id < 0 {
		return
	}
	e.watchIn(p, "")
	if p.url != "" {
		p.arrival.after = p.sent
		p.state.Loading = true
	}
}

// arriving reports whether the page is still on the empty document, of which
// the app needn't know.
func (p *page) arriving() bool { return p.arrival.after != 0 }

// watched is that watch.js is there.
func (e *engine) watched(p *page) {
	p.arrival.after, p.arrival.goes = 0, true
	e.do(wire.Command{Do: wire.Load, Page: p.id, URL: p.url})
	held := p.arrival.held
	p.arrival.held = nil
	for _, k := range held {
		e.do(k)
	}
}

// arrived is that the page has its first document: there's none to go back to.
func (p *page) arrived(over bool) {
	if p.arrival.goes {
		p.send("Page.resetNavigationHistory", nil)
		p.arrival.goes = !over
	}
}

// early keeps what's for the page's document until it has one.
func (e *engine) early(k wire.Command) bool {
	p := e.byID[k.Page]
	if p == nil || !p.arriving() {
		return false
	}
	switch k.Do {
	case wire.Load, wire.Go, wire.Reload, wire.Stop, wire.Tool, wire.Find, wire.Zoom, wire.Edit:
		p.arrival.held = append(p.arrival.held, k)
		return true
	}
	return false
}

// watchIn is watches for the frames in one process: session is "" for the
// page's own.
func (e *engine) watchIn(p *page, session string) {
	p.sendTo(session, "Page.enable", nil) // the protocol's scripts run only with it
	// A document that goes takes back what it said.
	source := `if (location.protocol.startsWith("http")) {
const say = console.debug.bind(console), me = "` + secret + `" + Math.random() + " ", tell = (n) => say(me + n);
addEventListener("pagehide", () => tell(0));
(` + watch + `)(tell);
}`
	// Workers wait as well, so they mustn't be filtered out: nothing would let
	// them go.
	p.sendTo(session, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true})
	p.sendTo(session, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": source, "worldName": "agentyard", "runImmediately": true})
}

// heard takes from a page's console what watch.js says.
func (e *engine) heard(p *page, text string) bool {
	if p == e.clip.page {
		e.copied()
		return true
	}
	rest, ok := strings.CutPrefix(text, secret)
	if !ok {
		return false
	}
	frame, n, _ := strings.Cut(rest, " ")
	if what, err := strconv.Atoi(n); err == nil {
		e.said(p, frame, what)
	}
	return true
}

// overhear takes from the protocol's messages those of frames that come. The
// rest is agents' (watching).
func (e *engine) overhear(h c.P) {
	c.On(h, c.CefDevToolsMessageObserver_OnDevToolsMessage, func(_, b, message c.P, size uintptr) uintptr {
		p := e.of(b)
		if p != nil && p == e.clip.page {
			e.clipSays(c.Bytes(message, int(size)))
			return 1
		}
		if p == nil || size > 1<<20 {
			return 0
		}
		m := c.Bytes(message, int(size))
		if n := p.arrival.after; n != 0 && bytes.HasPrefix(m, fmt.Appendf(nil, `{"id":%d,`, n)) {
			e.post(func() {
				if e.byID[p.id] == p && p.arriving() {
					e.watched(p)
				}
			})
			return 1
		}
		if !bytes.HasPrefix(m, []byte(`{"method":"Target.`)) {
			return 0
		}
		var ev struct {
			Method string `json:"method"`
			Params struct {
				Session string `json:"sessionId"`
				Target  struct {
					Type string `json:"type"`
				} `json:"targetInfo"`
			} `json:"params"`
		}
		if json.Unmarshal(m, &ev) == nil && ev.Method == "Target.attachedToTarget" {
			e.post(func() { // the frame begins to wait only after this
				if e.byID[p.id] != p {
					return
				}
				if ev.Params.Target.Type == "iframe" {
					e.watchIn(p, ev.Params.Session)
					e.looksIn(p, ev.Params.Session)
				}
				p.sendTo(ev.Params.Session, "Runtime.runIfWaitingForDebugger", nil)
			})
		}
		return 1
	})
}
