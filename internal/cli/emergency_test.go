package cli

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// phase3Daemon has held tasks, pause state, kinds, and pause, resume,
// kill and defer, as the broker reports them.
type phase3Daemon struct {
	controlDaemon
	mu     sync.Mutex
	all    bool
	traces []string
	calls  []string
}

func (d *phase3Daemon) Tasks() []wire.Task {
	return []wire.Task{
		{TaskID: "t-3", From: "backend", To: "infra", Status: wire.TaskAwaitingApproval, Held: "approval", Trace: "tr-2", Message: "Plan the db migration",
			PeerState: "waiting for your approval in agentyard (agentyard approve t-3)"},
		{TaskID: "t-4", From: "lead", To: "frontend", Status: wire.TaskSubmitted, Held: "accept", Trace: "tr-3", Message: "Page through users",
			PeerState: "idle, but the user is at its pane: waiting for them to hand it over (agentyard accept t-4, or agentyard defer t-4)"},
		{TaskID: "t-5", From: "lead", To: "backend", Status: wire.TaskSubmitted, Held: "deferred", Trace: "tr-3", Message: "Paginate GET /users",
			PeerState: "deferred by the user: typed in once it's idle and nobody is at its pane (agentyard accept t-5 hands it over now)"},
	}
}
func (d *phase3Daemon) Kinds() map[string]string {
	return map[string]string{"backend": "project", "frontend": "project", "infra": "project", "lead": "orchestrator"}
}
func (d *phase3Daemon) PauseState() (bool, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.all, d.traces
}
func (d *phase3Daemon) note(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, s)
}
func (d *phase3Daemon) Pause(tr string) ([]string, error) {
	d.note("pause " + tr)
	if tr == "tr-9" {
		return nil, fmt.Errorf("no trace tr-9 (agentyard status lists the active traces)")
	}
	d.mu.Lock()
	if tr == "" {
		d.all = true
	} else {
		d.traces = append(d.traces, tr)
	}
	d.mu.Unlock()
	return []string{"t-4", "t-5"}, nil
}
func (d *phase3Daemon) Resume(tr string) ([]string, error) {
	d.note("resume " + tr)
	d.mu.Lock()
	d.all, d.traces = false, nil
	d.mu.Unlock()
	return []string{"t-4", "t-5"}, nil
}
func (d *phase3Daemon) Kill(tr string) ([]string, error) {
	d.note("kill " + tr)
	if tr == "tr-1" {
		return nil, nil
	}
	return []string{"t-4", "t-5"}, nil
}
func (d *phase3Daemon) SendNow(_ context.Context, t string) (string, error) {
	d.note("send_now " + t)
	return "", nil
}
func (d *phase3Daemon) Defer(t string) error { d.note("defer " + t); return nil }

