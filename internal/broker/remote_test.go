package broker

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// remoteMesh has backend here and trainer on devbox, each a peer of the
// other.
const remoteMesh = `
defaults:
  guardrails: { max_hops: 3, max_tasks_per_trace: 5 }
hosts:
  devbox: ssh://me@devbox
projects:
  frontend: { path: $ROOT/frontend }
  backend:  { path: $ROOT/backend }
  trainer:  { host: devbox }
peers:
  backend: [trainer@devbox, frontend]
  frontend: [backend]
  trainer@devbox: [backend]
`

// fakeRemote records what the broker hands the link.
type fakeRemote struct {
	mu         sync.Mutex
	tasks      []RemoteTask
	cancels    []string
	replies    []RemoteReply
	kills      []string
	progress   []string
	fail       error
	failCancel error
}

func (r *fakeRemote) SendTask(host string, t RemoteTask) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fail != nil {
		return r.fail
	}
	r.tasks = append(r.tasks, t)
	return nil
}
func (r *fakeRemote) SendCancel(host, id, why string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failCancel != nil {
		return r.failCancel
	}
	r.cancels = append(r.cancels, host+":"+id)
	return nil
}
func (r *fakeRemote) SendReply(host string, p RemoteReply) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.replies = append(r.replies, p)
	return nil
}
func (r *fakeRemote) SendKill(host, trace string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kills = append(r.kills, host+":"+trace)
	return nil
}
func (r *fakeRemote) SendProgress(host, id, status, msg string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = append(r.progress, id+" "+status+" "+msg)
	return true
}

func (r *fakeRemote) snapshot() fakeRemote {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fakeRemote{tasks: slices.Clone(r.tasks), cancels: slices.Clone(r.cancels), replies: slices.Clone(r.replies), kills: slices.Clone(r.kills), progress: slices.Clone(r.progress)}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second) // a slow machine's, too
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newRemoteHarness(t *testing.T) (*harness, *fakeRemote) {
	h := newHarness(t, withMesh(remoteMesh))
	r := &fakeRemote{}
	h.b.SetRemote(r)
	return h, r
}

func TestRemoteSendAndReply(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)

	// A bare name is a local agent: trainer alone isn't a peer.
	if _, err := h.call("backend", wire.MethodSendTask, map[string]any{"peer": "trainer", "message": "x"}); err == nil || !strings.Contains(err.Error(), "write trainer@devbox") {
		t.Errorf("bare name: %v", err)
	}

	call := h.callAsync("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "Train the model."})
	eventually(t, "the task on the link", func() bool { return len(r.snapshot().tasks) == 1 })
	rt := r.snapshot().tasks[0]
	if rt.To != "trainer" || rt.From != "backend" || rt.Hop != 1 || rt.Trace != "tr-1" || rt.TraceTasks != 1 || rt.Message != "Train the model." {
		t.Errorf("sent %+v", rt)
	}
	call.waitStarted(t)
	h.b.RemoteAcked("devbox", rt.ID, "t-7")
	h.b.RemoteProgress("devbox", rt.ID, wire.TaskWorking, "working (Training…)")
	eventually(t, "the owner's progress", func() bool {
		return slices.ContainsFunc(call.messages(), func(m string) bool { return strings.Contains(m, "working (Training…)") })
	})
	h.b.RemoteLinkChanged("devbox", false)
	eventually(t, "the link-down progress", func() bool {
		return slices.ContainsFunc(call.messages(), func(m string) bool { return strings.Contains(m, "link to devbox is down, reconnecting") })
	})
	if l := h.rlive("trainer@devbox"); l.State != state.Unknown || l.StateReason != state.ReasonLinkDown {
		t.Errorf("trainer@devbox while down: %+v", l)
	}
	h.b.RemoteLinkChanged("devbox", true)
	if err := h.b.RemoteReply("devbox", RemoteReply{TaskID: rt.ID, RemoteID: "t-7", Status: wire.TaskCompleted, Summary: "Loss 0.12.", TraceTasks: 1}); err != nil {
		t.Fatal(err)
	}
	res := call.result(t)
	if res["status"] != wire.TaskCompleted || res["summary"] != "Loss 0.12." {
		t.Errorf("result %v", res)
	}
	// A resend after a reconnect is taken and ignored.
	if err := h.b.RemoteReply("devbox", RemoteReply{TaskID: rt.ID, Status: wire.TaskCompleted, Summary: "again"}); err != nil {
		t.Error(err)
	}
	if k := h.auditKinds(rt.ID); !slices.Contains(k, "sent_remote") || !slices.Contains(k, "acked_remote") || !slices.Contains(k, "replied") {
		t.Errorf("audit %v", k)
	}
}

