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
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/wire"
)

// SocketPath is an agent's socket, bridged into its VM at
// /run/agentyard.sock. The socket is the identity (§4.1).
func SocketPath(dir, name string) string { return filepath.Join(dir, "agents", name+".sock") }

// ListenAgents opens every local agent's socket and serves it until ctx
// ends or the broker closes. It returns once all are listening. Agents
// that a later SetMesh adds get their socket then, and a worker its own
// once Start has made its task go on.
func (b *Broker) ListenAgents(ctx context.Context) error {
	if err := b.recall(); err != nil {
		return err
	}
	dir := filepath.Join(b.cfg.Dir, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b.mu.Lock()
	b.listenCtx = ctx
	agents := b.agentList()
	b.mu.Unlock()
	for _, a := range agents {
		if a.worker != nil {
			continue
		}
		if err := b.listenAgent(a.addr, a.spec.Name, true); err != nil {
			b.closeListeners()
			return err
		}
	}
	go func() {
		select {
		case <-ctx.Done():
		case <-b.ctx.Done():
		}
		b.closeListeners()
	}()
	return nil
}

// listenAgent opens one agent's socket, and (withSSH: not a worker) its
// SSH agent socket, if the broker listens and it has none yet. Called
// without the lock.
func (b *Broker) listenAgent(addr, name string, withSSH bool) error {
	if config.SubOf(addr) != "" {
		return nil // it's on its main agent's (sayer)
	}
	b.mu.Lock()
	ctx := b.listenCtx
	_, open := b.listeners[addr]
	b.mu.Unlock()
	if ctx == nil || open {
		return nil
	}
	path := SocketPath(b.cfg.Dir, name)
	ln, err := listen.Unix(path) // in place of a stale one from an earlier run
	if err != nil {
		return fmt.Errorf("agent socket for %s: %w", addr, err)
	}
	// Its SSH agent socket: the user's keys it may use, if any (the
	// policy is read for each connection, so it's always there).
	var sshLn net.Listener
	if withSSH {
		sshPath := SSHSocketPath(b.cfg.Dir, name)
		if sshLn, err = listen.Unix(sshPath); err != nil {
			ln.Close()
			return fmt.Errorf("SSH agent socket for %s: %w", addr, err)
		}
	}
	b.mu.Lock()
	if b.listeners == nil {
		b.listeners = map[string]net.Listener{}
	}
	b.listeners[addr] = ln
	if sshLn != nil {
		b.listeners[addr+sshListener] = sshLn
	}
	b.mu.Unlock()
	go b.serveAgent(ctx, addr, ln)
	if sshLn != nil {
		go b.serveSSH(addr, sshLn)
	}
	return nil
}

// sshListener keys an agent's SSH socket in listeners.
const sshListener = "\x00ssh"

// SSHSocketPath is an agent's SSH agent socket (spec.Spec.SSHSocketPath).
func SSHSocketPath(dir, name string) string { return filepath.Join(dir, "agents", name+".ssh.sock") }

// closeListeners closes every agent socket, and returns once they're
// closed (and their files unlinked), so a new daemon can bind the same
// paths at once.
func (b *Broker) closeListeners() {
	b.closingLns.Lock()
	defer b.closingLns.Unlock()
	b.mu.Lock()
	lns := b.listeners
	b.listeners = nil
	b.mu.Unlock()
	for _, l := range lns {
		l.Close()
	}
}

// An agent's socket takes a connection for its MCP server and one for each
// hook that runs: these are the most at a time, how long one may stay quiet
// at first, and the most calls one may have waiting.
const (
	maxConns = 128
	maxCalls = 200
	// maxLines is the bytes of an agent's messages that are being read, or
	// whose calls wait: four of the longest.
	maxLines = 4 * wire.DefaultMaxLine
)

// helloWait is how long a connection may take to say hello.
const helloWait = 30 * time.Second

func (b *Broker) serveAgent(ctx context.Context, addr string, ln net.Listener) {
	limit, lines := listen.Limit{Max: maxConns}, wire.NewBudget(maxLines)
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		if c, ok := limit.Take(c); ok {
			go b.serveConn(ctx, addr, c, lines)
		}
	}
}

// ServeConn serves one connection on addr's socket: a hello first, then
// acked hooks, pings and a2a tool calls. Tool calls run concurrently; a
// cancel notification or the connection closing ends the call's wait, but
// never the task.
func (b *Broker) ServeConn(ctx context.Context, addr string, c net.Conn) {
	b.serveConn(ctx, addr, c, wire.NewBudget(maxLines))
}

// serveConn is ServeConn with the budget of all of addr's connections.
func (b *Broker) serveConn(ctx context.Context, addr string, c net.Conn, lines *wire.Budget) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); c.Close() }()
	r, w := wire.NewReader(c), wire.NewWriter(c)
	r.Share(lines)
	defer r.Release()

	hush := time.AfterFunc(b.helloWait, func() { c.Close() })
	first, err := r.Next()
	hush.Stop()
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
	addr = b.sayer(addr, hello.AgentHint) // which of the sandbox's agents; never one of another's
	if hello.Role == wire.RoleMCP && len(hello.Tools) > 0 {
		b.mu.Lock()
		if a := b.agents[addr]; a != nil {
			a.offers = hello.Tools
		}
		b.mu.Unlock()
	}
	reply(w, first.ID, wire.HelloResult{Agent: addr, Proto: wire.Proto})

	var mu sync.Mutex
	calls := map[string]context.CancelFunc{}
	running := 0 // an id may be used twice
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
		case m.IsNotification() && m.Method == wire.MethodToolFailed:
			var p wire.ToolFailedParams
			if m.DecodeParams(&p) == nil {
				b.toolFailed(addr, p)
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
			if errors.Is(err, errClosed) {
				return // unanswered, so the guest keeps it for the next daemon
			}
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
			full := running >= maxCalls || !lines.Take(len(m.Params))
			if !full {
				running++
				calls[key] = stop
			}
			mu.Unlock()
			if full {
				stop()
				w.Send(wire.NewError(m.ID, &wire.Error{Code: wire.CodeToolError, Message: "too many calls at once: wait for some to return"}))
				continue
			}
			go func(m *wire.Message) {
				defer func() {
					mu.Lock()
					running--
					delete(calls, key)
					mu.Unlock()
					lines.Give(len(m.Params))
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
	if we, ok := errors.AsType[*wire.Error](err); ok {
		return we
	}
	if errors.Is(err, context.Canceled) {
		return &wire.Error{Code: wire.CodeToolError, Message: "cancelled: the task goes on; its reply will be typed in"}
	}
	return &wire.Error{Code: wire.CodeInternal, Message: err.Error()}
}
