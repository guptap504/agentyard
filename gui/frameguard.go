package main

// The canvas runs Excalidraw on scenes agents write, in a frame of its own
// (frontend/canvas.html) sandboxed to an opaque origin: it must never reach
// the Service's methods (start, stop, settings, sending tasks) or the
// terminals' streams. Outside its server mode Wails takes every request to
// /wails/ from the page, so frameGuard is in front of it:
//
//   - /wails/ answers the app's own page only. The frame's requests carry
//     Origin: null (an opaque origin can't make a same-origin request), and
//     it can't add the x-wails-* headers the runtime always sends, not
//     without a CORS preflight, which is refused here (no OPTIONS, and no
//     Access-Control-Allow-* headers on these answers).
//   - The rest is the app's own files (scripts, styles, fonts): anyone in
//     the webview may read them, so Access-Control-Allow-Origin: *, which
//     an opaque origin needs to load module scripts and fonts at all.

import (
	"net/http"
	"strings"
)

// frameGuard is the asset server's middleware (see above).
func frameGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/wails/") {
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}
			next.ServeHTTP(w, r)
			return
		}
		if !fromThePage(r) {
			http.Error(w, "not from the app's page", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// fromThePage says whether a /wails/ request is the app page's own.
func fromThePage(r *http.Request) bool {
	if r.Method == http.MethodOptions || r.Header.Get("Origin") == "null" {
		return false
	}
	switch p := r.URL.Path; {
	case p == "/wails/runtime.js" || p == "/wails/transport.js" || p == "/wails/custom.js":
		return true // the runtime's own scripts: files, nothing they run
	case strings.HasPrefix(p, "/wails/eventpayload/"):
		return true // an event's payload, fetched by a random id the page alone is told
	}
	for k := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-wails-") {
			return true
		}
	}
	return false
}
