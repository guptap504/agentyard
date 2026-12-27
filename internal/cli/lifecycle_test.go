package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/update"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
)

// lifeDaemon is a control.Lifecycle daemon: up makes agents idle after a
// few polls, stop and down make them stopped.
type lifeDaemon struct {
	controlDaemon
	mu    sync.Mutex
	calls []string
	polls int
	quit  func()
	rexVM bool // the agents' sessions are on their VMs' own servers (rex: vm)
	// sessions, when set, are the agents' real Rex session IDs (tests on
	// a real Rex server).
	sessions map[string]string
	rex      string // the Rex server Info reports ("": unix:///tmp/rx.sock)
	// asks is what each agent's repo spec asks for (repospec_test.go).
	asks map[string]*spec.RepoReview
	next *spec.RepoReview // what the file asks for by the time of the first answer
	need *signin.Need     // what backend lacks to start with (signin_test.go)
}

func (d *lifeDaemon) RepoSpec(_ context.Context, a string) (spec.RepoReview, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.asks[a]; r != nil {
		return *r, nil
	}
	return spec.RepoReview{Agent: a}, nil
}

func (d *lifeDaemon) RepoAnswer(_ context.Context, p control.RepoAnswerParams) (spec.RepoReview, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.asks[p.Agent]
	if d.next != nil {
		r, d.next = d.next, nil
		d.asks[p.Agent] = r
	}
	if !slices.Equal(p.Shown, spec.AskIDs(r.Changes)) {
		out := *r
		out.Changed = true
		return out, nil
	}
	d.calls = append(d.calls, fmt.Sprintf("answer %s %v", p.Agent, p.Allow))
	if p.Allow {
		d.asks[p.Agent] = nil
	} else {
		r.Refused = true
	}
	return spec.RepoReview{Agent: p.Agent}, nil
}

func (d *lifeDaemon) Live(ctx context.Context) (map[string]registry.Live, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.polls++
	out := map[string]registry.Live{}
	for k, v := range d.fakeDaemon {
		if v.State == state.Starting && d.polls > 2 {
			v.State = state.Idle
			d.fakeDaemon[k] = v
		}
		out[k] = v
	}
	return out, nil
}

func (d *lifeDaemon) set(addr string, st state.State) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fakeDaemon[addr] = registry.Live{State: st, Inbox: &registry.Inbox{}}
}

func (d *lifeDaemon) record(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, s)
}

func (d *lifeDaemon) Info() control.DaemonInfo {
	rex := "unix:///tmp/rx.sock"
	if d.rex != "" {
		rex = d.rex
	}
	return control.DaemonInfo{PID: 42, Started: time.Now().Add(-time.Minute), Rex: rex, Login: time.Now().Add(2 * time.Hour), Notice: "run claude on the host once", Build: update.BuildID()}
}

func (d *lifeDaemon) Up(_ context.Context, agents []string) (map[string]string, error) {
	d.record("up " + strings.Join(agents, ","))
	if len(agents) == 0 {
		agents = []string{"backend"}
	}
	out := map[string]string{}
	for _, a := range agents {
		d.set(a, state.Starting)
		out[a] = "starting"
	}
	return out, nil
}

func (d *lifeDaemon) Down(context.Context) (map[string]string, error) {
	d.record("down")
	d.quit()
	return map[string]string{"backend": "stopped", "frontend": "stopped already"}, nil
}

