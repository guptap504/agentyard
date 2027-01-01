package broker

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

const subMesh = `
version: 1
projects:
  frontend: { path: $ROOT/frontend }
  backend:
    path: $ROOT/backend
    description: "The API."
    subagents:
      review: { description: "Reviews changes." }
      tests: {}
  infra: { path: $ROOT/infra }
peers:
  frontend: [backend]
`

// vmCalls counts what was done to the backend's VM ("create", "start", "stop",
// "delete").
func (h *harness) vmCalls(kind string) (n int) {
	for _, c := range h.vm.Calls() {
		if c == kind+" backend-agent" {
			n++
		}
	}
	return n
}

// A message to a subagent starts it alone, in its main agent's sandbox and
// session; the main agent joins it there, and the sandbox stops with the last.
func TestSubagentSharesTheSandbox(t *testing.T) {
	var log eventLog
	h := newHarness(t, withMesh(subMesh), withEvents(&log))
	res := h.mustCall("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/review", Message: "look at the diff", Wait: ptr(false)})
	h.advance(3 * time.Second)
	c := h.claude("backend/review")
	if len(c.prompts) != 1 || !strings.Contains(c.prompts[0], "look at the diff") {
		t.Fatalf("the subagent was told %q", c.prompts)
	}
	if h.state("backend") != state.Stopped {
		t.Errorf("its main agent is %s", h.state("backend"))
	}
	ls := h.rex.Launches()
	if argv := strings.Join(ls[len(ls)-1].Argv, " "); !strings.Contains(argv, "--window backend/review") || !strings.HasPrefix(argv, "rex new backend ") {
		t.Errorf("launched as %s", argv)
	}
	h.mustCall("backend/review", wire.MethodReply, wire.ReplyParams{TaskID: res["task_id"].(string), Summary: "fine"})
	h.stop("backend/review", 0)

	h.up("backend")
	h.up("backend/tests")
	if n := h.vmCalls("create"); n != 1 {
		t.Errorf("%d sandboxes for the three: %v", n, h.vm.Calls())
	}
	ls = h.rex.Launches()
	for _, l := range ls[len(ls)-2:] {
		if argv := strings.Join(l.Argv, " "); !strings.HasPrefix(argv, "rex window new -s backend ") {
			t.Errorf("not in the session they share: %s", argv)
		}
	}
	// Each has a state and home of its own.
	for sub, dir := range map[string]string{"backend": "", "backend/review": "subs/review", "backend/tests": "subs/tests"} {
		if fi, err := os.Stat(filepath.Join(h.dir, "state", "backend", dir, "claude")); err != nil || !fi.IsDir() {
			t.Errorf("%s has no home of its own: %v", sub, err)
		}
	}

	for _, one := range []string{"backend", "backend/review"} {
		if one == "backend" { // only itself: its window is closed
			h.rex.CloseByUser(h.claude("backend").block)
		} else if err := h.b.Stop(one); err != nil {
			t.Fatal(err)
		}
		h.advance(3 * time.Second)
		if h.vmCalls("stop") != 0 || h.state("backend/tests") != state.Idle {
			t.Fatalf("stopping %s: the last one is %s, %v", one, h.state("backend/tests"), h.vm.Calls())
		}
	}
	if err := h.b.Stop("backend/tests"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	waitFor(t, func() bool { return h.vmCalls("stop") == 1 })
	said := false
	for _, e := range eventsOf(log.all(), progress.OpStop, progress.StepStopped) {
		said = said || strings.Contains(e.Msg, "keeps running for backend/tests")
	}
	if !said {
		t.Error("nothing says why the sandbox stayed up")
	}
}

func ptr[T any](v T) *T { return &v }

