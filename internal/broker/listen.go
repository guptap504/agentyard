package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/smolmesh/smolmesh/internal/wire"
)

// SocketPath is an agent's socket, bridged into its VM at
// /run/smolmesh.sock. The socket is the identity (§4.1).
func SocketPath(dir, name string) string { return filepath.Join(dir, "agents", name+".sock") }

// ListenAgents opens every local agent's socket and serves it until ctx
// ends. It returns once all are listening.
func (b *Broker) ListenAgents(ctx context.Context) error {
	dir := filepath.Join(b.cfg.Dir, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b.mu.Lock()
	agents := b.agentList()
	b.mu.Unlock()
	var lns []net.Listener
	for _, a := range agents {
		path := SocketPath(b.cfg.Dir, a.spec.Name)
		_ = os.Remove(path) // a stale socket from an earlier run
		ln, err := net.Listen("unix", path)
		if err != nil {
			for _, l := range lns {
				l.Close()
			}
			return fmt.Errorf("agent socket for %s: %w", a.addr, err)
		}
		_ = os.Chmod(path, 0o600)
		lns = append(lns, ln)
		go b.serveAgent(ctx, a.addr, ln)
	}
	go func() {
		<-ctx.Done()
		for _, l := range lns {
			l.Close()
		}
	}()
	return nil
}

func (b *Broker) serveAgent(ctx context.Context, addr string, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go b.ServeConn(ctx, addr, c)
	}
}

// ServeConn serves one connection on addr's socket: a hello first, then
// acked hooks, pings and a2a tool calls. Tool calls run concurrently; a
// cancel notification or the connection closing ends the call's wait, but
// never the task.
func (b *Broker) ServeConn(ctx context.Context, addr string, c net.Conn) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); c.Close() }()
	r, w := wire.NewReader(c), wire.NewWriter(c)

	first, err := r.Next()
	if err != nil {
		return
	}
	if !first.IsRequest() || first.Method != wire.MethodHello {
		w.Send(wire.NewError(first.ID, &wire.Error{Code: wire.CodeInvalidRequest, Message: "the first message must be a hello request"}))
		return
	}
	var hello wire.HelloParams
	if err := first.DecodeParams(&hello); err != nil {
		w.Send(wire.NewError(first.ID, asWireErr(err)))
		return
	}
	if hello.Proto != wire.Proto {
		w.Send(wire.NewError(first.ID, &wire.Error{Code: wire.CodeInvalidRequest, Message: fmt.Sprintf("protocol %d isn't supported (the broker speaks %d)", hello.Proto, wire.Proto)}))
		return
	}
	reply(w, first.ID, wire.HelloResult{Agent: addr, Proto: wire.Proto}) // AgentHint is never trusted

	var mu sync.Mutex
	calls := map[string]context.CancelFunc{}
	for {
		m, err := r.Next()
		var le *wire.LineError
		switch {
		case errors.As(err, &le):
			if len(le.ID) > 0 {
				w.Send(wire.NewError(le.ID, asWireErr(le.Err)))
			}
			continue
		case errors.Is(err, io.EOF), err != nil:
			return // cancel() ends every call's wait
		}
		switch {
		case m.IsNotification() && m.Method == wire.MethodCancel:
			var p wire.CancelParams
			if m.DecodeParams(&p) == nil {
				mu.Lock()
				if f := calls[string(p.ID)]; f != nil {
					f()
				}
				mu.Unlock()
			}
		case !m.IsRequest():
			// stray responses and unknown notifications are ignored
		case m.Method == wire.MethodHook:
			at := b.clk.Now() // the host timestamps on receipt
			var p wire.HookParams
			if err := m.DecodeParams(&p); err != nil {
				w.Send(wire.NewError(m.ID, asWireErr(err)))
				continue
			}
			res, err := b.Hook(addr, p, at)
			if err != nil {
				w.Send(wire.NewError(m.ID, &wire.Error{Code: wire.CodeInternal, Message: err.Error()}))
				continue
			}
			reply(w, m.ID, res)
		case m.Method == wire.MethodPing:
			reply(w, m.ID, wire.PingResult{Agent: addr, HostRecvNs: b.clk.Now().UnixNano()})
		default:
			callCtx, stop := context.WithCancel(ctx)
			key := string(m.ID)
			mu.Lock()
			calls[key] = stop
			mu.Unlock()
			go func(m *wire.Message) {
				defer func() {
					mu.Lock()
					delete(calls, key)
					mu.Unlock()
					stop()
				}()
				progress := func(p wire.ProgressParams) {
					p.ID = m.ID
					if n, err := wire.NewNotification(wire.MethodProgress, p); err == nil {
						w.Send(n)
					}
				}
				res, err := b.Call(callCtx, addr, m.Method, m.Params, progress)
				if err != nil {
					w.Send(wire.NewError(m.ID, asWireErr(err)))
					return
				}
				reply(w, m.ID, res)
			}(m)
		}
	}
}

func reply(w *wire.Writer, id json.RawMessage, v any) {
	m, err := wire.NewResult(id, v)
	if err != nil {
		w.Send(wire.NewError(id, &wire.Error{Code: wire.CodeInternal, Message: err.Error()}))
		return
	}
	w.Send(m)
}

func asWireErr(err error) *wire.Error {
	var we *wire.Error
	if errors.As(err, &we) {
		return we
	}
	if errors.Is(err, context.Canceled) {
		return &wire.Error{Code: wire.CodeToolError, Message: "cancelled: the task goes on; its reply will be typed in"}
	}
	return &wire.Error{Code: wire.CodeInternal, Message: err.Error()}
}