func TestRemoteRefusalFailsTheTask(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	res := h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "x", "wait": false})
	id, _ := res["task_id"].(string)
	eventually(t, "the task on the link", func() bool { return len(r.snapshot().tasks) == 1 })
	h.b.RemoteFailed("devbox", id, "backend@mac may not message trainer on this host")
	got := h.mustCall("backend", wire.MethodGetTask, map[string]any{"task_id": id})
	if got["status"] != wire.TaskFailed || !strings.Contains(got["error"].(string), "devbox refused it") {
		t.Errorf("task %v", got)
	}

	// The link can't take it at all: the caller's tool error.
	r.mu.Lock()
	r.fail = &wire.Error{Code: -32005, Message: "the message is 17 MB, over the link's 16 MiB cap"}
	r.mu.Unlock()
	if _, err := h.call("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "y"}); err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Errorf("too large: %v", err)
	}
}

func TestRemoteInbound(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)
	in := RemoteTask{ID: "t-3", From: "trainer", To: "backend", Message: "Add /metrics.", Trace: "tr-2@devbox", Hop: 1, TraceTasks: 1}
	id, status, err := h.b.RemoteTask("devbox", in)
	if err != nil || id == "" || status != wire.TaskSubmitted {
		t.Fatalf("RemoteTask = %q %q %v", id, status, err)
	}
	if again, _, _ := h.b.RemoteTask("devbox", in); again != id {
		t.Errorf("a resend made a second task: %s, %s", id, again)
	}
	h.advance(2 * time.Second)
	p := h.pastes("backend")
	if len(p) != 1 || !strings.Contains(p[0], "from trainer@devbox") || !strings.Contains(p[0], id) {
		t.Fatalf("pastes %q", p)
	}
	// Progress goes back while it works; the reply once.
	eventually(t, "progress to devbox", func() bool { return len(r.snapshot().progress) > 0 })
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": id, "summary": "Done."})
	eventually(t, "the reply to devbox", func() bool { return len(r.snapshot().replies) == 1 })
	rep := r.snapshot().replies[0]
	if rep.TaskID != "t-3" || rep.RemoteID != id || rep.Status != wire.TaskCompleted || rep.Summary != "Done." {
		t.Errorf("reply %+v", rep)
	}
	time.Sleep(600 * time.Millisecond) // two sweeps
	if n := len(r.snapshot().replies); n != 1 {
		t.Errorf("%d replies sent", n)
	}

	// This side's ACL: frontend isn't trainer@devbox's peer here.
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-4", From: "trainer", To: "frontend", Message: "x", Trace: "tr-3@devbox", Hop: 1}); err == nil || !strings.Contains(err.Error(), "peers") {
		t.Errorf("not a peer: %v", err)
	}
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-5", From: "ghost", To: "backend", Message: "x", Trace: "tr-4@devbox", Hop: 1}); err == nil || !strings.Contains(err.Error(), "ghost@devbox isn't in this host's mesh.yaml: add it (projects: { ghost: { host: devbox } })") {
		t.Errorf("unknown sender: %v", err)
	}
	// devbox's own backend isn't this host's backend: it has none of its
	// links, and isn't listed here.
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-5b", From: "backend", To: "frontend", Message: "x", Trace: "tr-4b@devbox", Hop: 1}); err == nil || !strings.Contains(err.Error(), "backend@devbox isn't in this host's mesh.yaml: add it (projects: { backend@devbox: {} })") {
		t.Errorf("a sender there with the name of an agent here: %v", err)
	}
	// Guardrails hold across hosts: the hop and the trace's task count travel.
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-6", From: "trainer", To: "backend", Message: "x", Trace: "tr-5@devbox", Hop: 4}); err == nil || !strings.Contains(err.Error(), "max_hops") {
		t.Errorf("max_hops: %v", err)
	}
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-8", From: "trainer", To: "backend", Message: "x", Trace: "tr-6@devbox", Hop: 1, TraceTasks: 6}); err == nil || !strings.Contains(err.Error(), "max_tasks_per_trace") {
		t.Errorf("max_tasks_per_trace: %v", err)
	}
}