// Stopping the main agent stops its subagents; stopping all of them leaves no
// sandbox, whatever the order.
func TestStoppingTheMainAgentStopsAll(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	for _, a := range []string{"backend", "backend/review", "backend/tests"} {
		h.up(a)
	}
	id := h.mustCall("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/review", Message: "x", Wait: ptr(false)})["task_id"].(string)
	h.advance(time.Second)
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	for _, a := range []string{"backend", "backend/review", "backend/tests"} {
		if st := h.state(a); st != state.Stopped {
			t.Errorf("%s is %s", a, st)
		}
	}
	if h.vmCalls("stop") != 1 {
		t.Errorf("the VM: %v", h.vm.Calls())
	}
	if got := h.mustCall("frontend", wire.MethodGetTask, wire.TaskIDParams{TaskID: id}); got["status"] != wire.TaskFailed {
		t.Errorf("its task is %v", got["status"])
	}
	h.up("backend/tests")
	h.up("backend")
	if err := h.b.Down(); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if h.vmCalls("stop") != 2 {
		t.Errorf("down left the VM: %v", h.vm.Calls())
	}
}

// Many at once make one sandbox and one session.
func TestCrewStartsTogether(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	for _, a := range []string{"backend/tests", "backend", "backend/review"} {
		if err := h.b.Up(a); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		h.advance(time.Second)
		return h.state("backend") == state.Idle && h.state("backend/tests") == state.Idle && h.state("backend/review") == state.Idle
	})
	if h.vmCalls("create") != 1 || h.vmCalls("stop") != 0 {
		t.Errorf("%v", h.vm.Calls())
	}
	sessions := 0
	for _, l := range h.rex.Launches() {
		if l.Argv[1] == "new" {
			sessions++
		}
	}
	if sessions != 1 {
		t.Errorf("%d Rex sessions", sessions)
	}
}

// A subagent's restart restarts only it; a change that needs another sandbox
// is refused to it, and the main agent's restart takes them all along.
func TestRestartWithSubagents(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	for _, a := range []string{"backend", "backend/review"} {
		h.up(a)
	}
	was := h.claude("backend").launches
	if err := h.b.Restart("backend/review"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if h.claude("backend/review").launches != 2 || h.claude("backend").launches != was || h.vmCalls("stop") != 0 {
		t.Fatalf("restarting one: %d and %d launches, %v", h.claude("backend/review").launches, h.claude("backend").launches, h.vm.Calls())
	}

	// More memory: another VM.
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(subMesh, `description: "The API."`, `description: "The API."
    memory: 3000`, 1)))
	err := h.b.Restart("backend/review")
	if err == nil || !strings.Contains(err.Error(), "restart backend, which restarts what runs with it") {
		t.Fatalf("a subagent's restart may not end its main agent: %v", err)
	}
	if h.state("backend/review") != state.Idle || h.claude("backend/review").launches != 2 {
		t.Errorf("the refused restart touched it: %s", h.state("backend/review"))
	}
	id := h.mustCall("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/review", Message: "mid turn", Wait: ptr(false)})["task_id"].(string)
	h.advance(2 * time.Second)
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		h.advance(time.Second)
		return h.claude("backend").launches == was+1 && h.claude("backend/review").launches == 3
	})
	if h.vmCalls("create") != 2 || h.vmCalls("stop") != 1 {
		t.Errorf("the sandbox: %v", h.vm.Calls())
	}
	h.advance(3 * time.Second)
	if p := h.claude("backend/review").prompts; !strings.Contains(p[len(p)-1], "mid turn") {
		t.Errorf("the turn it was in isn't given again: %q", p)
	}
	if got := h.mustCall("frontend", wire.MethodGetTask, wire.TaskIDParams{TaskID: id}); got["status"] == wire.TaskFailed {
		t.Error("its task failed with the restart")
	}
}

