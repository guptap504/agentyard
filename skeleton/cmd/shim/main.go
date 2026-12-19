// shim: the walking skeleton's guest MCP server (stdio). Stateless: every
// tool call is forwarded as one JSON-RPC request over the agent socket
// (AGENTYARD_SOCK, default /run/agentyard.sock) to the host broker, which is
// where identity (the socket), tasks and policy live. Ported from the P4 spike
// (connection handling, hello, progress relay, cancel) with the a2a_* tools.
//
// Env: AGENTYARD_SOCK, AGENTYARD_SHIM_LOG (append log here; stderr otherwise).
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

	"agentyard-skeleton/wire"
)

var (
	sockPath = envOr("AGENTYARD_SOCK", "/run/agentyard.sock")
	nextID   atomic.Int64
)

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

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
	// In a smolvm guest connect() succeeds even with no host listener: only a hello reply proves the broker is there.
	id := wire.MustJSON(nextID.Add(1))
	pd := &pending{progress: make(chan wire.Progress, 1), done: make(chan wire.Msg, 1)}
	bc.mu.Lock()
	bc.pend[string(id)] = pd
	bc.mu.Unlock()
	if err := bc.w.Send(wire.Msg{ID: id, Method: "hello", Params: wire.MustJSON(map[string]any{"shim": "skeleton"})}); err != nil {
		bc.kill(err)
		return nil, err
	}
	select {
	case m := <-pd.done:
		if m.Error != nil {
			bc.kill(errors.New(m.Error.Message))
			return nil, errors.New(m.Error.Message)
		}
		log.Printf("hello ok: %s", m.Result)
		return bc, nil
	case <-bc.dead:
		return nil, fmt.Errorf("no broker behind the socket (%v)", bc.err)
	case <-time.After(3 * time.Second):
		bc.kill(errors.New("hello timeout"))
		return nil, errors.New("no answer from broker in 3s")
	}
}

func (bc *brokerConn) kill(err error) {
	bc.once.Do(func() { bc.err = err; bc.c.Close(); close(bc.dead) })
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
				default:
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

func getConn() (*brokerConn, error) {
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
	cur = bc
	return bc, nil
}

// forward sends one request and waits for the response, relaying broker
// progress as MCP progress (Claude always sends a progress token, P4).
func forward(ctx context.Context, req *mcp.CallToolRequest, method string, params any) (json.RawMessage, error) {
	start := time.Now()
	bc, err := getConn()
	if err != nil {
		return nil, fmt.Errorf("agentyard broker unreachable (%v). The host side is down or restarting; nothing was sent. Retry in a few seconds", err)
	}
	id := wire.MustJSON(nextID.Add(1))
	pd := &pending{progress: make(chan wire.Progress, 64), done: make(chan wire.Msg, 1)}
	bc.mu.Lock()
	bc.pend[string(id)] = pd
	bc.mu.Unlock()
	defer func() { bc.mu.Lock(); delete(bc.pend, string(id)); bc.mu.Unlock() }()
	if err := bc.w.Send(wire.Msg{ID: id, Method: method, Params: wire.MustJSON(params)}); err != nil {
		bc.kill(err)
		return nil, fmt.Errorf("agentyard broker connection broke while sending (%v); the call was probably not delivered. Retry", err)
	}
	token := req.Params.GetProgressToken()
	taskID := ""
	for {
		select {
		case p := <-pd.progress:
			if p.TaskID != "" {
				taskID = p.TaskID
			}
			if token != nil {
				if err := req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token, Progress: p.Progress, Total: p.Total, Message: p.Message,
				}); err != nil {
					log.Printf("id=%s relay progress: %v", id, err)
				}
			}
		case m := <-pd.done:
			log.Printf("id=%s %s done in %s", id, method, time.Since(start).Round(time.Millisecond))
			if m.Error != nil {
				return nil, fmt.Errorf("%s", m.Error.Message)
			}
			return m.Result, nil
		case <-bc.dead:
			select {
			case m := <-pd.done:
				if m.Error == nil {
					return m.Result, nil
				}
			default:
			}
			if taskID != "" {
				return nil, fmt.Errorf("lost the agentyard broker connection after %s (%v). Task %s is owned by the broker and keeps going; call a2a_get_task(%q) to check it, or wait for the reply to be delivered to you", time.Since(start).Round(time.Second), bc.err, taskID, taskID)
			}
			return nil, fmt.Errorf("lost the agentyard broker connection mid-call after %s (%v); outcome unknown. Retry (the next call reconnects)", time.Since(start).Round(time.Second), bc.err)
		case <-ctx.Done():
			_ = bc.w.Send(wire.Msg{Method: "cancel", Params: wire.MustJSON(wire.Cancel{ID: id})})
			log.Printf("id=%s %s cancelled by MCP client after %s", id, method, time.Since(start).Round(time.Millisecond))
			return nil, ctx.Err()
		}
	}
}