func (d *lifeDaemon) Stop(_ context.Context, a string) error {
	if a == "nobody" {
		return errors.New("no agent nobody")
	}
	d.record("stop " + a)
	d.set(a, state.Stopped)
	return nil
}
func (d *lifeDaemon) Restart(_ context.Context, a string) error { d.record("restart " + a); return nil }
func (d *lifeDaemon) Open(_ context.Context, a string) (control.OpenResult, error) {
	d.record("open " + a)
	res := control.OpenResult{Session: a, SessionID: "session:1", Windows: []string{"agent", "shell"}}
	if id, ok := d.sessions[a]; ok {
		res.SessionID = id
	}
	res.RexServer = cmp.Or(d.rex, "unix:///tmp/rx.sock") // the daemon's server
	if d.rexVM {
		res.RexServer = "unix:///h/.agentyard/rex/" + a + ".sock"
	}
	return res, nil
}
func (d *lifeDaemon) OpenRunning(ctx context.Context, a string) (control.OpenResult, error) {
	d.mu.Lock()
	st := d.fakeDaemon[a].State
	d.mu.Unlock()
	if st == state.Stopped {
		return control.OpenResult{NotRunning: true}, nil
	}
	return d.Open(ctx, a)
}
func (d *lifeDaemon) Shell(_ context.Context, p control.ShellParams) (control.ShellResult, error) {
	d.record(fmt.Sprintf("shell %s host=%v %s", p.Agent, p.Host, strings.Join(p.Command, " ")))
	label := "shell"
	if len(p.Command) > 0 {
		label = p.Command[0]
	}
	if p.Host {
		label = "mac"
	}
	res := control.ShellResult{Session: p.Agent, SessionID: "session:1", Window: label, WindowID: "window:7", Block: "block:7", Host: p.Host}
	if d.rexVM {
		res.RexServer = "unix:///h/.agentyard/rex/" + p.Agent + ".sock"
	}
	return res, nil
}
func (d *lifeDaemon) Shutdown() { d.record("shutdown") }

// serveLife runs a lifeDaemon on a real control socket that only exists
// once StartDaemon has been called (the autostart path).
func serveLife(t *testing.T, f *fixture) (*lifeDaemon, *int) {
	t.Helper()
	// The fake daemon says its pid is 42, which is no process of its: down
	// mustn't wait for whatever really has that pid here (on Linux, often a
	// kernel thread that never exits).
	was := processAlive
	processAlive = func(pid int) bool { return pid != 42 && was(pid) }
	t.Cleanup(func() { processAlive = was })
	dir := testkit.ShortDir(t)
	d := &lifeDaemon{fakeDaemon: fakeDaemon{
		"backend":  {State: state.Stopped, Inbox: &registry.Inbox{}},
		"frontend": {State: state.Stopped, Inbox: &registry.Inbox{}},
	}}
	starts := 0
	var cancel context.CancelFunc
	f.env.StartDaemon = func(ctx context.Context, _, rex string) error {
		starts++
		if rex != "unix:///tmp/rx.sock" {
			t.Errorf("daemon started with rex %q", rex)
		}
		ln, err := net.Listen("unix", control.SocketPath(dir))
		if err != nil {
			return err
		}
		var sctx context.Context
		sctx, cancel = context.WithCancel(context.Background())
		d.quit = func() {
			go func() { time.Sleep(50 * time.Millisecond); cancel(); os.Remove(control.SocketPath(dir)) }()
		}
		go control.Serve(sctx, ln, d)
		return nil
	}
	t.Cleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	return d, &starts
}

func TestLifecycleCommands(t *testing.T) {
	f := newFixture(t)
	d, starts := serveLife(t, f)

	if code := f.run("-S", "unix:///tmp/rx.sock", "up"); code != 0 || *starts != 1 {
		t.Fatalf("up: %d starts=%d %s", code, *starts, f.err)
	}
	if !strings.Contains(f.out.String(), "backend: idle (") {
		t.Errorf("up output = %q", f.out)
	}
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_REX_SERVER": "unix:///tmp/rx.sock"}[k] }
	if code := f.run("open", "frontend"); code != 0 || !strings.Contains(f.out.String(), "frontend: open in Rex (session frontend): agentyard attach frontend shows it here, or the app\n") {
		t.Errorf("open: %d %q %q", code, f.out, f.err)
	}
	if code := f.run("stop", "frontend"); code != 0 || f.out.String() != "frontend: stopped\n" {
		t.Errorf("stop: %d %q", code, f.out)
	}
	if code := f.run("restart", "backend"); code != 0 {
		t.Errorf("restart: %d", code)
	}
	if code := f.run("stop"); code != 2 {
		t.Errorf("stop without a project: %d", code)
	}
	if code := f.run("status"); code != 0 {
		t.Fatalf("status: %d %s", code, f.err)
	}
	for _, want := range []string{"daemon: running (pid 42, up 1m0s, rex unix:///tmp/rx.sock)", "notice: run claude on the host once", "load: 0 of 2 agents active", "active traces: tr-1 (1 open)"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, f.out)
		}
	}
	if code := f.run("down"); code != 0 || !strings.Contains(f.out.String(), "daemon: stopped") {
		t.Errorf("down: %d %q %q", code, f.out, f.err)
	}
	if *starts != 1 {
		t.Errorf("the daemon was started %d times", *starts)
	}
	want := "up ,open frontend,stop frontend,restart backend,down"
	if got := strings.Join(d.calls, ","); got != want {
		t.Errorf("calls = %s, want %s", got, want)
	}
}