// A new subagent of another coding agent doesn't fit a sandbox that runs
// already: it says what to do, and starts once that's done.
func TestSubagentOfAnotherHarness(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	h.up("backend")
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(subMesh, "tests: {}", "tests: {}\n      codex: { harness: codex }", 1)))
	if s := h.stale("backend"); s == nil || !*s {
		t.Error("the main agent doesn't say that a restart brings something")
	}
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: func() string { s, _ := h.b.Spec("backend"); return s.TemplateHash() }()})
	h.mustCall("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/codex", Message: "hello", Wait: ptr(false)})
	h.advance(3 * time.Second)
	live, _ := h.b.Live(context.Background())
	if l := live["backend/codex"]; l.State != state.Error || !strings.Contains(l.StartError, "restart backend") {
		t.Fatalf("it is %s: %s", l.State, l.StartError)
	}
	if h.state("backend") != state.Idle || h.vmCalls("delete") != 0 {
		t.Fatalf("the main agent is %s, %v", h.state("backend"), h.vm.Calls())
	}
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	codex := func() bool {
		for _, l := range h.rex.Launches() {
			if subOf(l.Argv) == "backend/codex" && slices.Contains(l.Argv, "codex") {
				return true
			}
		}
		return false
	}
	waitFor(t, func() bool { h.advance(time.Second); return codex() && h.state("backend") == state.Idle })
}

