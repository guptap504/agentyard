package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	hn "github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// working puts backend on t-1 from frontend: delivered and in its turn.
func working(h *harness) *fakeClaude {
	h.up("frontend")
	be := h.up("backend")
	sendNoWait(h, "frontend", "backend", taskMsg)
	h.advance(3 * time.Second)
	h.work("backend", "Editing main.go")
	h.advance(time.Second)
	if st := h.state("backend"); st != state.Working {
		h.t.Fatalf("backend = %s", st)
	}
	return be
}

func (h *harness) task(id string) map[string]any {
	h.t.Helper()
	raw, _ := json.Marshal(h.taskView(id))
	var m map[string]any
	json.Unmarshal(raw, &m)
	return m
}

func (h *harness) launchesOf(vm string) int {
	n := 0
	for _, l := range h.rex.Launches() {
		if flagValue(l.Argv, "--name") == vm && slices.Contains(l.Argv, "claude") {
			n++
		}
	}
	return n
}

// stoppedBack checks the stop's effects: backend stopped and not
// respawned, t-1 failed back to frontend as stopped by user, its VM
// stopped.
func stoppedBack(t *testing.T, h *harness) {
	t.Helper()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("backend launched %d times", n)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskFailed || tk["error"] != stoppedByUser {
		t.Errorf("t-1 = %v", tk)
	}
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "failed: stopped by user") {
		t.Errorf("frontend got %q", p)
	}
	if !slices.Contains(h.vm.Calls(), "stop backend-agent") {
		t.Errorf("VM not stopped: %v", h.vm.Calls())
	}
}

// Closing the agent's window (block_closed with no child_exited) is a stop.
func TestWindowClosedIsStop(t *testing.T) {
	h := newHarness(t)
	be := working(h)
	h.rex.CloseByUser(be.block)
	stoppedBack(t, h)
	if !slices.Contains(h.auditKinds(""), "stopped") {
		t.Error("no stopped audit")
	}
}

// /exit: SessionEnd prompt_input_exit, then child_exited 0: a stop too.
func TestExitIsStop(t *testing.T) {
	h := newHarness(t)
	be := working(h)
	h.hookAt("backend", "SessionEnd", map[string]any{"reason": "prompt_input_exit"})
	h.advance(time.Second) // nothing respawns between the hook and the exit
	h.rex.ExitWith(be.block, 0)
	stoppedBack(t, h)
}

// Another session that has the agent's hooks ends (one of Claude Code's
// background ones, or a Claude in another tab): the agent, whose window runs
// on, isn't stopped, opening it starts no second one, and what's sent to it
// is delivered.
func TestAnotherSessionsEndIsNoStop(t *testing.T) {
	for _, reason := range []string{"other", "prompt_input_exit"} {
		t.Run(reason, func(t *testing.T) {
			h := newHarness(t)
			h.up("frontend")
			be := h.up("backend")
			h.hookAt("backend", "SessionEnd", map[string]any{"reason": reason})
			if st := h.state("backend"); st != state.Idle {
				t.Errorf("it's %s at once", st)
			}
			if err := h.b.UpFor("backend", progress.OpOpen); err != nil {
				t.Fatal(err)
			}
			h.advance(exitWithin + time.Second)
			sendNoWait(h, "frontend", "backend", "do it")
			h.advance(3 * time.Second)
			if n := h.launchesOf("backend-agent"); n != 1 || h.state("backend") != state.Working {
				t.Errorf("%d launches, %s", n, h.state("backend"))
			}
			// Its own process then ends with 0, with no /exit: a crash.
			h.rex.ExitWith(be.block, 0)
			h.advance(3 * time.Second)
			if n := h.launchesOf("backend-agent"); n != 2 {
				t.Errorf("%d launches after its own end, want a recovery", n)
			}
		})
	}
}