func TestUpNamed(t *testing.T) {
	f := newFixture(t)
	f.env.RexServer = ""
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_REX_SERVER": "unix:///tmp/rx.sock"}[k] }
	d, _ := serveLife(t, f)
	if code := f.run("up", "--no-wait", "frontend"); code != 0 || f.out.String() != "frontend: starting\n" {
		t.Errorf("up --no-wait: %d %q %q", code, f.out, f.err)
	}
	if d.calls[0] != "up frontend" {
		t.Errorf("calls = %v", d.calls)
	}
}

func TestNoDaemonNoAutostart(t *testing.T) {
	f := newFixture(t)
	if code := f.run("up"); code != 1 || !strings.Contains(f.err.String(), "daemon isn't running") {
		t.Errorf("up with no daemon and no autostart: %d %q", code, f.err)
	}
}

func TestLog(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".agentyard")
	db, err := audit.Open(filepath.Join(dir, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 17, 16, 0, 0, 0, time.UTC)
	for _, e := range []audit.Entry{
		{At: at, Kind: "task_created", Agent: "frontend", Task: "t-1", Trace: "tr-1", Detail: map[string]any{"to": "backend"}},
		{At: at.Add(time.Second), Kind: "delivered", Agent: "backend", Task: "t-1", Trace: "tr-1"},
		{At: at.Add(2 * time.Second), Kind: "spawned", Agent: "frontend"},
	} {
		if err := db.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	if code := f.run("log", "--trace", "tr-1"); code != 0 {
		t.Fatalf("log: %d %s", code, f.err)
	}
	lines := strings.Split(strings.TrimSpace(f.out.String()), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "2026-12-17 21:30:00.000  task_created    frontend   t-1    tr-1   {\"to\":\"backend\"}") {
		t.Errorf("log --trace:\n%s", f.out)
	}
	if code := f.run("log", "-n", "1", "--json"); code != 0 || !strings.Contains(f.out.String(), `"kind":"spawned"`) || strings.Count(f.out.String(), "\n") != 1 {
		t.Errorf("log -n 1 --json: %d %q", code, f.out)
	}
}

func TestResetAndRollback(t *testing.T) {
	f := newFixture(t)
	stateDir := filepath.Join(f.home, ".agentyard", "state", "backend")
	if err := os.MkdirAll(filepath.Join(stateDir, "claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if code := f.run("reset", "backend"); code != 2 || !strings.Contains(f.err.String(), "add --yes") {
		t.Errorf("reset without --yes: %d %q", code, f.err)
	}
	// A running agent can't be reset.
	d, _ := serveLife(t, f)
	f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
	d.set("backend", state.Idle)
	if code := f.run("reset", "backend", "--yes"); code != 1 || !strings.Contains(f.err.String(), "backend is idle") {
		t.Errorf("reset while idle: %d %q", code, f.err)
	}
	d.set("backend", state.Stopped)
	if code := f.run("reset", "backend", "--yes"); code != 0 {
		t.Fatalf("reset: %d %q", code, f.err)
	}
	if _, err := os.Stat(stateDir); !os.IsNotExist(err) {
		t.Errorf("state dir survived the reset: %v", err)
	}

	// rollback: a checkpoint, an agent commit, then back.
	repo := filepath.Join(f.home, "code", "backend")
	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@x"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "main.go"), []byte("v1"), 0o644)
	git("add", "-A")
	git("commit", "-qm", "one")
	if _, err := (checkpoint.Git{}).Checkpoint(context.Background(), repo, "t-1"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(repo, "main.go"), []byte("agent"), 0o644)
	git("commit", "-qam", "agent")
	head := func() string {
		out, _ := exec.Command("git", "-C", repo, "rev-parse", "--short", "HEAD").Output()
		return strings.TrimSpace(string(out))
	}
	agentHead := head()

	// Without --yes it shows what it would undo, and changes nothing.
	d.set("backend", state.Idle)
	if code := f.run("rollback", "backend", "t-1"); code != 0 {
		t.Fatalf("rollback preview: %d %q", code, f.err)
	}
	preview := f.out.String()
	for _, want := range []string{"agentyard rollback backend t-1 puts ~/code/backend back to the checkpoint taken before t-1",
		"It removes 1 commit from main:\n  " + agentHead + " agent\n", "main.go | 2 +-", "1 file changed",
		"kept at refs/agentyard/undone/t-1", "Nothing changed yet: agentyard rollback backend t-1 --yes rolls back."} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview lacks %q:\n%s", want, preview)
		}
	}
	t.Logf("rollback preview:\n%s", preview)
	if b, _ := os.ReadFile(filepath.Join(repo, "main.go")); string(b) != "agent" || head() != agentHead {
		t.Fatal("the preview changed the folder")
	}

	// Refused while the agent works there, or with uncommitted changes.
	d.set("backend", state.Working)
	if code := f.run("rollback", "backend", "t-1", "--yes"); code != 1 || !strings.Contains(f.err.String(), "not rolling back: backend is working in that folder") {
		t.Errorf("rollback while working: %d %q", code, f.err)
	}
	d.set("backend", state.Idle)
	os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("mine"), 0o644)
	if code := f.run("rollback", "backend", "t-1", "--yes"); code != 1 || !strings.Contains(f.err.String(), "~/code/backend has uncommitted changes (1 path): commit or stash them first") {
		t.Errorf("rollback with uncommitted changes: %d %q", code, f.err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "main.go")); string(b) != "agent" {
		t.Fatal("a refused rollback changed the folder")
	}

	// --force --yes rolls back, and says how to get it all back.
	if code := f.run("rollback", "--force", "--yes", "backend", "t-1"); code != 0 || !strings.Contains(f.out.String(), "backend: rolled ~/code/backend back to before t-1.") {
		t.Fatalf("rollback: %d %q %q", code, f.out, f.err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "main.go")); string(b) != "v1" {
		t.Errorf("main.go = %q after rollback", b)
	}
	if _, err := os.Stat(filepath.Join(repo, "notes.txt")); !os.IsNotExist(err) {
		t.Error("an untracked file made after the checkpoint survived the rollback")
	}
	undo := f.out.String()[strings.Index(f.out.String(), "To get it back:\n  ")+len("To get it back:\n  "):]
	undo = strings.TrimSpace(undo)
	if !strings.Contains(undo, "refs/agentyard/undone/t-1~1") {
		t.Fatalf("undo command = %q", undo)
	}
	// The undo command restores the commits and the uncommitted file.
	cmd := exec.Command(testkit.Sh(t), "-c", strings.ReplaceAll(undo, "~/", f.home+"/")) // on Windows, Git's sh: a line a command
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("undo %q: %v %s", undo, err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "main.go")); string(b) != "agent" || head() != agentHead {
		t.Errorf("after undo: main.go %q, HEAD %s (want %s)", b, head(), agentHead)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "notes.txt")); string(b) != "mine" {
		t.Errorf("after undo: notes.txt %q", b)
	}
	// Back at the checkpoint, there's nothing to undo.
	if _, err := (checkpoint.Git{}).Checkpoint(context.Background(), repo, "t-2"); err != nil {
		t.Fatal(err)
	}
	if code := f.run("rollback", "backend", "t-2", "--yes"); code != 0 || !strings.Contains(f.out.String(), "nothing to undo") {
		t.Errorf("rollback with nothing to undo: %d %q", code, f.out)
	}
	if code := f.run("rollback", "--force", "backend", "t-9"); code != 1 || !strings.Contains(f.err.String(), "no checkpoint for task t-9") {
		t.Errorf("rollback of an unknown task: %d %q", code, f.err)
	}
}