// The daemon restarts: what ran goes on, and nothing takes the sandbox away
// from the one that's in it.
func TestSubagentsOverADaemonRestart(t *testing.T) {
	h := newHarness(t, withMesh(subMesh), withStore())
	h.up("backend/review")
	h.restartBroker()
	h.advance(3 * time.Second)
	if h.state("backend/review") != state.Idle || h.vmCalls("stop") != 0 {
		t.Fatalf("it is %s, %v", h.state("backend/review"), h.vm.Calls())
	}
	h.up("backend")
	h.restartBroker()
	h.advance(3 * time.Second)
	if h.state("backend") != state.Idle || h.state("backend/review") != state.Idle || h.vmCalls("stop") != 0 {
		t.Fatalf("they are %s and %s, %v", h.state("backend"), h.state("backend/review"), h.vm.Calls())
	}
	// Both windows went while no daemon ran: then the sandbox goes too.
	h.b.Close()
	for _, a := range []string{"backend", "backend/review"} {
		h.rex.CloseByUser(h.claude(a).block)
	}
	b, err := New(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.b = b
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	waitFor(t, func() bool { h.advance(time.Second); return h.vmCalls("stop") == 1 })
}

// Each says who it is on the socket they share, and nobody can be another
// sandbox's agent.
func TestSubagentSaysWhoItIs(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	for hint, want := range map[string]string{"backend/review": "backend/review", "": "backend", "backend": "backend", "frontend": "backend", "backend/none": "backend", "infra/review": "backend"} {
		here, there := net.Pipe()
		go h.b.ServeConn(context.Background(), "backend", there)
		r, w := wire.NewReader(here), wire.NewWriter(here)
		m, _ := wire.NewRequest(json.RawMessage("1"), wire.MethodHello, wire.HelloParams{Proto: wire.Proto, AgentHint: hint})
		w.Send(m)
		got, err := r.Next()
		if err != nil {
			t.Fatal(err)
		}
		var res wire.HelloResult
		_ = json.Unmarshal(got.Result, &res)
		if res.Agent != want {
			t.Errorf("hint %q: it's %q, want %q", hint, res.Agent, want)
		}
		here.Close()
	}
	if _, err := os.Stat(SocketPath(h.dir, "backend/review")); err == nil {
		t.Error("a subagent has a socket of its own")
	}
}

// Who may message whom, and what each is told of the others.
func TestSubagentPeers(t *testing.T) {
	h := newHarness(t, withMesh(strings.Replace(subMesh, "path: $ROOT/backend\n", "path: $ROOT/backend\n    approval_required: true\n", 1)))
	for from, to := range map[string]string{"backend/review": "backend", "backend": "backend/tests", "backend/tests": "backend/review", "frontend": "backend/tests"} {
		res := h.mustCall(from, wire.MethodSendTask, wire.SendTaskParams{Peer: to, Message: "hi", Wait: ptr(false)})
		want := wire.TaskSubmitted
		if from == "frontend" {
			want = wire.TaskAwaitingApproval // the main agent's rule is theirs too
		}
		if res["status"] != want {
			t.Errorf("%s → %s: %v, want %s", from, to, res["status"], want)
		}
	}
	for from, to := range map[string]string{"backend/review": "infra", "infra": "backend/review", "backend/tests": "backend/tests", "frontend": "backend/none"} {
		if _, err := h.call(from, wire.MethodSendTask, wire.SendTaskParams{Peer: to, Message: "hi", Wait: ptr(false)}); err == nil {
			t.Errorf("%s may message %s", from, to)
		}
	}
	brief := func(addr string) string {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return h.b.brief(h.b.agents[addr])
	}
	for addr, want := range map[string][]string{
		"backend":        {"you are `backend`", "You have subagents", "`backend/review`: Reviews changes.", "`backend/tests`"},
		"backend/review": {"you are `backend/review`, a subagent of `backend`", "What you're for: Reviews changes.", "`backend` (your main agent): The API.", "`backend/tests`"},
		"frontend":       {"`backend`: The API.", "`backend/review` (a subagent of `backend`): Reviews changes.", "A subagent works in its main agent's project"},
	} {
		b := brief(addr)
		for _, w := range want {
			if !strings.Contains(b, w) {
				t.Errorf("%s's brief lacks %q: %s", addr, w, b)
			}
		}
	}
	if b := brief("infra"); strings.Contains(b, "backend") || strings.Contains(b, "a subagent of") {
		t.Errorf("infra's brief: %s", b)
	}
	raw, err := h.call("frontend", wire.MethodListPeers, nil)
	if err != nil || !strings.Contains(string(raw), `"subagent_of":"backend"`) {
		t.Errorf("a2a_list_peers: %s %v", raw, err)
	}
}

// One started for a message stops by itself after a while, and leaves the
// others their sandbox; its next message finds it with its conversation.
func TestSubagentIdles(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	h.up("backend")
	send := func() {
		id := h.mustCall("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/review", Message: "x", Wait: ptr(false)})["task_id"].(string)
		h.advance(3 * time.Second)
		h.mustCall("backend/review", wire.MethodReply, wire.ReplyParams{TaskID: id, Summary: "ok"})
		h.stop("backend/review", 0)
	}
	send()
	h.advance(4 * time.Minute)
	if h.state("backend/review") != state.Idle {
		t.Fatalf("stopped early: %s", h.state("backend/review"))
	}
	h.advance(2 * time.Minute)
	waitFor(t, func() bool { h.advance(time.Second); return h.state("backend/review") == state.Stopped })
	if h.state("backend") != state.Idle || h.vmCalls("stop") != 0 {
		t.Fatalf("its main agent is %s, %v", h.state("backend"), h.vm.Calls())
	}
	send()
	if n := h.claude("backend/review").launches; n != 2 {
		t.Errorf("%d launches", n)
	}
	ls := h.rex.Launches()
	if argv := ls[len(ls)-1].Argv; subOf(argv) != "backend/review" || !slices.Contains(argv, "--continue") {
		t.Errorf("it starts afresh: %v", argv)
	}
}

// Out of mesh.yaml: it takes no messages, runs until it's stopped, and goes.
func TestSubagentRemoved(t *testing.T) {
	h := newHarness(t, withMesh(subMesh), withStore())
	h.up("backend")
	h.up("backend/review")
	h.cfg.Mesh = parseMesh(t, h.root, strings.Replace(subMesh, `      review: { description: "Reviews changes." }
`, "", 1))
	h.b.SetMesh(h.cfg.Mesh)
	if _, err := h.call("frontend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/review", Message: "x", Wait: ptr(false)}); err == nil {
		t.Error("it takes messages")
	}
	h.restartBroker()
	h.advance(time.Second)
	if !h.b.Has("backend/review") {
		t.Fatal("the next daemon doesn't know what runs")
	}
	if err := h.b.Stop("backend/review"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if h.b.Has("backend/review") || h.state("backend") != state.Idle || h.vmCalls("stop") != 0 {
		t.Errorf("there: %v; its main agent is %s, %v", h.b.Has("backend/review"), h.state("backend"), h.vm.Calls())
	}
}

