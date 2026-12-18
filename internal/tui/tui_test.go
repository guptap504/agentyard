package tui

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// fakeBackend records what the UI asks for.
type fakeBackend struct {
	mu       sync.Mutex
	snap     Snapshot
	calls    []string
	settings Settings
	saved    *Settings
	plan     AddPlan
	planErr  error
	log      []LogLine
}

func (f *fakeBackend) call(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

func (f *fakeBackend) did(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, call)
}

func (f *fakeBackend) Snapshot(context.Context) Snapshot { return f.snap }
func (f *fakeBackend) Events(context.Context) (<-chan progress.Event, error) {
	return make(chan progress.Event), nil
}
func (f *fakeBackend) Log(_ context.Context, after int64, _ int) ([]LogLine, error) {
	var out []LogLine
	for _, l := range f.log {
		if l.ID > after {
			out = append(out, l)
		}
	}
	return out, nil
}
func (f *fakeBackend) Start(_ context.Context, a []string) (map[string]string, error) {
	f.call("start %v", a)
	return map[string]string{}, nil
}
func (f *fakeBackend) Stop(_ context.Context, a string) error    { f.call("stop %s", a); return nil }
func (f *fakeBackend) Restart(_ context.Context, a string) error { f.call("restart %s", a); return nil }
func (f *fakeBackend) ShowInRex(_ context.Context, a string) (string, error) {
	f.call("open %s", a)
	return "", nil
}
func (f *fakeBackend) Down(context.Context) error { f.call("down"); return nil }
func (f *fakeBackend) AttachCommand(a string) *exec.Cmd {
	f.call("attach %s", a)
	return exec.Command("true")
}
func (f *fakeBackend) Accept(_ context.Context, t string) error  { f.call("accept %s", t); return nil }
func (f *fakeBackend) Defer(_ context.Context, t string) error   { f.call("defer %s", t); return nil }
func (f *fakeBackend) Approve(_ context.Context, t string) error { f.call("approve %s", t); return nil }
func (f *fakeBackend) Deny(_ context.Context, t string) error    { f.call("deny %s", t); return nil }
func (f *fakeBackend) Pause(_ context.Context, tr string) ([]string, error) {
	f.call("pause %q", tr)
	return nil, nil
}
func (f *fakeBackend) Resume(_ context.Context, tr string) ([]string, error) {
	f.call("resume %q", tr)
	return nil, nil
}
func (f *fakeBackend) Kill(_ context.Context, tr string) ([]string, error) {
	f.call("kill %q", tr)
	return nil, nil
}
func (f *fakeBackend) PlanAdd(_ context.Context, r AddRequest) (AddPlan, error) {
	f.call("plan %s %s %s %v %v", r.Path, r.Name, r.Harness, r.Peers, r.Detect)
	p := f.plan
	p.Request = r
	return p, f.planErr
}
func (f *fakeBackend) Add(_ context.Context, p AddPlan) error { f.call("add %s", p.Name); return nil }
func (f *fakeBackend) Settings(a string) (Settings, error) {
	f.call("settings %s", a)
	return f.settings, nil
}
func (f *fakeBackend) SaveSettings(a string, s Settings) error {
	f.call("save %s", a)
	f.mu.Lock()
	f.saved = &s
	f.mu.Unlock()
	return nil
}
func (f *fakeBackend) Peer(a, b string, one bool) error {
	f.call("peer %s %s %v", a, b, one)
	return nil
}
func (f *fakeBackend) Unpeer(a, b string, one bool) error {
	f.call("unpeer %s %s %v", a, b, one)
	return nil
}
func (f *fakeBackend) Remove(_ context.Context, a string) error { f.call("remove %s", a); return nil }

func strp(s string) *string { return &s }