// A daemon that holds the home's lock but doesn't answer yet (starting)
// or any more (exiting, after agentyard down) is waited for: no second one
// is spawned to find the lock taken ("already running" in the log).
func TestStartDaemonWaitsForAHeldDaemon(t *testing.T) {
	dir := t.TempDir()
	was := heldDaemon
	t.Cleanup(func() { heldDaemon = was })
	var spawned int
	spawn := func(string, []string) (func() error, error) { spawned++; return func() error { select {} }, nil }

	// Exiting: once its lock is free, this start spawns the next one.
	gone := time.Now().Add(300 * time.Millisecond)
	heldDaemon = func(string) bool { return time.Now().Before(gone) }
	var answers bool
	dial := func(context.Context, string) (registry.Source, error) {
		if answers {
			return nil, nil
		}
		if spawned > 0 {
			answers = true
		}
		return nil, registry.ErrNoDaemon
	}
	if err := startDaemon(context.Background(), dir, "", spawn, dial); err != nil {
		t.Fatal(err)
	}
	if spawned != 1 || time.Now().Before(gone) {
		t.Errorf("spawned %d before the held daemon was gone", spawned)
	}

	// Starting: it answers meanwhile, and nothing is spawned.
	spawned, answers = 0, false
	start := time.Now()
	heldDaemon = func(string) bool { return true }
	dial = func(context.Context, string) (registry.Source, error) {
		if time.Since(start) > 200*time.Millisecond {
			return nil, nil
		}
		return nil, registry.ErrNoDaemon
	}
	if err := startDaemon(context.Background(), dir, "", spawn, dial); err != nil || spawned != 0 {
		t.Errorf("err %v, spawned %d alongside a starting daemon", err, spawned)
	}
}