// The session's other tabs are the main agent's, whoever opened them, and a
// subagent's own tab is nobody's to reopen or close.
func TestSubagentTabs(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	h.up("backend")
	h.up("backend/review")
	h.mustCall("backend/review", wire.MethodOpenTab, wire.TabParams{Label: "watch", Command: []string{"make", "watch"}})
	h.advance(3 * time.Second)
	raw, err := h.call("backend", wire.MethodReadTab, wire.TabParams{})
	if err != nil {
		t.Fatal(err)
	}
	var tabs wire.TabsResult
	_ = json.Unmarshal(raw, &tabs)
	by := map[string]wire.Tab{}
	for _, x := range tabs.Tabs {
		by[x.Label] = x
	}
	if by["watch"].OpenedBy != "backend/review" || by["backend/review"].Of != "backend/review" || !by["agent"].Agent && !by["backend"].Agent {
		t.Fatalf("the tabs: %+v", tabs.Tabs)
	}
	if _, err := h.call("backend", wire.MethodCloseTab, wire.TabParams{Tab: by["backend/review"].ID}); err == nil {
		t.Error("the main agent may close its subagent's own tab")
	}
	h.b.mu.Lock()
	main, sub := h.b.agents["backend"], h.b.agents["backend/review"]
	mine, its := len(main.tabs), len(sub.tabs)
	h.b.mu.Unlock()
	if mine != 1 || its != 0 {
		t.Errorf("%d tabs are the main agent's and %d the subagent's", mine, its)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	h.b.mu.Lock()
	saved := main.saved
	h.b.mu.Unlock()
	for _, x := range saved.Tabs {
		if x.Label == "backend/review" {
			t.Error("a subagent's tab would come back as a shell")
		}
	}
}

// claudeFolder is what Claude calls a folder's conversations.
func claudeFolder(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, dir)
}

// Without a sandbox Claude keeps the conversations of a folder together: each
// takes up its own, and a new one doesn't take up another's.
func TestSubagentsWithoutIsolation(t *testing.T) {
	h := newHarness(t, withHost(), withMesh(subMesh))
	user := t.TempDir()
	h.cfg.UserHome = user
	h.restartBroker()
	dir := filepath.Join(user, ".claude", "projects", claudeFolder(filepath.Join(h.root, "backend")))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const first, second = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	conv := func(addr, id string) {
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		h.hookAt(addr, "SessionStart", map[string]any{"source": "startup", "session_id": id})
	}
	last := func() string { ls := h.rex.Launches(); return strings.Join(ls[len(ls)-1].Argv, " ") }
	start := func(addr string) string {
		if err := h.b.Up(addr); err != nil {
			t.Fatal(err)
		}
		h.advance(3 * time.Second)
		return last()
	}
	start("backend")
	conv("backend", first)
	if got := start("backend/review"); strings.Contains(got, "--continue") || strings.Contains(got, "--resume") {
		t.Errorf("a new subagent takes up a conversation that isn't its own: %s", got)
	}
	conv("backend/review", second)
	for addr, id := range map[string]string{"backend": first, "backend/review": second} {
		if err := h.b.Restart(addr); err != nil {
			t.Fatal(err)
		}
		h.advance(3 * time.Second)
		if got := last(); !strings.Contains(got, "--resume "+id) {
			t.Errorf("%s restarts as %s", addr, got)
		}
	}
	if got := last(); !strings.Contains(got, "AGENTYARD_AGENT=backend") {
		t.Errorf("it doesn't know who it is: %s", got)
	}
}