func TestRemoteCancelAndKill(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)
	res := h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "x", "wait": false})
	id := res["task_id"].(string)
	h.mustCall("backend", wire.MethodCancelTask, map[string]any{"task_id": id})
	eventually(t, "the cancel on the link", func() bool { return slices.Contains(r.snapshot().cancels, "devbox:"+id) })

	// A task from devbox, cancelled there.
	in := RemoteTask{ID: "t-9", From: "trainer", To: "backend", Message: "Long job.", Trace: "tr-7@devbox", Hop: 1}
	mine, _, err := h.b.RemoteTask("devbox", in)
	if err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if err := h.b.RemoteCancel("devbox", "t-9", "cancelled by trainer"); err != nil {
		t.Fatal(err)
	}
	got := h.mustCall("backend", wire.MethodGetTask, map[string]any{"task_id": mine})
	if got["status"] != wire.TaskCanceled {
		t.Errorf("after the remote cancel: %v", got)
	}
	eventually(t, "the cancelled end back to devbox", func() bool {
		return slices.ContainsFunc(r.snapshot().replies, func(p RemoteReply) bool { return p.TaskID == "t-9" && p.Status == wire.TaskCanceled })
	})

	// agentyard kill here reaches devbox; a kill from devbox isn't sent back.
	res = h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "y", "wait": false})
	tr := h.mustCall("backend", wire.MethodGetTask, map[string]any{"task_id": res["task_id"]})["trace"].(string)
	if _, err := h.b.Kill(tr); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the kill on the link", func() bool { return slices.Contains(r.snapshot().kills, "devbox:"+tr) })
	in = RemoteTask{ID: "t-11", From: "trainer", To: "backend", Message: "z", Trace: "tr-9@devbox", Hop: 1}
	if _, _, err := h.b.RemoteTask("devbox", in); err != nil {
		t.Fatal(err)
	}
	if err := h.b.RemoteKill("devbox", "tr-9@devbox"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if slices.Contains(r.snapshot().kills, "devbox:tr-9@devbox") {
		t.Error("the kill went back to the host it came from")
	}
	if err := h.b.RemoteKill("devbox", "tr-404@devbox"); err != nil {
		t.Errorf("a kill of a trace that never reached here: %v", err)
	}
}

func TestRemoteCards(t *testing.T) {
	h, _ := newRemoteHarness(t)
	h.up("backend")
	// What devbox may see: backend (trainer@devbox's peer), not frontend.
	var names []string
	for _, c := range h.b.CardsFor("devbox", false) {
		names = append(names, c.Name)
		if c.Name == "backend" && c.State != state.Idle {
			t.Errorf("backend card %+v", c)
		}
	}
	if !slices.Equal(names, []string{"backend"}) {
		t.Errorf("shared with devbox: %v", names)
	}
	// Its owner, who dialled in as this host's user, sees every agent.
	names = nil
	for _, c := range h.b.CardsFor("devbox", true) {
		names = append(names, c.Name)
	}
	if !slices.Contains(names, "backend") || !slices.Contains(names, "frontend") {
		t.Errorf("shared with the owner: %v", names)
	}

	if l := h.rlive("trainer@devbox"); l.State != state.Unknown || l.StateReason != state.ReasonLinkDown {
		t.Errorf("before the link: %+v", l)
	}
	h.b.RemoteLinkChanged("devbox", true)
	if l := h.rlive("trainer@devbox"); l.StateReason != state.ReasonNotShared {
		t.Errorf("up, no card: %+v", l)
	}
	// A start that failed there: the owner sees why, in words.
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "trainer", Kind: "project", Harness: "claude", State: state.Error, Reason: state.ReasonStartTimeout, StartError: "claude is up but waiting for you"}})
	if l := h.rlive("trainer@devbox"); l.State != state.Error || l.StartError != "claude is up but waiting for you" {
		t.Errorf("failed start there: %+v", l)
	}
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "trainer", Kind: "project", Description: "Trains models.", Harness: "claude", State: state.Working, Task: "t-2@mac", Trace: "tr-1", Inbox: &registry.Inbox{Queued: 1}}})
	l := h.rlive("trainer@devbox")
	if l.State != state.Working || l.Remote == nil || l.Remote.Description != "Trains models." || *l.Task != "t-2@mac" || l.Inbox.Queued != 1 {
		t.Errorf("from its card: %+v", l)
	}
	cards := registry.Build(h.b.allSpecs(), map[string]registry.Live{"trainer@devbox": l}, "/home/me")
	for _, c := range cards {
		if c.Address == "trainer@devbox" && (c.HostName() != "devbox" || c.Description == nil || *c.Description != "Trains models." || c.State != state.Working) {
			raw, _ := json.Marshal(c)
			t.Errorf("card %s", raw)
		}
	}
	h.b.RemoteLinkChanged("devbox", false)
	if l := h.rlive("trainer@devbox"); l.State != state.Unknown || l.StateReason != state.ReasonLinkDown || l.Remote == nil {
		t.Errorf("down again (kept, as unknown): %+v", l)
	}
}

