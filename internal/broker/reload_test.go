package broker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// meshWith is testMesh with extra text under projects: (and peers).
func meshWith(projects, peers string) string {
	m := strings.Replace(testMesh, "projects:\n", "projects:\n"+projects, 1)
	return strings.Replace(m, "peers:\n", "peers:\n"+peers, 1)
}

func (h *harness) stale(addr string) *bool {
	live, _ := h.b.Live(context.Background())
	return live[addr].Stale
}

// B1: a project added to mesh.yaml while the daemon runs gets an agent,
// stopped, that starts like any other; its new peer can send it tasks.
func TestReloadAddsAgent(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	gitRepo(t, filepath.Join(h.root, "docs"))
	m := parseMesh(t, h.root, meshWith("  docs: { path: $ROOT/docs }\n", "  docs: [frontend]\n"))
	m.Peers["frontend"] = append(m.Peers["frontend"], "docs")
	ch := h.b.SetMesh(m)
	if !slices.Equal(ch.Added, []string{"docs"}) || len(ch.Removed) != 0 {
		t.Fatalf("change = %+v", ch)
	}
	if !h.b.Has("docs") || h.state("docs") != state.Stopped {
		t.Fatalf("docs: has %v, %s", h.b.Has("docs"), h.state("docs"))
	}
	if e := findStep(log.news(), progress.StepState); e == nil || e.Agent != "docs" || !strings.HasPrefix(e.Msg, "added") {
		t.Errorf("added event: %+v", e)
	}
	s, _ := spec.Resolve(m, "docs")
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.up("frontend")
	sendNoWait(h, "frontend", "docs", "write the README")
	h.advance(3 * time.Second)
	if st := h.state("docs"); st != state.Working {
		t.Errorf("docs after a task = %s", st)
	}
}

// B1: a spec edit (model, egress) makes a running agent stale; restart
// starts it from the new spec and says what changed, and it's no longer
// stale. A stopped agent is never stale: its next start uses the new spec.
func TestReloadStaleAndRestart(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	if s := h.stale("backend"); s == nil || *s {
		t.Fatalf("stale before any edit = %v", s)
	}
	m := parseMesh(t, h.root, strings.Replace(testMesh, `backend:  { path: $ROOT/backend,`, `backend:  { path: $ROOT/backend, model: sonnet, egress: [github.com],`, 1))
	ch := h.b.SetMesh(m)
	if !slices.Equal(ch.Stale, []string{"backend"}) {
		t.Fatalf("change = %+v", ch)
	}
	if s := h.stale("backend"); s == nil || !*s {
		t.Fatalf("stale after the edit = %v", s)
	}
	if s := h.stale("frontend"); s != nil {
		t.Errorf("stopped frontend's stale = %v", *s)
	}
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; !slices.Equal(l.Changes, []string{"model (default) → sonnet", "egress +github.com"}) || !strings.Contains(l.NewVM, "VM's settings changed") {
		t.Errorf("before the restart, it says what changed (%q) and that it takes a new VM (%q)", l.Changes, l.NewVM)
	}
	log.take("backend")
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	e := find(t, log.take("backend"), progress.StepSpec, progress.OK)
	if !strings.Contains(e.Msg, "model sonnet") || !strings.Contains(e.Msg, "(changed since its last start: model (default) → sonnet, egress +github.com)") {
		t.Errorf("spec: %q", e.Msg)
	}
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if flagValue(l.Argv, "--model") != "sonnet" {
		t.Errorf("relaunch = %q", l.Argv)
	}
	if !slices.Contains(h.vm.Calls(), "delete backend-agent") {
		t.Errorf("egress changed the create args, so the VM is recreated: %v", h.vm.Calls())
	}
	if e := findStep(log.news(), progress.StepStop); e != nil && !strings.Contains(e.Msg, "needs a new one") {
		t.Errorf("stop: %q", e.Msg)
	}
	if s := h.stale("backend"); s == nil || *s {
		t.Errorf("stale after the restart = %v", s)
	}
}

// An agent that runs without a sandbox has no VM to replace.
func TestNewVMFromNone(t *testing.T) {
	a := &agent{spawned: &specSummary{}, wantVM: wanted{template: "x"}}
	if a.newVM() == "" {
		t.Error("one whose VM isn't known")
	}
	a.ranIn = config.IsolationNone
	if why := a.newVM(); why != "" {
		t.Error(why)
	}
}

// Another harness, isolation or login is said by name.
func TestChangesOfHow(t *testing.T) {
	was := &specSummary{Harness: "claude", Isolation: "vm", Login: "reuse", Template: "a"}
	now := &specSummary{Harness: "codex", Login: "api_key", Template: "b"}
	if got := changes(was, now); !slices.Equal(got, []string{"harness claude → codex", "isolation vm → (default)", "login reuse → api_key", "template a → b"}) {
		t.Errorf("%q", got)
	}
	was.Harness = "" // of an agentyard that didn't keep it
	if got := changes(was, now); !slices.Equal(got, []string{"template a → b"}) {
		t.Errorf("%q", got)
	}
}

