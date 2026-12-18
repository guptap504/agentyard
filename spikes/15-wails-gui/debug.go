package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// The debug socket ($WAILSGUI_DEBUG_SOCK, tests only): POST /eval with a JS
// expression runs it in the window and answers with its JSON value, so a
// test can read the page's state from the shell.
type debugEval struct {
	mu   sync.Mutex
	next int
	wait map[string]chan string
}

var dbg = &debugEval{wait: map[string]chan string{}}

// DebugReply is how the page answers an eval (tests only).
func (m *Mesh) DebugReply(id, value string) {
	dbg.mu.Lock()
	ch := dbg.wait[id]
	dbg.mu.Unlock()
	if ch != nil {
		ch <- value
	}
}

func serveDebug(window func() application.Window, path string) {
	os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return
	}
	http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		js, _ := io.ReadAll(r.Body)
		dbg.mu.Lock()
		dbg.next++
		id := strconv.Itoa(dbg.next)
		ch := make(chan string, 1)
		dbg.wait[id] = ch
		dbg.mu.Unlock()
		defer func() { dbg.mu.Lock(); delete(dbg.wait, id); dbg.mu.Unlock() }()
		q, _ := json.Marshal(id)
		win := window()
		if win == nil {
			http.Error(w, "no window", 500)
			return
		}
		win.ExecJS(`(async()=>{let r;try{r=await (` + string(js) + `)}catch(e){r='ERR '+e};window.__p15reply(` + string(q) + `, JSON.stringify(r===undefined?null:r))})()`)
		select {
		case v := <-ch:
			io.WriteString(w, v+"\n")
		case <-time.After(60 * time.Second):
			http.Error(w, "timeout", 504)
		}
	}))
}
