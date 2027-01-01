package broker

import (
	"slices"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
)

// codexMesh makes frontend a Codex agent; backend stays Claude.
const codexMesh = `
projects:
  frontend: { path: $ROOT/frontend, harness: codex, description: "Go CLI." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API." }
peers:
  frontend: [backend]
  backend:  [frontend]
`

// newCodexHarness plays Codex in Codex blocks: no hook and no status
// record at launch, only its window title (the project's name when idle).
func newCodexHarness(t *testing.T, opts ...option) *harness {
	h := newHarness(t, append([]option{withMesh(codexMesh)}, opts...)...)
	h.rex.OnLaunch = func(l fake.Launch) {
		if !slices.Contains(l.Argv, "codex") {
			h.onLaunch(l)
			return
		}
		name := testkit.AgentOfVM(flagValue(l.Argv, "--name"))
		c := h.claude(name)
		h.mu.Lock()
		c.block, c.session = l.Block.ID, l.Block.SessionID
		c.launches++
		h.mu.Unlock()
		h.clk.AfterFunc(800*time.Millisecond, func() {
			h.rex.SetTitle(c.block, "frontend")
			// Its MCP servers starting: a spinner with no thread, no status.
			h.clk.AfterFunc(100*time.Millisecond, func() { h.rex.SetTitle(c.block, "⠙ frontend") })
			h.clk.AfterFunc(200*time.Millisecond, func() { h.rex.SetTitle(c.block, "frontend") })
		})
	}
	return h
}

// Codex's state comes from its window title: a spinner is working, its
// action-required mark blocked, anything else idle; a spinner's frames
// are one status, and Claude's own OSC records don't move it.
func TestCodexStatusFromTitle(t *testing.T) {
	var log eventLog
	h := newCodexHarness(t, withEvents(&log))
	fe := h.up("frontend") // ready by its title alone
	if e := find(t, log.take("frontend"), progress.StepReady, progress.OK); e.Str(progress.DetailState) != "idle" {
		t.Errorf("ready %q %v: the start's spinner counted", e.Msg, e.Detail)
	}
	argv := h.rex.Launches()[0].Argv
	if slices.Contains(argv, "resume") {
		t.Errorf("a first launch resumes: %v", argv)
	}
	h.rex.Status(fe.block, "working", "")
	h.advance(3 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("claude-code OSC moved Codex to %s", st)
	}
	h.rex.SetTitle(fe.block, "⠋ task | frontend")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Working {
		t.Errorf("spinner → %s", st)
	}
	h.rex.SetTitle(fe.block, "⠙ task | frontend")
	h.advance(10 * time.Millisecond)
	h.rex.SetTitle(fe.block, "[ ! ] Action Required | task | frontend")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Blocked {
		t.Errorf("action required → %s", st)
	}
	h.rex.SetTitle(fe.block, "⠹ task | frontend")
	h.advance(10 * time.Millisecond)
	if st := h.state("frontend"); st != state.Working {
		t.Errorf("answered → %s", st)
	}
	h.rex.SetTitle(fe.block, "frontend")
	h.advance(3 * time.Second)
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("done → %s", st)
	}
}

// A daemon that starts again reads Codex's title: Codex writes no status
// record, and an agent that's unknown would get no task until its next hook.
func TestCodexTitleReadAtAdoption(t *testing.T) {
	for title, want := range map[string]state.State{
		"frontend":          state.Idle,
		"⠋ task | frontend": state.Working,
		"[ ! ] Action Required | task | frontend": state.Blocked,
		"": state.Unknown,
	} {
		h := newCodexHarness(t, withStore())
		fe := h.up("frontend")
		h.rex.SetTitle(fe.block, title)
		h.restartBroker()
		h.advance(3 * time.Second)
		if st := h.state("frontend"); st != want {
			t.Errorf("%q: %s, want %s", title, st, want)
		}
	}
}
