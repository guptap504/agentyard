package broker

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// withShortDir puts the broker's sockets under a short temp path: macOS
// caps unix socket paths at 104 bytes, and t.TempDir() is long.
func withShortDir(t *testing.T) option {
	return func(_ *harness, c *Config) {
		dir, err := os.MkdirTemp("", "sm")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		c.Dir = dir
	}
}

type client struct {
	t *testing.T
	c net.Conn
	r *wire.Reader
	w *wire.Writer
	n int
}

func dial(t *testing.T, path string) *client {
	t.Helper()
	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	return &client{t: t, c: c, r: wire.NewReader(c), w: wire.NewWriter(c)}
}

func (c *client) send(method string, params any) json.RawMessage {
	c.t.Helper()
	c.n++
	m, err := wire.NewRequest(c.n, method, params)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.w.Send(m); err != nil {
		c.t.Fatal(err)
	}
	return m.ID
}

func (c *client) next() *wire.Message {
	c.t.Helper()
	m, err := c.r.Next()
	if err != nil {
		c.t.Fatal(err)
	}
	return m
}

func (c *client) call(method string, params, result any) *wire.Error {
	c.t.Helper()
	c.send(method, params)
	m := c.next()
	if m.Error != nil {
		return m.Error
	}
	if err := m.DecodeResult(result); err != nil {
		c.t.Fatal(err)
	}
	return nil
}

// The socket is the identity: the hello's agent hint is never trusted.
// Hooks are acked (replayed ones too), with the brief on SessionStart; a2a
// calls get progress, and a cancel ends the wait but not the task.
func TestAgentSocket(t *testing.T) {
	h := newHarness(t, withShortDir(t))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := h.b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	c := dial(t, SocketPath(h.b.cfg.Dir, "frontend"))
	var hello wire.HelloResult
	if err := c.call(wire.MethodHello, wire.HelloParams{Proto: wire.Proto, Role: wire.RoleMCP, AgentHint: "backend"}, &hello); err != nil || hello.Agent != "frontend" {
		t.Fatalf("hello = %+v, %v", hello, err)
	}
	var ping wire.PingResult
	if err := c.call(wire.MethodPing, wire.PingParams{SentNs: 1}, &ping); err != nil || ping.Agent != "frontend" {
		t.Fatalf("ping = %+v, %v", ping, err)
	}
	var hook wire.HookResult
	err := c.call(wire.MethodHook, wire.HookParams{Event: "SessionStart", Input: json.RawMessage(`{"source":"startup"}`), Replayed: true}, &hook)
	if err != nil || !strings.Contains(hook.Stdout, "you are `frontend`") {
		t.Fatalf("SessionStart ack = %+v, %v", hook, err)
	}

	id := c.send(wire.MethodSendTask, wire.SendTaskParams{Peer: "backend", Message: "do it"})
	m := c.next()
	var p wire.ProgressParams
	if m.Method != wire.MethodProgress || m.DecodeParams(&p) != nil || p.TaskID != "t-1" || string(p.ID) != string(id) {
		t.Fatalf("first message = %+v", m)
	}
	n, _ := wire.NewNotification(wire.MethodCancel, wire.CancelParams{ID: id})
	c.w.Send(n)
	m = c.next()
	if m.Error == nil || !strings.Contains(m.Error.Message, "the task goes on") {
		t.Fatalf("after cancel = %+v", m)
	}
	var task wire.Task
	if err := c.call(wire.MethodGetTask, wire.TaskIDParams{TaskID: "t-1"}, &task); err != nil || task.Status != wire.TaskSubmitted {
		t.Fatalf("the task didn't outlive the wait: %+v %v", task, err)
	}
	if err := c.call(wire.MethodSendTask, wire.SendTaskParams{Peer: "infra", Message: "x"}, &task); err == nil || err.Code != wire.CodeToolError {
		t.Fatalf("ACL error = %v", err)
	}
	if err := c.call("a2a_nope", nil, &task); err == nil || err.Code != wire.CodeMethodNotFound {
		t.Fatalf("unknown method = %v", err)
	}

	// Every agent has its own socket.
	c2 := dial(t, SocketPath(h.b.cfg.Dir, "backend"))
	if err := c2.call(wire.MethodHello, wire.HelloParams{Proto: wire.Proto, Role: wire.RoleHook}, &hello); err != nil || hello.Agent != "backend" {
		t.Fatalf("backend hello = %+v, %v", hello, err)
	}
}

func TestAgentSocketNeedsHello(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		method string
		params any
		want   string
	}{
		{wire.MethodPing, wire.PingParams{}, "must be a hello"},
		{wire.MethodHello, wire.HelloParams{Proto: 99}, "protocol 99"},
	} {
		srv, cli := net.Pipe()
		go h.b.ServeConn(context.Background(), "frontend", srv)
		cl := &client{t: t, c: cli, r: wire.NewReader(cli), w: wire.NewWriter(cli)}
		var res any
		if err := cl.call(c.method, c.params, &res); err == nil || !strings.Contains(err.Message, c.want) {
			t.Errorf("%s: %v", c.method, err)
		}
		cli.Close()
	}
}

var (
	_ control.Daemon   = (*Broker)(nil)
	_ registry.Watcher = (*Broker)(nil)
)
