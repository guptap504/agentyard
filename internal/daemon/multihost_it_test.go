package daemon

// TestITMultiHost runs two real daemons, homes A ("a") and B ("b"), in
// this process on fake VM/Rex/harness drivers, linked over real ssh to a
// private user-level sshd on 127.0.0.1 (scratch keys; nothing in ~/.ssh is
// read or written). A's agent x sends tasks to y@b. It shows a reply, a
// link drop mid-task with the reply delivered after the reconnect, a
// cancel and a kill across hosts, open of a remote agent, and list and
// status on both sides through the real CLI. It needs AGENTYARD_IT=1 and
// /usr/sbin/sshd; it makes no VMs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

func TestITMultiHost(t *testing.T) {
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("multi-host test: set AGENTYARD_IT=1 to run it (a private sshd on 127.0.0.1)")
	}
	if _, err := os.Stat("/usr/sbin/sshd"); err != nil {
		t.Skip("no /usr/sbin/sshd")
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	tmp := testkit.ShortDir(t)
	homeA, homeB := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for _, d := range []string{homeA, homeB} {
		os.MkdirAll(d, 0o700)
	}

	// The agentyard B's sshd runs (link --stdio), built here, not in bin/.
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Join(filepath.Dir(file), "../..")
	exe := filepath.Join(tmp, "agentyard")
	if out, err := exec.Command("go", "build", "-o", exe, filepath.Join(repo, "cmd", "agentyard")).CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	sshArgs, port := privateSSHD(t, tmp, u.Username)

	// Exit 3 with a link_error line when no daemon runs on the far side.
	{
		cmd := exec.Command("ssh", append(append([]string{"-T", "-p", port}, sshArgs...), u.Username+"@127.0.0.1", exe+" link --stdio --home "+filepath.Join(tmp, "nobody"))...)
		cmd.Stdin = strings.NewReader("")
		out, err := cmd.Output()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 3 || !strings.Contains(string(out), `"method":"link_error"`) {
			t.Fatalf("link --stdio with no daemon: %v %q", err, out)
		}
		t.Logf("no daemon over ssh: exit %d, stdout %q", ee.ExitCode(), out)
	}

	// The project repos.
	for _, p := range []string{"x", "y"} {
		gitInit(t, filepath.Join(tmp, "repo", p))
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var sargs []string
	for _, a := range sshArgs {
		sargs = append(sargs, q(a))
	}
	meshA := fmt.Sprintf(`self: a
hosts:
  b:
    url: ssh://%s@127.0.0.1:%s
    agentyard: %s
    home: %s
    autostart: false
    ssh_args: [%s]
projects:
  x: { path: %s }
  y: { host: b }
peers:
  x: [y@b]
`, u.Username, port, exe, homeB, strings.Join(sargs, ", "), filepath.Join(tmp, "repo", "x"))
	meshB := fmt.Sprintf(`self: b
hosts:
  a: {}
projects:
  y: { path: %s, description: "Trains the model." }
  x: { host: a }
peers:
  x@a: [y]
  y: [x@a]
`, filepath.Join(tmp, "repo", "y"))
	os.WriteFile(filepath.Join(homeA, "mesh.yaml"), []byte(meshA), 0o600)
	os.WriteFile(filepath.Join(homeB, "mesh.yaml"), []byte(meshB), 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// A's link dials through this: the test can hold the network down.
	var netDown atomic.Bool
	dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
		if netDown.Load() {
			return nil, errors.New("test: the network is down")
		}
		return link.SSH(ctx, h)
	}
	a := startTestDaemon(t, ctx, tmp, homeA, LinkOptions{Dial: dial, BackoffMax: 300 * time.Millisecond})
	b := startTestDaemon(t, ctx, tmp, homeB, LinkOptions{})

	cli := func(home string, args ...string) string {
		cmd := exec.Command(exe, args...)
		cmd.Env = append(os.Environ(), "AGENTYARD_HOME="+home, "NO_COLOR=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("agentyard %s: %v", strings.Join(args, " "), err)
		}
		return string(out)
	}
	linkUp := func(d *Daemon, host string) bool {
		for _, l := range d.Links() {
			if l.Host == host {
				return l.Up
			}
		}
		return false
	}
	waitUntil(t, "the link a→b", 20*time.Second, func() bool { return linkUp(a.d, "b") && linkUp(b.d, "a") })
	if err := a.d.Broker.Up("x"); err != nil {
		t.Fatal(err)
	}
	if err := b.d.Broker.Up("y"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "y@b idle on A", 15*time.Second, func() bool {
		live, _ := a.d.Broker.Live(ctx)
		return live["y@b"].State == "idle" && live["x"].State == "idle"
	})
	t.Logf("A: agentyard list\n%s", cli(homeA, "list", "--format", "table"))
	t.Logf("A: agentyard status\n%s", cli(homeA, "status"))

	// 1. A task and its reply.
	send := func(msg string, wait bool) (*callResult, string) {
		raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": msg, "wait": wait})
		r := &callResult{done: make(chan struct{})}
		go func() {
			defer close(r.done)
			res, err := a.d.Broker.Call(ctx, "x", wire.MethodSendTask, raw, func(p wire.ProgressParams) {
				r.mu.Lock()
				r.progress = append(r.progress, p.Message)
				r.mu.Unlock()
			})
			r.err = err
			r.res, _ = json.Marshal(res)
		}()
		return r, ""
	}
	start := time.Now()
	c1, _ := send("Report the loss.", true)
	m := c1.wait(t, 20*time.Second)
	if m["status"] != wire.TaskCompleted || !strings.HasPrefix(m["summary"].(string), "y did it") {
		t.Fatalf("task 1: %v", m)
	}
	t.Logf("task 1: x → y@b in %s: %s, %q; progress %q", time.Since(start).Round(time.Millisecond), m["status"], m["summary"], c1.messages())

	// 2. The link drops mid-task; the reply arrives after the reconnect.
	b.agents.holdOn("y", true)
	c2, _ := send("Train for an hour.", true)
	waitUntil(t, "y working on task 2", 10*time.Second, func() bool { return b.agents.heldCount("y") == 1 })
	waitUntil(t, "B's progress for task 2", 10*time.Second, func() bool {
		return slices.ContainsFunc(c2.messages(), func(s string) bool { return strings.Contains(s, "y@b: working") })
	})
	netDown.Store(true)
	if out, err := exec.Command("pkill", "-KILL", "-f", "^ssh .*"+regexp.QuoteMeta(homeB)).CombinedOutput(); err != nil {
		t.Fatalf("pkill ssh: %v %s", err, out)
	}
	waitUntil(t, "A to see the link down", 10*time.Second, func() bool { return !linkUp(a.d, "b") })
	waitUntil(t, "the down progress", 10*time.Second, func() bool {
		return slices.ContainsFunc(c2.messages(), func(s string) bool { return strings.Contains(s, "link to b is down, reconnecting") })
	})
	b.agents.release("y") // y replies while the link is down: it waits in B's outbox
	waitUntil(t, "B's outbox to hold the reply", 10*time.Second, func() bool {
		for _, l := range b.d.Links() {
			if l.Host == "a" && l.Outbox > 0 {
				return true
			}
		}
		return false
	})
	t.Logf("A: agentyard status, link down\n%s", cli(homeA, "status"))
	t.Logf("B: agentyard status, link down, the reply queued\n%s", cli(homeB, "status"))
	t.Logf("A: agentyard list, link down\n%s", cli(homeA, "list", "--format", "table"))
	if c2.returned() {
		t.Fatal("task 2's call returned while the link was down")
	}
	netDown.Store(false)
	m = c2.wait(t, 30*time.Second)
	if m["status"] != wire.TaskCompleted {
		t.Fatalf("task 2: %v", m)
	}
	t.Logf("task 2 after the reconnect: %s %q; progress %q", m["status"], m["summary"], c2.messages())

	// 3. A cancel across hosts.
	b.agents.holdOn("y", true)
	c3, _ := send("Sweep the hyperparameters.", false)
	m3 := c3.wait(t, 10*time.Second)
	id3 := m3["task_id"].(string)
	waitUntil(t, "y working on task 3", 10*time.Second, func() bool { return b.agents.heldCount("y") == 1 })
	raw, _ := json.Marshal(map[string]any{"task_id": id3})
	if _, err := a.d.Broker.Call(ctx, "x", wire.MethodCancelTask, raw, nil); err != nil {
		t.Fatal(err)
	}
	var bTask wire.Task
	waitUntil(t, "B's task cancelled", 10*time.Second, func() bool {
		for _, tk := range b.d.Broker.Tasks() {
			if tk.From == "x@a" && tk.Status == wire.TaskCanceled {
				bTask = tk
				return true
			}
		}
		return false
	})
	b.agents.release("y") // its turn ends; the cancel notice is typed at its next idle
	waitUntil(t, "y told of the cancel", 10*time.Second, func() bool { return b.agents.sawCancel("y") })
	t.Logf("task 3: cancelled on A (%s), and on B as %s from %s (status %s); y got %q", id3, bTask.TaskID, bTask.From, bTask.Status, lastPrompt(b.agents.promptsOf("y")))

	// 4. agentyard kill on A reaches B.
	b.agents.holdOn("y", true)
	c4, _ := send("Run the long eval.", false)
	m4 := c4.wait(t, 10*time.Second)
	waitUntil(t, "y working on task 4", 10*time.Second, func() bool { return b.agents.heldCount("y") == 1 })
	tr := ""
	for _, tk := range a.d.Broker.Tasks() {
		if tk.TaskID == m4["task_id"] {
			tr = tk.Trace
		}
	}
	t.Logf("A: agentyard kill %s\n%s", tr, cli(homeA, "kill", tr))
	waitUntil(t, "B's task killed", 10*time.Second, func() bool {
		for _, tk := range b.d.Broker.Tasks() {
			if tk.Trace == tr+"@a" && tk.Status == wire.TaskCanceled {
				return true
			}
		}
		return false
	})
	b.agents.release("y")

	// 5. open of the remote agent: B's daemon opens it on B's Rex server.
	t.Logf("A: agentyard open --no-focus y@b\n%s", cli(homeA, "open", "--no-focus", "y@b"))

	waitUntil(t, "y idle again on A", 15*time.Second, func() bool {
		live, _ := a.d.Broker.Live(ctx)
		return live["y@b"].State == "idle"
	})
	t.Logf("A: agentyard list\n%s", cli(homeA, "list", "--format", "table"))
	t.Logf("A: agentyard list --json --host b\n%s", cli(homeA, "list", "--json", "--host", "b"))
	t.Logf("A: agentyard status\n%s", cli(homeA, "status"))
	t.Logf("B: agentyard list\n%s", cli(homeB, "list", "--format", "table"))
	t.Logf("B: agentyard status\n%s", cli(homeB, "status"))
	if prompts := b.agents.promptsOf("y"); len(prompts) < 4 {
		t.Errorf("y's prompts: %q", prompts)
	}
	logs := a.log.String() + b.log.String()
	for _, want := range []string{"links: task from x@a for y", "links: completed from b"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the logs lack %q", want)
		}
	}
	if testing.Verbose() {
		t.Logf("A's log:\n%s", tail(a.log.String(), 40))
		t.Logf("B's log:\n%s", tail(b.log.String(), 40))
	}
}

