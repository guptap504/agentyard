package guest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/harness/claude"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// TestIT runs the real linux/arm64 binary inside a smolvm VM against broker
// sockets on the host: the real broker (internal/broker on fake drivers)
// for the happy paths, and the scripted fake broker for outages, losses and
// cancels. It needs smolvm and the P5 template, so it runs only with
// AGENTYARD_IT=1 (make it).
//
// The VM is smtest-c-1, created with testdata/vm/mkagent.sh (P5's; build
// its template first with testdata/vm/build-template.sh),
// and deleted at the end.
func TestIT(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") == "" {
		t.Skip("set AGENTYARD_IT=1 to run the VM integration test")
	}
	const vm = "smtest-c-1"
	_, here, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(here), "..", "..")
	mkagent := filepath.Join(repo, "internal", "guest", "testdata", "vm", "mkagent.sh")

	dir := testkit.ShortDir(t)
	guestDir := filepath.Join(dir, "guest")
	build := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(guestDir, "agentyard"), "./cmd/agentyard")
	build.Dir = repo
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm64")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	ws := filepath.Join(dir, "ws")
	os.MkdirAll(ws, 0o755)

	sock, stopReal := startRealBroker(t, dir, broker.Options{ProgressEvery: 300 * time.Millisecond})
	home, _ := os.UserHomeDir()
	stateDir := filepath.Join(home, ".agentyard-spike", "state", vm)
	spoolPath := filepath.Join(stateDir, SpoolName)

	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	exec.Command("smolvm", "machine", "delete", "--name", vm, "-f").Run()
	os.RemoveAll(stateDir)
	t.Cleanup(func() {
		exec.Command("smolvm", "machine", "stop", "--name", vm).Run()
		exec.Command("smolvm", "machine", "delete", "--name", vm, "-f").Run()
		os.RemoveAll(stateDir)
	})
	create := exec.Command("sh", mkagent, vm, ws, "-v", guestDir+":/opt/agentyard:ro", "--mount-socket", sock+":/run/agentyard.sock", "-e", "AGENTYARD_AGENT=frontend")
	create.Env = append(os.Environ(), "NO_SOCKET=1")
	st := time.Now()
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("mkagent: %v\n%s", err, out)
	}
	t.Logf("VM up in %s", time.Since(st).Round(time.Millisecond))

	// guestHook runs one hook in the VM and returns its stdout and stderr.
	guestHook := func(event, input string) (string, string) {
		t.Helper()
		cmd := exec.Command("smolvm", "machine", "exec", "--name", vm, "-i", "--", "/opt/agentyard/agentyard", "guest", "hook", event)
		cmd.Stdin = strings.NewReader(input)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			t.Fatalf("guest hook %s: %v (a hook must always exit 0)\n%s", event, err, errb.String())
		}
		return out.String(), errb.String()
	}

	t.Run("hook brief from the real broker", func(t *testing.T) {
		out, errOut := guestHook("SessionStart", `{"hook_event_name":"SessionStart","source":"startup","session_id":"s1"}`)
		if !strings.Contains(out, "you are `frontend`") || errOut != "" {
			t.Errorf("stdout %q stderr %q", out, errOut)
		}
		out, _ = guestHook("Stop", `{"hook_event_name":"Stop","background_tasks":[]}`)
		if out != "" {
			t.Errorf("Stop printed %q", out)
		}
	})

	t.Run("hook latency in the guest", func(t *testing.T) {
		// 20 hooks in one exec, timed by the guest's own clock.
		script := `s=$(date +%s%N); i=0; while [ $i -lt 20 ]; do echo '{"hook_event_name":"PreToolUse"}' | /opt/agentyard/agentyard guest hook PreToolUse; i=$((i+1)); done; e=$(date +%s%N); echo $(( (e-s)/20000 ))`
		out := strings.TrimSpace(run("smolvm", "machine", "exec", "--name", vm, "--", "sh", "-c", script))
		t.Logf("guest hook: %s µs per run (process start, hello, ack, exit)", out)
	})

	// Swap the real broker for the scripted one on the same host path.
	stopReal()
	os.Remove(sock)

	t.Run("spool while down, replay in order", func(t *testing.T) {
		for _, ev := range []string{"UserPromptSubmit", "PreToolUse", "Stop"} {
			st := time.Now()
			out, _ := guestHook(ev, fmt.Sprintf(`{"hook_event_name":%q}`, ev))
			if out != "" {
				t.Errorf("%s printed %q with the broker down", ev, out)
			}
			t.Logf("%s with no broker: %s (incl. machine exec)", ev, time.Since(st).Round(time.Millisecond))
		}
		b, err := os.ReadFile(spoolPath)
		if err != nil || bytes.Count(b, []byte("\n")) != 3 {
			t.Fatalf("spool on the host: %q (%v)", b, err)
		}
		fb := newFakeBrokerAt(t, sock)
		fb.handle(wire.MethodHook, func(fc *fakeCall) (any, *wire.Error) {
			var p wire.HookParams
			fc.m.DecodeParams(&p)
			if p.Event == "SessionStart" {
				return wire.HookResult{Stdout: "fake brief"}, nil
			}
			return wire.HookResult{}, nil
		})
		out, _ := guestHook("SessionStart", `{"hook_event_name":"SessionStart","source":"resume"}`)
		if out != "fake brief\n" {
			t.Errorf("SessionStart printed %q", out)
		}
		want := []string{"UserPromptSubmit(r)", "PreToolUse(r)", "Stop(r)", "SessionStart"}
		if got := fb.hookEvents(); !slices.Equal(got, want) {
			t.Errorf("broker got %v, want %v", got, want)
		}
		if b, _ := os.ReadFile(spoolPath); len(bytes.TrimSpace(b)) != 0 {
			t.Errorf("spool not drained: %q", b)
		}
		fb.mu.Lock()
		hint := fb.hooks[len(fb.hooks)-1].AgentHint
		fb.mu.Unlock()
		if hint != "frontend" {
			t.Errorf("agent hint = %q", hint)
		}

		// Under a pty (machine exec -t, as the agent window runs Claude), the
		// hook reports it for badge writes.
		pty := exec.Command("script", "-q", "/dev/null", "smolvm", "machine", "exec", "--name", vm, "-i", "-t", "--",
			"sh", "-c", `echo '{}' | /opt/agentyard/agentyard guest hook Notification`)
		if out, err := pty.CombinedOutput(); err != nil {
			t.Logf("pty run: %v %q", err, out)
		}
		fb.mu.Lock()
		last := fb.hooks[len(fb.hooks)-1]
		fb.mu.Unlock()
		if last.Event != "Notification" || !strings.HasPrefix(last.TTY, "/dev/pts/") {
			t.Errorf("hook under a pty: event %s tty %q", last.Event, last.TTY)
		} else {
			t.Logf("hook under machine exec -t reports tty %s", last.TTY)
		}
		fb.stop()
		os.Remove(sock)
	})

	t.Run("mcp over machine exec -i", func(t *testing.T) {
		var progress []string
		var pmu sync.Mutex
		client := mcp.NewClient(&mcp.Implementation{Name: "agentyard-it", Version: "1"}, &mcp.ClientOptions{
			ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
				pmu.Lock()
				progress = append(progress, req.Params.Message)
				pmu.Unlock()
			},
		})
		ctx := context.Background()
		cmd := exec.Command("smolvm", "machine", "exec", "--name", vm, "-i", "--", "/opt/agentyard/agentyard", "guest", "mcp")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		st := time.Now()
		sess, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer func() {
			sess.Close()
			t.Logf("guest mcp stderr:\n%s", stderr.String())
		}()
		t.Logf("spawned guest mcp and negotiated %s in %s", sess.InitializeResult().ProtocolVersion, time.Since(st).Round(time.Millisecond))
		tools, err := sess.ListTools(ctx, nil)
		if err != nil || len(tools.Tools) != 6 {
			t.Fatalf("tools: %v %v", tools, err)
		}
		call := func(ctx context.Context, name string, args any, tok any) *mcp.CallToolResult {
			t.Helper()
			p := &mcp.CallToolParams{Name: name, Arguments: args, Meta: mcp.Meta{claude.ToolUseMeta: "toolu_it"}}
			if tok != nil {
				p.Meta["progressToken"] = tok
			}
			st := time.Now()
			res, err := sess.CallTool(ctx, p)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			t.Logf("%s (%s): error=%v %s", name, time.Since(st).Round(time.Millisecond), res.IsError, oneLineText(res))
			return res
		}

		// Broker down: a clear tool error, fast.
		res := call(ctx, wire.MethodListPeers, nil, nil)
		if !res.IsError || !strings.Contains(text(res), "unreachable") {
			t.Errorf("down: %s", text(res))
		}

		// The real broker back on the same path: the same session reconnects.
		sock2, stop2 := startRealBroker(t, dir, broker.Options{ProgressEvery: 300 * time.Millisecond})
		if sock2 != sock {
			t.Fatalf("socket moved: %s", sock2)
		}
		res = call(ctx, wire.MethodListPeers, nil, nil)
		if res.IsError || !strings.Contains(text(res), `"backend"`) {
			t.Errorf("list_peers: %s", text(res))
		}
		res = call(ctx, wire.MethodSendTask, map[string]any{"peer": "backend", "message": "add pagination", "wait": false}, 1)
		if res.IsError || !strings.Contains(text(res), `"t-1"`) {
			t.Errorf("send wait=false: %s", text(res))
		}
		res = call(ctx, wire.MethodSendTask, map[string]any{"peer": "backend", "message": "and tests", "timeout": 2}, 2)
		var task wire.Task
		json.Unmarshal([]byte(text(res)), &task)
		pmu.Lock()
		np := len(progress)
		first := ""
		if np > 0 {
			first = progress[0]
		}
		pmu.Unlock()
		if res.IsError || task.Status != wire.TaskWorking || np < 4 || !strings.Contains(first, "t-2") {
			t.Errorf("capped wait: %s; %d progress, first %q", text(res), np, first)
		}
		res = call(ctx, wire.MethodGetTask, map[string]any{"task_id": "kstrsmzou"}, nil)
		if res.IsError || !strings.Contains(text(res), "t-N") {
			t.Errorf("get_task: %s", text(res))
		}
		stop2()
		os.Remove(sock)

		// Lost mid-call, and a cancel, on the scripted broker.
		fb := newFakeBrokerAt(t, sock)
		fb.handle(wire.MethodSendTask, func(fc *fakeCall) (any, *wire.Error) {
			var p wire.SendTaskParams
			fc.m.DecodeParams(&p)
			if p.Peer == "lose" {
				fc.progress(wire.ProgressParams{Progress: 1, TaskID: "t-81", Message: "task t-81 sent to backend"})
				time.Sleep(500 * time.Millisecond)
				fc.drop()
				return nil, nil
			}
			<-fc.gone
			return nil, nil
		})
		res = call(ctx, wire.MethodSendTask, map[string]any{"peer": "lose", "message": "x"}, 3)
		if !res.IsError || !strings.Contains(text(res), "outcome is unknown") || !strings.Contains(text(res), `a2a_get_task with task_id "t-81"`) {
			t.Errorf("lost mid-call: %s", text(res))
		}
		cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		_, err = sess.CallTool(cctx, &mcp.CallToolParams{Name: wire.MethodSendTask, Arguments: map[string]any{"peer": "backend", "message": "x"}, Meta: mcp.Meta{"progressToken": 4}})
		cancel()
		if err == nil {
			t.Error("cancelled call returned no error")
		}
		waitFor(t, "the cancel to reach the broker", func() bool { return len(fb.gotCancels()) == 1 })
		calls := fb.gotCalls()
		if got, want := fb.gotCancels()[0], calls[len(calls)-1].ID; got != want {
			t.Errorf("cancel for %s, call was %s", got, want)
		}
		var p wire.SendTaskParams
		json.Unmarshal(calls[0].Params, &p)
		if p.ToolUseID != "toolu_it" {
			t.Errorf("tool_use_id = %q", p.ToolUseID)
		}
	})
}

func oneLineText(r *mcp.CallToolResult) string {
	s := strings.ReplaceAll(text(r), "\n", " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
