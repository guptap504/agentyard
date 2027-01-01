// Package guest is the inside-the-VM half of agentyard: the hook relay
// (`agentyard guest hook <Event>`) and the stdio MCP server (`agentyard guest
// mcp`). Both are stateless clients of the host broker, reached over the
// agent socket bridged in at /run/agentyard.sock (PLAN.md §4.1). The socket is
// the identity; nothing here is trusted by the broker beyond that.
//
// Environment (both commands):
//
//	AGENTYARD_SOCK   the agent socket (default /run/agentyard.sock)
//	AGENTYARD_STATE  the agent's state dir, home of the hook spool (default /state)
//	AGENTYARD_AGENT  the agent's address: which it is of those in its sandbox
//	AGENTYARD_DEBUG  non-empty: say on stderr why something failed
package guest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

// Defaults.
const (
	DefaultSock  = "/run/agentyard.sock"
	DefaultState = "/state"
	SpoolName    = wire.SpoolName
)

// errNotSent: the request never reached the broker (dial, hello or the
// write failed). Retrying is safe.
type errNotSent struct{ err error }

func (e *errNotSent) Error() string { return e.err.Error() }
func (e *errNotSent) Unwrap() error { return e.err }

// errLost: the request was written, and then the connection died before
// its answer. The outcome is unknown.
type errLost struct {
	err   error
	after time.Duration
}

func (e *errLost) Error() string { return e.err.Error() }
func (e *errLost) Unwrap() error { return e.err }

// conn is one connection to the broker. It is up only once the broker
// answered its hello: inside a smolvm guest connect() succeeds even when
// nothing listens on the host (P4), so the dial alone proves nothing.
// Requests are multiplexed by id, so tool calls run concurrently.
type conn struct {
	c     net.Conn
	w     *wire.Writer
	agent string // the broker's name for us, from the hello

	mu     sync.Mutex
	pend   map[string]*pending
	nextID int64

	dead chan struct{}
	err  error // why it died; read after dead is closed
	once sync.Once
}

type pending struct {
	progress chan wire.ProgressParams
	done     chan *wire.Message
}

// dial connects to the socket at path and says hello. ctx bounds both.
func dial(ctx context.Context, path, role, hint string, tools ...string) (*conn, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	return handshake(ctx, c, role, hint, tools...)
}

// handshake says hello on a fresh connection; ctx bounds the answer. On
// failure c is closed.
func handshake(ctx context.Context, c net.Conn, role, hint string, tools ...string) (*conn, error) {
	bc := &conn{c: c, w: wire.NewWriter(c), pend: map[string]*pending{}, dead: make(chan struct{})}
	if dl, ok := ctx.Deadline(); ok {
		c.SetWriteDeadline(dl)
	}
	go bc.readLoop()
	stop := context.AfterFunc(ctx, func() { bc.kill(ctx.Err()) })
	defer stop()
	raw, err := bc.call(ctx, wire.MethodHello, wire.HelloParams{Proto: wire.Proto, Role: role, AgentHint: hint, Tools: tools}, nil)
	if err != nil {
		bc.kill(err)
		if we, ok := errors.AsType[*wire.Error](err); ok {
			return nil, fmt.Errorf("the broker refused the hello: %s", we.Message)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("no answer to hello: %w", ctx.Err())
		}
		return nil, fmt.Errorf("no broker behind the socket (%v)", errors.Unwrap(err))
	}
	if !stop() { // ctx ended right as the hello came back
		return nil, fmt.Errorf("no answer to hello: %w", ctx.Err())
	}
	var hr wire.HelloResult
	_ = json.Unmarshal(raw, &hr)
	bc.agent = hr.Agent
	c.SetWriteDeadline(time.Time{})
	return bc, nil
}

func (bc *conn) kill(err error) {
	bc.once.Do(func() {
		if err == nil {
			err = errors.New("closed")
		}
		bc.err = err
		bc.c.Close()
		close(bc.dead)
	})
}

func (bc *conn) close() { bc.kill(errors.New("closed")) }

func (bc *conn) alive() bool {
	select {
	case <-bc.dead:
		return false
	default:
		return true
	}
}

func (bc *conn) readLoop() {
	r := wire.NewReader(bc.c)
	for {
		m, err := r.Next()
		var le *wire.LineError
		switch {
		case errors.As(err, &le):
			continue // one bad line; the stream is still in sync
		case errors.Is(err, io.EOF):
			bc.kill(errors.New("the broker closed the connection"))
			return
		case err != nil:
			bc.kill(err)
			return
		}
		switch {
		case m.IsNotification() && m.Method == wire.MethodProgress:
			var p wire.ProgressParams
			if m.DecodeParams(&p) != nil {
				continue
			}
			bc.mu.Lock()
			pd := bc.pend[string(p.ID)]
			bc.mu.Unlock()
			if pd != nil {
				select {
				case pd.progress <- p:
				default: // never block the reader; progress is advisory
				}
			}
		case m.IsResponse():
			bc.mu.Lock()
			pd := bc.pend[string(m.ID)]
			delete(bc.pend, string(m.ID))
			bc.mu.Unlock()
			if pd != nil {
				pd.done <- m
			}
		}
	}
}

// call sends one request and waits for its answer, handing each progress
// notification for it to progress (which may be nil) on the caller's
// goroutine. Errors:
//   - *wire.Error: the broker's answer was an error
//   - *errNotSent: nothing reached the broker
//   - *errLost: sent, then the connection died; outcome unknown
//   - ctx.Err(): the caller gave up; a cancel notification was sent
func (bc *conn) call(ctx context.Context, method string, params any, progress func(wire.ProgressParams)) (json.RawMessage, error) {
	bc.mu.Lock()
	bc.nextID++
	id := bc.nextID
	bc.mu.Unlock()
	m, err := wire.NewRequest(id, method, params)
	if err != nil {
		return nil, &errNotSent{err}
	}
	pd := &pending{progress: make(chan wire.ProgressParams, 64), done: make(chan *wire.Message, 1)}
	key := string(m.ID)
	bc.mu.Lock()
	bc.pend[key] = pd
	bc.mu.Unlock()
	defer func() {
		bc.mu.Lock()
		delete(bc.pend, key)
		bc.mu.Unlock()
	}()
	if !bc.alive() {
		return nil, &errNotSent{bc.err}
	}
	start := time.Now()
	if err := bc.w.Send(m); err != nil {
		bc.kill(err)
		return nil, &errNotSent{err}
	}
	for {
		select {
		case p := <-pd.progress:
			if progress != nil {
				progress(p)
			}
		case r := <-pd.done:
			return r.Result, r.DecodeResult(nil)
		case <-bc.dead:
			select { // an answer that raced the disconnect still counts
			case r := <-pd.done:
				return r.Result, r.DecodeResult(nil)
			default:
			}
			return nil, &errLost{err: bc.err, after: time.Since(start)}
		case <-ctx.Done():
			if n, err := wire.NewNotification(wire.MethodCancel, wire.CancelParams{ID: m.ID}); err == nil {
				bc.c.SetWriteDeadline(time.Now().Add(time.Second))
				bc.w.Send(n)
				bc.c.SetWriteDeadline(time.Time{})
			}
			return nil, ctx.Err()
		}
	}
}