// Each host says with an agent's card whom it lets it exchange tasks with,
// and what an agent there allows is known only while its host can say.
func TestCardsSayWhatTheirHostAllows(t *testing.T) {
	h, _ := newRemoteHarness(t)
	card := func(name string, owner bool) *RemotePeers {
		for _, c := range h.b.CardsFor("devbox", owner) {
			if c.Name == name {
				return c.Peers
			}
		}
		t.Fatalf("no card of %s", name)
		return nil
	}
	if p := card("backend", false); !slices.Equal(p.From, []string{"trainer"}) || !slices.Equal(p.To, []string{"trainer"}) || p.Here != nil || p.Owner {
		t.Errorf("to devbox: %+v", p)
	}
	if p := card("frontend", true); len(p.From) != 0 || !slices.Contains(p.Here, "backend") || !p.Owner {
		t.Errorf("to the owner: %+v", p)
	}

	allows := func() *registry.Allows { return h.rlive("trainer@devbox").Allows }
	h.b.RemoteLinkChanged("devbox", true)
	if a := allows(); a != nil {
		t.Errorf("before it said anything: %+v", a)
	}
	h.b.RemoteCards("devbox", []RemoteCard{})
	if a := allows(); a == nil || len(a.From) != 0 || !a.ToUnknown {
		t.Errorf("not shared: %+v", a)
	}
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "trainer", State: state.Idle}})
	if a := allows(); a != nil {
		t.Errorf("an older agentyard's: %+v", a)
	}
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "trainer", State: state.Idle, Peers: &RemotePeers{From: []string{"backend"}, Here: []string{"etl"}, Owner: true}}})
	if a := allows(); a == nil || !slices.Equal(a.From, []string{"backend"}) || !slices.Equal(a.To, []string{"etl@devbox"}) || !a.All || a.ToUnknown {
		t.Errorf("told: %+v", a)
	}
	h.b.RemoteLinkChanged("devbox", false)
	if a := allows(); a != nil {
		t.Errorf("offline: %+v", a)
	}
}

func (h *harness) rlive(addr string) registry.Live {
	live, _ := h.b.Live(context.Background())
	return live[addr]
}

const namesakeMesh = `
hosts:
  devbox: ssh://me@devbox
projects:
  frontend: { path: $ROOT/frontend }
  backend:  { path: $ROOT/backend }
  trainer:  { host: devbox }
  backend@devbox: {}
peers:
  backend: [backend@devbox, trainer@devbox, frontend]
  frontend: [backend]
  trainer@devbox: [backend]
  backend@devbox: [backend]
`