// Another machine's subagents are in its mesh.yaml: it tells of them, they're
// messaged as web/review@host, and a message from one of them is its.
func TestSubagentsOfAnotherMachine(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(remoteMesh, "$ROOT/backend", "$ROOT/backend, subagents: { review: {} }", 1)))
	h.b.RemoteLinkChanged("devbox", true)
	if _, err := h.call("backend", wire.MethodSendTask, wire.SendTaskParams{Peer: "trainer/eval@devbox", Message: "x", Wait: ptr(false)}); err == nil {
		t.Error("one that nobody told of can be messaged")
	}
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "trainer", Kind: "project", Harness: "claude", State: state.Idle}, {Name: "trainer/eval", Kind: "project", Harness: "codex", Description: "Runs evals.", State: state.Working}})
	raw, err := h.call("backend/review", wire.MethodListPeers, nil)
	if err != nil || !strings.Contains(string(raw), `"trainer/eval@devbox"`) || !strings.Contains(string(raw), `"subagent_of":"trainer@devbox"`) || !strings.Contains(string(raw), "Runs evals.") {
		t.Errorf("a2a_list_peers: %s %v", raw, err)
	}
	if l := h.rlive("trainer/eval@devbox"); l.State != state.Working || l.Remote.Harness != "codex" {
		t.Errorf("it is %+v", l)
	}
	h.mustCall("backend/review", wire.MethodSendTask, wire.SendTaskParams{Peer: "trainer/eval@devbox", Message: "x", Wait: ptr(false)})
	if ts := r.snapshot().tasks; len(ts) != 1 || ts[0].From != "backend/review" || ts[0].To != "trainer/eval" {
		t.Errorf("sent %+v", ts)
	}
	for from, ok := range map[string]bool{"trainer/eval": true, "stranger/eval": false} {
		id, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-9-" + from, From: from, To: "backend/review", Message: "back", Trace: "tr-x", Hop: 1})
		if (err == nil) != ok {
			t.Errorf("a task from %s: %v", from, err)
		}
		if ok {
			if tk := h.task(id); tk["from"] != "trainer/eval@devbox" || tk["to"] != "backend/review" {
				t.Errorf("it's %v", tk)
			}
		}
	}
	var names []string
	for _, c := range h.b.CardsFor("devbox", false) {
		names = append(names, c.Name)
		if c.Name == "backend/review" && !slices.Contains(c.Peers.From, "trainer") {
			t.Errorf("it doesn't say who may message it: %+v", c.Peers)
		}
	}
	if !slices.Equal(names, []string{"backend", "backend/review"}) {
		t.Errorf("shared with devbox: %v", names)
	}
}