// A change only the harness needs (the model) restarts the harness alone:
// the VM keeps running, and the agent said so before the restart.
func TestRestartKeepsVMForHarnessChange(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(testMesh, `backend:  { path: $ROOT/backend,`, `backend:  { path: $ROOT/backend, model: sonnet,`, 1)))
	live, _ := h.b.Live(context.Background())
	if l := live["backend"]; l.Stale == nil || !*l.Stale || !slices.Equal(l.Changes, []string{"model (default) → sonnet"}) || l.NewVM != "" {
		t.Fatalf("stale %v, changes %q, new VM %q", l.Stale, l.Changes, l.NewVM)
	}
	log.take("backend")
	calls := len(h.vm.Calls())
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if c := h.vm.Calls()[calls:]; len(c) != 0 {
		t.Errorf("the VM was touched: %v", c)
	}
	evs := log.take("backend")
	if e := find(t, evs, progress.StepStop, progress.Start); !strings.Contains(e.Msg, "keeps running") {
		t.Errorf("stop: %q", e.Msg)
	}
	if e := find(t, evs, progress.StepVM, progress.OK); !strings.Contains(e.Msg, "already running") {
		t.Errorf("vm: %q", e.Msg)
	}
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if flagValue(l.Argv, "--model") != "sonnet" || h.state("backend") == state.Stopped {
		t.Errorf("relaunch = %q, state %s", l.Argv, h.state("backend"))
	}
	if s := h.stale("backend"); s == nil || *s {
		t.Errorf("stale after the restart = %v", s)
	}
}

// B1: an edit to the repo's .agentyard.yaml shows at the next Refresh.
func TestRefreshSeesRepoSpec(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	os.WriteFile(filepath.Join(h.root, "backend", ".agentyard.yaml"), []byte("agent:\n  model: haiku\n"), 0o644)
	if ch := h.b.Refresh(); !slices.Equal(ch.Stale, []string{"backend"}) {
		t.Fatalf("refresh = %+v", ch)
	}
	if s := h.stale("backend"); s == nil || !*s {
		t.Errorf("stale = %v", s)
	}
	// A broken repo spec: reported once, and the last good one stays.
	os.WriteFile(filepath.Join(h.root, "backend", ".agentyard.yaml"), []byte("agent:\n  modle: haiku\n"), 0o644)
	if ch := h.b.Refresh(); len(ch.Errors) != 1 || !strings.HasPrefix(ch.Errors[0], "backend: ") {
		t.Fatalf("refresh = %+v", ch)
	}
	if ch := h.b.Refresh(); !ch.Empty() {
		t.Errorf("second refresh = %+v", ch)
	}
	if errs := h.b.SpecErrors(); errs["backend"] == "" {
		t.Errorf("spec errors = %v", errs)
	}
	if s, _ := h.b.Spec("backend"); s == nil || s.Model != "haiku" {
		t.Errorf("spec kept = %+v", s)
	}
}

// B1: a removed project's running agent runs on with its current task,
// takes no new ones (queued ones fail back), and is forgotten once stopped.
func TestReloadRemovesAgent(t *testing.T) {
	h := newHarness(t)
	working(h)                                             // backend on t-1
	sendNoWait(h, "frontend", "backend", "and a /healthz") // t-2 waits behind it
	h.advance(time.Second)
	m := parseMesh(t, h.root, `
version: 1
projects:
  frontend: { path: $ROOT/frontend }
  infra:    { path: $ROOT/infra }
peers:
  frontend: [infra]
`)
	ch := h.b.SetMesh(m)
	if !slices.Equal(ch.Removed, []string{"backend", "lead"}) {
		t.Fatalf("change = %+v", ch)
	}
	if tk := h.task("t-2"); tk["status"] != wire.TaskFailed || tk["error"] != "backend was removed from mesh.yaml" {
		t.Errorf("t-2 = %v", tk)
	}
	if tk := h.task("t-1"); tk["status"] != wire.TaskWorking {
		t.Errorf("t-1 = %v", tk)
	}
	if st := h.state("backend"); st != state.Working {
		t.Errorf("backend = %s", st)
	}
	if s := h.stale("backend"); s == nil || !*s {
		t.Errorf("removed and running: stale = %v", s)
	}
	if h.b.Has("lead") {
		t.Error("lead was stopped: it should be forgotten at once")
	}
	if err := h.b.Up("backend"); err == nil {
		t.Error("up of a removed agent: no error")
	}
	mustReply(t, h, "backend", "t-1")
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	if h.b.Has("backend") {
		t.Error("backend still known after its stop")
	}
	if _, ok := mustLive(h)["backend"]; ok {
		t.Error("backend still in live state")
	}
}