func lastPrompt(p []string) string {
	if len(p) == 0 {
		return ""
	}
	s, _, _ := strings.Cut(p[len(p)-1], "\n")
	return s
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

func waitUntil(t *testing.T, what string, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func gitInit(t *testing.T, dir string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"commit", "-qm", "base"}} {
		testkit.Git(t, dir, args...)
	}
}

// privateSSHD runs sshd as this user on a free 127.0.0.1 port with scratch
// keys (P7's setup), killed when the test ends. It returns the ssh options
// that reach it without ~/.ssh or the ssh-agent.
func privateSSHD(t *testing.T, dir, username string) ([]string, string) {
	t.Helper()
	sd := filepath.Join(dir, "sshd")
	os.MkdirAll(sd, 0o700)
	for _, k := range []string{"hostkey", "id"} {
		if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(sd, k)).CombinedOutput(); err != nil {
			t.Fatalf("ssh-keygen: %v %s", err, out)
		}
	}
	pub, _ := os.ReadFile(filepath.Join(sd, "id.pub"))
	os.WriteFile(filepath.Join(sd, "authorized_keys"), pub, 0o600)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	conf := fmt.Sprintf(`Port %s
ListenAddress 127.0.0.1
HostKey %s/hostkey
PidFile %s/sshd.pid
AuthorizedKeysFile %s/authorized_keys
UsePAM no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
StrictModes no
AllowUsers %s
LogLevel VERBOSE
`, port, sd, sd, sd, username)
	os.WriteFile(filepath.Join(sd, "sshd_config"), []byte(conf), 0o600)
	logf, _ := os.Create(filepath.Join(sd, "sshd.log"))
	cmd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", filepath.Join(sd, "sshd_config"))
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			cmd.Process.Kill()
		}
		logf.Close()
		// Its per-connection children too (the remote link --stdio ends with them).
		exec.Command("pkill", "-f", "sshd-session.*"+username+"@notty").Run()
		t.Logf("sshd on 127.0.0.1:%s stopped", port)
	})
	args := []string{"-F", "/dev/null", "-i", filepath.Join(sd, "id"), "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-o", "UserKnownHostsFile=" + filepath.Join(sd, "known_hosts"), "-o", "StrictHostKeyChecking=accept-new", "-o", "BatchMode=yes"}
	waitUntil(t, "sshd", 10*time.Second, func() bool {
		c, err := net.Dial("tcp", "127.0.0.1:"+port)
		if err == nil {
			c.Close()
		}
		return err == nil
	})
	return args, port
}

