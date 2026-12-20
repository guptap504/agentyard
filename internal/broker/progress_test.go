package broker

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"github.com/guptap504/agentyard/internal/testpath"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
)

// eventLog collects a broker's progress events.
type eventLog struct {
	mu sync.Mutex
	ev []progress.Event
}

func (l *eventLog) Emit(e progress.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ev = append(l.ev, e)
}

// take returns agent's spawn events (a start's steps, not task, state or
// stop news), and forgets every event of agent's.
func (l *eventLog) take(agent string) []progress.Event {
	var out []progress.Event
	for _, e := range l.takeAll(agent) {
		if e.Spawn() {
			out = append(out, e)
		}
	}
	return out
}

// takeAll returns all of agent's events, and forgets them.
func (l *eventLog) takeAll(agent string) []progress.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out, rest []progress.Event
	for _, e := range l.ev {
		if e.Agent == agent {
			out = append(out, e)
		} else {
			rest = append(rest, e)
		}
	}
	l.ev = rest
	return out
}

func withEvents(l *eventLog) option {
	return func(_ *harness, c *Config) { c.Progress = l }
}

// credsHarness is the fake renderer, reporting a credentials step the way
// the Claude adapter's projector does.
type credsHarness struct{ driver.Harness }

func (c credsHarness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	rep := progress.From(ctx)
	rep.Begin(progress.StepCreds)
	rep.OK(progress.StepCreds, "reusing the host Claude login (expires 02:35)", map[string]any{"kind": "host_login"})
	rep.Begin(progress.StepRender)
	return c.Harness.Render(ctx, s, p, created)
}

func withCredsHarness() option {
	return func(h *harness, c *Config) { c.Harness = credsHarness{h.hn} }
}

// steps is "step status" per event, the sequence a test checks.
func steps(evs []progress.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Step + " " + string(e.Status)
	}
	return out
}

func checkSteps(t *testing.T, evs []progress.Event, want []string) {
	t.Helper()
	if got := steps(evs); !slices.Equal(got, want) {
		t.Errorf("steps:\n  got  %q\n  want %q\nevents:\n%s", got, want, dump(evs))
	}
}

func dump(evs []progress.Event) string {
	var b strings.Builder
	for _, e := range evs {
		b.WriteString("  " + e.Step + " " + string(e.Status) + ": " + e.Msg + "\n")
	}
	return b.String()
}

func find(t *testing.T, evs []progress.Event, step string, st progress.Status) progress.Event {
	t.Helper()
	for _, e := range evs {
		if e.Step == step && e.Status == st {
			return e
		}
	}
	t.Fatalf("no %s %s event in:\n%s", step, st, dump(evs))
	return progress.Event{}
}

// A cold start: the template is built (each build step reported), the
// instance created, and the agent comes up; every step says what it did.
func TestProgressColdSpawn(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withCredsHarness())
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	h.tpl.Steps = []string{"machine create", "machine start (runs init)", "pack create"}
	log.take("backend") // the reconcile notes at start

	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	evs := log.take("backend")
	checkSteps(t, evs, []string{
		"spec ok",
		"template start",
		"template.step start", "template.output info", "template.step ok",
		"template.step start", "template.output info", "template.step ok",
		"template.step start", "template.output info", "template.step ok",
		"template ok",
		"vm ok", "vm info", "vm info",
		"creds ok",
		"render ok",
		"rex ok",
		"harness start", "harness ok",
		"ready ok",
	})
	for _, e := range evs {
		if e.Agent != "backend" || e.Op != progress.OpUp || e.Time.IsZero() {
			t.Errorf("event %s %s: agent %q op %q time %v", e.Step, e.Status, e.Agent, e.Op, e.Time)
		}
	}
	if e := find(t, evs, progress.StepSpec, progress.OK); !strings.Contains(e.Msg, "claude") || e.Detail["template"] != s.TemplateHash() {
		t.Errorf("spec: %q %v", e.Msg, e.Detail)
	}
	if e := find(t, evs, progress.StepTemplate, progress.Start); !strings.Contains(e.Msg, "about a minute") || e.Detail["cached"] != false {
		t.Errorf("template start: %q %v", e.Msg, e.Detail)
	}
	if e := find(t, evs, progress.StepTemplateStep, progress.Start); e.Msg != "1/3 machine create" || e.Detail["i"] != 1 || e.Detail["of"] != 3 {
		t.Errorf("first build step: %q %v", e.Msg, e.Detail)
	}
	if e := find(t, evs, progress.StepVM, progress.OK); e.Msg != "created backend-agent (new) from template "+s.TemplateHash() || e.Detail["action"] != "created" || e.Detail["reason"] != "new" {
		t.Errorf("vm: %q %v", e.Msg, e.Detail)
	}
	var infos []string
	for _, e := range evs {
		if e.Step == progress.StepVM && e.Status == progress.Info {
			infos = append(infos, e.Msg)
		}
	}
	if len(infos) != 2 || !strings.HasPrefix(infos[0], "mounts: /workspace ← ") || !strings.HasSuffix(infos[0], ", and 3 more (/state, /opt/agentyard, /opt/layers)") ||
		!strings.HasPrefix(infos[1], "egress: api.anthropic.com") {
		t.Errorf("vm infos = %q", infos)
	}
	for _, e := range evs {
		if e.Step == progress.StepVM && e.Status == progress.Info && strings.HasPrefix(e.Msg, "mounts:") {
			if full := e.Str(progress.DetailFull); !strings.Contains(full, "/opt/agentyard ← ") || !strings.Contains(full, " (ro)") {
				t.Errorf("mounts in full = %q", full)
			}
		}
	}
	if e := find(t, evs, progress.StepRex, progress.OK); !strings.HasPrefix(e.Msg, "new Rex session backend with window agent (block ") || e.Detail["new_session"] != true {
		t.Errorf("rex: %q %v", e.Msg, e.Detail)
	}
	if e := find(t, evs, progress.StepHarness, progress.Start); !strings.Contains(e.Msg, "waiting for its SessionStart") {
		t.Errorf("harness: %q", e.Msg)
	}
	ready := find(t, evs, progress.StepReady, progress.OK)
	if ready.Msg != "idle and ready" || ready.Detail[progress.DetailState] != "idle" || ready.Elapsed < 300*time.Millisecond || !ready.Final() {
		t.Errorf("ready: %q %v %v", ready.Msg, ready.Detail, ready.Elapsed)
	}
}