func servePhase3(t *testing.T, f *fixture) *phase3Daemon {
	t.Helper()
	dir := testkit.ShortDir(t)
	ln, err := net.Listen("unix", control.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	d := &phase3Daemon{fakeDaemon: fakeDaemon{
		"backend":  {State: state.Idle, Inbox: &registry.Inbox{Queued: 1}},
		"frontend": {State: state.Idle, Inbox: &registry.Inbox{AwaitingAccept: 1}},
		"infra":    {State: state.Stopped, Inbox: &registry.Inbox{AwaitingApproval: 1}},
		"lead":     {State: state.Working, Inbox: &registry.Inbox{}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go control.Serve(ctx, ln, d)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	return d
}

// status puts what waits for you first: pause state, then approvals,
// accepts and deferred tasks, each with its command; agents have a KIND.
func TestStatusHeldAndPaused(t *testing.T) {
	f := newFixture(t)
	d := servePhase3(t, f)
	if code := f.run("pause"); code != 0 {
		t.Fatalf("pause: %d %s", code, f.err)
	}
	if code := f.run("status"); code != 0 {
		t.Fatalf("status: %d %s", code, f.err)
	}
	out := f.out.String()
	t.Logf("status:\n%s", out)
	for _, want := range []string{
		"delivery: PAUSED by you: nothing is typed into agents or started for a message; tasks queue (agentyard resume)\n",
		"\nWaiting for your approval:\n  t-3  backend → infra  “Plan the db migration”  agentyard approve t-3  ·  agentyard deny t-3\n",
		"\nWaiting for you to hand over (you're at the agent's pane):\n  t-4  lead → frontend  “Page through users”  agentyard accept t-4  ·  agentyard defer t-4\n",
		"\nDeferred by you (typed in once nobody is at the agent's pane):\n  t-5  lead → backend  “Paginate GET /users”  agentyard accept t-5\n",
		"AGENT     KIND          STATE    INBOX",
		"lead      orchestrator  working",
		"infra     project       stopped  1 awaiting approval",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if strings.Index(out, "Waiting for your approval") > strings.Index(out, "AGENT") {
		t.Errorf("approvals aren't listed before the agents:\n%s", out)
	}
	f.run("resume")
	d.mu.Lock()
	d.traces = []string{"tr-3"}
	d.mu.Unlock()
	f.run("status")
	if !strings.Contains(f.out.String(), "delivery: paused for tr-3: their messages queue (agentyard resume <trace>)") {
		t.Errorf("status with a paused trace:\n%s", f.out)
	}
}

func TestEmergencyCommands(t *testing.T) {
	f := newFixture(t)
	if code := f.run("pause"); code != 1 || !strings.Contains(f.err.String(), "no daemon is running, so nothing is being delivered") {
		t.Errorf("pause with no daemon: %d %q", code, f.err)
	}
	d := servePhase3(t, f)
	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"pause"}, 0, "paused: agentyard types nothing more into any agent and starts none for a message. New tasks still queue, and their senders see \"paused by you\". Agents keep running.\nheld: t-4, t-5\nagentyard resume lets it go; agentyard kill cancels it.\n"},
		{[]string{"pause", "tr-3"}, 0, "paused tr-3: nothing more of it is typed into an agent or started. Agents keep running.\nheld: t-4, t-5\nagentyard resume tr-3 lets it go; agentyard kill tr-3 cancels it.\n"},
		{[]string{"resume", "tr-3"}, 0, "resumed tr-3: queued messages are typed in again as each agent is ready.\nmoving again: t-4, t-5\n"},
		{[]string{"kill", "tr-3"}, 0, "killed tr-3: cancelled t-4, t-5.\nTheir waiting calls returned as cancelled, and nothing more is typed for them. The agents keep running (agentyard stop <agent> stops one); a2a_check_inbox still shows what was killed.\n"},
		{[]string{"kill", "tr-1"}, 0, "killed tr-1: no open tasks to cancel.\n"},
		{[]string{"defer", "t-4"}, 0, "defer: t-4\n"},
	} {
		code := f.run(c.args...)
		if code != c.code || !strings.HasPrefix(f.out.String(), c.out) {
			t.Errorf("%v: %d\n got  %q\n want %q (stderr %q)", c.args, code, f.out, c.out, f.err)
		}
		t.Logf("$ agentyard %s\n%s", strings.Join(c.args, " "), f.out)
	}
	if code := f.run("pause", "tr-9"); code != 1 || !strings.Contains(f.err.String(), "no trace tr-9") {
		t.Errorf("pause tr-9: %d %q", code, f.err)
	}
	if code := f.run("kill", "backend"); code != 2 || !strings.Contains(f.err.String(), "kill takes a trace id like tr-3") {
		t.Errorf("kill backend: %d %q", code, f.err)
	}
	if code := f.run("resume", "tr-1", "tr-2"); code != 2 {
		t.Errorf("resume with two traces: %d", code)
	}
	d.mu.Lock()
	got := strings.Join(d.calls, ",")
	d.mu.Unlock()
	if got != "pause ,pause tr-3,resume tr-3,kill tr-3,kill tr-1,defer t-4,pause tr-9" {
		t.Errorf("calls = %s", got)
	}
	f.run("help")
	if strings.Contains(f.out.String(), "pause, ") || strings.Contains(f.out.String(), "Not built yet") || !strings.Contains(f.out.String(), "  kill [trace]  ") {
		t.Errorf("help:\n%s", f.out)
	}
}
