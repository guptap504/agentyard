package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/smolmesh/smolmesh/internal/broker"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/driver/fake"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// These tests run the guest against the real broker (internal/broker on fake
// drivers), so the two halves of the protocol can't drift apart.

const realMesh = `
version: 1
projects:
  frontend: { path: $ROOT/frontend, description: "Go CLI that lists users from the API." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API; owns openapi.yaml." }
peers:
  frontend: [backend]
  backend:  [frontend]
`

type noCheckpoints struct{}

func (noCheckpoints) Checkpoint(context.Context, string, string) (string, error) {
	return "0000000", nil
}

// startRealBroker runs a broker for frontend and backend in dir and returns
// frontend's agent socket. It stops at the end of the test, or at stop.
func startRealBroker(t *testing.T, dir string, opts broker.Options) (sock string, stop func()) {
	t.Helper()
	return startRealBrokerAudited(t, dir, opts, nil)
}

func startRealBrokerAudited(t *testing.T, dir string, opts broker.Options, rec broker.Recorder) (sock string, stop func()) {
	t.Helper()
	root := filepath.Join(dir, "repos")
	for _, p := range []string{"frontend", "backend"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	m, err := config.ParseMesh("mesh.yaml", []byte(strings.ReplaceAll(realMesh, "$ROOT", root)), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		t.Fatal(err)
	}
	tpl := fake.NewTemplates()
	for _, s := range specs {
		tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	b, err := broker.New(broker.Config{
		Dir: dir, Mesh: m, TZ: "UTC", VM: fake.NewVM(), Rex: fake.NewRex(), Templates: tpl, Harness: &fake.Harness{},
		Checkpoints: noCheckpoints{}, Options: opts, Audit: rec,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); b.Close() }) }
	t.Cleanup(stop)
	if err := b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	return broker.SocketPath(dir, "frontend"), stop
}

func TestRealBrokerHookAndTools(t *testing.T) {
	dir := shortDir(t)
	sock, _ := startRealBroker(t, dir, broker.Options{ProgressEvery: 200 * time.Millisecond})
	state := filepath.Join(dir, "state")
	os.Mkdir(state, 0o700)
	getenv := func(k string) string {
		return map[string]string{"SMOLMESH_SOCK": sock, "SMOLMESH_STATE": state, "SMOLMESH_AGENT": "frontend"}[k]
	}

	var out bytes.Buffer
	Hook(context.Background(), HookOptions{Event: "SessionStart", Stdin: strings.NewReader(`{"hook_event_name":"SessionStart","source":"startup"}`),
		Stdout: &out, Getenv: getenv, TTY: func() string { return "/dev/pts/0" }})
	if b := out.String(); !strings.Contains(b, "you are `frontend`") || !strings.Contains(b, "`backend`: Go stdlib HTTP API") || !strings.HasSuffix(b, "\n") {
		t.Errorf("brief = %q", b)
	}
	out.Reset()
	Hook(context.Background(), HookOptions{Event: "Stop", Stdin: strings.NewReader(`{"hook_event_name":"Stop","background_tasks":[]}`), Stdout: &out, Getenv: getenv})
	if out.Len() != 0 {
		t.Errorf("Stop printed %q", out.String())
	}

	e := newMCPEnvAt(t, sock)

	res := e.mustCall(wire.MethodListPeers, nil, "p", "")
	if res.IsError || !strings.Contains(text(res), `"backend"`) {
		t.Errorf("list_peers: %s", text(res))
	}

	res = e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "add cursor pagination to /users", "wait": false}, "p", "toolu_X")
	var task wire.Task
	if err := json.Unmarshal([]byte(text(res)), &task); res.IsError || err != nil || task.TaskID != "t-1" || !strings.Contains(task.Note, "[a2a reply · from backend · task t-1]") {
		t.Errorf("send_task wait=false: %s", text(res))
	}

	res = e.mustCall(wire.MethodGetTask, map[string]any{"task_id": "kstrsmzou"}, "p", "")
	if res.IsError || !strings.Contains(text(res), "not Claude's background task id") || !strings.Contains(text(res), `"t-1"`) {
		t.Errorf("get_task with Claude's id: %s", text(res))
	}

	// wait=true to the cap (1 s), with the broker's progress relayed.
	res = e.mustCall(wire.MethodSendTask, map[string]any{"peer": "backend", "message": "and a test", "timeout": 1}, "tok", "")
	if err := json.Unmarshal([]byte(text(res)), &task); res.IsError || err != nil || task.Status != wire.TaskWorking || task.TaskID != "t-2" {
		t.Errorf("capped wait: %s", text(res))
	}
	e.mu.Lock()
	n := len(e.progress)
	first := ""
	if n > 0 {
		first = e.progress[0].Message
	}
	e.mu.Unlock()
	if n < 3 || !strings.Contains(first, "task t-2 sent to backend") {
		t.Errorf("%d progress notifications relayed, first %q", n, first)
	}

	res = e.mustCall(wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "x"}, "p", "")
	if !res.IsError || !strings.Contains(text(res), `no task "t-1" addressed to you`) {
		t.Errorf("reply to own task: %v %s", res.IsError, text(res))
	}
	res = e.mustCall(wire.MethodCancelTask, map[string]any{"task_id": "t-1"}, "p", "")
	if res.IsError || !strings.Contains(text(res), `"canceled"`) {
		t.Errorf("cancel: %s", text(res))
	}
	res = e.mustCall(wire.MethodCheckInbox, nil, "p", "")
	if res.IsError || !strings.Contains(text(res), `"open"`) {
		t.Errorf("check_inbox: %s", text(res))
	}
}