// This host and devbox each have a backend. The two are told apart by
// address everywhere: whose card it is, whose links, whose tasks.
func TestRemoteNamesake(t *testing.T) {
	h := newHarness(t, withMesh(namesakeMesh))
	r := &fakeRemote{}
	h.b.SetRemote(r)
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)

	// The far one's card is the far one's: this host's own stays as it is.
	h.b.RemoteCards("devbox", []RemoteCard{{Name: "backend", Kind: "project", Description: "devbox's API.", Harness: "claude", State: state.Working, Task: "t-9", Inbox: &registry.Inbox{Queued: 2}}})
	if l := h.rlive("backend@devbox"); l.State != state.Working || l.Remote == nil || l.Remote.Description != "devbox's API." || l.Inbox.Queued != 2 {
		t.Errorf("backend@devbox: %+v", l)
	}
	if l := h.rlive("backend"); l.State != state.Idle || l.Remote != nil || l.Task != nil {
		t.Errorf("this host's backend: %+v", l)
	}
	// What devbox is told of this host's backend: its links with devbox's
	// agents, each by the name it has there.
	for _, c := range h.b.CardsFor("devbox", false) {
		if c.Name != "backend" {
			continue
		}
		if p := c.Peers; !slices.Equal(p.From, []string{"backend", "trainer"}) || !slices.Equal(p.To, []string{"backend", "trainer"}) {
			t.Errorf("backend's card for devbox: %+v", p)
		}
	}

	// A task to devbox's backend goes over the link, and one to itself nowhere.
	call := h.callAsync("backend", wire.MethodSendTask, map[string]any{"peer": "backend@devbox", "message": "Yours?"})
	eventually(t, "the task on the link", func() bool { return len(r.snapshot().tasks) == 1 })
	if rt := r.snapshot().tasks[0]; rt.To != "backend" || rt.From != "backend" {
		t.Errorf("sent %+v", rt)
	}
	call.waitStarted(t)
	if _, err := h.call("backend", wire.MethodSendTask, map[string]any{"peer": "backend", "message": "x"}); err == nil {
		t.Error("backend sent itself a task")
	}
	// From devbox's backend to this host's: it's that agent's task, held
	// against that agent's links.
	id, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-3", From: "backend", To: "backend", Message: "Mine.", Trace: "tr-7@devbox", Hop: 1})
	if err != nil {
		t.Fatal(err)
	}
	if tk := h.wtask(id); tk.From != "backend@devbox" || tk.To != "backend" {
		t.Errorf("the task here: %+v", tk)
	}
	if _, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: "t-4", From: "backend", To: "frontend", Message: "x", Trace: "tr-8@devbox", Hop: 1}); err == nil || !strings.Contains(err.Error(), "backend@devbox may not message frontend") {
		t.Errorf("devbox's backend with this host's backend's link to frontend: %v", err)
	}
}

// A task that the daemon may have died on before the link had it is handed to
// it at the host's first link, unless that host has it or it has ended.
func TestRemoteTaskSentAfterACrash(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	send := func() string {
		return h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "x", "wait": false})["task_id"].(string)
	}
	lost, has, over := send(), send(), send()
	h.b.RemoteAcked("devbox", has, "t-7")
	h.b.RemoteFailed("devbox", over, "no")
	r.mu.Lock()
	r.tasks = nil // as if it had died there
	r.mu.Unlock()
	h.b.RemoteLinkChanged("devbox", true)
	eventually(t, "the task on the link", func() bool { return len(r.snapshot().tasks) > 0 })
	h.b.RemoteLinkChanged("devbox", false)
	h.b.RemoteLinkChanged("devbox", true)
	time.Sleep(400 * time.Millisecond)
	if got := r.snapshot().tasks; len(got) != 1 || got[0].ID != lost || got[0].To != "trainer" {
		t.Errorf("sent %+v, want %s once", got, lost)
	}
}

// A cancel that the link has no room for goes when it has, and is said to
// have failed once.
func TestRemoteCancelTriedAgain(t *testing.T) {
	h, r := newRemoteHarness(t)
	h.up("backend")
	id := h.mustCall("backend", wire.MethodSendTask, map[string]any{"peer": "trainer@devbox", "message": "x", "wait": false})["task_id"].(string)
	r.mu.Lock()
	r.failCancel = errors.New("the queue is full")
	r.mu.Unlock()
	h.mustCall("backend", wire.MethodCancelTask, map[string]any{"task_id": id})
	failed := func() (n int) {
		for _, k := range h.auditKinds(id) {
			if k == "remote_failed" {
				n++
			}
		}
		return n
	}
	eventually(t, "the failure", func() bool { return failed() > 0 })
	time.Sleep(600 * time.Millisecond)
	if n := failed(); n != 1 {
		t.Errorf("it's said %d times", n)
	}
	r.mu.Lock()
	r.failCancel = nil
	r.mu.Unlock()
	eventually(t, "the cancel", func() bool { return slices.Contains(r.snapshot().cancels, "devbox:"+id) })
}
