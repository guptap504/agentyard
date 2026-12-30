//go:build darwin || windows || linux

package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unsafe"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// Pages of an agent's. They have cookies of their own, in memory, and a proxy,
// which the app runs, decides where they get to.

// context is where a page's cookies and settings are: 0 is the user's,
// or of the place that it's in.
func (e *engine) context(p *page, proxy string) (c.P, error) {
	own := p.own
	if own == "" {
		x := e.places[p.profile]
		if p.profile == "" {
			return 0, nil
		}
		if x == nil || !x.there {
			return 0, errors.New("Chromium couldn't open the profile that this agent's browser has to itself")
		}
		return c.AddRef(x.at), nil
	}
	if proxy == "" {
		return 0, errors.New("an agent's page needs a proxy")
	}
	x := e.contexts[own]
	if x == nil {
		s := c.New(c.SizeofCefRequestContextSettings) // no CachePath: nothing is kept
		x = &context{at: c.Fn("cef_request_context_create_context", s, 0)}
		c.Free(s)
		if x.at == 0 {
			return 0, errors.New("Chromium couldn't make a place for the agent's pages")
		}
		e.contexts[own] = x
	}
	_, at := account(proxy)
	if x.proxy != proxy {
		for name, v := range map[string]c.P{
			// Chromium goes to this computer directly unless told not to.
			"proxy": dictionary(map[string]string{"mode": "fixed_servers", "server": at, "bypass_list": "<-loopback>"}),
			// Calls and data channels would go around the proxy.
			"webrtc.ip_handling_policy": value(func(v c.P) {
				c.WithString("disable_non_proxied_udp", func(s c.P) { c.Call(v, c.CefValue_SetString, s) })
			}),
		} {
			why := c.New(c.SizeofCefStringUtf16)
			ok := false
			c.WithString(name, func(n c.P) { ok = c.CallBool(x.at, c.CefPreferenceManager_SetPreference, n, v, why) })
			text := c.GoString(why)
			c.Free(why)
			if !ok { // without its proxy it would reach everything
				return 0, errors.New("Chromium didn't take the setting " + name + ": " + text)
			}
		}
		x.proxy = proxy
	}
	return c.AddRef(x.at), nil
}

// signIn gives an agent's proxy its name and secret. One that refuses them
// asks again.
func (e *engine) signIn(p *page, callback c.P) {
	defer c.Release(callback)
	x := e.contexts[p.own]
	if x == nil {
		return
	}
	if now := time.Now(); now.Sub(x.since) > 10*time.Second {
		x.since, x.asked = now, 0
	}
	if x.asked++; x.asked > 100 { // it isn't the proxy any more
		c.Call(callback, c.CefAuthCallback_Cancel)
		return
	}
	who, _ := account(x.proxy)
	name, secret, _ := strings.Cut(who, ":")
	c.WithString(name, func(n c.P) {
		c.WithString(secret, func(s c.P) { c.Call(callback, c.CefAuthCallback_Cont, n, s) })
	})
}

type context struct {
	at    c.P
	proxy string
	since time.Time // of the sign-ins counted in asked
	asked int
}

func value(set func(v c.P)) c.P {
	v := c.Fn("cef_value_create")
	set(v)
	return v
}

func dictionary(m map[string]string) c.P {
	d := c.Fn("cef_dictionary_value_create")
	for k, s := range m {
		c.WithString(k, func(k c.P) { c.WithString(s, func(s c.P) { c.Call(d, c.CefDictionaryValue_SetString, k, s) }) })
	}
	return value(func(v c.P) { c.Call(v, c.CefValue_SetDictionary, d) })
}

