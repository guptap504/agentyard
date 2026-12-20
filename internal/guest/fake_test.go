package guest

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// fakeBroker is a scriptable broker on a unix socket, speaking internal/wire.
// Handlers run per request on their own goroutine and may send progress,
// sleep, or drop the connection.
type fakeBroker struct {
	t    *testing.T
	path string
	ln   *net.UnixListener

	mu       sync.Mutex
	hellos   []wire.HelloParams
	hooks    []wire.HookParams
	calls    []recv
	cancels  []string // request ids
	conns    []net.Conn
	handlers map[string]handler
	helloFn  func() (any, *wire.Error) // nil: answer {agent: "frontend"}
	helloLag time.Duration
}

type recv struct {
	Method string
	ID     string
	Params json.RawMessage
}

// fakeCall is what a handler gets: the request and a way to talk back.
type fakeCall struct {
	b    *fakeBroker
	c    net.Conn
	w    *wire.Writer
	m    *wire.Message
	gone chan struct{} // closed when the connection ends
}

func (fc *fakeCall) progress(p wire.ProgressParams) {
	p.ID = fc.m.ID
	n, _ := wire.NewNotification(wire.MethodProgress, p)
	fc.w.Send(n)
}

// drop kills the connection (a broker crash, as the guest sees it).
func (fc *fakeCall) drop() { fc.c.Close() }

type handler func(fc *fakeCall) (any, *wire.Error)

// shortDir is a temp dir short enough for a unix socket path (macOS caps
// them at 104 bytes; t.TempDir() is long).
func shortDir(t *testing.T) string {
	dir, err := os.MkdirTemp("", "smg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newFakeBroker(t *testing.T, dir string) *fakeBroker {
	return newFakeBrokerAt(t, filepath.Join(dir, "a.sock"))
}

func newFakeBrokerAt(t *testing.T, path string) *fakeBroker {
	b := &fakeBroker{t: t, path: path, handlers: map[string]handler{}}
	b.start()
	t.Cleanup(b.stop)
	return b
}

func (b *fakeBroker) start() {
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: b.path, Net: "unix"})
	if err != nil {
		b.t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false) // a stopped broker leaves its socket file, like a smolvm guest sees it
	b.mu.Lock()
	b.ln = ln
	b.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b.mu.Lock()
			b.conns = append(b.conns, c)
			b.mu.Unlock()
			go b.serve(c)
		}
	}()
}

// stop closes the listener and every connection. The socket file stays, so
// a dial gets "connection refused".
func (b *fakeBroker) stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ln != nil {
		b.ln.Close()
		b.ln = nil
	}
	for _, c := range b.conns {
		c.Close()
	}
	b.conns = nil
}

// restart replaces the socket with a fresh listener, as a restarted broker does.
func (b *fakeBroker) restart() {
	b.stop()
	os.Remove(b.path)
	b.start()
}

func (b *fakeBroker) handle(method string, h handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[method] = h
}

func (b *fakeBroker) serve(c net.Conn) {
	defer c.Close()
	r, w := wire.NewReader(c), wire.NewWriter(c)
	gone := make(chan struct{})
	defer close(gone)
	first := true
	for {
		m, err := r.Next()
		if _, ok := errors.AsType[*wire.LineError](err); ok {
			continue
		}
		if err != nil {
			return
		}
		if m.IsNotification() && m.Method == wire.MethodCancel {
			var p wire.CancelParams
			m.DecodeParams(&p)
			b.mu.Lock()
			b.cancels = append(b.cancels, string(p.ID))
			b.mu.Unlock()
			continue
		}
		if !m.IsRequest() {
			continue
		}
		if first {
			first = false
			if m.Method != wire.MethodHello {
				w.Send(wire.NewError(m.ID, &wire.Error{Code: wire.CodeInvalidRequest, Message: "hello first"}))
				return
			}
			var hp wire.HelloParams
			m.DecodeParams(&hp)
			b.mu.Lock()
			b.hellos = append(b.hellos, hp)
			fn, lag := b.helloFn, b.helloLag
			b.mu.Unlock()
			time.Sleep(lag)
			var res any = wire.HelloResult{Agent: "frontend", Proto: wire.Proto}
			var we *wire.Error
			if fn != nil {
				res, we = fn()
			}
			if we != nil {
				w.Send(wire.NewError(m.ID, we))
				return
			}
			if res == nil {
				continue // never answers
			}
			out, _ := wire.NewResult(m.ID, res)
			w.Send(out)
			continue
		}
		b.mu.Lock()
		if m.Method == wire.MethodHook {
			var hp wire.HookParams
			m.DecodeParams(&hp)
			b.hooks = append(b.hooks, hp)
		}
		b.calls = append(b.calls, recv{Method: m.Method, ID: string(m.ID), Params: m.Params})
		h := b.handlers[m.Method]
		b.mu.Unlock()
		fc := &fakeCall{b: b, c: c, w: w, m: m, gone: gone}
		go func() {
			var res any = map[string]any{"ok": true}
			var we *wire.Error
			if h != nil {
				res, we = h(fc)
			}
			switch {
			case we != nil:
				w.Send(wire.NewError(m.ID, we))
			case res != nil:
				out, _ := wire.NewResult(m.ID, res)
				w.Send(out)
			}
		}()
	}
}

func (b *fakeBroker) hookEvents() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []string
	for _, h := range b.hooks {
		e := h.Event
		if h.Replayed {
			e += "(r)"
		}
		out = append(out, e)
	}
	return out
}

func (b *fakeBroker) gotCalls() []recv {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]recv(nil), b.calls...)
}

func (b *fakeBroker) gotCancels() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.cancels...)
}

// waitFor polls cond for up to 5 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (b *fakeBroker) setHello(fn func() (any, *wire.Error)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.helloFn = fn
}
