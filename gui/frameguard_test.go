package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The canvas's sandboxed frame can't call the Service or touch the
// terminal streams; the app's page can; anyone may read the app's files.
// Every request comes with the headers Wails adds to all of a window's
// requests (webViewAssetRequest.Header in pkg/application), as it does
// in the app: they're the frame's as much as the page's.
func TestFrameGuard(t *testing.T) {
	reached := false
	h := frameGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	try := func(method, path string, hdr map[string]string) (int, http.Header) {
		reached = false
		r := httptest.NewRequest(method, "wails://localhost"+path, strings.NewReader(`{"object":0,"method":0}`))
		r.Header.Set("x-wails-window-id", "1")
		r.Header.Set("x-wails-window-name", "main")
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code == http.StatusOK && !reached {
			t.Fatalf("%s %s: OK without the handler", method, path)
		}
		return w.Code, w.Header()
	}
	page := map[string]string{"x-wails-client-id": "abc", "Content-Type": "application/json"}
	for _, c := range []struct {
		name, method, path string
		hdr                map[string]string
		ok                 bool
	}{
		{"the page calls the Service", "POST", "/wails/runtime", page, true},
		{"the page sends a call's chunk", "POST", "/wails/runtime", map[string]string{"x-wails-client-id": "abc", "x-wails-chunk-id": "c"}, true},
		{"the page polls a terminal", "GET", "/wails/stream/poll", map[string]string{"x-wails-stream-session": "s"}, true},
		{"the page gets an event's payload", "GET", "/wails/eventpayload/123", nil, true},
		{"the runtime's script", "GET", "/wails/runtime.js", nil, true},
		// The frame: a simple POST (no preflight) carries Origin: null.
		{"the frame posts a call", "POST", "/wails/runtime", map[string]string{"Origin": "null", "Content-Type": "text/plain"}, false},
		// Its custom headers would need a preflight: refused.
		{"the frame's preflight", "OPTIONS", "/wails/runtime", map[string]string{"Origin": "null", "Access-Control-Request-Headers": "x-wails-client-id"}, false},
		{"the frame with the header", "POST", "/wails/runtime", map[string]string{"Origin": "null", "x-wails-client-id": "abc"}, false},
		// An <img> or no-cors GET: no Origin, and only the headers Wails
		// adds itself. Wails takes a call from the query when there's no
		// body, so this one would run.
		{"a GET with the call in its query", "GET", "/wails/runtime?object=0&method=0&args=%7B%7D", nil, false},
		{"a GET naming its window", "GET", "/wails/runtime?object=0&method=0&args=%7B%7D", map[string]string{"x-wails-window-name": "main"}, false},
		{"a frame's GET of a stream", "GET", "/wails/stream/send", nil, false},
		{"the frame's event payload", "GET", "/wails/eventpayload/123", map[string]string{"Origin": "null"}, false},
	} {
		code, h := try(c.method, c.path, c.hdr)
		if ok := code != http.StatusForbidden; ok != c.ok {
			t.Errorf("%s: %d", c.name, code)
		}
		if h.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: a /wails/ answer has CORS headers", c.name)
		}
	}
	// The app's files: readable from the frame's opaque origin.
	for _, p := range []string{"/canvas.html", "/assets/canvas-x.js", "/excalidraw/fonts/Excalifont/a.woff2"} {
		if code, h := try("GET", p, map[string]string{"Origin": "null"}); code != http.StatusOK || h.Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s: %d, ACAO %q", p, code, h.Get("Access-Control-Allow-Origin"))
		}
	}
}
