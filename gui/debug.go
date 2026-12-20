//go:build debug

package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// debugLights reports where macOS draws the window's buttons, and
// debugSnap writes the page as a PNG (debug_darwin.go).
var (
	debugLights func(application.Window) string
	debugSnap   func(application.Window, string) error
)

// A test hook, built only with -tags debug: $AGENTYARD_GUI_DEBUG_SOCK is a
// Unix socket where POST /eval runs a JS expression in the window and
// answers with its JSON value, so a test can drive the app from a shell.
func init() {
	debugHook = func(app *application.App, svc *Service, win func() application.Window) {
		path := os.Getenv("AGENTYARD_GUI_DEBUG_SOCK")
		if path == "" {
			return
		}
		var mu sync.Mutex
		next := 0
		wait := map[string]chan string{}
		app.Event.On("debug-reply", func(e *application.CustomEvent) {
			m, _ := e.Data.(map[string]any)
			id, _ := m["id"].(string)
			v, _ := m["value"].(string)
			mu.Lock()
			ch := wait[id]
			mu.Unlock()
			if ch != nil {
				ch <- v
			}
		})
		os.Remove(path)
		ln, err := net.Listen("unix", path)
		if err != nil {
			return
		}
		os.Chmod(path, 0o600)
		go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/terms" { // the terminals the service holds: id agent window
				svc.mu.Lock()
				out := []string{}
				for id, t := range svc.terms {
					out = append(out, id+" "+t.agent+" "+t.window)
				}
				svc.mu.Unlock()
				sort.Strings(out)
				json.NewEncoder(w).Encode(out)
				return
			}
			if r.URL.Path == "/lights" && debugLights != nil { // macOS's window buttons, where they are
				io.WriteString(w, debugLights(win())+"\n")
				return
			}
			if r.URL.Path == "/snap" && debugSnap != nil { // POST the PNG's path
				p, _ := io.ReadAll(r.Body)
				if err := debugSnap(win(), string(p)); err != nil {
					http.Error(w, err.Error(), 500)
					return
				}
				io.WriteString(w, "ok\n")
				return
			}
			js, _ := io.ReadAll(r.Body)
			mu.Lock()
			next++
			id := strconv.Itoa(next)
			ch := make(chan string, 1)
			wait[id] = ch
			mu.Unlock()
			defer func() { mu.Lock(); delete(wait, id); mu.Unlock() }()
			q, _ := json.Marshal(id)
			win().ExecJS(`(async()=>{let r;try{r=await (` + string(js) + `)}catch(e){r='ERR '+e};window.__smReply(` + string(q) + `, JSON.stringify(r===undefined?null:r))})()`)
			select {
			case v := <-ch:
				io.WriteString(w, v+"\n")
			case <-time.After(60 * time.Second):
				http.Error(w, "timeout", 504)
			}
		}))
	}
}