func text(raw json.RawMessage) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}
}

type noArgs struct{}

type sendIn struct {
	Peer     string `json:"peer" jsonschema:"name of the peer agent, e.g. backend"`
	Message  string `json:"message" jsonschema:"the full task for the peer: what to change and why, and what you need back. The peer cannot see your conversation"`
	Wait     *bool  `json:"wait,omitempty" jsonschema:"wait in this call for the peer's reply (default true). With false the call returns a task_id at once and the reply is delivered to you later"`
	TimeoutS *int   `json:"timeout_s,omitempty" jsonschema:"longest time to wait in seconds (default 1800, max 3600). If reached, the call returns status working and the reply is delivered to you later"`
}

type replyIn struct {
	TaskID    string         `json:"task_id" jsonschema:"the task id from the [a2a · from … · task t-N] header"`
	Summary   string         `json:"summary" jsonschema:"what you did, for the agent that asked: API changes, how to use them, anything they must do"`
	Artifacts map[string]any `json:"artifacts,omitempty" jsonschema:"optional details: commit (sha), branch, files (changed files), tests (test result)"`
}

type taskIn struct {
	TaskID string `json:"task_id" jsonschema:"task id, e.g. t-1"`
}

func main() {
	if p := os.Getenv("AGENTYARD_SHIM_LOG"); p != "" {
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	log.SetPrefix("shim[" + strconv.Itoa(os.Getpid()) + "] ")
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("start sock=%s", sockPath)

	s := mcp.NewServer(&mcp.Implementation{Name: "agentyard", Version: "skeleton"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_list_peers", Description: "List the agentyard peer agents you may delegate to, with their project, description and live state."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := forward(ctx, req, "a2a_list_peers", map[string]any{})
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_send_task", Description: "Delegate a task to a peer agent, which works on it in its own project and replies. " +
		"By default waits for the reply (progress shows the peer's live state). If the wait goes past 2 minutes it continues in the background and the reply arrives as a task notification; you don't need to poll."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sendIn) (*mcp.CallToolResult, any, error) {
			log.Printf("a2a_send_task peer=%s wait=%v timeout=%v toolUseId=%v", in.Peer, in.Wait, in.TimeoutS, req.Params.Meta["claudecode/toolUseId"])
			p := map[string]any{"peer": in.Peer, "message": in.Message, "tool_use_id": req.Params.Meta["claudecode/toolUseId"]}
			if in.Wait != nil {
				p["wait"] = *in.Wait
			}
			if in.TimeoutS != nil {
				p["timeout_s"] = *in.TimeoutS
			}
			raw, err := forward(ctx, req, "a2a_send_task", p)
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_reply", Description: "Finish a task another agent sent you (a message starting [a2a · from <agent> · task <id>]): send your summary and artifacts back to it. Call it exactly once per task, when the work is done (or if you can't do it, say why)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in replyIn) (*mcp.CallToolResult, any, error) {
			raw, err := forward(ctx, req, "a2a_reply", in)
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_check_inbox", Description: "Full text of tasks sent to you and replies to tasks you sent, with their status."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, any, error) {
			raw, err := forward(ctx, req, "a2a_check_inbox", map[string]any{})
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "a2a_get_task", Description: "Status and result of a task you sent or received."},
		func(ctx context.Context, req *mcp.CallToolRequest, in taskIn) (*mcp.CallToolResult, any, error) {
			raw, err := forward(ctx, req, "a2a_get_task", in)
			if err != nil {
				return nil, nil, err
			}
			return text(raw), nil, nil
		})
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Printf("exit: %v", err)
	}
	log.Printf("stdin closed, exiting")
}
