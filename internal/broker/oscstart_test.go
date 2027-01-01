package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver/fake"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// agyMesh makes frontend an agy agent; backend stays Claude.
const agyMesh = `
projects:
  frontend: { path: $ROOT/frontend, harness: agy, instructions: "Answer in one line.", description: "Go CLI." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API." }
peers:
  frontend: [backend]
  backend:  [frontend]
`

// newAgyHarness plays agy in agy blocks (Claude's stand-in keeps the others):
// what the broker sees of agy once the guest has translated its hooks.
// agy fires no hook at launch, only its own OSC status (app
// "antigravity"); with a first prompt (-i) it fires SessionStart and
// PreInvocation 0 (UserPromptSubmit) together.
func newAgyHarness(t *testing.T, blockedAt string, opts ...option) *harness {
	h := newHarness(t, append([]option{withMesh(agyMesh)}, opts...)...)
	{
		h.rex.OnLaunch = func(l fake.Launch) {
			if !slices.Contains(l.Argv, "agy") {
				h.onLaunch(l)
				return
			}
			name := testkit.AgentOfVM(flagValue(l.Argv, "--name"))
			c := h.claude(name)
			h.mu.Lock()
			c.block, c.session = l.Block.ID, l.Block.SessionID
			c.launches++
			h.mu.Unlock()
			last := l.Argv[len(l.Argv)-1]
			h.clk.AfterFunc(800*time.Millisecond, func() {
				if blockedAt == "flash" { // 1.6.x: blocked/auth, then idle once its login is renewed
					h.rex.StatusOf(c.block, "antigravity", "blocked", "auth", "")
					h.clk.AfterFunc(2*time.Second, func() { h.rex.StatusOf(c.block, "antigravity", "idle", "", "") })
					return
				}
				if blockedAt != "" {
					h.rex.StatusOf(c.block, "antigravity", "blocked", blockedAt, "")
					return
				}
				h.rex.StatusOf(c.block, "antigravity", "idle", "", "")
				if strings.HasPrefix(last, "[a2a") && l.Argv[len(l.Argv)-2] == "-i" {
					h.clk.AfterFunc(100*time.Millisecond, func() {
						h.agyHook(name, "SessionStart", map[string]any{"source": "startup"})
						h.rex.StatusOf(c.block, "antigravity", "working", "", "")
						h.submit(name, last)
					})
				}
			})
		}
	}
	return h
}

// agyStop ends agy's turn: Stop, then its done status (P9).
func (h *harness) agyStop(addr string, c *fakeClaude) {
	h.agyHook(addr, "Stop", map[string]any{"background_tasks": []any{}, "agy_event": "Stop"})
	h.clk.AfterFunc(10*time.Millisecond, func() { h.rex.StatusOf(c.block, "antigravity", "done", "", "") })
}

func (h *harness) agyHook(addr, event string, input map[string]any) wire.HookResult {
	h.t.Helper()
	input["harness"] = "agy"
	raw, _ := json.Marshal(input)
	res, err := h.b.Hook(addr, wire.HookParams{Event: event, Input: raw, Harness: "agy"}, h.clk.Now())
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

func TestAgyStartsByOSC(t *testing.T) {
	var log eventLog
	h := newAgyHarness(t, "", withEvents(&log))
	fe := h.up("frontend")
	argv := h.rex.Launches()[0].Argv
	if i := slices.Index(argv, "agy"); i < 0 || slices.Contains(argv, "-i") || slices.Contains(argv, spec.EnvelopeArg) || slices.Contains(argv, "--continue") {
		t.Errorf("launch %v", argv)
	}
	evs := log.take("frontend")
	if e := find(t, evs, progress.StepHarness, progress.OK); !strings.Contains(e.Msg, "by its own status") {
		t.Errorf("harness step %q", e.Msg)
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Agent: "frontend", Kind: "hook"})
	if len(es) != 1 || es[0].Detail["source"] != "osc" {
		t.Errorf("audit %+v", es)
	}

	// Claude's OSC app is ignored; agy's drives the state.
	h.rex.Status(fe.block, "working", "")
	h.advance(3 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("claude-code OSC moved agy to %s", st)
	}
	h.rex.StatusOf(fe.block, "antigravity", "blocked", "permission", "")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Blocked {
		t.Errorf("agy blocked → %s", st)
	}
	h.rex.StatusOf(fe.block, "antigravity", "idle", "", "")
	h.advance(3 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("agy idle → %s", st)
	}
	// Blocked mid-turn: agy has no hook for it, so its OSC counts alone.
	h.human("frontend", "do it")
	h.work("frontend", "")
	h.advance(5 * time.Millisecond)
	h.rex.StatusOf(fe.block, "antigravity", "blocked", "question", "")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Blocked {
		t.Errorf("blocked mid-turn → %s", st)
	}
	h.hookAt("frontend", "PostToolUse", map[string]any{"tool_name": "x"})
	h.rex.StatusOf(fe.block, "antigravity", "working", "", "")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Working {
		t.Errorf("answered → %s", st)
	}
	h.agyStop("frontend", fe)
	h.advance(3 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("Stop → %s", st)
	}
}