// A conversation that Claude Code moved to its background has the agent's
// hooks. The agent's state is its window's all the same, it takes tasks
// there, and that session still gets its brief.
func TestABackgroundSessionIsNotTheWindow(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	be := h.up("backend")
	h.rex.Status(be.block, "idle", "")
	hook := func(event, source string) string {
		res, err := h.b.Hook("backend", wire.HookParams{Event: event, Events: []hn.Event{{Kind: map[string]hn.EventKind{
			"SessionStart": hn.SessionStart, "PreToolUse": hn.ToolStart, "SessionEnd": hn.SessionEnd}[event], Name: event, Source: source, SessionID: "s-bg", Detached: true, UserExit: true}}}, h.clk.Now())
		if err != nil {
			t.Fatal(err)
		}
		return res.Stdout
	}
	if hook("SessionStart", "fork") == "" {
		t.Error("no brief")
	}
	for range 5 {
		hook("PreToolUse", "")
		h.advance(3 * time.Second)
		if st := h.state("backend"); st != state.Idle {
			t.Fatalf("it's %s", st)
		}
	}
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
		t.Errorf("t-1 = %v", tk)
	}
	hook("SessionEnd", "")
	h.advance(time.Second)
	if n := h.launchesOf("backend-agent"); n != 1 || h.state("backend") != state.Working {
		t.Errorf("%d launches, %s", n, h.state("backend"))
	}
}

// A child_exited 0 without /exit before it is still a crash: recovery.
func TestExitZeroWithoutSessionEndRecovers(t *testing.T) {
	h := newHarness(t)
	be := working(h)
	h.rex.ExitWith(be.block, 0)
	h.advance(3 * time.Second)
	if n := h.launchesOf("backend-agent"); n != 2 {
		t.Errorf("backend launched %d times, want a recovery", n)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
		t.Errorf("t-1 = %v", tk)
	}
}

// agentyard stop: the block is closed, the VM stopped, t-1 fails back; a new
// task later starts it on demand.
func TestStop(t *testing.T) {
	h := newHarness(t)
	be := working(h)
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.rex.Closes(), be.block) {
		t.Errorf("closes = %v", h.rex.Closes())
	}
	stoppedBack(t, h)
	sendNoWait(h, "frontend", "backend", "and a /healthz")
	h.advance(3 * time.Second)
	if n := h.launchesOf("backend-agent"); n != 2 || h.state("backend") != state.Working {
		t.Errorf("a new task: %d launches, %s", n, h.state("backend"))
	}
}

// agentyard restart: close, VM stop, start again with --continue and the
// cut-off task as the first prompt. The task doesn't fail.
func TestRestart(t *testing.T) {
	h := newHarness(t)
	old := working(h).block
	end := strings.Join((&spec.Spec{}).EndHarness(), " ")
	launchesAtEnd := -1
	h.vm.OnExec = func(name string, argv []string) error {
		if name == "backend-agent" && strings.Join(argv, " ") == end {
			launchesAtEnd = len(h.rex.Launches())
		}
		return nil
	}
	before := len(h.rex.Launches())
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	// The VM's exec left the old harness running: it's ended before the
	// new one launches.
	if launchesAtEnd != before {
		t.Errorf("the old harness was ended at launch %d (want %d, before the relaunch)", launchesAtEnd, before)
	}
	// Nothing changed: only the harness restarts, in the VM that keeps
	// running (its shells and servers with it).
	if !slices.Contains(h.rex.Closes(), old) || slices.Contains(h.vm.Calls(), "stop backend-agent") {
		t.Errorf("closes %v calls %v", h.rex.Closes(), h.vm.Calls())
	}
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if !slices.Contains(l.Argv, "--continue") || !strings.HasPrefix(l.Argv[len(l.Argv)-1], "[a2a · from frontend · task t-1]") {
		t.Errorf("relaunch = %q", l.Argv)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
		t.Errorf("t-1 = %v", tk)
	}
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("frontend got %q", p)
	}
}

