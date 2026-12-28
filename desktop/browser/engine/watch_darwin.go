package main

import (
	_ "embed"
	"fmt"
	"os"
	"strings"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// A page's own process tells whether it plays sound and whether something is
// typed in it that wasn't sent (watch.js), in every frame of it: Chromium
// doesn't say, and such a page mustn't be unloaded. A page could lie about
// both, and gain only staying loaded.
//
//go:embed watch.js
var watch string

const watched = "agentyard.watched"

// What watch.js reports, together.
const (
	sounds = 1 << iota
	edited
)

// helper runs one of Chromium's processes, and returns its exit code.
func helper() int {
	framework := ""
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, "--framework-dir-path="); ok {
			framework = v
		}
	}
	err := c.Sandbox(framework)
	if err == nil {
		_, err = c.Load(framework)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentyard-browser helper:", err)
		return 1
	}
	app := c.Handler(c.SizeofCefApp)
	c.Gives(app, c.CefApp_GetRenderProcessHandler, watcher())
	return int(int32(c.Fn("cef_execute_process", c.MainArgs(), app, 0)))
}

func watcher() c.P {
	tell := c.Handler(c.SizeofCefV8Handler)
	c.On(tell, c.CefV8Handler_Execute, func(_, name, object c.P, n uintptr, args, result, exception c.P) uintptr {
		if n > 0 {
			now := c.Call(c.Get[c.P](args, 0), c.CefV8Value_GetIntValue)
			if x := c.Fn("cef_v8_context_get_current_context"); x != 0 {
				if f := c.Call(x, c.CefV8Context_GetFrame); f != 0 {
					c.WithString(watched, func(s c.P) {
						m := c.Fn("cef_process_message_create", s)
						l := c.Call(m, c.CefProcessMessage_GetArgumentList)
						c.Call(l, c.CefListValue_SetInt, 0, now)
						c.Release(l)
						c.Call(f, c.CefFrame_SendProcessMessage, 0, m) // PID_BROWSER; it takes m
					})
					c.Release(f)
				}
				c.Release(x)
			}
		}
		for i := range n {
			c.Release(c.Get[c.P](args, i*8))
		}
		c.Release(object)
		return 1
	})
	h := c.Handler(c.SizeofCefRenderProcessHandler)
	c.On(h, c.CefRenderProcessHandler_OnContextCreated, func(_, browser, frame, context c.P) uintptr {
		defer c.Release(browser, frame, context)
		if !strings.HasPrefix(c.Take(c.Call(frame, c.CefFrame_GetUrl)), "http") {
			return 0
		}
		box := c.Zero(16) // what eval returns: a value, or an exception
		defer c.Free(box)
		c.WithString(watch, func(code c.P) {
			c.WithString("", func(from c.P) {
				c.Call(context, c.CefV8Context_Eval, code, from, 0, box, box+8)
			})
		})
		start := c.Get[c.P](box, 0)
		c.Release(c.Get[c.P](box, 8))
		if start == 0 {
			return 0
		}
		c.WithString("tell", func(name c.P) {
			f := c.Fn("cef_v8_value_create_function", name, tell)
			arg := c.Zero(8)
			c.Set(arg, 0, f) // the call takes it
			c.Release(c.Call(start, c.CefV8Value_ExecuteFunctionWithContext, c.AddRef(context), 0, 1, arg))
			c.Free(arg)
		})
		c.Release(start)
		return 0
	})
	return h
}
