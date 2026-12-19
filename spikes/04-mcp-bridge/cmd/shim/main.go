// shim: a stateless stdio MCP server. Every tool call is forwarded as a
// JSON-RPC request over the agent socket (AGENTYARD_SOCK, default
// /run/agentyard.sock). Broker "progress" notifications are relayed as MCP
// progress notifications when the MCP client supplied a progress token.
//
// Env:
//
//	AGENTYARD_SOCK      socket path (default /run/agentyard.sock)
//	AGENTYARD_DIAL      "persistent" (default: one lazily-dialled conn, redialled after failure) or "per-call"
//	AGENTYARD_SHIM_LOG  append a log here (stderr is used otherwise)
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"agentyard-spike/p4/internal/wire"
)

var (
	sockPath = envOr("AGENTYARD_SOCK", "/run/agentyard.sock")
	perCall  = os.Getenv("AGENTYARD_DIAL") == "per-call"
	nextID   atomic.Int64
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// ---- broker connection (a cache, not state: losing it loses nothing) ----

type pending struct {
	progress chan wire.Progress
	done     chan wire.Msg
}

type brokerConn struct {
	c    net.Conn
	w    *wire.Writer
	mu   sync.Mutex
	pend map[string]*pending
	dead chan struct{}
	err  error
	once sync.Once
}

func dial() (*brokerConn, error) {
	c, err := net.DialTimeout("unix", sockPath, 3*time.Second)
	if err != nil {
		return nil, err
	}
	bc := &brokerConn{c: c, w: wire.NewWriter(c), pend: map[string]*pending{}, dead: make(chan struct{})}
	go bc.readLoop()
	// Inside a smolvm guest the --mount-socket proxy accepts the connect even
	// when nothing listens on the host, so a successful dial proves nothing.
	// A hello round-trip does: only then is the connection "up".
	if err := bc.hello(); err != nil {
		bc.kill(err)
		return nil, err
	}
	return bc, nil
}

func (bc *brokerConn) hello() error {
	id := wire.MustJSON(nextID.Add(1))
	pd := &pending{progress: make(chan wire.Progress, 1), done: make(chan wire.Msg, 1)}
	bc.mu.Lock()
	bc.pend[string(id)] = pd
	bc.mu.Unlock()
	defer func() { bc.mu.Lock(); delete(bc.pend, string(id)); bc.mu.Unlock() }()
	if err := bc.w.Send(wire.Msg{ID: id, Method: "hello", Params: wire.MustJSON(map[string]any{"shim": "p4"})}); err != nil {
		return fmt.Errorf("hello: %v", err)
	}
	select {
	case m := <-pd.done:
		if m.Error != nil {
			return fmt.Errorf("hello: %s", m.Error.Message)
		}
		log.Printf("hello ok: %s", m.Result)
		return nil
	case <-bc.dead:
		return fmt.Errorf("no broker behind the socket (%v)", bc.err)
	case <-time.After(3 * time.Second):
		return errors.New("hello: no answer from broker in 3s")
	}
}

func (bc *brokerConn) kill(err error) {
	bc.once.Do(func() {
		bc.err = err
		bc.c.Close()
		close(bc.dead)
	})
}

func (bc *brokerConn) readLoop() {
	r := wire.NewReader(bc.c)
	for {
		m, err := r.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("broker closed the connection")
			}
			bc.kill(err)
			return
		}
		switch {
		case m.Method == "progress":
			var p wire.Progress
			if json.Unmarshal(m.Params, &p) != nil {
				continue
			}
			bc.mu.Lock()
			pd := bc.pend[string(p.ID)]
			bc.mu.Unlock()
			if pd != nil {
				select {
				case pd.progress <- p:
				default: // never block the reader; drop if the handler is behind
				}
			}
		case len(m.ID) > 0:
			bc.mu.Lock()
			pd := bc.pend[string(m.ID)]
			bc.mu.Unlock()
			if pd != nil {
				pd.done <- m
			}
		}
	}
}

var (
	curMu sync.Mutex
	cur   *brokerConn
)

// getConn returns a live connection, dialling if there is none or the last died.
func getConn() (*brokerConn, error) {
	if perCall {
		return dial()
	}
	curMu.Lock()
	defer curMu.Unlock()
	if cur != nil {
		select {
		case <-cur.dead:
			cur = nil
		default:
			return cur, nil
		}
	}
	bc, err := dial()
	if err != nil {
		return nil, err
	}
	log.Printf("connected to broker at %s", sockPath)
	cur = bc
	return bc, nil
}