// A restart closes the harness's window, and the harness may say, as the
// window goes, that its session ended as a user's exit (Copilot does):
// that SessionEnd is the old window's, and the restart, and any start
// after it, goes on. It held the agent stopped for good, its task queued.
func TestRestartLateUserExit(t *testing.T) {
	h := newHarness(t)
	working(h)
	before := len(h.rex.Launches())
	h.rex.OnClose = func(string) { h.hookAt("backend", "SessionEnd", map[string]any{"reason": "prompt_input_exit"}) }
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.rex.OnClose = nil
	h.advance(3 * time.Second)
	if len(h.rex.Launches()) != before+1 {
		t.Fatalf("launches %d, want %d: state %s", len(h.rex.Launches()), before+1, h.state("backend"))
	}
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if !strings.HasPrefix(l.Argv[len(l.Argv)-1], "[a2a · from frontend · task t-1]") {
		t.Errorf("relaunch = %q", l.Argv)
	}
}

func TestDown(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	if err := h.b.Down(); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	for _, a := range []string{"frontend", "backend"} {
		if st := h.state(a); st != state.Stopped || !slices.Contains(h.vm.Calls(), "stop "+a+"-agent") {
			t.Errorf("%s = %s, calls %v", a, st, h.vm.Calls())
		}
	}
	if len(h.rex.Closes()) != 2 {
		t.Errorf("closes = %v", h.rex.Closes())
	}
}

// Badges go to the pty the SessionStart hook reported; before one is
// known, the pgrep form.
func TestBadgeTTY(t *testing.T) {
	h := newHarness(t)
	h.up("frontend")
	h.up("backend")
	raw, _ := json.Marshal(map[string]any{"source": "resume"})
	if _, err := h.b.Hook("backend", wire.HookParams{Event: "SessionStart", Input: raw, TTY: "/dev/pts/3"}, h.clk.Now()); err != nil {
		t.Fatal(err)
	}
	h.b.SetNotice("the host Claude login expires soon: run claude on the host once")
	h.advance(3 * time.Second)
	last := func(vm string) []string {
		e := h.vm.Execs(vm)
		if len(e) == 0 {
			t.Fatalf("no badge in %s", vm)
		}
		return e[len(e)-1]
	}
	if a := last("backend-agent"); a[2] != `[ -c "$1" ] && printf %s "$2" > "$1"` || a[4] != "/dev/pts/3" || !strings.HasPrefix(decodeBadge(a[5]), "error the host Claude login") {
		t.Errorf("backend badge = %q", a)
	}
	if a := last("frontend-agent"); !strings.Contains(a[2], "pgrep -xo claude") {
		t.Errorf("frontend badge = %q", a)
	}
	h.b.SetNotice("")
	h.advance(time.Second)
	if b := h.badges("backend"); b[len(b)-1] != "clear" {
		t.Errorf("badges = %q", b)
	}
}

// A replayed SessionStart (spooled while the broker was down) never put
// the brief into context: it's typed at the next stable idle, once.
func TestReplayedSessionStartTypesBrief(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	for range 2 {
		if _, err := h.b.Hook("backend", wire.HookParams{Event: "SessionStart", Input: raw, Replayed: true}, h.clk.Now()); err != nil {
			t.Fatal(err)
		}
	}
	h.advance(4 * time.Second)
	p := h.pastes("backend")
	if len(p) != 1 || !strings.HasPrefix(p[0], "[agentyard brief] agentyard brief (replaces any earlier") {
		t.Fatalf("pastes = %q", p)
	}
	h.stop("backend", 0)
	h.advance(5 * time.Second)
	if n := len(h.pastes("backend")); n != 1 {
		t.Errorf("brief typed %d times", n)
	}
}