// calls are those of the DevTools protocol that stay within their page. Others
// reach the whole browser, through any page: Target lists and makes the
// user's, Browser and Storage have its downloads and cookies, DOM and Page
// read files.
var calls = map[string]bool{
	"Runtime.evaluate": true, "Runtime.callFunctionOn": true, "Runtime.releaseObject": true, "Runtime.releaseObjectGroup": true,
	"Accessibility.getFullAXTree": true, "DOM.resolveNode": true, "DOM.scrollIntoViewIfNeeded": true, "DOM.getContentQuads": true, "DOM.focus": true,
	"Input.dispatchMouseEvent": true, "Input.dispatchKeyEvent": true, "Input.insertText": true,
	"Page.captureScreenshot": true, "Page.getLayoutMetrics": true,
	"Emulation.setDeviceMetricsOverride": true, "Emulation.clearDeviceMetricsOverride": true,
}

// tool gives a page a call of the DevTools protocol. There's no port for it
// that another program could find, and only agents' pages take one.
func (e *engine) tool(p *page, k wire.Command) {
	refuse := func(why string) {
		b, _ := json.Marshal(map[string]string{"message": why})
		e.tell(wire.Event{Ev: wire.Told, Page: p.id, ID: k.ID, Kind: "error", Text: string(b)})
	}
	if p.own == "" {
		refuse("this page is the user's")
		return
	}
	var call struct {
		ID     int             `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params,omitempty"`
	}
	if err := json.Unmarshal([]byte(k.Text), &call); err != nil || call.Method == "" {
		refuse("not a call")
		return
	}
	if call.Method == wire.Console {
		b, _ := json.Marshal(p.console)
		e.tell(wire.Event{Ev: wire.Told, Page: p.id, ID: k.ID, Text: string(b)})
		return
	}
	if !calls[call.Method] {
		refuse(call.Method + " isn't for agents' pages")
		return
	}
	if p.calls == nil {
		p.calls = map[int]int{}
	}
	p.calls[p.sent+1] = k.ID
	var params any
	if len(call.Params) > 0 {
		params = call.Params
	}
	if !p.send(call.Method, params) {
		delete(p.calls, p.sent)
		refuse("the page didn't take the call")
	}
}

// send makes a call of the DevTools protocol, numbered p.sent.
func (p *page) send(method string, params any) bool { return p.sendTo("", method, params) }

// sendTo is send to a part of the page that has a session of its own.
func (p *page) sendTo(session, method string, params any) bool {
	p.sent++
	call := map[string]any{"id": p.sent, "method": method}
	if session != "" {
		call["sessionId"] = session
	}
	if params != nil {
		call["params"] = params
	}
	b, err := json.Marshal(call)
	return err == nil && c.CallBool(p.host, c.CefBrowserHost_SendDevToolsMessage, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
}

// watching hears the answers.
func (e *engine) watching() c.P {
	h := c.Handler(c.SizeofCefDevToolsMessageObserver)
	c.On(h, c.CefDevToolsMessageObserver_OnDevToolsMethodResult, func(_, b c.P, id, ok int32, result c.P, size uintptr) uintptr {
		p := e.of(b)
		if p == nil {
			return 0
		}
		to, asked := p.calls[int(id)]
		if !asked { // a key's (command)
			return 0
		}
		delete(p.calls, int(id))
		if size > wire.MaxTold {
			e.tell(wire.Event{Ev: wire.Told, Page: p.id, ID: to, Kind: "error", Text: `{"message":"that's too much at once: read the page as text, or pick out what you need with a script"}`})
			return 0
		}
		ev := wire.Event{Ev: wire.Told, Page: p.id, ID: to, Text: string(c.Bytes(result, int(size)))}
		if ok == 0 {
			ev.Kind = "error"
		}
		e.tell(ev)
		return 0
	})
	c.On(h, c.CefDevToolsMessageObserver_OnDevToolsEvent, func(_, b, method, params c.P, size uintptr) uintptr {
		p := e.of(b)
		if p == nil || size > 1<<20 || c.GoString(method) != "Log.entryAdded" {
			return 0
		}
		p.console.failed(c.Bytes(params, int(size)))
		return 0
	})
	e.overhear(h)
	return h
}