func meshSnap() Snapshot {
	return Snapshot{
		MeshFile: "~/.smolmesh/mesh.yaml",
		Daemon:   &control.DaemonInfo{PID: 42, Started: time.Now().Add(-time.Hour)},
		Cards: []registry.Card{
			{Address: "backend", Name: "backend", Kind: "project", State: state.Idle, Harness: "claude", Lifecycle: "resident", Inbound: "auto", RexSession: "backend", Path: strp("~/code/backend"), Inbox: &registry.Inbox{AwaitingApproval: 1}},
			{Address: "frontend", Name: "frontend", Kind: "project", State: state.Stopped, Harness: "claude", Lifecycle: "on-demand", Inbound: "auto", RexSession: "frontend"},
			{Address: "docs", Name: "docs", Kind: "project", State: state.Working, Harness: "agy", Lifecycle: "resident", Inbound: "ask", Task: strp("t-3")},
		},
		Peers: map[string][]string{"frontend": {"backend"}, "backend": {"frontend"}},
		Tasks: []wire.Task{
			{TaskID: "t-1", Status: wire.TaskCompleted, From: "frontend", To: "backend", Message: "add a /health endpoint", Summary: "done: GET /health", Trace: "tr-1"},
			{TaskID: "t-2", Status: wire.TaskAwaitingApproval, From: "frontend", To: "backend", Message: "drop the users table", Trace: "tr-2", Held: "approval"},
		},
	}
}

// run feeds msg to the model and then whatever its commands answer, until
// they settle. Commands that don't answer at once (ticks, event waits) are
// dropped.
func run(t *testing.T, m *Model, msgs ...tea.Msg) {
	t.Helper()
	queue := append([]tea.Msg(nil), msgs...)
	for n := 0; len(queue) > 0; n++ {
		if n > 200 {
			t.Fatal("the model doesn't settle")
		}
		msg := queue[0]
		queue = queue[1:]
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				queue = append(queue, exec1(c)...)
			}
			continue
		}
		_, cmd := m.Update(msg)
		queue = append(queue, exec1(cmd)...)
	}
}

func exec1(c tea.Cmd) []tea.Msg {
	if c == nil {
		return nil
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- c() }()
	select {
	case msg := <-ch:
		switch msg.(type) {
		case nil, tickMsg:
			return nil
		}
		if _, ok := msg.(tea.QuitMsg); ok {
			return nil
		}
		// tea.ExecProcess answers with an internal message: run it here.
		if fmt.Sprintf("%T", msg) == "tea.execMsg" {
			return nil
		}
		return []tea.Msg{msg}
	case <-time.After(100 * time.Millisecond):
		return nil
	}
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "ctrl+s":
		return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	if r >= 'A' && r <= 'Z' {
		return tea.KeyPressMsg{Code: r + 32, ShiftedCode: r, Text: s, Mod: tea.ModShift}
	}
	return tea.KeyPressMsg{Code: r, Text: s}
}