// A main agent asks the user for a subagent, and manages those it has; none of
// them is more than its main agent, and none widens itself or another.
func TestSubagentsAndTheTools(t *testing.T) {
	f := &fakeAdmin{}
	mesh := subMesh + "orchestrator:\n  lead: { coordinates: [backend], subagents: { notes: { description: Keeps notes. } } }\n"
	h := newHarness(t, withAdmin(f), withMesh(mesh))
	h.up("backend")
	h.up("backend/review")
	// It's made at once, with no approval, and it's there when the answer is.
	f.added = func(p wire.AddSubagentParams) {
		h.b.SetMesh(parseMesh(t, h.root, strings.Replace(mesh, "tests: {}", "tests: {}\n      "+p.Name+": { description: "+p.Description+", harness: "+or(p.Harness, "claude")+" }", 1)))
	}
	res := h.mustCall("backend", wire.MethodAddSubagent, map[string]any{"name": "docs", "description": "Writes the docs", "model": "haiku", "session": "fresh", "reason": "they lag behind"})
	if did, _ := res["did"].(string); res["ok"] != true || !strings.Contains(did, "added subagent backend/docs (haiku)") || strings.Contains(did, "restart") {
		t.Fatalf("%v", res)
	}
	if !slices.Contains(f.calls(), "subagent backend docs ") {
		t.Fatalf("calls: %v", f.calls())
	}
	h.mustCall("backend", wire.MethodSendTask, wire.SendTaskParams{Peer: "backend/docs", Message: "hello", Wait: ptr(false)})
	h.b.SetMesh(parseMesh(t, h.root, mesh))
	// One of another coding agent waits for what the sandbox lacks: it's told.
	res = h.mustCall("backend", wire.MethodAddSubagent, map[string]any{"name": "codex", "description": "Reviews", "harness": "codex", "reason": "r"})
	if did, _ := res["did"].(string); !strings.Contains(did, "First restart yourself with agentyard_restart") || !strings.Contains(did, "doesn't have codex") {
		t.Errorf("%v", res)
	}
	h.b.SetMesh(parseMesh(t, h.root, mesh))
	f.added = nil

	add := func(k, v string) map[string]any {
		m := map[string]any{"name": "docs", "description": "Writes the docs.", "reason": "r"}
		m[k] = v
		return m
	}
	for _, c := range []struct {
		who, method string
		args        map[string]any
		want        string
	}{
		{"backend/review", wire.MethodAddSubagent, add("model", ""), "you're one yourself: ask backend"},
		{"backend/review", wire.MethodAddSubagent, add("agent", "backend"), "you're one yourself"},
		{"backend/review", wire.MethodAddAgent, map[string]any{"path": "/x"}, "only for orchestrators"},
		{"backend", wire.MethodAddSubagent, add("agent", "frontend"), "only yourself"},
		{"backend", wire.MethodAddSubagent, add("name", "../up"), "name"},
		{"backend", wire.MethodAddSubagent, add("name", "review"), "already"},
		{"backend", wire.MethodAddSubagent, add("description", " "), "what it's for"},
		{"backend", wire.MethodAddSubagent, add("harness", "nope"), "no coding agent"},
		{"backend/review", wire.MethodStop, map[string]any{"agent": "backend", "reason": "r"}, "only yourself"},
		{"backend/review", wire.MethodRestart, map[string]any{"agent": "backend/tests", "reason": "r"}, "only yourself"},
		{"lead/notes", wire.MethodStatus, nil, "only for orchestrators"},
		{"lead/notes", wire.MethodStop, map[string]any{"agent": "backend", "reason": "r"}, "only yourself"},
		// What's the user's stays theirs: its own settings, and its peers.
		{"backend", wire.MethodSetSettings, map[string]any{"agent": "backend", "settings": map[string]any{"max_running_subagents": 9}, "reason": "r"}, "only the user"},
		{"backend", wire.MethodSetSettings, map[string]any{"settings": map[string]any{"model": "x"}, "reason": "r"}, "name the agent"},
		{"backend", wire.MethodSetSettings, map[string]any{"agent": "frontend", "settings": map[string]any{"model": "x"}, "reason": "r"}, "only yourself"},
		{"backend", wire.MethodGetSettings, map[string]any{"agent": "frontend"}, "only yourself"},
		{"backend", wire.MethodRemoveAgent, map[string]any{"agent": "backend", "reason": "r"}, "only the user"},
		{"backend", wire.MethodRemoveAgent, map[string]any{"reason": "r"}, "name the agent"},
		{"backend", wire.MethodRemoveAgent, map[string]any{"agent": "frontend", "reason": "r"}, "only yourself"},
		{"backend", wire.MethodInspect, map[string]any{"agent": "frontend"}, "only yourself"},
		{"backend", wire.MethodMachine, map[string]any{"host": "devbox"}, "leave host out"},
		{"backend", wire.MethodStatus, nil, "only for orchestrators"},
		{"backend/review", wire.MethodRemoveAgent, map[string]any{"agent": "backend/tests", "reason": "r"}, "you're one yourself"},
		{"backend/review", wire.MethodSetSettings, map[string]any{"agent": "backend/review", "settings": map[string]any{"model": "x"}, "reason": "r"}, "you're one yourself"},
		{"backend/review", wire.MethodTasks, nil, "you're one yourself"},
		{"lead", wire.MethodSetSettings, map[string]any{"agent": "lead", "settings": map[string]any{"model": "x"}, "reason": "r"}, "only the user"},
	} {
		if _, err := h.call(c.who, c.method, c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %s %v: %v, want %q", c.who, c.method, c.args, err, c.want)
		}
	}
	// Its own it stops; the orchestrator, those of its projects.
	h.mustCall("backend", wire.MethodStop, map[string]any{"agent": "backend/review", "reason": "done"})
	h.mustCall("lead", wire.MethodStart, map[string]any{"agent": "backend/tests", "reason": "go"})
	h.mustCall("lead", wire.MethodSetSettings, map[string]any{"agent": "backend/tests", "settings": map[string]any{"model": "x"}, "reason": "r"})
	h.mustCall("lead", wire.MethodRemoveAgent, map[string]any{"agent": "lead/notes", "reason": "r"})
	h.mustCall("backend", wire.MethodStart, map[string]any{"agent": "backend/review", "reason": "r"})
	h.mustCall("backend", wire.MethodGetSettings, map[string]any{"agent": "backend/review"})
	h.mustCall("backend", wire.MethodSetSettings, map[string]any{"agent": "backend/review", "settings": map[string]any{"harness": "codex", "model": ""}, "reason": "r"})
	h.mustCall("backend", wire.MethodInspect, map[string]any{"agent": "backend/review"})
	h.mustCall("backend", wire.MethodTasks, nil)
	h.mustCall("backend", wire.MethodMachine, nil)
	h.mustCall("backend", wire.MethodRemoveAgent, map[string]any{"agent": "backend/review", "reason": "r"})
	// Its conversation goes for good: that's the user's to say.
	r := h.mustCall("backend", wire.MethodRemoveAgent, map[string]any{"agent": "backend/tests", "purge": true, "reason": "r"})
	id, _ := r["task_id"].(string)
	if td, err := h.b.TaskDetail(id); err != nil || r["status"] != wire.TaskAwaitingApproval || !strings.Contains(td.Message, "remove backend/tests and delete its conversation (purge)") {
		t.Errorf("%v: %q %v", r, td.Message, err)
	}
	for _, want := range []string{"stop backend/review", "start backend/tests", "set backend/tests 1", "remove lead/notes purge=false", "start backend/review", "settings backend/review",
		"set backend/review 2", "inspect backend/review", "tasks [backend/review backend/tests backend] false", "machine ", "remove backend/review purge=false"} {
		if !slices.Contains(f.calls(), want) {
			t.Errorf("no %q in %v", want, f.calls())
		}
	}
}