type testDaemon struct {
	d      *Daemon
	log    *syncBuffer
	agents *autoAgents
	ended  chan struct{} // closed once Run returned
}

// startTestDaemon runs a daemon on home with fake drivers and auto-playing
// agents, until the test ends.
func startTestDaemon(t *testing.T, ctx context.Context, tmp, home string, lo LinkOptions) *testDaemon {
	t.Helper()
	return startTestDaemonWith(t, ctx, tmp, home, lo, func(*Options) {}, fake.NewRex())
}

// startTestDaemonWith is startTestDaemon with set's changes to its options.
func startTestDaemonWith(t *testing.T, ctx context.Context, tmp, home string, lo LinkOptions, set func(*Options), rex *fake.Rex) *testDaemon {
	t.Helper()
	guest := filepath.Join(tmp, "guest-agentyard")
	os.WriteFile(guest, []byte("#!/bin/sh\n"), 0o755)
	m, err := config.LoadMesh(config.MeshFile(home), tmp)
	if err != nil {
		t.Fatal(err)
	}
	specs, err := spec.ResolveAll(m)
	if err != nil {
		t.Fatal(err)
	}
	tpl := fake.NewTemplates()
	for _, s := range specs {
		if s.Local() {
			tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
		}
	}
	td := &testDaemon{log: &syncBuffer{}, ended: make(chan struct{})}
	ready := make(chan *Daemon, 1)
	td.agents = &autoAgents{t: t, ctx: ctx, rex: rex, blocks: map[string]string{}, hold: map[string]bool{}, held: map[string][]chan struct{}{}, prompts: map[string][]string{}, up: make(chan struct{})}
	t.Cleanup(func() {
		td.agents.mu.Lock()
		td.agents.over = true
		td.agents.mu.Unlock()
	})
	rex.OnLaunch = td.agents.onLaunch
	rex.OnWrite = td.agents.onWrite
	dctx, dcancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		o := Options{
			Dir: home, UserHome: tmp, GuestBinary: guest, Log: td.log, Getenv: testGetenv(home),
			Drivers: &Drivers{VM: fake.NewVM(), Rex: rex, Templates: tpl, Harness: &fake.Harness{}},
			Link:    lo,
			Manage:  testManage,
			Started: func(d *Daemon) {
				td.agents.b = d
				close(td.agents.up)
				ready <- d
			},
		}
		set(&o)
		err := Run(dctx, o)
		close(td.ended)
		done <- err
	}()
	select {
	case td.d = <-ready:
	case err := <-done:
		t.Fatalf("daemon %s: %v\n%s", home, err, td.log)
	case <-time.After(20 * time.Second):
		t.Fatalf("daemon %s didn't start\n%s", home, td.log)
	}
	t.Cleanup(func() {
		dcancel()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			buf := make([]byte, 4<<20)
			t.Errorf("daemon %s didn't stop\n%s\n%s", home, td.log, buf[:runtime.Stack(buf, true)])
		}
	})
	return td
}