// forward sends one request to the broker and waits for its response,
// relaying progress to the MCP client if it asked for progress.
func forward(ctx context.Context, req *mcp.CallToolRequest, method string, params any) (json.RawMessage, error) {
	start := time.Now()
	bc, err := getConn()
	if err != nil {
		return nil, fmt.Errorf("agentyard broker unreachable (%s: %v). The host side is down or restarting; nothing was sent. Retry in a few seconds", sockPath, err)
	}
	if perCall {
		defer bc.kill(errors.New("per-call close"))
	}
	id := wire.MustJSON(nextID.Add(1))
	pd := &pending{progress: make(chan wire.Progress, 64), done: make(chan wire.Msg, 1)}
	bc.mu.Lock()
	bc.pend[string(id)] = pd
	bc.mu.Unlock()
	defer func() { bc.mu.Lock(); delete(bc.pend, string(id)); bc.mu.Unlock() }()

	if err := bc.w.Send(wire.Msg{ID: id, Method: method, Params: wire.MustJSON(params)}); err != nil {
		bc.kill(err)
		return nil, fmt.Errorf("agentyard broker connection broken while sending (%v); the call was probably not delivered. Retry", err)
	}
	token := req.Params.GetProgressToken()
	var nprog int
	for {
		select {
		case p := <-pd.progress:
			nprog++
			if token != nil {
				if err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token, Progress: p.Progress, Total: p.Total, Message: p.Message,
				}); err != nil {
					log.Printf("id=%s relay progress: %v", id, err)
				}
			}
		case m := <-pd.done:
			log.Printf("id=%s %s done in %s (progress from broker: %d, token: %v)", id, method, time.Since(start).Round(time.Millisecond), nprog, token != nil)
			if m.Error != nil {
				return nil, fmt.Errorf("broker error %d: %s", m.Error.Code, m.Error.Message)
			}
			return m.Result, nil
		case <-bc.dead:
			select { // a response that raced the disconnect still wins
			case m := <-pd.done:
				if m.Error == nil {
					return m.Result, nil
				}
			default:
			}
			return nil, fmt.Errorf("lost the agentyard broker connection mid-call after %s (%v). The host may have restarted; this call's outcome is unknown. Retry (the next call reconnects)", time.Since(start).Round(time.Second), bc.err)
		case <-ctx.Done():
			_ = bc.w.Send(wire.Msg{Method: "cancel", Params: wire.MustJSON(wire.Cancel{ID: id})})
			log.Printf("id=%s %s cancelled by MCP client after %s", id, method, time.Since(start).Round(time.Millisecond))
			return nil, ctx.Err()
		}
	}
}

// ---- tools ----

type pingIn struct{}

type waitIn struct {
	Seconds  int  `json:"seconds" jsonschema:"how long the host should block before replying"`
	Progress bool `json:"progress,omitempty" jsonschema:"ask the host to send a progress notification every 10 s"`
}

// result wraps the broker's JSON with what the shim saw, so a human (or
// Claude) reading the tool output can tell whether a progress token came in.
func result(raw json.RawMessage, req *mcp.CallToolRequest, start time.Time) *mcp.CallToolResult {
	out := map[string]any{
		"broker":                 raw,
		"shim_elapsed_ms":        time.Since(start).Milliseconds(),
		"progress_token_present": req.Params.GetProgressToken() != nil,
	}
	b, _ := json.Marshal(out)
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

func main() {
	if p := os.Getenv("AGENTYARD_SHIM_LOG"); p != "" {
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	log.SetPrefix("shim[" + strconv.Itoa(os.Getpid()) + "] ")
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("start sock=%s per-call=%v", sockPath, perCall)

	s := mcp.NewServer(&mcp.Implementation{Name: "agentyard-shim-spike", Version: "p4"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_ping", Description: "Round-trip to the agentyard host broker; returns pong and the host's time."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ pingIn) (*mcp.CallToolResult, any, error) {
			start := time.Now()
			raw, err := forward(ctx, req, "a2a_ping", map[string]any{})
			if err != nil {
				return nil, nil, err
			}
			return result(raw, req, start), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_wait", Description: "Ask the agentyard host broker to block for N seconds before replying (timeout test). Optional progress notifications every 10 s."},
		func(ctx context.Context, req *mcp.CallToolRequest, in waitIn) (*mcp.CallToolResult, any, error) {
			start := time.Now()
			log.Printf("a2a_wait seconds=%d progress=%v token=%v", in.Seconds, in.Progress, req.Params.GetProgressToken())
			raw, err := forward(ctx, req, "a2a_wait", in)
			if err != nil {
				return nil, nil, err
			}
			return result(raw, req, start), nil, nil
		})
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Printf("exit: %v", err)
	}
	log.Printf("stdin closed, exiting")
}
