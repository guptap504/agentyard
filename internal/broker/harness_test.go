package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

var t0 = time.Date(2026, 12, 17, 18, 35, 0, 0, time.UTC)

// testMesh is the skeleton's two agents plus an approval-gated infra and an
// orchestrator. $ROOT is the temp folder holding the project repos.
const testMesh = `
version: 1
defaults:
  guardrails: { max_hops: 3, max_tasks_per_trace: 5, max_turns_per_task: 25 }
projects:
  frontend: { path: $ROOT/frontend, reads: [backend], description: "Go CLI that lists users from the API." }
  backend:  { path: $ROOT/backend, description: "Go stdlib HTTP API; owns openapi.yaml." }
  infra:    { path: $ROOT/infra, approval_required: true, description: "Terraform." }
orchestrator:
  lead: { coordinates: [frontend, backend] }
peers:
  frontend: [backend]
  backend:  [frontend, infra]
`

// harness runs a broker on a fake clock against fake drivers, with a
// scripted stand-in for Claude in each agent (fakeClaude).
type harness struct {
	t     *testing.T
	clk   *FakeClock
	vm    *fake.VM
	rex   *fake.Rex
	vmrex *fake.Rex // rex: vm agents' own servers (withVMRex)
	own   *fake.Rex // agentyard's own server, once a test moves to it (elsewhere_test.go)
	tpl   *fake.Templates
	hn    *fake.Harness
	aud   *audit.Log
	b     *Broker
	brk   atomic.Pointer[Broker] // b, for what runs beside the test
	cfg   Config
	dir   string // agentyard home
	root  string // project repos
	mesh  *config.Mesh
	mu    sync.Mutex
	agent map[string]*fakeClaude // by address

	answers bool // a test that answers prompts, with the user's keys
}

// fakeClaude plays Claude Code in one agent block: SessionStart when
// launched, and a UserPromptSubmit for each paste (unless deaf). The test
// says when turns end.
type fakeClaude struct {
	addr     string
	block    string
	session  string
	launches int
	deaf     bool          // ignores pastes: no UserPromptSubmit
	prompts  []string      // every prompt submitted
	noStart  bool          // never sends SessionStart
	late     time.Duration // sends SessionStart this long after the launch (0: 300 ms)
	early    string        // sends SessionStart with this tty before the launch command returns (a warm VM)
	dialog   []string      // shows this dialog after SessionStart instead of the box
	// crashes launches die at once with crash on their window (no
	// SessionStart): smolvm's error, a missing binary. hang shows it and
	// keeps running, with no SessionStart.
	crashes int
	crash   []string
	hang    []string
	// atOnce: it has died, with code, before Rex answers with its block, as
	// a program that isn't there has.
	atOnce bool
	code   int
	// stale: a launch with --continue exits at once, status 0, showing
	// this (a conversation Claude can't resume).
	stale []string
}

type option func(*harness, *Config)

func withOptions(o Options) option { return func(_ *harness, c *Config) { c.Options = o } }

// withStore persists the broker's state in the audit database, through a
// queue as the daemon does.
func withStore() option {
	return func(h *harness, c *Config) {
		q := audit.NewQueue(h.aud)
		h.t.Cleanup(func() { q.Close() })
		c.Store = q
	}
}