// What keeps a subagent from starting is said when it's asked for.
func TestSubagentThatCantBe(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f), withMesh("version: 1\nprojects:\n  once: { path: $ROOT/frontend, lifecycle: ephemeral }\n  web: { path: $ROOT/backend }\n"))
	h.up("web")
	if err := h.b.canHaveSub("once", ""); err == nil || !strings.Contains(err.Error(), "can't have subagents") {
		t.Errorf("an ephemeral one: %v", err)
	}
	if err := h.b.canHaveSub("web", "codex"); err != nil {
		t.Error(err)
	}
	brief := func(a string) string {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return h.b.brief(h.b.agents[a])
	}
	if b := brief("web"); !strings.Contains(b, "add it yourself with agentyard_add_subagent") {
		t.Errorf("it isn't told: %s", b)
	}
	// And which to use, and to take away what it added for one job; a
	// subagent, which can add none, isn't.
	m := newHarness(t, withAdmin(f), withMesh("version: 1\nprojects:\n  none: { path: $ROOT/frontend }\n  web: { path: $ROOT/backend, subagents: { tests: {} } }\n"))
	for a, want := range map[string]bool{"none": true, "web": true, "web/tests": false} {
		m.b.mu.Lock()
		b := m.b.brief(m.b.agents[a])
		m.b.mu.Unlock()
		if strings.Contains(b, wire.SubagentsUse) != want {
			t.Errorf("%s is told %v: %s", a, !want, b)
		}
	}
}