// A daemon restart: tasks, counters and blocks come back from the store.
// Running agents are adopted, in the state Claude's status says until a
// hook; an undelivered task is delivered; the in-progress one can be
// replied to; ids go on.
func TestPersistAcrossRestart(t *testing.T) {
	h := newHarness(t, withStore())
	working(h)
	sendNoWait(h, "frontend", "backend", "and a /healthz") // t-2: queued behind t-1
	h.advance(time.Second)
	launches := len(h.rex.Launches())

	h.restartBroker()
	live, _ := h.b.Live(t.Context())
	for a, want := range map[string]state.State{"frontend": state.Idle, "backend": state.Working} {
		if l := live[a]; l.State != want {
			t.Errorf("%s after restart = %s (%s), want %s from its status", a, l.State, l.StateReason, want)
		}
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
		t.Errorf("t-1 = %v", tk)
	}
	if n := len(h.rex.Launches()); n != launches {
		t.Errorf("a restart launched %d agents", n-launches)
	}
	// Hooks settle the state; the old blocks' Rex events still arrive.
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": "t-1", "summary": "Paginated."})
	h.stop("backend", 0)
	h.hookAt("frontend", "Stop", map[string]any{"background_tasks": []any{}})
	h.rex.Status(h.claude("frontend").block, "idle", "")
	h.advance(5 * time.Second)
	if p := h.pastes("frontend"); len(p) != 1 || !strings.Contains(p[0], "Paginated.") {
		t.Errorf("frontend got %q", p)
	}
	if p := h.pastes("backend"); len(p) != 2 || !strings.HasPrefix(p[1], "[a2a · from frontend · task t-2]") {
		t.Errorf("backend got %q", p)
	}
	if id := sendNoWait(h, "frontend", "backend", "third"); id != "t-3" {
		t.Errorf("next id = %s", id)
	}
	if tr := h.task("t-3")["trace"]; tr != "tr-3" {
		t.Errorf("next trace = %v", tr)
	}
}

// A daemon restart after a Rex restart: the persisted blocks are from the
// old instance, so they're closed and the agents relaunched with
// --continue, the working one with its task.
func TestPersistStaleInstance(t *testing.T) {
	h := newHarness(t, withStore())
	old := working(h).block
	h.b.Close()
	h.rex.RestartServer() // nobody's listening
	h.restartBroker()
	h.advance(5 * time.Second)
	if !slices.Contains(h.rex.Closes(), old) {
		t.Errorf("closes = %v", h.rex.Closes())
	}
	if n := h.launchesOf("backend-agent"); n != 2 {
		t.Fatalf("backend launched %d times", n)
	}
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if !slices.Contains(l.Argv, "--continue") {
		t.Errorf("relaunch = %q", l.Argv)
	}
	if st := h.state("backend"); st != state.Working {
		t.Errorf("backend = %s", st)
	}
	if st := h.state("frontend"); st != state.Idle {
		t.Errorf("frontend = %s", st)
	}
}

// On a warm VM the SessionStart hook can beat the launch command's return:
// the agent is idle (not start_timeout), and the hook's tty is kept.
func TestSessionStartBeforeLaunchReturns(t *testing.T) {
	h := newHarness(t)
	h.claude("backend").early = "/dev/pts/7"
	be := h.up("backend")
	h.advance(15 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Fatalf("backend = %s", st)
	}
	sendNoWait(h, "frontend", "backend", taskMsg)
	h.advance(5 * time.Second)
	e := h.vm.Execs("backend-agent")
	if len(e) == 0 || e[len(e)-1][4] != "/dev/pts/7" {
		t.Errorf("badge execs = %q", e)
	}
	_ = be
}

// A stop while the sender is still waiting: the failure is the waiting
// call's result, and it is never typed into the sender's pane as well,
// not even after a daemon restart reloads the task.
func TestStopWhileSenderWaits(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("frontend")
	be := h.up("backend")
	h.submit("frontend", "paginate")
	call := h.callAsync("frontend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": taskMsg})
	call.waitStarted(t)
	h.advance(3 * time.Second)
	h.work("backend", "Editing main.go")
	h.advance(time.Second)
	h.rex.CloseByUser(be.block)
	h.advance(time.Second)
	if res := call.result(t); res["status"] != string(wire.TaskFailed) || res["error"] != stoppedByUser {
		t.Fatalf("result = %v", res)
	}
	h.stop("frontend", 0)
	h.advance(10 * time.Second)
	h.restartBroker()
	h.hookAt("frontend", "Stop", nil)
	h.advance(10 * time.Second)
	if p := h.pastes("frontend"); len(p) != 0 {
		t.Errorf("frontend was also typed %q", p)
	}
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
}

// An adopted agent with no status record (none written, or it can't be
// read) is unknown until its next hook.
func TestAdoptedWithoutStatus(t *testing.T) {
	h := newHarness(t, withStore())
	be := h.up("backend")
	h.rex.ClearStatus(be.block)
	h.restartBroker()
	live, _ := h.b.Live(t.Context())
	if l := live["backend"]; l.State != state.Unknown || l.StateReason != state.ReasonBrokerRestart {
		t.Errorf("after restart = %s (%s)", l.State, l.StateReason)
	}
}