func typed(s string) []tea.Msg {
	var out []tea.Msg
	for _, r := range s {
		out = append(out, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return out
}

func newTest(t *testing.T, snap Snapshot) (*Model, *fakeBackend) {
	t.Helper()
	b := &fakeBackend{snap: snap}
	m := New(context.Background(), b)
	run(t, m, tea.WindowSizeMsg{Width: 140, Height: 40}, snapMsg(snap))
	return m, b
}

func screen(m *Model) string { return stripANSI(m.render()) }

func TestKeyNames(t *testing.T) {
	for _, s := range []string{"enter", "esc", "space", "ctrl+s", "K", "y", "tab"} {
		if got := key(s).String(); got != s {
			t.Errorf("key(%q).String() = %q", s, got)
		}
	}
}

func TestAgentsTab(t *testing.T) {
	m, _ := newTest(t, meshSnap())
	s := screen(m)
	for _, want := range []string{"backend", "frontend", "docs", "daemon", "pid 42", "1 Agents", "2 Messages 1", "~/code/backend", "hears from"} {
		if !strings.Contains(s, want) {
			t.Errorf("agents screen lacks %q:\n%s", want, s)
		}
	}
}

func TestNoAgents(t *testing.T) {
	m, _ := newTest(t, Snapshot{MeshFile: "~/.smolmesh/mesh.yaml"})
	s := screen(m)
	if !strings.Contains(s, "No agents yet") || !strings.Contains(s, "no daemon") {
		t.Errorf("empty mesh screen:\n%s", s)
	}
	run(t, m, key("s"), key("enter"), key("x"), key("3"), key("space"), key("2"), key("y"))
}

func TestStartStopRestartAttach(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("s")) // backend is idle: stop
	run(t, m, key("down"), key("s"), key("r"), key("o"))
	run(t, m, key("enter"))
	if s := screen(m); !strings.Contains(s, "Attaching to frontend") || !strings.Contains(s, `ctrl-\ to come back`) {
		t.Errorf("no attach notice:\n%s", s)
	}
	run(t, m, attachNowMsg{"frontend"})
	for _, c := range []string{"stop backend", "start [frontend]", "restart frontend", "open frontend", "attach frontend"} {
		if !b.did(c) {
			t.Errorf("no %q in %v", c, b.calls)
		}
	}
}

func TestApproveFromMessages(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("2"))
	s := screen(m)
	if !strings.Contains(s, "needs approval") || !strings.Contains(s, "drop the users table") {
		t.Fatalf("messages screen:\n%s", s)
	}
	// Held tasks come first.
	if i, j := strings.Index(s, "t-2"), strings.Index(s, "t-1"); i < 0 || j < 0 || i > j {
		t.Errorf("t-2 (held) should list before t-1:\n%s", s)
	}
	run(t, m, key("enter"))
	if !strings.Contains(screen(m), "y approve") {
		t.Errorf("task details lack the approve key:\n%s", screen(m))
	}
	run(t, m, key("y"))
	if !b.did("approve t-2") {
		t.Errorf("calls %v", b.calls)
	}
	run(t, m, key("esc"), key("x"), key("y"))
	if !b.did(`kill "tr-2"`) {
		t.Errorf("x in messages kills the trace: %v", b.calls)
	}
}

func TestBoard(t *testing.T) {
	b := &fakeBackend{snap: meshSnap(), log: []LogLine{
		{ID: 1, At: time.Now(), Kind: "task_created", Task: "t-1", Who: "frontend → backend", What: "task created (12 bytes, waits)"},
		{ID: 2, At: time.Now(), Kind: "replied", Task: "t-1", Who: "backend", What: "replied in 4 s"},
	}}
	m := New(context.Background(), b)
	run(t, m, tea.WindowSizeMsg{Width: 120, Height: 40}, snapMsg(b.snap), m.readLog()())
	run(t, m, key("2"))
	s := screen(m)
	if !strings.Contains(s, "task created (12 bytes, waits)") || !strings.Contains(s, "replied in 4 s") {
		t.Errorf("board:\n%s", s)
	}
	if m.messages.after != 2 {
		t.Errorf("after = %d", m.messages.after)
	}
}

func TestPeersGrid(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("3"))
	s := screen(m)
	if !strings.Contains(s, "⇄") || !strings.Contains(s, "from ↓") {
		t.Fatalf("peers screen:\n%s", s)
	}
	// backend → frontend is on both ways: b takes both back.
	run(t, m, key("right"), key("b"))
	if !b.did("unpeer backend frontend false") {
		t.Errorf("calls %v", b.calls)
	}
	// backend → docs is off: space allows one way.
	run(t, m, key("right"), key("space"))
	if !b.did("peer backend docs true") {
		t.Errorf("calls %v", b.calls)
	}
}

func TestPauseAndKillAll(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("P"))
	if !b.did(`pause ""`) {
		t.Errorf("P pauses: %v", b.calls)
	}
	snap := meshSnap()
	snap.Paused = &control.PauseInfo{All: true}
	run(t, m, snapMsg(snap))
	if !strings.Contains(screen(m), "PAUSED") {
		t.Errorf("no paused banner:\n%s", screen(m))
	}
	run(t, m, key("P"))
	if !b.did(`resume ""`) {
		t.Errorf("P resumes: %v", b.calls)
	}
	run(t, m, key("K"), key("n"))
	if b.did(`kill ""`) {
		t.Error("n must not kill")
	}
	run(t, m, key("K"), key("y"))
	if !b.did(`kill ""`) {
		t.Errorf("K y kills: %v", b.calls)
	}
	run(t, m, key("D"), key("y"))
	if !b.did("down") {
		t.Errorf("D y: %v", b.calls)
	}
}