// restartBroker closes the broker and starts a new one on the same drivers
// and store, as a daemon restart does. The agents keep running.
func (h *harness) restartBroker() {
	h.t.Helper()
	h.b.Close()
	b, err := New(h.cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.b = b
	h.brk.Store(b)
	if err := b.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(b.Close)
}

// withMesh replaces the mesh's peers-and-projects text (the defaults stay).
func withMesh(yaml string) option {
	return func(h *harness, _ *Config) { h.mesh = parseMesh(h.t, h.root, yaml) }
}

func withGuardrails(g config.Guardrails) option {
	return func(h *harness, _ *Config) { h.mesh.Guardrails = g }
}

func newHarness(t *testing.T, opts ...option) *harness {
	t.Helper()
	h := &harness{
		t: t, clk: NewFakeClock(t0), vm: fake.NewVM(), rex: fake.NewRex(), tpl: fake.NewTemplates(),
		hn: &fake.Harness{}, dir: t.TempDir(), root: t.TempDir(), agent: map[string]*fakeClaude{},
	}
	for _, p := range []string{"frontend", "backend", "infra"} {
		gitRepo(t, filepath.Join(h.root, p))
	}
	h.mesh = parseMesh(t, h.root, testMesh)
	var err error
	if h.aud, err = audit.Open(filepath.Join(h.dir, "audit.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.aud.Close() })
	cfg := Config{Dir: h.dir, TZ: "Asia/Kolkata", VM: h.vm, Rex: h.rex, Templates: h.tpl, Harness: h.hn, Audit: h.aud, Clock: h.clk}
	for _, o := range opts {
		o(h, &cfg)
	}
	cfg.Mesh = h.mesh
	// Every template exists unless a test removes it.
	specs, err := spec.ResolveAll(h.mesh)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range specs {
		h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	}
	h.cfg = cfg
	if h.b, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	h.brk.Store(h.b)
	h.rex.OnLaunch = h.onLaunch
	h.rex.OnWrite = h.onWrite
	if err := h.b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.b.Close)
	t.Cleanup(h.checkNoHazards)
	return h
}

// checkNoHazards is §3 guard 7, after every test: everything ever typed
// into a pane is one bracketed paste plus Enter, with no Ctrl-C (a second
// one exits Claude) and no other Esc (Esc-Esc opens Rewind).
func (h *harness) checkNoHazards() {
	if h.answers {
		return // keys of the user's own, at a prompt (AnswerPrompt)
	}
	for _, w := range h.allWrites() {
		inner, ok := strings.CutPrefix(w, pasteStart)
		inner, ok2 := strings.CutSuffix(inner, pasteEnd+"\r")
		if !ok || !ok2 || strings.ContainsAny(inner, "\x1b\x03\r") {
			h.t.Errorf("hazardous write: %q", w)
		}
	}
}

func parseMesh(t *testing.T, root, yaml string) *config.Mesh {
	t.Helper()
	m, err := config.ParseMesh("mesh.yaml", []byte(strings.ReplaceAll(yaml, "$ROOT", root)), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// gitRepo makes a repo with one commit in dir: a copy of one that git made
// once, for git takes far longer to start than most tests here run.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	baseRepo.Lock()
	defer baseRepo.Unlock()
	if baseRepo.files == nil {
		from := t.TempDir()
		if err := os.WriteFile(filepath.Join(from, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"init", "-q", "-b", "main", "--template="}, {"add", "."}, {"commit", "-qm", "base"}} {
			testkit.Git(t, from, args...)
		}
		files := fstest.MapFS{}
		if err := fs.WalkDir(os.DirFS(from), ".", func(at string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				files[at] = &fstest.MapFile{Mode: fs.ModeDir | 0o755}
				return err
			}
			b, err := os.ReadFile(filepath.Join(from, at))
			files[at] = &fstest.MapFile{Data: b, Mode: 0o644}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		baseRepo.files = files
	}
	if err := os.CopyFS(dir, baseRepo.files); err != nil {
		t.Fatal(err)
	}
}

// baseRepo is the repo that gitRepo copies, once it's made.
var baseRepo struct {
	sync.Mutex
	files fs.FS
}

// claude returns the fake Claude for an agent, making it on first use.
func (h *harness) claude(addr string) *fakeClaude {
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.agent[addr]
	if c == nil {
		c = &fakeClaude{addr: addr}
		h.agent[addr] = c
	}
	return c
}

// launched notes an agent's new window, for a harness whose program the test
// plays itself.
func (h *harness) launched(l fake.Launch) (string, *fakeClaude) {
	name := testkit.AgentOfVM(flagValue(l.Argv, "--name"))
	c := h.claude(name)
	h.mu.Lock()
	defer h.mu.Unlock()
	c.block, c.session = l.Block.ID, l.Block.SessionID
	c.launches++
	return name, c
}

// onLaunch plays Claude starting in a new agent block: SessionStart after
// 300 ms, then the first prompt if the command line carries one.
func (h *harness) onLaunch(l fake.Launch) {
	if !slices.Contains(l.Argv, "claude") {
		return // a VM shell or a host window (tabs.go), not the harness
	}
	name := testkit.AgentOfVM(flagValue(l.Argv, "--name"))
	if name == "" { // rex: vm: claude runs in the VM's own Rex server, no smolvm exec
		if name = flagValue(l.Argv, "-s"); l.Argv[1] == "new" {
			name = l.Argv[2]
		}
	}
	stateDir := filepath.Join(h.dir, "state", name)
	if m := workerVMRE.FindStringSubmatch(name); m != nil { // an ephemeral worker's VM: project-t-N
		name, stateDir = spec.WorkerAddress(m[1], m[2]), spec.WorkerStateDir(h.dir, m[1], m[2])
	}
	if sub := subOf(l.Argv); sub != "" { // a subagent, in its main agent's sandbox
		name = sub
		main, own, _ := strings.Cut(sub, "/")
		stateDir = filepath.Join(h.dir, "state", main, "subs", strings.Replace(own, "#", ".", 1))
	}
	c := h.claude(name)
	// Claude keeps a transcript in the state dir from its first start, so
	// a later recovery passes --continue.
	tdir := filepath.Join(stateDir, "claude", "projects", "-workspace")
	os.MkdirAll(tdir, 0o700)
	os.WriteFile(filepath.Join(tdir, "s.jsonl"), []byte("{}\n"), 0o600)
	h.mu.Lock()
	c.block, c.session = l.Block.ID, l.Block.SessionID
	c.launches++
	noStart, dialog, early, late := c.noStart, c.dialog, c.early, c.late
	crash, hang := []string(nil), c.hang
	if c.crashes > 0 {
		c.crashes--
		crash = c.crash
	}
	stale := c.stale != nil && slices.Contains(l.Argv, "--continue")
	if stale {
		crash = c.stale
	}
	atOnce, code := c.atOnce, c.code
	h.mu.Unlock()
	if crash != nil && atOnce {
		h.rexFor(l.Block.ID).SetDialog(l.Block.ID, crash...)
		h.rexFor(l.Block.ID).ExitWith(l.Block.ID, code)
		return
	}
	if crash != nil {
		blk := l.Block.ID
		h.clk.AfterFunc(100*time.Millisecond, func() {
			h.rexFor(blk).SetDialog(blk, crash...)
			if stale {
				h.rexFor(blk).ExitWith(blk, 0)
			} else {
				h.rexFor(blk).Exit(blk)
			}
		})
		return
	}
	if hang != nil {
		h.rexFor(l.Block.ID).SetDialog(l.Block.ID, hang...)
		return
	}
	if early != "" {
		raw, _ := json.Marshal(map[string]any{"source": "startup"})
		if _, err := h.brk.Load().Hook(name, wire.HookParams{Event: "SessionStart", Input: raw, TTY: early}, h.clk.Now()); err != nil {
			h.t.Fatal(err)
		}
		h.rexFor(l.Block.ID).Status(l.Block.ID, "idle", "")
		return
	}
	last := l.Argv[len(l.Argv)-1]
	source := "startup"
	if slices.Contains(l.Argv, "--continue") {
		source = "resume"
	}
	if noStart {
		return
	}
	if late == 0 {
		late = 300 * time.Millisecond
	}
	h.clk.AfterFunc(late, func() {
		h.hookAt(name, "SessionStart", map[string]any{"source": source, "session_id": "s-" + name})
		if dialog != nil {
			h.rexFor(c.block).SetDialog(c.block, dialog...)
			return
		}
		h.rexFor(c.block).Status(c.block, "idle", "")
		if strings.HasPrefix(last, "[a2a") {
			h.clk.AfterFunc(100*time.Millisecond, func() {
				h.rexFor(c.block).Status(c.block, "working", "")
				h.submit(name, last)
			})
		}
	})
}

// subOf is the subagent a launch is of ("": it's an agent's own).
func subOf(argv []string) string {
	for _, a := range argv {
		if s, ok := strings.CutPrefix(a, "AGENTYARD_AGENT="); ok && strings.Contains(s, "/") {
			return s
		}
	}
	return ""
}

// workerVMRE is a worker's VM name (spec.WorkerVM).
var workerVMRE = regexp.MustCompile(`^(.+)-(t-[0-9]+)$`)

// rexFor is the fake Rex server holding the block.
func (h *harness) rexFor(block string) *fake.Rex {
	if h.vmrex != nil && h.vmrex.Has(block) {
		return h.vmrex
	}
	if h.own != nil && h.own.Has(block) {
		return h.own
	}
	return h.rex
}

func flagValue(argv []string, flag string) string {
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag {
			return argv[i+1]
		}
	}
	return ""
}

// onWrite plays Claude taking a bracketed paste: its status goes working
// and UserPromptSubmit carries the text, 20–25 ms later.
func (h *harness) onWrite(block, data string) {
	c := h.byBlock(block)
	if c == nil || c.deaf {
		return
	}
	text, ok := strings.CutPrefix(data, pasteStart)
	if !ok {
		return
	}
	text, _ = strings.CutSuffix(text, pasteEnd+"\r")
	h.clk.AfterFunc(20*time.Millisecond, func() { h.rexFor(block).Status(block, "working", "") })
	h.clk.AfterFunc(25*time.Millisecond, func() { h.submit(c.addr, text) })
}

func (h *harness) byBlock(block string) *fakeClaude {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.agent {
		if c.block == block {
			return c
		}
	}
	return nil
}

// submit is a UserPromptSubmit for prompt (a pasted chip still carries the
// full text inside <pasted_content>, which is what the hook sees).
func (h *harness) submit(addr, prompt string) {
	c := h.claude(addr)
	h.mu.Lock()
	c.prompts = append(c.prompts, prompt)
	h.mu.Unlock()
	h.hookAt(addr, "UserPromptSubmit", map[string]any{"prompt": prompt})
}

func (h *harness) hookAt(addr, event string, input map[string]any) {
	h.t.Helper()
	raw, _ := json.Marshal(input)
	b := h.brk.Load()
	p := wire.HookParams{Event: event, Input: raw}
	_, err := b.Hook(addr, p, h.clk.Now())
	if errors.Is(err, errClosed) { // the guest keeps it for the next daemon
		p.Replayed = true
		b.mu.Lock()
		spool := filepath.Join(b.agents[addr].spec.StateDir(b.cfg.Dir), wire.SpoolName)
		b.mu.Unlock()
		line, _ := json.Marshal(p)
		if err = os.MkdirAll(filepath.Dir(spool), 0o755); err == nil {
			err = os.WriteFile(spool, append(line, '\n'), 0o600)
		}
	}
	if err != nil {
		h.t.Fatal(err)
	}
}

// --- what a test does to an agent ---

// up starts the agent with no message and lets it reach a stable idle.
func (h *harness) up(addr string) *fakeClaude {
	h.t.Helper()
	if err := h.b.Up(addr); err != nil {
		h.t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if st := h.state(addr); st != state.Idle {
		h.t.Fatalf("%s after up: %s", addr, st)
	}
	return h.claude(addr)
}

// human types a prompt and submits it, as a person in the pane would.
func (h *harness) human(addr, prompt string) {
	c := h.claude(addr)
	h.rexFor(c.block).Status(c.block, "working", "")
	h.submit(addr, prompt)
}

// keys is you typing keys in addr's window, as the app reports it: ended
// when they finish with Enter or Ctrl-C.
func (h *harness) keys(addr, keys string) {
	h.b.Keys(addr, strings.HasSuffix(keys, "\r") || strings.HasSuffix(keys, "\x03"))
}

// work is a tool call in the current turn: PreToolUse, with Claude's
// status message.
func (h *harness) work(addr, msg string) {
	c := h.claude(addr)
	h.hookAt(addr, "PreToolUse", map[string]any{"tool_name": "Bash"})
	h.rexFor(c.block).Status(c.block, "working", msg)
}

// stop ends the turn: Stop, then Claude's done status 10 ms later (the
// order seen at every turn boundary).
func (h *harness) stop(addr string, backgroundTasks int) {
	c := h.claude(addr)
	bg := make([]map[string]any, backgroundTasks)
	for i := range bg {
		bg[i] = map[string]any{"type": "mcp", "status": "running"}
	}
	h.hookAt(addr, "Stop", map[string]any{"background_tasks": bg})
	h.clk.AfterFunc(10*time.Millisecond, func() { h.rexFor(c.block).Status(c.block, "done", "") })
}

// replied is addr's reply to the task id.
func (h *harness) replied(addr, id string) {
	h.t.Helper()
	h.mustCall(addr, wire.MethodReply, map[string]any{"task_id": id, "summary": "done"})
}

func (h *harness) advance(d time.Duration) { h.clk.Advance(d) }

func (h *harness) state(addr string) state.State {
	live, _ := h.b.Live(context.Background())
	return live[addr].State
}

// pastes returns what was typed into the agent, envelope text only.
func (h *harness) pastes(addr string) []string {
	c := h.claude(addr)
	var out []string
	for _, w := range h.rexFor(c.block).Writes(c.block) {
		text, _ := strings.CutPrefix(w, pasteStart)
		text, _ = strings.CutSuffix(text, pasteEnd+"\r")
		out = append(out, text)
	}
	return out
}

// allWrites is every write into every agent block, raw.
func (h *harness) allWrites() []string {
	var out []string
	for _, l := range h.rex.Launches() {
		out = append(out, h.rex.Writes(l.Block.ID)...)
	}
	if h.own != nil {
		for _, l := range h.own.Launches() {
			out = append(out, h.own.Writes(l.Block.ID)...)
		}
	}
	return out
}

func (h *harness) call(addr, method string, params any) (json.RawMessage, error) {
	h.t.Helper()
	raw, _ := json.Marshal(params)
	res, err := h.b.Call(context.Background(), addr, method, raw, nil)
	if err != nil {
		return nil, err
	}
	out, _ := json.Marshal(res)
	return out, nil
}

func (h *harness) mustCall(addr, method string, params any) map[string]any {
	h.t.Helper()
	raw, err := h.call(addr, method, params)
	if err != nil {
		h.t.Fatalf("%s %s: %v", addr, method, err)
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

// pending is a tool call running in its own goroutine.
type pending struct {
	cancel   context.CancelFunc
	done     chan struct{}
	res      json.RawMessage
	err      error
	mu       sync.Mutex
	progress []wire.ProgressParams
}

func (h *harness) callAsync(addr, method string, params any) *pending {
	raw, _ := json.Marshal(params)
	ctx, cancel := context.WithCancel(context.Background())
	p := &pending{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		res, err := h.brk.Load().Call(ctx, addr, method, raw, func(pp wire.ProgressParams) {
			p.mu.Lock()
			p.progress = append(p.progress, pp)
			p.mu.Unlock()
		})
		p.err = err
		if err == nil {
			p.res, _ = json.Marshal(res)
		}
	}()
	return p
}

// result waits (in real time) for the call to return.
func (p *pending) result(t *testing.T) map[string]any {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the call didn't return")
	}
	if p.err != nil {
		t.Fatalf("call failed: %v", p.err)
	}
	var m map[string]any
	_ = json.Unmarshal(p.res, &m)
	return m
}

func (p *pending) returned() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *pending) messages() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, pp := range p.progress {
		out = append(out, pp.Message)
	}
	return out
}

// waitFor polls (in real time) until the call has made n progress reports
// or returned: the waiting goroutine starts asynchronously.
func (p *pending) waitStarted(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		n := len(p.progress)
		p.mu.Unlock()
		if n > 0 || p.returned() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the call never started waiting")
}

// auditKinds lists the audit entries' kinds for a task, in order.
func (h *harness) auditKinds(task string) []string {
	es, err := h.aud.Query(context.Background(), audit.Filter{Task: task})
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Kind)
	}
	return out
}

func (h *harness) gitRef(project, ref string) string {
	out, err := exec.Command("git", "-C", filepath.Join(h.root, project), "rev-parse", "-q", "--verify", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