// killStore is a Store whose daemon can be killed: what wasn't flushed by
// then is lost.
type killStore struct {
	Store
	mu   sync.Mutex
	puts []func()
}

func (s *killStore) Put(key string, v []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts = append(s.puts, func() { s.Store.Put(key, v) })
}

func (s *killStore) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.puts {
		f()
	}
	s.puts = nil
	s.Store.Flush()
}

func (s *killStore) Load(prefix string) (map[string][]byte, error) {
	s.Flush()
	return s.Store.Load(prefix)
}

// lostRex is a Rex a daemon doesn't get to ask before its end.
type lostRex struct{ driver.Rex }

func (lostRex) Instance(context.Context) (string, error) { return "", errors.New("killed") }

// deadStore is a killed daemon's: what of it still runs in the test's
// process writes nothing.
type deadStore struct{ Store }

func (deadStore) Put(string, []byte) {}

// kill ends the daemon at once: nothing more is written.
func (h *harness) kill() {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	h.b.closed = true // restartBroker's Close writes nothing
	h.b.cfg.Store = deadStore{h.b.cfg.Store}
	h.b.persistLocked() // as what still runs may
	if s, ok := h.cfg.Store.(*killStore); ok {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.puts = nil
	}
}

// A harness with no status or title to read at adoption is what its last
// hook said even after the daemon was killed: that was written before the
// hook was answered, and one not answered waits in the spool. One with a
// status of its own is asked, and pays for no such write.
func TestAdoptedAfterAKill(t *testing.T) {
	for name, c := range map[string]struct {
		harness string
		events  []string
		waits   bool // one more hook, that nobody answered
		want    state.State
	}{
		"idle":               {"opencode", []string{"start"}, false, state.Idle},
		"working":            {"opencode", []string{"start", "prompt", "tool.before"}, false, state.Working},
		"a turn since":       {"opencode", []string{"start", "prompt", "session.execution.succeeded"}, false, state.Idle},
		"asking":             {"opencode", []string{"start", "prompt", "permission.asked"}, false, state.Blocked},
		"a question":         {"opencode", []string{"start", "prompt", "form.created"}, false, state.Blocked},
		"asking and waiting": {"opencode", []string{"start", "prompt", "permission.asked"}, true, state.Unknown}, // the answer, maybe
		"answered":           {"opencode", []string{"start", "prompt", "permission.asked", "permission.replied"}, false, state.Working},
		"a hook that waits":  {"opencode", []string{"start"}, true, state.Unknown},
		"asked by its title": {"codex", []string{"SessionStart"}, false, state.Unknown}, // it shows none here
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore(), func(_ *harness, c *Config) { c.Store = &killStore{Store: c.Store} },
				withMesh("projects:\n  backend: { path: $ROOT/backend, harness: "+c.harness+" }\n"))
			if err := h.b.Up("backend"); err != nil {
				t.Fatal(err)
			}
			h.advance(time.Second)
			spool := filepath.Join(h.b.agents["backend"].spec.StateDir(h.cfg.Dir), wire.SpoolName)
			left := "" // as the first hook leaves it
			if c.waits {
				left = "{}\n"
			}
			if err := os.MkdirAll(filepath.Dir(spool), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(spool, []byte(left), 0o600); err != nil {
				t.Fatal(err)
			}
			h.cfg.Store.(*killStore).Flush() // its start was long ago
			ad, _ := hn.Get(c.harness)
			for _, e := range c.events {
				ev, input, evs := ad.Events().Translate(e, json.RawMessage("{}"))
				if _, err := h.b.Hook("backend", wire.HookParams{Event: ev, Input: input, Events: evs}, h.clk.Now()); err != nil {
					t.Fatal(err)
				}
			}
			for n := range 3 { // killed again, with no hook between
				h.kill()
				if n == 1 { // and the next one as it starts
					cfg := h.cfg
					cfg.Rex = lostRex{cfg.Rex}
					b, err := New(cfg)
					if err != nil {
						t.Fatal(err)
					}
					if err := b.Start(); err == nil {
						t.Fatal("it started")
					}
					h.cfg.Store.(*killStore).Flush() // what it wrote by then
				}
				h.restartBroker()
				live, _ := h.b.Live(t.Context())
				if l := live["backend"]; l.State != c.want {
					t.Errorf("after kill %d: %s (%s), want %s", n+1, l.State, l.StateReason, c.want)
				}
			}
		})
	}
}