// A warm start: the template is cached and the stopped instance's labels
// match, so it's only started.
func TestProgressWarmStart(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	log.take("backend")

	h.up("backend")
	evs := log.take("backend")
	checkSteps(t, evs, []string{"spec ok", "template ok", "vm ok", "vm info", "vm info", "render ok", "rex ok", "harness start", "harness ok", "ready ok"})
	if e := find(t, evs, progress.StepTemplate, progress.OK); !strings.HasSuffix(e.Msg, " is cached, with Claude Code 2.1.351") || e.Detail["cached"] != true {
		t.Errorf("template: %q %v", e.Msg, e.Detail)
	}
	if e := find(t, evs, progress.StepVM, progress.OK); e.Msg != "started backend-agent (it was stopped; same template and create args as the plan)" || e.Detail["action"] != "started" {
		t.Errorf("vm: %q %v", e.Msg, e.Detail)
	}
	// The stop left backend's session with no windows, so it went (B4).
	if e := find(t, evs, progress.StepRex, progress.OK); !strings.HasPrefix(e.Msg, "new Rex session backend with window agent") {
		t.Errorf("rex: %q", e.Msg)
	}

	// The instance's template changed: it's recreated, and says why.
	h.b.Stop("backend")
	h.advance(time.Second)
	h.vm.Put(driver.Machine{Name: "backend-agent", Labels: map[string]string{spec.LabelAgent: "backend", spec.LabelTemplate: "0ld"}})
	log.take("backend")
	h.up("backend")
	evs = log.take("backend")
	if e := find(t, evs, progress.StepVM, progress.OK); !strings.HasPrefix(e.Msg, "recreated backend-agent: its template changed (image, setup commands, MCP packages or harness version): 0ld → ") || e.Detail["reason"] != "template" {
		t.Errorf("vm: %q %v", e.Msg, e.Detail)
	}
}

// A failed start: the failing step says what went wrong, that it will be
// retried, and what to run next. It's final.
func TestProgressFailure(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	log.take("backend")
	h.vm.Fail["create"] = errors.New("smolvm machine create: the machine database is busy (STORAGE_ERROR)")
	h.b.Up("backend")
	h.advance(2 * time.Second)
	evs := log.take("backend")
	checkSteps(t, evs, []string{"spec ok", "template ok", "vm fail"})
	e := evs[len(evs)-1]
	if !e.Final() || !strings.Contains(e.Msg, "start failed (retrying in 30s)") || e.Str(progress.DetailError) != "smolvm machine create: the machine database is busy (STORAGE_ERROR)" ||
		!strings.Contains(e.Str(progress.DetailHint), "agentyard log --agent backend") {
		t.Errorf("fail: %q %v", e.Msg, e.Detail)
	}

	// A failed build points at agentyard build -v.
	s, _ := spec.Resolve(h.mesh, "frontend")
	h.tpl.Forget(s.TemplateHash())
	h.tpl.Steps = []string{"machine create", "pack create"}
	h.tpl.Fail = errors.New("exit 1")
	log.take("frontend")
	h.b.Up("frontend")
	h.advance(2 * time.Second)
	evs = log.take("frontend")
	checkSteps(t, evs, []string{"spec ok", "template start", "template.step start", "template.output info", "template.step ok", "template.step start", "template.step fail"})
	if e := evs[len(evs)-1]; !strings.Contains(e.Str(progress.DetailHint), "agentyard build frontend -v") {
		t.Errorf("build fail hint: %v", e.Detail)
	}

	// A start that ends at a dialog is a final fail at ready, with a hint.
	h2 := newHarness(t, withEvents(&log))
	log.take("backend")
	h2.claude("backend").dialog = []string{"Do you trust the files in this folder?", "❯ 1. Yes, proceed", "  2. No, exit"}
	h2.b.Up("backend")
	h2.advance(7 * time.Second)
	evs = log.take("backend")
	e = evs[len(evs)-1]
	if e.Step != progress.StepReady || e.Status != progress.Fail || !strings.HasPrefix(e.Msg, "blocked (start_dialog)") || e.Str(progress.DetailHint) != "agentyard open backend and answer it" {
		t.Errorf("blocked start: %s %s %q %v", e.Step, e.Status, e.Msg, e.Detail)
	}
}