func TestAddWizard(t *testing.T) {
	m, b := newTest(t, meshSnap())
	b.plan = AddPlan{Dir: "/Users/me/code/api", Name: "api", Found: []string{"Go 1.27"}, Egress: []string{"proxy.golang.org"},
		YAML: "api:\n  path: ~/code/api\n  egress: [proxy.golang.org]\n"}
	run(t, m, key("a"))
	if !strings.Contains(screen(m), "Add a project") {
		t.Fatalf("no wizard:\n%s", screen(m))
	}
	run(t, m, typed("~/code/api")...)
	// To the peers field: tick backend.
	run(t, m, key("tab"), key("tab"), key("tab"), key("tab"), key("space"))
	run(t, m, key("ctrl+s"))
	if !b.did("plan ~/code/api   [backend] true") {
		t.Fatalf("calls %v", b.calls)
	}
	s := screen(m)
	for _, want := range []string{"Add api?", "Go 1.27", "egress: [proxy.golang.org]", "add and start"} {
		if !strings.Contains(s, want) {
			t.Errorf("review lacks %q:\n%s", want, s)
		}
	}
	run(t, m, key("s"))
	if !b.did("add api") || !b.did("start [api]") {
		t.Errorf("calls %v", b.calls)
	}
	if m.modal != nil {
		t.Error("the wizard should close")
	}
}

func TestAddWizardErrors(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("a"), key("ctrl+s"))
	if !strings.Contains(screen(m), "which folder?") {
		t.Errorf("empty path:\n%s", screen(m))
	}
	b.planErr = fmt.Errorf("no folder at ~/nope")
	run(t, m, typed("~/nope")...)
	run(t, m, key("ctrl+s"))
	if !strings.Contains(screen(m), "no folder at ~/nope") {
		t.Errorf("plan error:\n%s", screen(m))
	}
	run(t, m, key("esc"))
	if m.modal != nil {
		t.Error("esc closes the wizard")
	}
}