// An adopted agent with no status of its own is what its last hook said, if
// the daemon before ended in order and no hook came since.
func TestAdoptedAsItsLastHookSaid(t *testing.T) {
	spool := func(h *harness) string {
		dir := h.b.agents["backend"].spec.StateDir(h.cfg.Dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, wire.SpoolName)
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		before, between func(h *harness)
		want            state.State
	}{
		"idle":                          {nil, nil, state.Idle},
		"working":                       {func(h *harness) { h.submit("backend", "go on") }, nil, state.Working},
		"blocked may be answered since": {func(h *harness) { h.hookAt("backend", "PermissionRequest", nil) }, nil, state.Unknown},
		"a hook waits":                  {nil, func(h *harness) { write(spool(h), "{}\n") }, state.Unknown},
		"a late hook waits":             {nil, func(h *harness) { write(filepath.Join(spool(h)+wire.SpoolLate, "1.jsonl"), "{}\n") }, state.Unknown},
		"no spool to go by":             {nil, func(h *harness) { os.Remove(spool(h)) }, state.Unknown},
		"killed":                        {nil, (*harness).kill, state.Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore())
			be := h.up("backend")
			write(spool(h), "")
			if c.before != nil {
				c.before(h)
			}
			h.rex.ClearStatus(be.block)
			if c.between != nil {
				c.between(h)
			}
			old := h.b
			h.restartBroker()
			live, _ := h.b.Live(t.Context())
			if l := live["backend"]; l.State != c.want {
				t.Errorf("after the restart: %s (%s), want %s", l.State, l.StateReason, c.want)
			}
			// What the old daemon hears as it ends is left to the new one.
			if _, err := old.Hook("backend", wire.HookParams{Event: "Stop"}, h.clk.Now()); !errors.Is(err, errClosed) {
				t.Errorf("a hook after the end: %v", err)
			}
			// It holds for one start only: this one may be killed.
			h.cfg.Store.(*audit.Queue).Flush()
			rows, _ := h.cfg.Store.Load(keyAgent + "backend")
			if s := string(rows[keyAgent+"backend"]); s == "" || strings.Contains(s, `"last"`) {
				t.Errorf("kept: %s", s)
			}
		})
	}
}