func TestAgySignInScreen(t *testing.T) {
	var log eventLog
	h := newAgyHarness(t, "auth", withEvents(&log))
	h.b.Up("frontend")
	h.advance(8 * time.Second)
	evs := log.take("frontend")
	e := evs[len(evs)-1]
	if e.Step != progress.StepReady || e.Status != progress.Fail || !strings.Contains(e.Msg, "sign-in screen") || !strings.Contains(e.Str(progress.DetailHint), "agentyard open frontend and sign in") {
		t.Errorf("ready: %s %s %q %v", e.Step, e.Status, e.Msg, e.Detail)
	}
}

// agy 1.6 shows blocked/auth at every start before idle, for as
// long as renewing its login takes: that's no sign-in screen, and the agent is never reported blocked.
func TestAgyStartFlashIsNotBlocked(t *testing.T) {
	var log eventLog
	h := newAgyHarness(t, "flash", withEvents(&log))
	if err := h.b.Up("frontend"); err != nil {
		t.Fatal(err)
	}
	h.advance(6 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Fatalf("frontend %s", st)
	}
	for _, e := range log.take("frontend") {
		if e.Status == progress.Fail || strings.Contains(e.Msg, "sign-in") || strings.Contains(e.Msg, "blocked") {
			t.Errorf("start flash reported: %s %s %q", e.Step, e.Status, e.Msg)
		}
	}
	// Once it's up, blocked counts at once.
	fe := h.claude("frontend")
	h.rex.StatusOf(fe.block, "antigravity", "blocked", "permission", "")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Blocked {
		t.Errorf("blocked after start → %s", st)
	}
}

// A task for a stopped agy agent is its first prompt, through -i; the
// SessionStart that comes with it gets the brief in agy's terms and the
// instructions apart.
func TestAgySpawnWithTask(t *testing.T) {
	h := newAgyHarness(t, "")
	h.up("backend")
	id := sendNoWait(h, "backend", "frontend", "add --json")
	h.advance(5 * time.Second)
	argv := h.rex.Launches()[1].Argv
	if n := len(argv); argv[n-2] != "-i" || !strings.HasPrefix(argv[n-1], "[a2a · from backend · task "+id+"] add --json") {
		t.Errorf("launch %v", argv)
	}
	if v := h.taskView(id); v.Status != wire.TaskWorking {
		t.Errorf("task %+v", v)
	}
	if st := h.state("frontend"); st != state.Working {
		t.Errorf("frontend %s", st)
	}
	res := h.agyHook("frontend", "SessionStart", map[string]any{"source": "startup"})
	for _, want := range []string{"mcp_agentyard_a2a_send_task", "mcp_agentyard_a2a_reply", "as an agy background task"} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("agy brief lacks %q:\n%s", want, res.Stdout)
		}
	}
	if strings.Contains(strings.ReplaceAll(res.Stdout, "mcp_agentyard_a2a_", ""), "a2a_send_task") || res.Instructions != "Answer in one line." {
		t.Errorf("brief:\n%s\ninstructions %q", res.Stdout, res.Instructions)
	}
	// Claude's brief and result are unchanged.
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	cres, _ := h.b.Hook("backend", wire.HookParams{Event: "SessionStart", Input: raw}, h.clk.Now())
	if strings.Contains(cres.Stdout, "mcp_agentyard") || cres.Instructions != "" || !strings.Contains(cres.Stdout, "a2a_send_task") {
		t.Errorf("claude brief:\n%s", cres.Stdout)
	}
}

// agy runs a wait=true a2a_send_task as one of its background tasks, with
// no time limit: the call waits for the reply like a Claude caller's, and
// the agent is waiting (Stop with fullyIdle false), not idle, meanwhile.
func TestAgyWaitIsNotCapped(t *testing.T) {
	h := newAgyHarness(t, "")
	h.up("frontend")
	h.up("backend")
	h.human("frontend", "ask backend")
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "add a field", "timeout": 600})
	call.waitStarted(t)
	h.advance(5 * time.Minute)
	if call.returned() {
		t.Fatal("an agy caller's wait was capped")
	}
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "field added"})
	m := call.result(t)
	if m["status"] != wire.TaskCompleted || !strings.Contains(fmt.Sprint(m), "field added") {
		t.Errorf("wait = %v", m)
	}
	h.advance(3 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("a reply the call returned was typed in too: %q", p)
	}
}

var (
	agyLaunch    = hn.Launch{Continue: []string{"--continue"}, PromptFlag: "-i"}
	claudeLaunch = hn.Launch{Continue: []string{"--continue"}}
)

func TestLaunchArgvPromptFlag(t *testing.T) {
	base := []string{"smolvm", "machine", "exec", "--", "agy", "--model", "m", "-i", spec.EnvelopeArg}
	for _, c := range []struct {
		env  string
		cont bool
		want []string
	}{
		{"", false, []string{"agy", "--model", "m"}},
		{"hi", false, []string{"agy", "--model", "m", "-i", "hi"}},
		{"hi", true, []string{"agy", "--model", "m", "--continue", "-i", "hi"}},
		{"", true, []string{"agy", "--model", "m", "--continue"}},
	} {
		got := agyLaunch.Fill(base, c.env, c.cont)
		if !slices.Equal(got[4:], c.want) {
			t.Errorf("%q %v: %v", c.env, c.cont, got)
		}
	}
	// Claude's (no flag) is unchanged.
	if got := claudeLaunch.Fill([]string{"claude", spec.EnvelopeArg}, "hi", true); !slices.Equal(got, []string{"claude", "--continue", "hi"}) {
		t.Errorf("claude %v", got)
	}
}