func mustReply(t *testing.T, h *harness, addr, task string) {
	t.Helper()
	h.mustCall(addr, wire.MethodReply, map[string]any{"task_id": task, "summary": "done"})
}

func mustLive(h *harness) map[string]any {
	live, _ := h.b.Live(context.Background())
	out := map[string]any{}
	for k, v := range live {
		out[k] = v
	}
	return out
}

// B1: an agent added by a reload gets its socket (its VM mounts it), and
// Close frees every socket path before it returns.
func TestReloadOpensSocket(t *testing.T) {
	h := newHarness(t, withShortDir(t))
	ctx := t.Context()
	if err := h.b.ListenAgents(ctx); err != nil {
		t.Fatal(err)
	}
	gitRepo(t, filepath.Join(h.root, "docs"))
	h.b.SetMesh(parseMesh(t, h.root, meshWith("  docs: { path: $ROOT/docs }\n", "")))
	c := dial(t, SocketPath(h.b.cfg.Dir, "docs"))
	var hello wire.HelloResult
	if err := c.call(wire.MethodHello, wire.HelloParams{Proto: wire.Proto, Role: wire.RoleMCP}, &hello); err != nil || hello.Agent != "docs" {
		t.Fatalf("hello = %+v, %v", hello, err)
	}
	h.b.Close()
	for _, name := range []string{"docs", "frontend"} {
		if _, err := os.Stat(SocketPath(h.b.cfg.Dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s's socket is left after Close: %v", name, err)
		}
	}
}

// A reload records the links it makes or takes back and each agent's
// changed settings, whatever edited mesh.yaml, so Activity shows them.
func TestReloadAuditsLinksAndSettings(t *testing.T) {
	h := newHarness(t)
	m := parseMesh(t, h.root, strings.Replace(testMesh, "  backend:  { path: $ROOT/backend,", "  backend:  { path: $ROOT/backend, model: opus, inbound: queue,", 1))
	m.Peers["infra"] = []string{"frontend"}
	m.Peers["backend"] = []string{"frontend"} // takes back backend → infra
	h.b.SetMesh(m)
	var got []string
	for _, k := range []string{"peer_added", "peer_removed", "settings_changed"} {
		for _, e := range h.gitAudit(k) {
			got = append(got, fmt.Sprintf("%s %s %v%v", k, e.Agent, e.Detail["peer"], e.Detail["changes"]))
		}
	}
	want := []string{
		"peer_added infra frontend<nil>",
		"peer_removed backend infra<nil>",
		"settings_changed backend <nil>[model (default) → opus inbound auto → queue]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("audit:\n%s", strings.Join(got, "\n"))
	}
	h.b.SetMesh(m) // the same mesh again: nothing new
	if n := len(h.gitAudit("peer_added")) + len(h.gitAudit("settings_changed")); n != 2 {
		t.Errorf("a reload with no change audited again (%d)", n)
	}
}

// A broken .agentyard.yaml, which its agent can write, is that agent's
// problem alone: a daemon still starts, and a project added with one is
// known, so that starting it says what's wrong.
func TestBrokenRepoSpec(t *testing.T) {
	h := newHarness(t)
	bad := func(p string) {
		gitRepo(t, filepath.Join(h.root, p))
		os.WriteFile(filepath.Join(h.root, p, ".agentyard.yaml"), []byte("agent: [\n"), 0o644)
	}
	bad("docs")
	m := parseMesh(t, h.root, meshWith("  docs: { path: $ROOT/docs }\n", ""))
	if ch := h.b.SetMesh(m); !slices.Equal(ch.Added, []string{"docs"}) || len(ch.Errors) != 1 {
		t.Errorf("change = %+v", ch)
	}
	if !h.b.Has("docs") || !h.b.Has("backend") || h.b.SpecErrors()["docs"] == "" {
		t.Errorf("docs %v, backend %v, errors %v", h.b.Has("docs"), h.b.Has("backend"), h.b.SpecErrors())
	}
	b, err := New(Config{Dir: t.TempDir(), Mesh: m, VM: h.vm, Rex: h.rex, Templates: h.tpl, Harness: h.hn})
	if err != nil {
		t.Fatal("a new broker:", err)
	}
	defer b.Close()
	if !b.Has("docs") || !b.Has("backend") || b.SpecErrors()["docs"] == "" {
		t.Errorf("a new broker: docs %v, backend %v, errors %v", b.Has("docs"), b.Has("backend"), b.SpecErrors())
	}
}