// TestHeardBeforeTheStart has an agent's hook, and its message to another,
// come as soon as the next daemon's sockets are there, which is before it has
// matched the agents to their windows. Both are taken, and nothing of what
// the last daemon left is lost: also not if that daemon is killed just then.
func TestHeardBeforeTheStart(t *testing.T) {
	for _, name := range []string{"claude", "opencode"} {
		for _, killed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s killed=%v", name, killed), func(t *testing.T) {
				h := newHarness(t, withStore(), func(h *harness, c *Config) {
					h.dir = testkit.ShortDir(t)
					c.Dir = h.dir
					c.Store = &killStore{Store: c.Store}
				}, withMesh("projects:\n  backend: { path: $ROOT/backend, harness: "+name+" }\n  frontend: { path: $ROOT/frontend, harness: "+name+" }\npeers:\n  backend: [frontend]\n"))
				if err := h.b.Up("backend"); err != nil {
					t.Fatal(err)
				}
				h.advance(3 * time.Second)
				send := func() string {
					res, err := h.b.Call(t.Context(), "backend", wire.MethodSendTask, json.RawMessage(`{"peer":"frontend","message":"Look at it.","wait":false}`), nil)
					if err != nil {
						t.Fatal(err)
					}
					raw, _ := json.Marshal(res)
					var r struct {
						TaskID string `json:"task_id"`
					}
					if err := json.Unmarshal(raw, &r); err != nil || r.TaskID == "" {
						t.Fatalf("sent: %s", raw)
					}
					return r.TaskID
				}
				spool := filepath.Join(h.b.agents["backend"].spec.StateDir(h.cfg.Dir), wire.SpoolName) // the guest's first hook makes it
				if err := errors.Join(os.MkdirAll(filepath.Dir(spool), 0o755), os.WriteFile(spool, nil, 0o600)); err != nil {
					t.Fatal(err)
				}
				first := send()
				block := h.b.agents["backend"].block.ID
				h.b.Close()
				h.cfg.Store.(*killStore).Flush()
				next := func() {
					b, err := New(h.cfg)
					if err != nil {
						t.Fatal(err)
					}
					h.b = b
					h.brk.Store(b)
					t.Cleanup(b.Close)
					if err := b.ListenAgents(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				next()
				if _, err := h.b.Hook("backend", wire.HookParams{Event: "turn", Events: []hn.Event{{Kind: hn.PromptSubmitted}}}, h.clk.Now()); err != nil {
					t.Fatal(err)
				}
				if second := send(); second == first {
					t.Errorf("another task got the id %s too", first)
				}
				h.cfg.Store.(*killStore).Flush()
				if killed {
					h.kill()
					next()
				}
				if err := h.b.Start(); err != nil {
					t.Fatal(err)
				}
				if got := h.b.agents["backend"].block.ID; got != block {
					t.Errorf("its window is %q, and it runs in %q", got, block)
				}
				if st := h.state("backend"); st != state.Working && !(killed && name == "claude") {
					t.Errorf("it's %s, and it said it works", st)
				}
				if h.b.tasks[first] == nil || h.b.tasks[first].To != "frontend" {
					t.Errorf("%s is gone", first)
				}
			})
		}
	}
}

// The hooks that no daemon took say what an adopted agent is at, such as the
// one of its start, which came as the daemon was killed: no other comes until
// somebody types to it. One that was just being sent counts once it's there.
func TestAdoptedWithHooksMissed(t *testing.T) {
	line := func(events ...string) string {
		ad, _ := hn.Get("opencode")
		var out strings.Builder
		for _, e := range events {
			ev, input, evs := ad.Events().Translate(e, json.RawMessage("{}"))
			b, err := json.Marshal(wire.HookParams{Event: ev, Input: input, Events: evs, Replayed: true})
			if err != nil {
				t.Fatal(err)
			}
			out.Write(append(b, '\n'))
		}
		return out.String()
	}
	for name, c := range map[string]struct {
		spool, late string
		after       bool // they're there only a moment after the daemon is
		want        state.State
	}{
		"its start":                {line("start"), "", false, state.Idle},
		"its start a moment later": {line("start"), "", true, state.Idle},
		"its start kept apart":     {"", line("start"), false, state.Idle},
		"and a turn":               {line("start"), line("prompt", "tool.before"), false, state.Working},
		"none":                     {"", "", false, state.Unknown},
		"torn":                     {line("start")[:20], "", false, state.Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore(), func(_ *harness, c *Config) { c.Store = &killStore{Store: c.Store} },
				withMesh("projects:\n  backend: { path: $ROOT/backend, harness: opencode }\n"))
			if err := h.b.Up("backend"); err != nil {
				t.Fatal(err)
			}
			h.advance(time.Second)
			spool := filepath.Join(h.b.agents["backend"].spec.StateDir(h.cfg.Dir), wire.SpoolName)
			write := func() {
				for f, text := range map[string]string{spool: c.spool, filepath.Join(spool+wire.SpoolLate, "1.jsonl"): c.late} {
					if text == "" {
						continue
					}
					if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(f, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			h.cfg.Store.(*killStore).Flush()
			h.kill()
			if !c.after {
				write()
			}
			h.restartBroker()
			if c.after {
				write()
				h.advance(missedWithin + time.Second)
			}
			live, _ := h.b.Live(t.Context())
			if l := live["backend"]; l.State != c.want {
				t.Errorf("%s (%s), want %s", l.State, l.StateReason, c.want)
			}
		})
	}
}