// Recovery says what it decided, and the respawn reports as op recover;
// a restart reports its stop, then the start, as op restart.
func TestProgressRecoveryAndRestart(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	be := working(h)
	log.take("backend")
	h.rex.Exit(be.block)
	h.advance(3 * time.Second)
	evs := log.take("backend")
	if len(evs) == 0 || evs[0].Step != progress.StepRecover || !strings.Contains(evs[0].Msg, "re-deliver a2a t-1") {
		t.Fatalf("recovery:\n%s", dump(evs))
	}
	for _, e := range evs {
		if e.Op != progress.OpRecover {
			t.Errorf("%s %s: op %s", e.Step, e.Status, e.Op)
		}
	}
	if e := find(t, evs, progress.StepReady, progress.OK); e.Msg != "up; task t-1 is its first prompt" {
		t.Errorf("ready after recovery: %q", e.Msg)
	}

	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	evs = log.take("backend")
	if len(evs) < 3 || steps(evs)[0] != "stop start" || steps(evs)[1] != "stop ok" {
		t.Fatalf("restart:\n%s", dump(evs))
	}
	for _, e := range evs {
		if e.Op != progress.OpRestart {
			t.Errorf("%s %s: op %s", e.Step, e.Status, e.Op)
		}
	}
	if e := evs[len(evs)-1]; !e.Final() || e.Status != progress.OK {
		t.Errorf("restart's last event: %s %s %q", e.Step, e.Status, e.Msg)
	}
}

// A message for a stopped agent reports as spawn-for-task.
func TestProgressSpawnForTask(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	log.take("backend")
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(3 * time.Second)
	evs := log.take("backend")
	if len(evs) == 0 || evs[0].Op != progress.OpTask {
		t.Fatalf("events:\n%s", dump(evs))
	}
	if e := find(t, evs, progress.StepHarness, progress.Start); !strings.Contains(e.Msg, "task t-1 as its first prompt") {
		t.Errorf("harness: %q", e.Msg)
	}
	if e := find(t, evs, progress.StepReady, progress.OK); e.Msg != "up; task t-1 is its first prompt" {
		t.Errorf("ready: %q", e.Msg)
	}
}

var update = flag.Bool("update", false, "rewrite the golden files")

// The cold start's events as `agentyard up` prints them: on a terminal, in
// a pipe, and as JSON Lines (testdata/progress-cold.*.golden; go test
// -update rewrites them). Temp paths read $ROOT (projects) and $HOME (the
// agentyard home).
func TestProgressColdSpawnRendered(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withCredsHarness())
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Forget(s.TemplateHash())
	h.tpl.Steps = []string{"machine create", "machine start (runs init)", "pack create"}
	log.take("backend")
	h.b.Up("backend")
	h.advance(3 * time.Second)
	evs := log.take("backend")
	for _, tc := range []struct {
		name string
		o    progress.RenderOptions
	}{
		{"progress-cold.color", progress.RenderOptions{Color: true, Verbose: true}},
		{"progress-cold.plain", progress.RenderOptions{}},
		{"progress-cold.quiet", progress.RenderOptions{Quiet: true}},
		{"progress-cold.json", progress.RenderOptions{JSON: true}},
	} {
		var buf bytes.Buffer
		r := progress.NewRenderer(&buf, tc.o)
		for _, e := range evs {
			r.Event(e)
		}
		got := strings.NewReplacer(h.root, "$ROOT", h.dir, "$HOME").Replace(buf.String())
		if testpath.Windows { // and as JSON writes them
			esc := func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }
			got = strings.NewReplacer(esc(h.root), "$ROOT", esc(h.dir), "$HOME").Replace(got)
			got = testpath.UnixUnder(testpath.UnixUnder(got, "$ROOT"), "$HOME")
		}
		path := filepath.Join("testdata", tc.name+".golden")
		if *update {
			os.MkdirAll("testdata", 0o755)
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (go test -update)", err)
		}
		if got != string(want) {
			t.Errorf("%s:\n--- got\n%s\n--- want\n%s", tc.name, got, want)
		}
	}
}