// Two that start a daemon at the same moment (the app as it opens, and the
// project added in it) both find none: the one whose daemon finds the lock
// taken waits for the other's, which is as good.
func TestStartDaemonLosesToAnother(t *testing.T) {
	was := heldDaemon
	t.Cleanup(func() { heldDaemon = was })
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		began, spawned := time.Now(), 0
		heldDaemon = func(string) bool { return spawned > 0 } // the other's, just after this one looked
		spawn := func(string, []string) (func() error, error) {
			spawned++
			return func() error { return errors.New("exit status 1") }, nil
		}
		dial := func(context.Context, string) (registry.Source, error) {
			if time.Since(began) < 3*time.Second {
				return nil, registry.ErrNoDaemon
			}
			return nil, nil
		}
		if err := startDaemon(t.Context(), dir, "", spawn, dial); err != nil || spawned != 1 {
			t.Errorf("err %v, spawned %d", err, spawned)
		}
	})
}

type stuckSource struct {
	registry.Source
	err error
}

func (s stuckSource) Status(context.Context) (control.Status, error) { return control.Status{}, s.err }

// A restart ends no process by a pid file that no daemon holds: its number
// may be another's by now.
func TestRestartStuckNotADaemon(t *testing.T) {
	was := heldDaemon
	heldDaemon = func(string) bool { return false }
	defer func() { heldDaemon = was }()
	for _, why := range []error{control.ErrStuck, control.ErrStranger, io.EOF} {
		env := testEnv(t, t.TempDir(), t.TempDir(), func(context.Context, string) (registry.Source, error) { return stuckSource{err: why}, nil })
		os.WriteFile(filepath.Join(env.dir(), "agentyardd.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
		if _, err := env.restartDaemon(context.Background()); err == nil || !strings.Contains(err.Error(), "isn't an agentyard daemon") {
			t.Errorf("%v: %v", why, err)
		}
	}
}

// A daemon that hangs in its start (it holds the lock and has no socket, so
// it can't be asked to end) is killed by a restart.
func TestRestartHeldInItsStart(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=TestHangsHelper")
	cmd.Env = append(os.Environ(), "AGENTYARD_TEST_HANG=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var gone atomic.Bool
	go func() { cmd.Wait(); gone.Store(true) }()
	was, ends := heldDaemon, heldEnds
	heldDaemon, heldEnds = func(string) bool { return !gone.Load() }, 200*time.Millisecond
	defer func() { heldDaemon, heldEnds = was, ends }()
	env := testEnv(t, t.TempDir(), t.TempDir(), func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon })
	env.StartDaemon = func(context.Context, string, string) error { return nil }
	os.WriteFile(filepath.Join(env.dir(), "agentyardd.pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	if pid, err := env.restartDaemon(context.Background()); err != nil || pid != cmd.Process.Pid {
		t.Errorf("pid %d, %v", pid, err)
	}
	for i := 0; !gone.Load() && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !gone.Load() {
		cmd.Process.Kill()
		t.Error("it still runs")
	}
}

// TestHangsHelper is a process that doesn't end by itself.
func TestHangsHelper(t *testing.T) {
	if os.Getenv("AGENTYARD_TEST_HANG") != "" {
		time.Sleep(time.Minute)
	}
}

// One that was only starting, and comes to answer, is asked.
func TestRestartWaitsForOneThatStarts(t *testing.T) {
	d := &fakeUninstallDaemon{pid: 99, ends: true}
	env, _, killed := uninstallEnv(t, d)
	aliveUntilKilled(t, d, killed)
	was, dial, n := heldDaemon, env.Dial, 0
	heldDaemon = func(string) bool { return !d.gone() }
	defer func() { heldDaemon = was }()
	env.Dial = func(ctx context.Context, dir string) (registry.Source, error) {
		if n++; n < 4 {
			return nil, registry.ErrNoDaemon
		}
		return dial(ctx, dir)
	}
	env.StartDaemon = func(context.Context, string, string) error { return nil }
	if pid, err := env.restartDaemon(context.Background()); err != nil || pid != 99 || d.asked != 1 || len(*killed) > 0 {
		t.Errorf("pid %d, %v; asked %d times, killed %v", pid, err, d.asked, *killed)
	}
}

// An agent that looks stopped as its project is removed may be starting
// again (a restart's two halves): it's stopped once it's out of mesh.yaml,
// not left running in no list.
func TestRemoveStopsItOnceItsOut(t *testing.T) {
	f := newFixture(t)
	d, _ := serveLife(t, f)
	if code := f.run("-S", "unix:///tmp/rx.sock", "up"); code != 0 {
		t.Fatalf("up: %d %s", code, f.err)
	}
	d.set("backend", state.Stopped)
	if code := f.run("remove", "backend"); code != 0 {
		t.Fatalf("remove: %d %s", code, f.err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.Contains(d.calls, "stop backend") {
		t.Errorf("the daemon was asked for %q", d.calls)
	}
}

// A daemon that's slow to answer (24 s, on a busy laptop) is waited for, by
// the command that started it and by one that comes meanwhile; one that
// never answers is given up on, saying where to look.
func TestStartDaemonWaitsForASlowOne(t *testing.T) {
	was := heldDaemon
	t.Cleanup(func() { heldDaemon = was })
	for _, c := range []struct {
		name    string
		held    bool // another command started it
		answers time.Duration
		err     string
	}{
		{"started here", false, 24 * time.Second, ""},
		{"started by another command", true, 24 * time.Second, ""},
		{"started here, never answers", false, time.Hour, "no answer after 45s: see "},
		{"another's, never answers", true, time.Hour, "hasn't answered for 45s: see "},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				began, spawned := time.Now(), 0
				heldDaemon = func(string) bool { return c.held }
				end := make(chan struct{})
				defer close(end)
				spawn := func(string, []string) (func() error, error) {
					spawned++
					return func() error { <-end; return nil }, nil
				}
				dial := func(context.Context, string) (registry.Source, error) {
					if time.Since(began) < c.answers {
						return nil, errors.New("no socket yet")
					}
					return nil, nil
				}
				err := startDaemon(t.Context(), dir, "", spawn, dial)
				if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
					t.Errorf("after %v: %v, want %q", time.Since(began), err, c.err)
				}
				if want := map[bool]int{false: 1, true: 0}[c.held]; spawned != want {
					t.Errorf("started %d daemons, want %d", spawned, want)
				}
			})
		})
	}
}

// agentyard stop reaches an agent mesh.yaml has no more, which runs until it's
// stopped.
func TestStopARemovedAgent(t *testing.T) {
	f := newFixture(t)
	serveLife(t, f)
	if code := f.run("-S", "unix:///tmp/rx.sock", "up"); code != 0 {
		t.Fatalf("up: %d %s", code, f.err)
	}
	// One that mesh.yaml has no more, which the daemon still runs, is stopped.
	if code := f.run("stop", "gone"); code != 0 || !strings.HasPrefix(f.out.String(), "gone: stopped (mesh.yaml has it no more") {
		t.Errorf("stop of a removed agent: %d %q %q", code, f.out, f.err)
	}
	if code := f.run("stop", "nobody"); code != 1 || !strings.Contains(f.err.String(), `no agent "nobody" (agents:`) {
		t.Errorf("stop of nobody: %d %q", code, f.err)
	}
}
