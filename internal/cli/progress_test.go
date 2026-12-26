package cli

import (
	"context"
	"encoding/json"
	"github.com/guptap504/agentyard/internal/update"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// eventDaemon is a lifeDaemon that streams scripted progress. Up, Open and
// Restart emit their events before they answer, so a CLI that subscribed
// after asking would miss them.
type eventDaemon struct {
	*lifeDaemon
	hub  *progress.Hub
	fail map[string]bool // these agents' starts fail
}

func (d *eventDaemon) SubscribeEvents(agents []string) (<-chan progress.Event, func()) {
	return d.hub.Subscribe(agents)
}

var evAt = time.Date(2026, 12, 17, 18, 35, 0, 0, time.UTC)

func (d *eventDaemon) script(agent string, op progress.Op) {
	ev := func(step string, st progress.Status, msg string, ms int, detail map[string]any) {
		d.hub.Emit(progress.Event{Time: evAt, Agent: agent, Op: op, Step: step, Status: st, Msg: msg, Elapsed: time.Duration(ms) * time.Millisecond, Detail: detail})
	}
	ev(progress.StepSpec, progress.OK, "claude, model haiku, permissions skip, template 3f2a9c1b04de", 0, nil)
	if d.fail[agent] {
		ev(progress.StepVM, progress.Fail, "start failed (retrying in 30s): no space left", 200, map[string]any{progress.DetailHint: "agentyard log --agent " + agent})
		return
	}
	ev(progress.StepTemplate, progress.Start, "building template 3f2a9c1b04de: it isn't cached (about a minute, once per toolchain)", 0, nil)
	ev(progress.StepTemplateStep, progress.Start, "1/1 pack create", 0, nil)
	ev(progress.StepTemplateOutput, progress.Info, "packing 412 MB", 0, nil)
	ev(progress.StepTemplateStep, progress.OK, "1/1 pack create", 40000, nil)
	ev(progress.StepTemplate, progress.OK, "built template 3f2a9c1b04de", 51300, nil)
	ev(progress.StepVM, progress.OK, "created "+agent+"-agent (new) from template 3f2a9c1b04de", 600, nil)
	ev(progress.StepHarness, progress.Start, "launched claude (model haiku); waiting for its SessionStart hook", 0, nil)
	ev(progress.StepReady, progress.OK, "idle and ready", 54400, map[string]any{"state": "idle"})
}

func (d *eventDaemon) Up(ctx context.Context, agents []string) (map[string]string, error) {
	out, err := d.lifeDaemon.Up(ctx, agents)
	for a := range out {
		d.script(a, progress.OpUp)
	}
	return out, err
}

func (d *eventDaemon) Open(ctx context.Context, a string) (control.OpenResult, error) {
	res, err := d.lifeDaemon.Open(ctx, a)
	d.script(a, progress.OpOpen)
	res.Started = true
	return res, err
}

func (d *eventDaemon) Restart(ctx context.Context, a string) error {
	d.hub.Emit(progress.Event{Time: evAt, Agent: a, Op: progress.OpRestart, Step: progress.StepStop, Status: progress.OK, Msg: "stopped"})
	d.script(a, progress.OpRestart)
	return d.lifeDaemon.Restart(ctx, a)
}

func serveEvents(t *testing.T, f *fixture) *eventDaemon {
	t.Helper()
	dir, err := os.MkdirTemp("", "smev")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	d := &eventDaemon{lifeDaemon: &lifeDaemon{fakeDaemon: fakeDaemon{
		"backend":  {State: state.Stopped, Inbox: &registry.Inbox{}},
		"frontend": {State: state.Stopped, Inbox: &registry.Inbox{}},
	}, quit: func() {}}, hub: &progress.Hub{}, fail: map[string]bool{}}
	ln, err := net.Listen("unix", control.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go control.Serve(ctx, ln, d)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	return d
}

func TestUpShowsProgress(t *testing.T) {
	f := newFixture(t)
	serveEvents(t, f)
	if code := f.run("up", "backend"); code != 0 {
		t.Fatalf("up: %d %s", code, f.err)
	}
	want := "backend  ✓ spec      claude, model haiku, permissions skip, template 3f2a9c1b04de\n" +
		"backend  → template  building template 3f2a9c1b04de: it isn't cached (about a minute, once per toolchain)\n" +
		"backend      → 1/1 pack create\n" +
		"backend      ✓ 1/1 pack create  40.0s\n" +
		"backend  ✓ template  built template 3f2a9c1b04de  51.3s\n" +
		"backend  ✓ vm        created backend-agent (new) from template 3f2a9c1b04de  0.6s\n" +
		"backend  → harness   launched claude (model haiku); waiting for its SessionStart hook\n" +
		"backend  ✓ ready     idle and ready  54.4s\n"
	if f.out.String() != want {
		t.Errorf("up:\n%s\nwant\n%s", f.out, want)
	}

	// -v adds the build output; -q only the final line; --color always.
	f.run("up", "-v", "backend")
	if !strings.Contains(f.out.String(), "backend      · packing 412 MB\n") {
		t.Errorf("up -v:\n%s", f.out)
	}
	f.run("up", "-q", "backend")
	if f.out.String() != "backend  ✓ ready     idle and ready  54.4s\n" {
		t.Errorf("up -q: %q", f.out)
	}
	f.run("up", "--color", "always", "backend")
	if !strings.Contains(f.out.String(), "\x1b[32m✓\x1b[0m ready") {
		t.Errorf("up --color always: %q", f.out)
	}
	f.env.IsTTY = true
	f.env.Getenv = func(k string) string { return map[string]string{"NO_COLOR": "1"}[k] }
	f.run("up", "backend")
	if strings.Contains(f.out.String(), "\x1b[") {
		t.Errorf("colour with NO_COLOR: %q", f.out)
	}
	if code := f.run("up", "--color", "rainbow", "backend"); code != 2 {
		t.Errorf("bad --color: %d", code)
	}
}

func TestUpJSON(t *testing.T) {
	f := newFixture(t)
	serveEvents(t, f)
	if code := f.run("up", "--json", "backend"); code != 0 {
		t.Fatalf("up --json: %d %s", code, f.err)
	}
	lines := strings.Split(strings.TrimSpace(f.out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("up --json: %d lines:\n%s", len(lines), f.out)
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil || m["agent"] != "backend" || m["op"] != "up" || m["time"] != "2026-12-17T18:35:00Z" {
			t.Errorf("line %s: %v", l, err)
		}
	}
	if !strings.Contains(lines[7], `"step":"ready","status":"ok","msg":"idle and ready","detail":{"state":"idle"},"elapsed_ms":54400`) {
		t.Errorf("last line: %s", lines[7])
	}
}

// A failed start ends up with exit 1 and the next command to run.
func TestUpFailure(t *testing.T) {
	f := newFixture(t)
	d := serveEvents(t, f)
	d.fail["frontend"] = true
	code := f.run("up", "frontend")
	if code != 1 {
		t.Fatalf("up of a failing agent: %d", code)
	}
	if want := "frontend  ✗ vm        start failed (retrying in 30s): no space left  0.2s\n" +
		"            hint: agentyard log --agent frontend\n"; !strings.HasSuffix(f.out.String(), want) {
		t.Errorf("up:\n%s", f.out)
	}
	if !strings.Contains(f.err.String(), "frontend didn't come up cleanly: see agentyard status and agentyard log --agent frontend") {
		t.Errorf("stderr: %s", f.err)
	}
}

func TestOpenAndRestartShowProgress(t *testing.T) {
	f := newFixture(t)
	f.env.RexServer = "unix:///tmp/rx.sock"
	serveEvents(t, f)
	if code := f.run("open", "frontend"); code != 0 {
		t.Fatalf("open: %d %s", code, f.err)
	}
	out := f.out.String()
	if !strings.Contains(out, "frontend  ✓ ready     idle and ready  54.4s\n") ||
		!strings.HasSuffix(out, "frontend: open in Rex (session frontend): agentyard attach frontend shows it here, or the app\n") {
		t.Errorf("open:\n%s", out)
	}
	f.run("open", "--json", "frontend")
	lines := strings.Split(strings.TrimSpace(f.out.String()), "\n")
	if last := lines[len(lines)-1]; !strings.Contains(last, `"op":"open","step":"open","status":"ok"`) || !strings.Contains(last, `"session_id":"session:1"`) {
		t.Errorf("open --json last line: %s", last)
	}
	if code := f.run("restart", "backend"); code != 0 {
		t.Fatalf("restart: %d %s", code, f.err)
	}
	if out := f.out.String(); !strings.HasPrefix(out, "backend  ✓ stop      stopped\n") || !strings.HasSuffix(out, "backend  ✓ ready     idle and ready  54.4s\n") {
		t.Errorf("restart:\n%s", out)
	}
}

func TestEventsCommand(t *testing.T) {
	f := newFixture(t)
	d := serveEvents(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out syncBuf
	env := f.env
	env.Stdout = &out
	go func() { done <- Run(ctx, []string{"events", "--json", "backend"}, env) }()
	for d.hub.Subscribers() == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	d.script("frontend", progress.OpTask)
	d.script("backend", progress.OpTask)
	for strings.Count(out.String(), "\n") < 8 {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("events: %d %s", code, f.err)
	}
	if s := out.String(); strings.Contains(s, "frontend") || !strings.Contains(s, `"op":"spawn-for-task"`) {
		t.Errorf("events --json backend:\n%s", s)
	}

	// No daemon: say so.
	f.env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	if code := f.run("events"); code != 1 || !strings.Contains(f.err.String(), "daemon isn't running") {
		t.Errorf("events with no daemon: %d %q", code, f.err)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// brokerDaemon is a control.Lifecycle over a real broker and its progress
// hub, on fake drivers and the real clock: `agentyard up` end to end, with
// nothing scripted but Claude's SessionStart.
type brokerDaemon struct {
	*broker.Broker
	hub *progress.Hub
}

func (d *brokerDaemon) SubscribeEvents(a []string) (<-chan progress.Event, func()) {
	return d.hub.Subscribe(a)
}
func (d *brokerDaemon) Info() control.DaemonInfo { return control.DaemonInfo{Build: update.BuildID()} }
func (d *brokerDaemon) RepoSpec(_ context.Context, a string) (spec.RepoReview, error) {
	return d.Broker.RepoReview(a)
}

func (d *brokerDaemon) RepoAnswer(_ context.Context, p control.RepoAnswerParams) (spec.RepoReview, error) {
	return d.Broker.AnswerRepo(p.Agent, p.Allow, p.Shown)
}

func (d *brokerDaemon) Up(ctx context.Context, agents []string) (map[string]string, error) {
	live, _ := d.Live(ctx)
	out := map[string]string{}
	for _, a := range agents {
		if st := live[a].State; st != state.Stopped {
			out[a] = "already " + string(st)
			continue
		}
		if err := d.Broker.Up(a); err != nil {
			return out, err
		}
		out[a] = "starting"
	}
	return out, nil
}
func (d *brokerDaemon) Down(context.Context) (map[string]string, error) { return nil, d.Broker.Down() }
func (d *brokerDaemon) Stop(_ context.Context, a string) error          { return d.Broker.Stop(a) }
func (d *brokerDaemon) Restart(_ context.Context, a string) error       { return d.Broker.Restart(a) }
func (d *brokerDaemon) Open(context.Context, string) (control.OpenResult, error) {
	return control.OpenResult{}, nil
}
func (d *brokerDaemon) Shutdown() {}

// slowVM takes a moment to start, as a real one does.
type slowVM struct{ *fake.VM }

func (v slowVM) Start(ctx context.Context, name string) error {
	time.Sleep(150 * time.Millisecond)
	return v.VM.Start(ctx, name)
}

// TestUpEndToEnd: `agentyard up backend` against a real broker with fake
// drivers: a cold start (template build, VM created) printed step by step.
// go test -v -run TestUpEndToEnd shows the output.
func TestUpEndToEnd(t *testing.T) {
	f := newFixture(t)
	smHome := filepath.Join(f.home, ".agentyard")
	m, err := config.LoadMesh(filepath.Join(smHome, "mesh.yaml"), f.home)
	if err != nil {
		t.Fatal(err)
	}
	vm, rx, tpl := fake.NewVM(), fake.NewRex(), fake.NewTemplates()
	tpl.Steps = []string{"machine create", "machine start (runs init)", "pack create", "machine delete"}
	tpl.OnBuild = func(spec.TemplatePlan) { time.Sleep(400 * time.Millisecond) }
	hub := &progress.Hub{}
	b, err := broker.New(broker.Config{Dir: smHome, Mesh: m, TZ: "UTC", VM: slowVM{vm}, Rex: rx, Templates: tpl, Harness: &fake.Harness{}, Progress: hub})
	if err != nil {
		t.Fatal(err)
	}
	rx.OnLaunch = func(l fake.Launch) {
		name := ""
		for i := 0; i+1 < len(l.Argv); i++ {
			if l.Argv[i] == "--name" {
				name = agentOfVM(l.Argv[i+1])
			}
		}
		go func() { // Claude starts: SessionStart, then its idle status
			time.Sleep(300 * time.Millisecond)
			b.Hook(name, wire.HookParams{Event: "SessionStart", Input: json.RawMessage(`{"source":"startup"}`)}, time.Now())
			rx.Status(l.Block.ID, "idle", "")
		}()
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	dir, err := os.MkdirTemp("", "smee")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", control.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	go control.Serve(ctx, ln, &brokerDaemon{Broker: b, hub: hub})
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }

	f.env.IsTTY = true
	if code := f.run("up", "backend"); code != 0 {
		t.Fatalf("up: %d\n%s%s", code, f.out, f.err)
	}
	t.Logf("agentyard up backend (on a terminal):\n%s", strings.ReplaceAll(f.out.String(), f.home, "~"))
	plain := stripANSI(f.out.String())
	for _, want := range []string{
		"backend  ✓ spec      claude, model opus, permissions skip, template ",
		"backend  → template  building template ",
		"backend      ✓ 4/4 machine delete",
		"backend  ✓ vm        created backend-agent (new) from template ",
		"backend  · vm        mounts: /workspace ← ~/code/backend, ",
		"backend  ✓ render    rendered claude's config into ~/.agentyard/state/backend",
		"backend  ✓ rex       new Rex session backend with window agent (block ",
		"backend  → harness   launched claude (model opus); waiting for its SessionStart hook",
		"backend  ✓ harness   SessionStart: the harness is up; checking its input box",
		"backend  ✓ ready     idle and ready  ",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("up lacks %q:\n%s", want, plain)
		}
	}
	f.env.IsTTY = false
	if code := f.run("up", "--json", "frontend"); code != 0 {
		t.Fatalf("up --json: %d\n%s%s", code, f.out, f.err)
	}
	t.Logf("agentyard up --json frontend:\n%s", strings.ReplaceAll(f.out.String(), f.home, "~"))
	if !strings.Contains(f.out.String(), `"step":"ready","status":"ok"`) {
		t.Errorf("up --json:\n%s", f.out)
	}
	if code := f.run("up", "backend"); code != 0 || f.out.String() != "backend  – ready     already idle\n" {
		t.Errorf("up of a running agent: %d %q", code, f.out)
	}
}

func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b {
			for i < len(s) && s[i] != 'm' {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// build reports through the same renderer; a cached template needs no
// smolvm at all.
func TestBuildCached(t *testing.T) {
	f := newFixture(t)
	s, err := spec.ResolveHeld(mustMesh(t, f), "backend", nil) // no daemon says its repo spec is approved
	if err != nil {
		t.Fatal(err)
	}
	f.seedCached(t, s)
	if code := f.run("build", "backend"); code != 0 || !strings.Contains(f.out.String(), "built without what its .agentyard.yaml asks for") || !strings.HasSuffix(f.out.String(), "\nbackend  ✓ template  template "+s.TemplateHash()+" and its layer (Claude Code 2.1.351) are cached: nothing to build\n") {
		t.Errorf("build: %d %q %q", code, f.out, f.err)
	}
	if code := f.run("build", "--json", "backend"); code != 0 || !strings.Contains(f.out.String(), `"op":"build","step":"template","status":"ok"`) {
		t.Errorf("build --json: %d %q", code, f.out)
	}
	if code := f.run("build", "nope"); code != 1 || !strings.Contains(f.err.String(), `no agent "nope" (agents: backend, frontend`) {
		t.Errorf("build nope: %d %q", code, f.err)
	}
	if code := f.run("build", "a", "b"); code != 2 {
		t.Errorf("build a b: %d", code)
	}
}
