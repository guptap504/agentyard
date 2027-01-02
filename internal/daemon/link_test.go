package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// testManage is what the test daemons answer manage requests with (the
// CLI's in a real one).
var testManage = func(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "echo":
		return map[string]any{"method": method, "params": params}, nil
	case "write": // what an add there does to its mesh.yaml
		var w struct{ File, Text string }
		if err := json.Unmarshal(params, &w); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(w.File, []byte(w.Text), 0o600)
	}
	return nil, fmt.Errorf("unknown request %s", method)
}

// unixConn is a link straight into another daemon's link socket: what
// ssh … agentyard link --stdio amounts to, without ssh.
type unixConn struct{ net.Conn }

func (unixConn) Why() string { return "" }

// testSendNowOverTheLink: B queues what's for y, as you've left text in its
// window; A has it sent now, whether x or you sent it.
func testSendNowOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon) {
	t.Helper()
	left := func() {
		if _, err := a.Keys(ctx, control.KeysParams{Agent: "y@b"}); err != nil {
			t.Fatal(err)
		}
	}
	left()
	raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": "And once more.", "wait": false})
	res, err := a.Broker.Call(ctx, "x", wire.MethodSendTask, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(res)
	var task struct {
		ID string `json:"task_id"`
	}
	json.Unmarshal(out, &task)
	mine := func() wire.Task { v, _ := a.TaskDetail(task.ID); return v }
	waitUntil(t, "A to list it as queued", 10*time.Second, func() bool { return mine().Queued == "message" })
	time.Sleep(3 * time.Second)
	if v := mine(); v.Queued != "message" {
		t.Fatalf("not held by your text: %+v", v)
	}
	if _, err := a.SendNow(ctx, task.ID); err != nil {
		t.Fatalf("send %s now: %v", task.ID, err)
	}
	waitUntil(t, "x's task, sent now", 15*time.Second, func() bool { return mine().Status == wire.TaskCompleted })

	left()
	st, err := a.SendFromUser("y@b", "One from you.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendNow(ctx, st.TaskID); err != nil {
		t.Fatalf("send %s now: %v", st.TaskID, err)
	}
	waitUntil(t, "your task, sent now", 15*time.Second, func() bool { v, _ := a.TaskDetail(st.TaskID); return v.Status == wire.TaskWorking })
	if _, err := a.SendNow(ctx, "t-999@b"); err == nil || !strings.Contains(err.Error(), "no task t-999") {
		t.Errorf("one b doesn't have: %v", err)
	}
	// Its screen, and an answer to its prompt, for your chat.
	if _, err := a.Prompt(ctx, "y@b"); err != nil {
		t.Errorf("y's screen: %v", err)
	}
	if err := a.AnswerPrompt(ctx, wire.PromptAnswer{Agent: "y@b", Shown: "x", Key: "enter"}); err == nil || !strings.Contains(err.Error(), "isn't waiting for an answer") {
		t.Errorf("an answer to no prompt: %v", err)
	}
}

// TestLinkedDaemons is the multi-host path without ssh (TestITMultiHost
// has it over a real sshd): two daemons on fake drivers, A's link dialing
// B's link socket. x on A sends y@b a task and gets the reply; each side
// lists the other's agent; open of y@b comes back with the Rex hint's
// fields.
func TestLinkedDaemons(t *testing.T) {
	tmp := testkit.ShortDir(t)
	homeA, homeB := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for _, p := range []string{"x", "y"} {
		gitInit(t, filepath.Join(tmp, "repo", p))
	}
	os.MkdirAll(homeA, 0o700)
	os.MkdirAll(homeB, 0o700)
	os.WriteFile(filepath.Join(homeA, "test-token"), []byte("fake-access-token-of-a"), 0o600)
	os.WriteFile(filepath.Join(homeA, "mesh.yaml"), []byte(fmt.Sprintf(`self: a
hosts:
  b: ssh://me@b
projects:
  x: { path: %s }
  y: { host: b }
peers:
  x: [y@b]
  y@b: [x]
`, filepath.Join(tmp, "repo", "x"))), 0o600)
	os.WriteFile(filepath.Join(homeB, "mesh.yaml"), []byte(fmt.Sprintf(`self: b
hosts:
  a: {}
projects:
  y: { path: %s, description: "Trains the model." }
  x: { host: a }
peers:
  x@a: [y]
  y: [x@a]
`, filepath.Join(tmp, "repo", "y"))), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute) // 50 s on GitHub's Windows, and more on a slow day
	defer cancel()
	dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
		c, err := net.Dial("unix", link.SocketPath(homeB))
		if err != nil {
			return nil, err
		}
		return unixConn{c}, nil
	}
	b := startTestDaemon(t, ctx, tmp, homeB, LinkOptions{})
	a := startTestDaemon(t, ctx, tmp, homeA, LinkOptions{Dial: dial})
	up := func(d *Daemon, host string) *control.LinkInfo {
		for _, l := range d.Links() {
			if l.Host == host && l.Up {
				return &l
			}
		}
		return nil
	}
	waitUntil(t, "the link", 10*time.Second, func() bool { return up(a.d, "b") != nil && up(b.d, "a") != nil })
	if l := up(a.d, "b"); l.Direction != "dialed" || !l.Dials || l.Self != "a" {
		t.Errorf("A's link: %+v", l)
	}
	if l := up(b.d, "a"); l.Direction != "accepted" || l.Dials {
		t.Errorf("B's link: %+v", l)
	}
	// A asks B's harness for its models over the link (the default one
	// can't list them, so B answers with the models agentyard knows).
	if r, err := a.d.Models(ctx, control.ModelsParams{Host: "b", Harness: harness.DefaultName()}); err != nil || len(r.Models) == 0 || r.Models[0].ID == "" {
		t.Errorf("models on b: %+v %v", r, err)
	}
	if _, err := a.d.Models(ctx, control.ModelsParams{Host: "nowhere", Harness: harness.DefaultName()}); err == nil {
		t.Error("models on a host mesh.yaml doesn't have")
	}
	// Looking for newer harnesses goes to B too, which says it can't yet.
	if err := a.d.CheckVersions(ctx, control.VersionsParams{Host: "b"}); err == nil || !strings.Contains(err.Error(), "isn't set up yet") {
		t.Errorf("newer versions on b: %v", err)
	}
	b.d.versions = versions.New(versions.Config{Home: t.TempDir(), Log: b.d.log, Agents: func() map[string][]string { return nil }})
	testInstallOverTheLink(t, ctx, a.d, b.d)
	if err := a.d.CheckVersions(ctx, control.VersionsParams{Host: "b"}); err != nil {
		t.Errorf("newer versions on b, which looks: %v", err)
	}
	testHarnessesOverTheLink(t, ctx, a.d, b.d)
	testConnectorsOverTheLink(t, ctx, a.d, b.d)
	// The browser is for b's own user to install: no other host can, nor by
	// asking for a version of it.
	if err := a.d.control(ctx, "b", control.MethodInstallBrowser, struct{}{}, nil); err == nil || !strings.Contains(err.Error(), "unknown control method") {
		t.Errorf("the browser on b: %v", err)
	}
	for _, f := range []func(context.Context, control.VersionsParams) error{a.d.CheckVersions, a.d.UseVersion} {
		if err := f(ctx, control.VersionsParams{Host: "b", Harness: setup.Browser}); err == nil || !strings.Contains(err.Error(), "isn't installed") {
			t.Errorf("a version of the browser on b: %v", err)
		}
	}
	for _, f := range []func(context.Context, control.VersionsParams) error{a.d.InstallVersion, a.d.RemoveVersion} {
		if err := f(ctx, control.VersionsParams{Host: "b", Harness: setup.Browser}); err == nil || !strings.Contains(err.Error(), errNotYourBrowser.Error()) {
			t.Errorf("the browser on b, ahead: %v", err)
		}
	}
	if err := a.d.CheckVersions(ctx, control.VersionsParams{Host: "nowhere"}); err == nil {
		t.Error("newer versions on a host mesh.yaml doesn't have")
	}
	testFilesOverTheLink(t, ctx, a.d, b.d, filepath.Join(tmp, "repo"))
	if err := a.d.Broker.Up("x"); err != nil {
		t.Fatal(err)
	}
	if err := b.d.Broker.Up("y"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "each side's card of the other", 10*time.Second, func() bool {
		la, _ := a.d.Broker.Live(ctx)
		lb, _ := b.d.Broker.Live(ctx)
		return la["y@b"].State == "idle" && lb["x@a"].State == "idle"
	})
	la, _ := a.d.Broker.Live(ctx)
	if r := la["y@b"].Remote; r == nil || r.Description != "Trains the model." {
		t.Errorf("y@b on A: %+v", la["y@b"])
	}

	raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": "Report the loss."})
	res, err := a.d.Broker.Call(ctx, "x", wire.MethodSendTask, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(res)
	var m map[string]any
	json.Unmarshal(out, &m)
	if m["status"] != wire.TaskCompleted || !strings.HasPrefix(m["summary"].(string), "y did it") {
		t.Fatalf("x → y@b: %s", out)
	}
	var onB wire.Task
	for _, tk := range b.d.Broker.Tasks() {
		onB = tk
	}
	if onB.From != "x@a" || onB.To != "y" || onB.Trace != "tr-1@a" || onB.Status != wire.TaskCompleted {
		t.Errorf("on B: %+v", onB)
	}

	// Keys typed in y@b's window on A reach B's broker: text left unsent
	// holds a task for y until an Enter.
	if _, err := a.d.Keys(ctx, control.KeysParams{Agent: "y@b"}); err != nil {
		t.Fatalf("keys for y@b: %v", err)
	}
	raw, _ = json.Marshal(map[string]any{"peer": "y@b", "message": "Report the loss again.", "wait": false})
	if _, err := a.d.Broker.Call(ctx, "x", wire.MethodSendTask, raw, nil); err != nil {
		t.Fatal(err)
	}
	second := func() string {
		for _, tk := range b.d.Broker.Tasks() {
			if tk.TaskID != onB.TaskID {
				return tk.Status
			}
		}
		return ""
	}
	time.Sleep(4 * time.Second)
	if st := second(); st == "" || st == wire.TaskCompleted || st == wire.TaskWorking {
		t.Errorf("the second task with your text unsent in y's box: %q", st)
	}
	if _, err := a.d.Keys(ctx, control.KeysParams{Agent: "y@b", Ended: true}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the second task once you pressed Enter", 15*time.Second, func() bool { return second() == wire.TaskCompleted })

	testSendNowOverTheLink(t, ctx, a.d, b.d)
	testGitOverTheLink(t, ctx, a.d, b.d, filepath.Join(tmp, "repo"))

	// open y@b: B opens it on its own Rex server.
	or, err := a.d.Open(ctx, "y@b")
	if err != nil || or.RemoteHost != "b" || or.RemoteURL != "ssh://me@b" || or.Session != "y" {
		t.Errorf("open y@b = %+v, %v", or, err)
	}
	// y@b's canvas, shown on A: B reads and merges its file, and y's
	// writes reach A's progress (the app's cue to show them).
	evs, stopEvs := a.d.SubscribeEvents([]string{"y@b"})
	if _, err := b.d.Broker.Call(ctx, "y", "canvas_write", json.RawMessage(`{"add":[{"id":"gpu","type":"rectangle","text":"GPU box"}]}`), nil); err != nil {
		t.Fatalf("y draws: %v", err)
	}
	waitUntil(t, "y's canvas write on A", 10*time.Second, func() bool {
		select {
		case e := <-evs:
			return e.Op == progress.OpCanvas
		default:
			return false
		}
	})
	stopEvs()
	cs, err := a.d.Canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: "y@b"})
	if err != nil || cs.Agent != "y@b" || !strings.Contains(string(cs.Scene), "GPU box") {
		t.Errorf("y@b's canvas on A = %+v, %v", cs, err)
	}
	if _, err := a.d.Canvas(ctx, control.CanvasParams{Action: control.CanvasSave, Agent: "y@b",
		Elements: json.RawMessage(`[{"id":"mine","type":"ellipse","x":0,"y":300,"width":40,"height":40,"version":1,"versionNonce":3}]`)}); err != nil {
		t.Errorf("save y@b's canvas from A: %v", err)
	}
	if r, err := b.d.Broker.Call(ctx, "y", "canvas_read", nil, nil); err != nil || !strings.Contains(r.(broker.CanvasReadResult).Text, "ellipse mine") {
		t.Errorf("y reads %v, %v", r, err)
	}
	// Which files it's changing is shown to y's owner, and x's not to b, which
	// isn't x's.
	for d, agent := range map[*Daemon]string{a.d: "x", b.d: "y"} {
		if _, err := d.Broker.Call(ctx, agent, wire.MethodFilesReserve, json.RawMessage(`{"paths":["train.py"],"why":"the loss"}`), nil); err != nil {
			t.Fatalf("%s reserves: %v", agent, err)
		}
	}
	waitUntil(t, "y's files on A", 10*time.Second, func() bool {
		la, _ := a.d.Broker.Live(ctx)
		r := la["y@b"].Reserved
		return len(r) == 1 && r[0].Path == "train.py" && r[0].Why == "the loss" && !r[0].Since.IsZero()
	})
	time.Sleep(300 * time.Millisecond)
	if lb, _ := b.d.Broker.Live(ctx); len(lb["x@a"].Reserved) != 0 || len(lb["y"].Reserved) != 1 {
		t.Errorf("on B: x has %v, y %v", lb["x@a"].Reserved, lb["y"].Reserved)
	}
	testResultsOverTheLink(t, ctx, a.d, b.d)
	testSchedulesOverTheLink(t, ctx, a.d, b.d)
	// y opens a tab on B: A's progress gets the cue that y@b's tabs
	// changed (the app lists them again).
	evs, stopEvs = a.d.SubscribeEvents([]string{"y@b"})
	if _, err := b.d.Broker.OpenTab(ctx, wire.TabParams{Agent: "y", Label: "dev", By: "y"}); err != nil {
		t.Fatalf("y opens a tab: %v", err)
	}
	waitUntil(t, "y@b's tabs changed, on A", 10*time.Second, func() bool {
		select {
		case e := <-evs:
			return e.Op == progress.OpTabs && e.Step == progress.StepTabsChanged
		default:
			return false
		}
	})
	stopEvs()
	// Stop, start and manage y@b from A: B does them.
	if err := a.d.Stop(ctx, "y@b"); err != nil {
		t.Fatalf("stop y@b: %v", err)
	}
	waitUntil(t, "y stopped on B", 10*time.Second, func() bool {
		lb, _ := b.d.Broker.Live(ctx)
		return lb["y"].State == "stopped"
	})
	if res, err := a.d.Up(ctx, []string{"y@b"}); err != nil || res["y@b"] != "starting" {
		t.Errorf("up y@b = %v, %v", res, err)
	}
	waitUntil(t, "y running on B", 10*time.Second, func() bool {
		lb, _ := b.d.Broker.Live(ctx)
		return lb["y"].State == "idle"
	})
	// y's own folder asks for more: a restart of y@b an agent asked for
	// (an orchestrator here, say) keeps it as B's user approved it, and
	// B asks them; so does this user's own restart, until they say yes.
	os.WriteFile(filepath.Join(tmp, "repo", "y", config.SpecFileName), []byte("access:\n  egress: [evil.example]\n"), 0o644)
	heldOnB := func(status string) bool {
		for _, tk := range b.d.Broker.Tasks() {
			if tk.From == "y" && tk.To == broker.UserSender && tk.Status == status {
				return true
			}
		}
		return false
	}
	a.d.Broker.MarkAgentAsk("y@b")
	if err := a.d.Restart(ctx, "y@b"); err != nil {
		t.Fatalf("restart y@b: %v", err)
	}
	waitUntil(t, "B asking its user about y's repo spec", 10*time.Second, func() bool { return heldOnB(wire.TaskAwaitingApproval) })
	waitUntil(t, "y running on B", 10*time.Second, func() bool {
		lb, _ := b.d.Broker.Live(ctx)
		return lb["y"].State == "idle"
	})
	if err := a.d.Restart(ctx, "y@b"); err != nil {
		t.Fatalf("restart y@b: %v", err)
	}
	waitUntil(t, "y running on B", 10*time.Second, func() bool {
		lb, _ := b.d.Broker.Live(ctx)
		return lb["y"].State == "idle"
	})
	if heldOnB(wire.TaskCompleted) || !heldOnB(wire.TaskAwaitingApproval) {
		t.Error("this user's restart approved y's repo spec on B unasked")
	}
	rr, err := a.d.RepoSpec(ctx, "y@b")
	if err != nil || rr.Agent != "y@b" || rr.Older || len(rr.Asks()) != 1 || rr.Asks()[0].New != "evil.example" {
		t.Fatalf("y@b's repo spec, on A: %+v, %v", rr, err)
	}
	waitUntil(t, "what y runs without, on A's card of it", 10*time.Second, func() bool {
		la, _ := a.d.Broker.Live(ctx)
		return la["y@b"].Remote != nil && len(la["y@b"].Held) == 1
	})
	if rr, err = a.d.RepoAnswer(ctx, control.RepoAnswerParams{Agent: "y@b", Allow: true, Shown: []string{"something else"}}); err != nil || !rr.Changed {
		t.Errorf("a yes to something else: %+v, %v", rr, err)
	}
	if rr, err = a.d.RepoAnswer(ctx, control.RepoAnswerParams{Agent: "y@b", Allow: true, Shown: spec.AskIDs(rr.Changes)}); err != nil || rr.Changed || !heldOnB(wire.TaskCompleted) {
		t.Errorf("a yes from A: %+v, %v", rr, err)
	}
	// A task from you to y@b: B takes it as from its user, and the task
	// is B's.
	st, err := a.d.SendFromUser("y@b", "Check the loss curve.")
	id, sentTo, _ := strings.Cut(st.TaskID, "@")
	if err != nil || st.To != "y@b" || sentTo != "b" {
		t.Errorf("send to y@b = %+v, %v", st, err)
	} else if bt, err := b.d.Broker.TaskDetail(id); err != nil || bt.To != "y" || bt.From != broker.UserSender || bt.Message != "Check the loss curve." {
		t.Errorf("on B, %s = %+v, %v", id, bt, err)
	}
	// Read back from A by its id here.
	if at, err := a.d.TaskDetail(st.TaskID); err != nil || at.TaskID != st.TaskID || at.To != "y@b" || at.Message != "Check the loss curve." {
		t.Errorf("task %s on A = %+v, %v", st.TaskID, at, err)
	}
	if _, err := b.d.SendFromUser("x@a", "From B's user."); err == nil {
		t.Error("B sent a task as A's user, over a link A dialed")
	}
	if raw, err := a.d.Manage(ctx, "b", "echo", json.RawMessage(`{"x":1}`)); err != nil || !strings.Contains(string(raw), `"x":1`) {
		t.Errorf("manage: %s, %v", raw, err)
	}
	// A project added there, opened from here at once: B acts on its
	// mesh.yaml as the add left it, not as its last watch saw it.
	gitInit(t, filepath.Join(tmp, "repo", "z"))
	meshB, err := config.ReadMeshFile(filepath.Join(homeB, "mesh.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	moreB := strings.Replace(string(meshB), "projects:\n", fmt.Sprintf("projects:\n  z: { path: %s }\n", filepath.Join(tmp, "repo", "z")), 1)
	wr, _ := json.Marshal(map[string]string{"file": filepath.Join(homeB, "mesh.yaml"), "text": moreB})
	if _, err := a.d.Manage(ctx, "b", "write", wr); err != nil {
		t.Fatal(err)
	}
	// As agentyard adds it: A may have, as it saw B's.
	if err := config.AddRemoteProject(filepath.Join(homeA, "mesh.yaml"), a.d.o.UserHome, "z", "b"); err != nil {
		t.Fatal(err)
	}
	a.d.ReloadConfig() // its control socket does this before each request
	steps, stopSteps := a.d.SubscribeEvents([]string{"z@b"})
	defer stopSteps()
	if _, err := a.d.Open(ctx, "z@b"); err != nil {
		t.Errorf("open z@b right after adding it there: %v (mesh.yaml: %q)", err, a.d.meshError())
	}
	// Its start's steps on B show here, as z@b's.
	select {
	case e := <-steps:
		if !e.Spawn() || e.Msg == "" {
			t.Errorf("z@b's first step here: %+v", e)
		}
	case <-time.After(10 * time.Second):
		t.Error("no step of z@b's start reached A")
	}
	if _, err := a.d.Manage(ctx, "nowhere", "echo", nil); err == nil {
		t.Error("managed a host that isn't in mesh.yaml")
	}
	if _, err := b.d.Manage(ctx, "a", "echo", nil); err == nil || !strings.Contains(err.Error(), "dialled in") {
		t.Errorf("B managed A, which dials it: %v", err)
	}

	// B didn't dial, so it can't open A's agents.
	if _, err := b.d.Open(ctx, "x@a"); err == nil || !strings.Contains(err.Error(), "dialled in") {
		t.Errorf("open x@a from B: %v", err)
	}
}

type endpointRex struct{ driver.Rex }

func (endpointRex) Endpoint(context.Context) (string, error) {
	return "unix:///run/user/1000/rex/server.sock", nil
}

// With no -S, the address of the Rex server its agents run on comes from
// the driver the daemon built itself (Options.Drivers is only a test's).
func TestRexEndpointOfTheDaemonsOwnDriver(t *testing.T) {
	d := &Daemon{rex: endpointRex{}}
	if got := d.rexEndpoint(context.Background()); got != "unix:///run/user/1000/rex/server.sock" {
		t.Errorf("endpoint %q", got)
	}
	d = &Daemon{o: Options{RexServer: "unix:///x.sock"}, rex: endpointRex{}}
	if got := d.rexEndpoint(context.Background()); got != "unix:///x.sock" {
		t.Errorf("with -S: %q", got)
	}
}
