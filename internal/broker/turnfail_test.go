package broker

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	hn "github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// refusedTurns is what each harness says when its service refuses a turn:
// its hook's event and input, and what its window says then (a state, and
// the kind of a blocked one).
var refusedTurns = map[string][]struct{ event, input, status string }{
	"claude":   {{"StopFailure", `{"error":"$WHY"}`, "idle"}, {"StopFailure", `{"error":"$WHY"}`, "blocked auth"}},
	"copilot":  {{"errorOccurred", `{"error":{"message":"$WHY","name":"Error"}}`, "error"}, {"agentStop", `{"stopReason":"error","error":{"message":"$WHY"}}`, "error"}},
	"opencode": {{"session.execution.failed", `{"error":"$WHY"}`, "idle"}},
	"pi":       {{"agent_settled", `{"outcome":"error","error":"$WHY"}`, "idle"}},
	"codex":    {{"PostModelRequest", `{"session_id":"s","thread_id":"s","status":"failed","error":"$WHY"}`, "idle"}},
	"agy":      {{"Stop", `{"terminationReason":"ERROR","error":"$WHY"}`, "idle"}},
}

// A task whose turn the harness's service refuses (no quota or money, a
// rate limit, a login it won't take) ends as failed with the harness's own
// reason, for every harness; it doesn't stay open.
func TestRefusedTurnFailsItsTask(t *testing.T) {
	for _, name := range hn.Names() {
		a, _ := hn.Get(name)
		cases := refusedTurns[name]
		if len(cases) == 0 {
			t.Errorf("%s: no refused turn is known: add what it says", name)
		}
		for _, why := range []string{"401 the login was refused", "402 You have no quota", "429 usage limit reached"} {
			for _, c := range cases {
				t.Run(name+"/"+c.event+"/"+c.status+"/"+why[:3], func(t *testing.T) {
					var log eventLog
					h := newHarness(t, withEvents(&log))
					h.up("frontend")
					cl := h.up("backend")
					id := sendNoWait(h, "frontend", "backend", "do it")
					h.advance(2 * time.Second)
					ev, input, evs := a.Events().Translate(c.event, json.RawMessage(strings.ReplaceAll(c.input, "$WHY", why)))
					if _, err := h.b.Hook("backend", wire.HookParams{Event: ev, Input: input, Events: evs}, h.clk.Now()); err != nil {
						t.Fatal(err)
					}
					st, kind, _ := strings.Cut(c.status, " ")
					h.rex.StatusOf(cl.block, hn.Default().Status().OSCApp, st, kind, "")
					h.advance(time.Second)
					if tk := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": id}); tk["status"] == wire.TaskFailed {
						t.Errorf("failed at once, with no time for a retry: %v", tk)
					}
					h.advance(5 * time.Second)
					tk := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": id})
					if e, _ := tk["error"].(string); tk["status"] != wire.TaskFailed || !strings.Contains(e, why) {
						t.Errorf("task = %v", tk)
					}
				})
			}
		}
	}
}

// Copilot asks, after a 429, whether to go on with another model: no hook
// says so, only its status. It's blocked then, not unknown.
func TestCopilotAsksAfterARateLimit(t *testing.T) {
	h := newHarness(t, withMesh(`
projects:
  backend: { path: $ROOT/backend, harness: copilot }
`))
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	block := h.rex.Launches()[0].Block.ID
	status := func(st, kind string, d time.Duration) {
		h.rex.StatusOf(block, "copilot", st, kind, "")
		h.advance(d)
	}
	status("idle", "", 3*time.Second)
	a, _ := hn.Get("copilot")
	ev, input, evs := a.Events().Translate("userPromptSubmitted", json.RawMessage(`{"prompt":"do it"}`))
	if _, err := h.b.Hook("backend", wire.HookParams{Event: ev, Input: input, Events: evs}, h.clk.Now()); err != nil {
		t.Fatal(err)
	}
	status("working", "", 50*time.Second)
	if st := h.state("backend"); st != state.Working {
		t.Fatalf("in a turn: %s", st)
	}
	status("blocked", "question", 10*time.Second)
	if st := h.state("backend"); st != state.Blocked {
		t.Errorf("while it asks: %s, want blocked", st)
	}
}

// Copilot takes a prompt while it still waits for its account's policy, and
// submits it only then (up to 12 s, where GitHub doesn't answer): the task
// isn't lost meanwhile, and isn't typed a second time. Later on, one that
// isn't confirmed is typed again after a few seconds, as anywhere.
func TestCopilotKeepsAPromptWhileItLoads(t *testing.T) {
	h := newHarness(t, withMesh(`
projects:
  frontend: { path: $ROOT/frontend }
  backend: { path: $ROOT/backend, harness: copilot }
peers:
  frontend: [backend]
`))
	h.up("frontend")
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	ls := h.rex.Launches()
	block := ls[len(ls)-1].Block.ID
	h.rex.StatusOf(block, "copilot", "idle", "", "")
	typed := func() (n int) {
		for _, w := range h.rex.Writes(block) {
			n += strings.Count(w, "do it")
		}
		return
	}
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(14 * time.Second)
	if n := typed(); n != 1 {
		t.Fatalf("typed %d times while Copilot loads, want once", n)
	}
	h.advance(15 * time.Second)
	if n := typed(); n != 2 {
		t.Errorf("never confirmed: typed %d times, want a second try", n)
	}
}