func TestEditSettings(t *testing.T) {
	m, b := newTest(t, meshSnap())
	b.settings = Settings{Model: "sonnet", Egress: []string{"github.com"}, Init: []string{"apt-get install -y jq"}}
	run(t, m, key("e"))
	if !b.did("settings backend") || !strings.Contains(screen(m), "Settings: backend") {
		t.Fatalf("no form: %v\n%s", b.calls, screen(m))
	}
	// Agent: claude (→ once); Model: clear and type opus.
	run(t, m, key("right"), key("right"), key("tab"))
	for range 6 {
		run(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	run(t, m, typed("opus")...)
	run(t, m, key("ctrl+s"))
	if b.saved == nil {
		t.Fatalf("not saved: %v", b.calls)
	}
	if b.saved.Harness != "agy" || b.saved.Model != "opus" || !slices.Equal(b.saved.Egress, []string{"github.com"}) || !slices.Equal(b.saved.Init, []string{"apt-get install -y jq"}) {
		t.Errorf("saved %+v", *b.saved)
	}
	if m.modal != nil {
		t.Error("the form should close")
	}
	if !strings.Contains(screen(m), "restart backend") {
		t.Errorf("a running agent's save says to restart:\n%s", screen(m))
	}
}

func TestRemoveConfirms(t *testing.T) {
	m, b := newTest(t, meshSnap())
	run(t, m, key("x"), key("esc"))
	if b.did("remove backend") {
		t.Error("esc must not remove")
	}
	run(t, m, key("x"), key("y"))
	if !b.did("remove backend") {
		t.Errorf("calls %v", b.calls)
	}
}

func TestSmallAndHelp(t *testing.T) {
	m, _ := newTest(t, meshSnap())
	for _, w := range []int{20, 50, 80} {
		run(t, m, tea.WindowSizeMsg{Width: w, Height: 12})
		for _, k := range []string{"1", "2", "3", "4"} {
			run(t, m, key(k))
			_ = m.render()
		}
	}
	run(t, m, tea.WindowSizeMsg{Width: 120, Height: 40}, key("?"))
	if !strings.Contains(screen(m), "Keys") {
		t.Errorf("help:\n%s", screen(m))
	}
	run(t, m, key("x"))
	if m.help {
		t.Error("any key closes help")
	}
}

func TestEventsTab(t *testing.T) {
	m, _ := newTest(t, meshSnap())
	run(t, m, eventMsg(progress.Event{Time: time.Now(), Agent: "frontend", Step: "vm", Status: progress.Start, Msg: "starting the VM"}),
		eventMsg(progress.Event{Time: time.Now(), Agent: "frontend", Step: "ready", Status: progress.OK, Msg: "ready", Elapsed: 3 * time.Second}))
	run(t, m, key("4"))
	s := screen(m)
	if !strings.Contains(s, "starting the VM") || !strings.Contains(s, "3.0s") {
		t.Errorf("events:\n%s", s)
	}
	run(t, m, key("1"), key("down"))
	if !strings.Contains(screen(m), "recent") {
		t.Errorf("frontend's detail shows its events:\n%s", screen(m))
	}
}

func failedSnap() Snapshot {
	s := meshSnap()
	s.Cards[0].State, s.Cards[0].StateReason = state.Error, strp("start_failed")
	s.Live = map[string]registry.Live{"backend": {State: state.Error, StateReason: state.ReasonStartFailed,
		StartError: "the harness exited at launch: Error: agent operation failed: run interactive: File exists (os error 17)"}}
	s.Warnings = []string{"project folder ~/code/gone is missing"}
	return s
}

func TestFailedStartIsExplained(t *testing.T) {
	m, b := newTest(t, failedSnap())
	s := screen(m)
	for _, want := range []string{"✗ failed", "File exists (os error 17)", "s tries again", "1 config warning"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q:\n%s", want, s)
		}
	}
	run(t, m, key("s"))
	if !b.did("start [backend]") || b.did("stop backend") {
		t.Errorf("s on a failed start starts it: %v", b.calls)
	}
	run(t, m, key("4"))
	if !strings.Contains(screen(m), "project folder ~/code/gone is missing") {
		t.Errorf("events tab lacks the warning:\n%s", screen(m))
	}
}

func TestStartOutcomeIsSaid(t *testing.T) {
	m, _ := newTest(t, meshSnap())
	long := "error (start_timeout): no SessionStart within 10 s of the launch; its window shows: Error: connect ECONNREFUSED 10.0.0.1:443 / retrying in a while because the network is not up yet"
	run(t, m, eventMsg(progress.Event{Time: time.Now(), Agent: "frontend", Op: progress.OpUp, Step: progress.StepReady, Status: progress.Fail, Msg: long,
		Detail: map[string]any{progress.DetailHint: "smolmesh open frontend to see its window"}}))
	s := screen(m)
	if !strings.Contains(s, "ECONNREFUSED") || !strings.Contains(s, "smolmesh open frontend to see its window") {
		t.Errorf("the failure isn't shown in full:\n%s", s)
	}
	// It stays through a refresh; a key (after a moment) clears it.
	run(t, m, snapMsg(meshSnap()))
	if !strings.Contains(screen(m), "ECONNREFUSED") {
		t.Error("error gone on refresh")
	}
	m.toastAt = time.Now().Add(-3 * time.Second)
	run(t, m, key("down"))
	if strings.Contains(screen(m), "ECONNREFUSED") {
		t.Error("error kept after a key")
	}
	run(t, m, eventMsg(progress.Event{Time: time.Now(), Agent: "frontend", Op: progress.OpUp, Step: progress.StepReady, Status: progress.OK, Msg: "idle and ready"}))
	if !strings.Contains(screen(m), "frontend: idle and ready") {
		t.Errorf("success not said:\n%s", screen(m))
	}
}