// autoAgents plays Claude Code in every agent block of one daemon, in
// real time: SessionStart at launch, then for each pasted task a turn
// that replies with a2a_reply (at once, or when the test releases it).
type autoAgents struct {
	t       *testing.T
	ctx     context.Context
	b       *Daemon
	rex     *fake.Rex
	mu      sync.Mutex
	blocks  map[string]string // block → agent
	hold    map[string]bool
	held    map[string][]chan struct{}
	prompts map[string][]string
	cancels map[string]int
	over    bool          // the test has ended
	up      chan struct{} // closed once b is set: a task that waited starts its agent before
}

var envelope = regexp.MustCompile(`^\[a2a(?: (cancel|reply))? · from (\S+) · task (t-\d+)\]`)

func (g *autoAgents) onLaunch(l fake.Launch) {
	if !slices.Contains(l.Argv, "claude") {
		return
	}
	name := ""
	for i := 0; i+1 < len(l.Argv); i++ {
		if l.Argv[i] == "--name" {
			name = testkit.AgentOfVM(l.Argv[i+1])
		}
	}
	g.mu.Lock()
	g.blocks[l.Block.ID] = name
	g.mu.Unlock()
	last := l.Argv[len(l.Argv)-1]
	go func() {
		time.Sleep(300 * time.Millisecond)
		g.hook(name, "SessionStart", map[string]any{"source": "startup", "session_id": "s-" + name})
		g.rex.Status(l.Block.ID, "idle", "")
		if strings.HasPrefix(last, "[a2a") {
			time.Sleep(100 * time.Millisecond)
			g.turn(name, l.Block.ID, last)
		}
	}()
}