// A harness that goes on by itself after an error keeps its task.
func TestRetriedTurnKeepsItsTask(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	c := h.up("backend")
	id := sendNoWait(h, "frontend", "backend", "do it")
	h.advance(2 * time.Second)
	h.rex.Status(c.block, "error", "")
	h.advance(2 * time.Second)
	h.rex.Status(c.block, "working", "")
	h.advance(10 * time.Second)
	if tk := h.mustCall("frontend", wire.MethodGetTask, map[string]any{"task_id": id}); tk["status"] == wire.TaskFailed {
		t.Errorf("task = %v", tk)
	}
}

// One refusal doesn't hold what comes after it for good: a minute later the
// next task is typed in, with nobody at the window.
func TestNextTaskAfterARefusedTurn(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	c := h.up("backend")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	h.hookAt("backend", "StopFailure", map[string]any{"error": "rate_limit"})
	h.rex.Status(c.block, "idle", "")
	h.advance(5 * time.Second)
	sendNoWait(h, "frontend", "backend", "the next one")
	h.advance(30 * time.Second)
	if n := len(h.pastes("backend")); n != 1 {
		t.Fatalf("typed %d times half a minute after the error", n)
	}
	h.advance(40 * time.Second)
	if p := h.pastes("backend"); len(p) != 2 || !strings.Contains(p[1], "the next one") {
		t.Errorf("typed: %q", p)
	}
}

// A blocking sender hears of the refusal at once.
func TestRefusedTurnAnswersAWaitingSender(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	c := h.up("backend")
	p := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "do it", "wait": true})
	p.waitStarted(t)
	h.advance(3 * time.Second)
	h.hookAt("backend", "StopFailure", map[string]any{"error": "rate_limit"})
	h.rex.Status(c.block, "idle", "")
	h.advance(5 * time.Second)
	if res := p.result(t); res["status"] != wire.TaskFailed || !strings.Contains(res["error"].(string), "rate_limit") {
		t.Errorf("the sender got %v", res)
	}
}

// Only the VM of an agent whose harness has a credential to answer with
// gets the daemon's answers: not another agent's, not one that signs in
// itself, not one outside a VM.
func TestAnsweredCredential(t *testing.T) {
	h := newHarness(t, withMesh(`
projects:
  key:   { path: $ROOT/frontend, harness: copilot, isolation: vm, auth: { copilot: { api_key: "env:K" } } }
  login: { path: $ROOT/backend, harness: copilot, isolation: vm, auth: { copilot: { mode: login } } }
  other: { path: $ROOT/infra, harness: claude, isolation: vm, auth: { claude: { api_key: "env:K" } } }
  bare:  { path: $ROOT, harness: copilot, isolation: none, auth: { copilot: { api_key: "env:K" } } }
`))
	vm := func(name string) string {
		s, err := spec.Resolve(h.mesh, name)
		if err != nil {
			t.Fatal(err)
		}
		return s.VMName()
	}
	name, file, ok := h.b.AnsweredCredential(vm("key"))
	if !ok || name != "copilot" || !strings.HasPrefix(file, h.dir) || !strings.Contains(file, "key") {
		t.Errorf("key: %s %s %v", name, file, ok)
	}
	for _, n := range []string{"login", "other", "bare"} {
		if _, file, ok := h.b.AnsweredCredential(vm(n)); ok {
			t.Errorf("%s is answered for, with %s", n, file)
		}
	}
	if _, _, ok := h.b.AnsweredCredential("nobody-agent"); ok {
		t.Error("a VM of no agent is answered for")
	}
}

// A VM's agent gets past the opening of TLS only to the hosts its harness
// says must not be opened: none for most, and none for a VM of no agent.
func TestUnopenedHosts(t *testing.T) {
	h := newHarness(t, withMesh(`
projects:
  free:  { path: $ROOT/frontend, harness: opencode, isolation: vm, auth: { opencode: { mode: login } } }
  other: { path: $ROOT/infra, harness: claude, isolation: vm, auth: { claude: { api_key: "env:K" } } }
  bare:  { path: $ROOT, harness: opencode, isolation: none }
`))
	for n, want := range map[string]string{"free": "opencode.ai", "other": "", "bare": ""} {
		s, err := spec.Resolve(h.mesh, n)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(h.b.UnopenedHosts(s.VMName()), " "); got != want {
			t.Errorf("%s: %q, want %q", n, got, want)
		}
	}
	if got := h.b.UnopenedHosts("nobody-agent"); got != nil {
		t.Errorf("a VM of no agent: %q", got)
	}
}