func (g *autoAgents) onWrite(block, data string) {
	text, ok := strings.CutPrefix(data, "\x1b[200~")
	if !ok {
		return
	}
	text, _ = strings.CutSuffix(text, "\x1b[201~\r")
	g.mu.Lock()
	name := g.blocks[block]
	g.mu.Unlock()
	if name == "" {
		return
	}
	go g.turn(name, block, text)
}

// turn is one prompt: working, UserPromptSubmit, the reply for a task,
// then Stop and done.
func (g *autoAgents) turn(name, block, text string) {
	time.Sleep(20 * time.Millisecond)
	g.rex.Status(block, "working", "")
	g.hook(name, "UserPromptSubmit", map[string]any{"prompt": text})
	g.mu.Lock()
	g.prompts[name] = append(g.prompts[name], text)
	g.mu.Unlock()
	if mm := envelope.FindStringSubmatch(text); mm != nil && mm[1] == "" {
		g.mu.Lock()
		var wait chan struct{}
		if g.hold[name] {
			wait = make(chan struct{})
			g.held[name] = append(g.held[name], wait)
		}
		g.mu.Unlock()
		if wait != nil {
			select {
			case <-wait:
			case <-g.ctx.Done():
				return
			}
		} else {
			time.Sleep(300 * time.Millisecond)
		}
		raw, _ := json.Marshal(map[string]any{"task_id": mm[3], "summary": name + " did it: " + mm[3]})
		if _, err := g.daemon().Broker.Call(g.ctx, name, wire.MethodReply, raw, nil); err != nil {
			g.logf("%s: a2a_reply %s: %v", name, mm[3], err) // a cancelled task refuses it
		}
	} else if mm != nil && mm[1] == "cancel" {
		g.mu.Lock()
		if g.cancels == nil {
			g.cancels = map[string]int{}
		}
		g.cancels[name]++
		g.mu.Unlock()
	}
	time.Sleep(50 * time.Millisecond)
	g.hook(name, "Stop", map[string]any{"background_tasks": []any{}})
	time.Sleep(10 * time.Millisecond)
	g.rex.Status(block, "done", "")
}

func (g *autoAgents) daemon() *Daemon {
	<-g.up
	return g.b
}

func (g *autoAgents) hook(name, event string, input map[string]any) {
	raw, _ := json.Marshal(input)
	if _, err := g.daemon().Broker.Hook(name, wire.HookParams{Event: event, Input: raw}, time.Now()); err != nil {
		g.logf("hook %s %s: %v", name, event, err)
	}
}

// logf is the test's Logf until it ends: a turn may outlast it.
func (g *autoAgents) logf(format string, args ...any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.over {
		g.t.Logf(format, args...)
	}
}

func (g *autoAgents) holdOn(name string, on bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold[name] = on
}

func (g *autoAgents) heldCount(name string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.held[name])
}

func (g *autoAgents) release(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hold[name] = false
	for _, c := range g.held[name] {
		close(c)
	}
	g.held[name] = nil
}

func (g *autoAgents) sawCancel(name string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cancels[name] > 0
}

func (g *autoAgents) promptsOf(name string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.prompts[name])
}

// callResult is a tool call running in its own goroutine.
type callResult struct {
	done     chan struct{}
	res      json.RawMessage
	err      error
	mu       sync.Mutex
	progress []string
}

func (r *callResult) wait(t *testing.T, d time.Duration) map[string]any {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(d):
		t.Fatalf("the call didn't return; progress %q", r.messages())
	}
	if r.err != nil {
		t.Fatalf("call: %v", r.err)
	}
	var m map[string]any
	_ = json.Unmarshal(r.res, &m)
	return m
}

func (r *callResult) returned() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *callResult) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.progress)
}

// testGetenv points a test daemon's Claude login at <home>/test-token
// when the test wrote one, so no test reads the Keychain.
func testGetenv(home string) func(string) string {
	return func(k string) string {
		if p := filepath.Join(home, "test-token"); k == "AGENTYARD_CLAUDE_TOKEN_FILE" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		return ""
	}
}
