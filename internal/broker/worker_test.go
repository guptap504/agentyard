package broker

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/checkpoint"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// lifecycle: ephemeral (worker.go, spike P10): every task sent to
// backend gets its own worker, backend#t-N, on the fake drivers. The fake
// VM plays the worker's in-VM git bundle on the host clone, and the host
// side (clone, verify, fetch) is real git.

const ephemeralMesh = `
version: 1
defaults:
  max_workers: 3
projects:
  frontend: { path: $ROOT/frontend }
  backend:  { path: $ROOT/backend, lifecycle: ephemeral, ephemeral: { max_parallel: 2 }, description: "Go API." }
  infra:    { path: $ROOT/infra, lifecycle: ephemeral, ephemeral: { keep_failed: true } }
peers:
  frontend: [backend, infra]
`

func newWorkerHarness(t *testing.T, opts ...option) *harness {
	t.Helper()
	h := newHarness(t, append([]option{withMesh(ephemeralMesh), func(h *harness, c *Config) {
		c.FreeSpace = func(string) (int64, error) { return 50e9, nil }
		// A short home: a worker's socket path must fit macOS's 104 bytes,
		// and t.TempDir() under /var/folders doesn't leave room.
		dir, err := os.MkdirTemp(map[bool]string{true: "/tmp"}[runtime.GOOS != "windows"], "smw") // Windows' temp folder is short
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		h.dir, c.Dir = dir, dir
	}}, opts...)...)
	h.vm.OnExec = h.playBundle
	return h
}

// playBundle is a worker VM running checkpoint.BundleScript: the same git
// commands on the host, with /workspace and /out at their host paths.
func (h *harness) playBundle(vm string, argv []string) error {
	if len(argv) < 3 || argv[0] != "sh" || argv[2] != checkpoint.BundleScript[2] {
		return nil // a badge write
	}
	m := workerVMRE.FindStringSubmatch(vm)
	if m == nil {
		return nil
	}
	branch, base := argv[len(argv)-2], argv[len(argv)-1]
	clone, out := spec.WorkerClone(h.dir, m[1], m[2]), spec.WorkerOut(h.dir, m[1], m[2])
	os.Remove(filepath.Join(out, "result.bundle"))
	os.Remove(filepath.Join(out, "none"))
	revs, err := exec.Command("git", "-C", clone, "rev-list", "-n", "1", "refs/heads/"+branch, "^"+base, "--").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(revs)) == "" {
		return os.WriteFile(filepath.Join(out, "none"), nil, 0o600)
	}
	if b, err := exec.Command("git", "-C", clone, "bundle", "create", "-q", filepath.Join(out, "result.bundle"), "refs/heads/"+branch, "^"+base).CombinedOutput(); err != nil {
		h.t.Errorf("git bundle: %v: %s", err, b)
		return err
	}
	return nil
}

// commitIn is the worker committing in its clone.
func commitIn(t *testing.T, dir, file, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", file}, {"commit", "-qm", "worker: " + file}} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=w", "GIT_AUTHOR_EMAIL=w@w", "GIT_COMMITTER_NAME=w", "GIT_COMMITTER_EMAIL=w@w")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	out, _ := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	return strings.TrimSpace(string(out))
}

func (h *harness) wtask(id string) wire.Task {
	h.t.Helper()
	for _, t := range h.b.Tasks() {
		if t.TaskID == id {
			return t
		}
	}
	h.t.Fatalf("no task %s", id)
	return wire.Task{}
}

func (h *harness) wlive(addr string) (registry.Live, bool) {
	live, _ := h.b.Live(context.Background())
	l, ok := live[addr]
	return l, ok
}

// finish is a worker replying and ending its turn; its commits land.
func (h *harness) finish(addr, task, summary string) map[string]any {
	h.t.Helper()
	res := h.mustCall(addr, wire.MethodReply, map[string]any{"task_id": task, "summary": summary, "artifacts": map[string]any{"tests": "go test ./... ok"}})
	h.stop(addr, 0)
	h.advance(time.Second)
	return res
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }

// A task to an ephemeral project gets a worker of its own: its VM, clone,
// socket and window, and the task is retargeted to it.
// On a Windows host the worker's VM works on a staged copy of its clone,
// sees the project's objects at a Linux path (which the clone's
// alternates name), and the broker chowns the copy as root after start.
func TestWorkerSpawnWindowsLayout(t *testing.T) {
	defer func(st bool, at string) { spec.WorkerStaged, spec.WorkerObjectsAt = st, at }(spec.WorkerStaged, spec.WorkerObjectsAt)
	spec.WorkerStaged, spec.WorkerObjectsAt = true, "/opt/agentyard-objects"
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "add pagination")
	h.advance(2 * time.Second)
	w := "backend#" + id
	if st := h.state(w); st != state.Working {
		t.Fatalf("%s = %s", w, st)
	}
	argv := strings.Join(h.vm.Creates()[len(h.vm.Creates())-1], " ")
	clone := spec.WorkerClone(h.dir, "backend", id)
	objects := filepath.Join(h.root, "backend", ".git", "objects")
	for _, want := range []string{"-v " + clone + ":/workspace:staged ", "-v " + objects + ":/opt/agentyard-objects:ro"} {
		if !strings.Contains(argv, want) {
			t.Errorf("create argv lacks %q:\n%s", want, argv)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(clone, ".git", "objects", "info", "alternates")); string(b) != "/opt/agentyard-objects\n" {
		t.Errorf("alternates = %q", b)
	}
	execs := h.vm.Execs("backend-" + id)
	if len(execs) == 0 || strings.Join(execs[0], " ") != "root: chown -R agent:agent /workspace" {
		t.Errorf("first exec = %q, want the chown", execs)
	}
}

func TestWorkerSpawn(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	if err := h.b.Up("backend"); err == nil || !strings.Contains(err.Error(), "ephemeral") {
		t.Fatalf("up backend: %v", err)
	}
	commitIn(t, filepath.Join(h.root, "backend"), "dirty.txt", "x") // HEAD moves; then the checkout is dirty
	os.WriteFile(filepath.Join(h.root, "backend", "main.go"), []byte("package main // edited\n"), 0o644)
	id := sendNoWait(h, "frontend", "backend", "add pagination")
	h.advance(2 * time.Second)

	w := "backend#" + id
	if st := h.state(w); st != state.Working {
		t.Fatalf("%s = %s", w, st)
	}
	if got := h.wtask(id).To; got != w {
		t.Errorf("task to = %s", got)
	}
	create := h.vm.Creates()[len(h.vm.Creates())-1]
	argv := strings.Join(create, " ")
	clone := spec.WorkerClone(h.dir, "backend", id)
	objects := filepath.Join(h.root, "backend", ".git", "objects")
	for _, want := range []string{
		"--name backend-" + id,
		"-v " + clone + ":/workspace",
		"-v " + objects + ":" + objects + ":ro",
		"-v " + spec.WorkerOut(h.dir, "backend", id) + ":/out",
		"-v " + spec.WorkerStateDir(h.dir, "backend", id) + ":/state",
		"--mount-socket " + filepath.Join(h.dir, "agents", "backend--"+id+".sock") + ":/run/agentyard.sock",
		"AGENTYARD_AGENT=backend#" + id,
		"--label agentyard.agent=backend", "--label agentyard.task=" + id, "--label agentyard.role=worker",
	} {
		if !strings.Contains(argv, want) {
			t.Errorf("create argv lacks %q:\n%s", want, argv)
		}
	}
	if strings.Contains(argv, filepath.Join(h.root, "backend")+":/workspace") {
		t.Errorf("the project folder itself is mounted: %s", argv)
	}
	// The clone is on its branch at the project's HEAD, and the edit isn't in it.
	head := h.gitRef("backend", "HEAD")
	out, _ := exec.Command("git", "-C", clone, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if b := strings.TrimSpace(string(out)); b != "agentyard/"+id {
		t.Errorf("clone branch = %q", b)
	}
	if out, _ := exec.Command("git", "-C", clone, "rev-parse", "HEAD").Output(); strings.TrimSpace(string(out)) != head {
		t.Errorf("clone not at HEAD %s", head)
	}
	if b, _ := os.ReadFile(filepath.Join(clone, "main.go")); strings.Contains(string(b), "edited") {
		t.Error("the user's uncommitted edit is in the clone")
	}
	// One window named after the task, in the project's session.
	l := h.rex.Launches()[len(h.rex.Launches())-1]
	if !slices.Contains(l.Argv, id) || flagValue(l.Argv, "--name") != "backend-"+id || (l.Argv[1] == "new" && l.Argv[2] != "backend") {
		t.Errorf("launch = %q", l.Argv)
	}
	prompt := h.claude(w).prompts
	if len(prompt) != 1 || !strings.Contains(prompt[0], "/workspace is a git clone of the project on branch agentyard/"+id) ||
		!strings.Contains(prompt[0], "Uncommitted changes in the user's checkout of backend are not in this copy") {
		t.Errorf("envelope = %q", prompt)
	}
	if brief := h.b.brief(h.b.agents[w]); !strings.Contains(brief, "a worker for the project `backend`") || !strings.Contains(brief, "can't delegate") {
		t.Errorf("brief = %s", brief)
	}
	// list: the worker's card, after the mesh's agents.
	live, _ := h.b.Live(context.Background())
	specs, _ := spec.ResolveAll(h.mesh)
	cards := registry.Build(specs, live, "/home/me")
	last := cards[len(cards)-1]
	if last.Address != w || last.Kind != spec.KindWorker || last.State != state.Working || last.Harness != "claude" || last.Name != "backend" {
		t.Errorf("worker card = %+v", last)
	}
	if kinds := h.b.Kinds(); kinds[w] != "worker" {
		t.Errorf("kinds = %v", kinds)
	}
	// The project's own agent never starts.
	if slices.Contains(h.vm.Calls(), "create backend-agent") {
		t.Errorf("calls = %v", h.vm.Calls())
	}
}

// The reply is held until the turn ends; then the bundle lands as
// agentyard/<task> in the project, the reply carries the branch and commit,
// and the worker is removed. The user's checkout is never written.
func TestWorkerLandAndCleanup(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	backend := filepath.Join(h.root, "backend")
	os.WriteFile(filepath.Join(backend, "main.go"), []byte("package main // the user's edit\n"), 0o644)
	headBefore := h.gitRef("backend", "HEAD")
	id := sendNoWait(h, "frontend", "backend", "add pagination")
	h.advance(2 * time.Second)
	w := "backend#" + id
	clone := spec.WorkerClone(h.dir, "backend", id)
	sha := commitIn(t, clone, "page.go", "package main // pagination\n")

	res := h.mustCall(w, wire.MethodReply, map[string]any{"task_id": id, "summary": "added pagination", "artifacts": map[string]any{"commit": "made-up"}})
	if !strings.Contains(res["note"].(string), "agentyard/"+id) {
		t.Errorf("reply result = %v", res)
	}
	h.advance(time.Second)
	if st := h.wtask(id).Status; st != wire.TaskWorking {
		t.Fatalf("before the turn ends: %s", st)
	}
	commitIn(t, clone, "more.go", "package main // after the reply\n") // the same turn commits more
	h.stop(w, 0)
	h.advance(2 * time.Second)

	got := h.wtask(id)
	if got.Status != wire.TaskCompleted || got.Artifacts == nil || got.Artifacts.Branch != "agentyard/"+id {
		t.Fatalf("task = %+v", got)
	}
	landed := h.gitRef("backend", "refs/heads/agentyard/"+id)
	if landed == "" || landed == sha || got.Artifacts.Commit != landed { // the later commit of the same turn landed too
		t.Errorf("landed %s, worker %s, reply %+v", landed, sha, got.Artifacts)
	}
	if h.gitRef("backend", "HEAD") != headBefore {
		t.Error("the project's HEAD moved")
	}
	if b, _ := os.ReadFile(filepath.Join(backend, "main.go")); !strings.Contains(string(b), "the user's edit") {
		t.Error("the user's checkout was written")
	}
	if exists(filepath.Join(backend, "page.go")) {
		t.Error("the worker's file is in the user's checkout")
	}
	// The reply reaches frontend with the branch and commit.
	h.advance(5 * time.Second)
	pasted := strings.Join(h.pastes("frontend"), "\n")
	if !strings.Contains(pasted, "branch agentyard/"+id) || !strings.Contains(pasted, "commit "+landed) {
		t.Errorf("frontend got %q", pasted)
	}
	// Cleanup: VM, clone, out, state, socket and the agent are gone.
	if !slices.Contains(h.vm.Calls(), "delete backend-"+id) {
		t.Errorf("calls = %v", h.vm.Calls())
	}
	for _, p := range []string{clone, spec.WorkerOut(h.dir, "backend", id), spec.WorkerStateDir(h.dir, "backend", id), spec.WorkerSocket(h.dir, "backend", id)} {
		if exists(p) {
			t.Errorf("%s is left", p)
		}
	}
	if _, ok := h.wlive(w); ok || h.b.Has(w) {
		t.Errorf("%s is still known", w)
	}
	if kinds := h.auditKinds(id); !slices.Contains(kinds, "worker_landed") || !slices.Contains(kinds, "worker_removed") {
		t.Errorf("audit = %v", kinds)
	}
}

// No commits: the reply says so, and no branch is made.
func TestWorkerNoCommits(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "look at it")
	h.advance(2 * time.Second)
	h.finish("backend#"+id, id, "nothing to change")
	got := h.wtask(id)
	if got.Status != wire.TaskCompleted || got.Artifacts.Branch != "" || !strings.Contains(got.Summary, "no commits") {
		t.Errorf("task = %+v", got)
	}
	if h.gitRef("backend", "refs/heads/agentyard/"+id) != "" {
		t.Error("a branch was made")
	}
}

// max_parallel: the third task queues, and the sender hears why; it gets
// a worker once one finishes. max_workers caps across projects.
func TestWorkerParallelLimit(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	ids := []string{sendNoWait(h, "frontend", "backend", "one"), sendNoWait(h, "frontend", "backend", "two"), sendNoWait(h, "frontend", "backend", "three")}
	h.advance(2 * time.Second)
	if got := h.b.workerAddrs(); !slices.Equal(got, []string{"backend#" + ids[0], "backend#" + ids[1]}) {
		t.Fatalf("workers = %v", got)
	}
	third := h.wtask(ids[2])
	if third.To != "backend" || third.Held != "workers" || !strings.Contains(third.PeerState, "queued (2 workers busy, max_parallel 2)") {
		t.Errorf("third = %+v", third)
	}
	if l, _ := h.wlive("backend"); l.Inbox.Queued != 1 {
		t.Errorf("backend inbox = %+v", l.Inbox)
	}
	// infra counts toward max_workers 3: one more on this host, then none.
	i1 := sendNoWait(h, "frontend", "infra", "plan")
	i2 := sendNoWait(h, "frontend", "infra", "apply")
	h.advance(2 * time.Second)
	if h.wtask(i1).To != "infra#"+i1 || !strings.Contains(h.wtask(i2).PeerState, "max_workers 3") {
		t.Errorf("infra tasks: %+v / %+v", h.wtask(i1), h.wtask(i2))
	}
	h.finish("backend#"+ids[0], ids[0], "done one")
	h.advance(2 * time.Second)
	if got := h.wtask(ids[2]).To; got != "backend#"+ids[2] {
		t.Errorf("third after one finished: to %s", got)
	}
	if st := h.state("backend#" + ids[2]); st != state.Working {
		t.Errorf("third worker = %s", st)
	}
}

// Below the disk floor no worker is made; the task waits and starts once
// there's room.
func TestWorkerDiskFloor(t *testing.T) {
	free := int64(1e9)
	h := newWorkerHarness(t, func(_ *harness, c *Config) {
		c.FreeSpace = func(string) (int64, error) { return free, nil }
	})
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	if got := h.wtask(id); got.To != "backend" || !strings.Contains(got.PeerState, "only 1.0 GB free") {
		t.Errorf("task = %+v", got)
	}
	free = 10e9
	h.advance(2 * time.Second)
	if st := h.state("backend#" + id); st != state.Working {
		t.Errorf("worker = %s", st)
	}
}

// Workers may reply and read their task, nothing else.
func TestWorkerACL(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	w := "backend#" + id
	for _, m := range []string{wire.MethodSendTask, wire.MethodListPeers, wire.MethodCancelTask} {
		_, err := h.call(w, m, map[string]any{"peer": "frontend", "message": "hi", "task_id": id})
		if err == nil || !strings.Contains(err.Error(), "ephemeral worker") {
			t.Errorf("%s: %v", m, err)
		}
	}
	if got := h.mustCall(w, wire.MethodGetTask, map[string]any{"task_id": id}); got["task_id"] != id {
		t.Errorf("get_task = %v", got)
	}
	if got := h.mustCall(w, wire.MethodCheckInbox, map[string]any{}); len(got["tasks"].([]any)) != 1 {
		t.Errorf("check_inbox = %v", got)
	}
	// It can't reply to another worker's task.
	other := sendNoWait(h, "frontend", "backend", "two")
	h.advance(2 * time.Second)
	if _, err := h.call(w, wire.MethodReply, map[string]any{"task_id": other, "summary": "x"}); err == nil {
		t.Error("replied to another worker's task")
	}
}

// A cancelled task's worker is removed; with keep_failed it's kept until
// agentyard discard.
func TestWorkerFailure(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	h.mustCall("frontend", wire.MethodCancelTask, map[string]any{"task_id": id})
	h.advance(time.Second)
	if h.b.Has("backend#"+id) || exists(spec.WorkerClone(h.dir, "backend", id)) {
		t.Error("cancelled worker kept without keep_failed")
	}

	ki := sendNoWait(h, "frontend", "infra", "plan")
	h.advance(2 * time.Second)
	w := "infra#" + ki
	h.mustCall("frontend", wire.MethodCancelTask, map[string]any{"task_id": ki})
	h.advance(2 * time.Second)
	l, ok := h.wlive(w)
	if !ok || l.Worker == nil || !strings.Contains(l.Worker.Note, "keep_failed") || !exists(spec.WorkerClone(h.dir, "infra", ki)) {
		t.Fatalf("keep_failed worker: %+v %v", l.Worker, ok)
	}
	if m, _ := h.vm.Machine(context.Background(), "infra-"+ki); !m.Exists {
		t.Error("its VM went")
	}
	if err := h.b.Discard(w); err != nil {
		t.Fatal(err)
	}
	if h.b.Has(w) || exists(spec.WorkerClone(h.dir, "infra", ki)) {
		t.Error("discard left it")
	}
	if m, _ := h.vm.Machine(context.Background(), "infra-"+ki); m.Exists {
		t.Error("discard left its VM")
	}
	if err := h.b.Discard("frontend"); err == nil {
		t.Error("discarded a project")
	}
}

// A worker a person was at is kept after it lands; closing its window
// lands what was committed since, then removes it.
func TestWorkerTouched(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	w := "backend#" + id
	c := h.claude(w)
	h.rex.Attach(c.session, true, c.block)
	h.human(w, "also fix the README")
	clone := spec.WorkerClone(h.dir, "backend", id)
	commitIn(t, clone, "a.go", "package main\n")
	h.finish(w, id, "done")
	h.advance(2 * time.Second)
	l, ok := h.wlive(w)
	if !ok || l.Worker == nil || l.Worker.Note != "done · touched: close its window to discard" {
		t.Fatalf("touched worker: %+v", l.Worker)
	}
	first := h.gitRef("backend", "refs/heads/agentyard/"+id)
	second := commitIn(t, clone, "b.go", "package main\n")
	h.rex.CloseByUser(c.block)
	h.advance(2 * time.Second)
	if h.b.Has(w) {
		t.Fatal("kept after its window closed")
	}
	if got := h.gitRef("backend", "refs/heads/agentyard/"+id); got != second || got == first {
		t.Errorf("agentyard/%s = %s, want the later commit %s", id, got, second)
	}
}

// Daemon restart: a running worker is adopted; a finished one is removed;
// an orphaned worker VM with no record and no workspace is deleted.
func TestWorkerReconcile(t *testing.T) {
	h := newWorkerHarness(t, withStore())
	h.up("frontend")
	a := sendNoWait(h, "frontend", "backend", "one")
	b := sendNoWait(h, "frontend", "backend", "two")
	h.advance(2 * time.Second)
	commitIn(t, spec.WorkerClone(h.dir, "backend", b), "b.go", "package main\n")
	h.vm.Put(driver.Machine{Name: "backend-t-99", Running: true, Labels: map[string]string{
		spec.LabelAgent: "backend", spec.LabelTask: "t-99", spec.LabelRole: spec.RoleWorker, spec.LabelHome: spec.HomeID(h.dir)}})
	// b replies, and the daemon goes down before its turn ends.
	h.mustCall("backend#"+b, wire.MethodReply, map[string]any{"task_id": b, "summary": "two done"})
	h.restartBroker()
	h.rex.OnLaunch, h.rex.OnWrite = h.onLaunch, h.onWrite
	h.advance(2 * time.Second)

	if m, _ := h.vm.Machine(context.Background(), "backend-t-99"); m.Exists {
		t.Error("the orphan VM is left")
	}
	if !h.b.Has("backend#" + a) {
		t.Fatalf("worker %s wasn't restored: %v", a, h.b.Agents())
	}
	h.hookAt("backend#"+a, "PreToolUse", map[string]any{"tool_name": "Bash"}) // adopted: it reports again
	if st := h.wtask(a).Status; st != wire.TaskWorking {
		t.Errorf("%s = %s", a, st)
	}
	// b's held reply survived: its commits land, and it's sent.
	if got := h.wtask(b); got.Status != wire.TaskCompleted || got.Artifacts == nil || got.Artifacts.Branch != "agentyard/"+b {
		t.Errorf("%s = %+v", b, got)
	}
	if h.b.Has("backend#" + b) {
		t.Error("finished worker kept after restart")
	}
	// A worker that finished while the daemon was down is removed at start.
	h.finish("backend#"+a, a, "one done")
	if h.b.Has("backend#" + a) {
		t.Error("worker kept")
	}
}

// The worker's VM died mid-task: it's started again with --continue and
// the task re-delivered, like any agent.
func TestWorkerRecovery(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	w := "backend#" + id
	c := h.claude(w)
	h.vm.StopMachine("backend-" + id)
	h.rex.Exit(c.block)
	h.advance(3 * time.Second)
	if c.launches != 2 || h.state(w) != state.Working {
		t.Fatalf("launches %d, state %s", c.launches, h.state(w))
	}
	last := h.rex.Launches()[len(h.rex.Launches())-1]
	if !slices.Contains(last.Argv, "--continue") {
		t.Errorf("relaunch = %q", last.Argv)
	}
}

// Spec: lifecycle: ephemeral resolves its options and forces session:
// fresh; a worker's spec is the project's for one task.
func TestEphemeralSpec(t *testing.T) {
	root := t.TempDir()
	m := parseMesh(t, root, `
version: 1
projects:
  backend: { path: $ROOT/backend, lifecycle: ephemeral, session: resume, ports: [8080] }
  infra:   { path: $ROOT/infra, lifecycle: ephemeral, ephemeral: { max_parallel: 1, base: main, keep_failed: true } }
`)
	s, err := spec.Resolve(m, "backend")
	if err != nil {
		t.Fatal(err)
	}
	if s.Session != "fresh" || s.Ephemeral == nil || *s.Ephemeral != (config.Ephemeral{MaxParallel: 4, Base: "head"}) || m.MaxWorkers != 8 {
		t.Errorf("backend: session %s, ephemeral %+v, max_workers %d", s.Session, s.Ephemeral, m.MaxWorkers)
	}
	if !slices.ContainsFunc(s.Warnings, func(w string) bool { return strings.Contains(w, "ports aren't forwarded") }) {
		t.Errorf("warnings = %v", s.Warnings)
	}
	i, _ := spec.Resolve(m, "infra")
	if *i.Ephemeral != (config.Ephemeral{MaxParallel: 1, Base: "main", KeepFailed: true}) {
		t.Errorf("infra: %+v", i.Ephemeral)
	}
	w := s.ForTask("t-7")
	if w.Address() != "backend#t-7" || w.VMName() != "backend-t-7" || len(w.Ports) != 0 || w.Kind != spec.KindWorker {
		t.Errorf("worker spec: %s %s %v %s", w.Address(), w.VMName(), w.Ports, w.Kind)
	}
	if p, task, ok := spec.ParseWorker("backend#t-7"); !ok || p != "backend" || task != "t-7" {
		t.Errorf("ParseWorker = %s %s %v", p, task, ok)
	}
	for _, bad := range []string{"backend", "backend#", "#t-1", "backend#x", "Back#t-1"} {
		if _, _, ok := spec.ParseWorker(bad); ok {
			t.Errorf("ParseWorker(%q) ok", bad)
		}
	}
	// A long home makes a socket path over macOS's limit: refused.
	long := "/" + strings.Repeat("x", 80)
	if _, err := spec.PlanSpawn(w, spec.Env{Dir: long}); err == nil || !strings.Contains(err.Error(), "over macOS's limit") {
		t.Errorf("long socket: %v", err)
	}
	raw, _ := json.Marshal(s)
	if !strings.Contains(string(raw), `"ephemeral":{"max_parallel":4,"base":"head","keep_failed":false}`) {
		t.Errorf("spec json: %s", raw)
	}
}

// While delivery is paused no worker starts, and the task says it's
// paused (not waiting for a worker). Resume starts it.
func TestWorkerPaused(t *testing.T) {
	h := newWorkerHarness(t)
	h.up("frontend")
	if _, err := h.b.Pause(""); err != nil {
		t.Fatal(err)
	}
	id := sendNoWait(h, "frontend", "backend", "one")
	h.advance(2 * time.Second)
	if got := h.b.workerAddrs(); len(got) != 0 {
		t.Fatalf("workers while paused = %v", got)
	}
	if v := h.wtask(id); v.Held != "paused" || v.PeerState != pausedWhy {
		t.Errorf("paused task = held %q, peer_state %q", v.Held, v.PeerState)
	}
	if _, err := h.b.Resume(""); err != nil {
		t.Fatal(err)
	}
	h.advance(2 * time.Second)
	if got := h.wtask(id).To; got != "backend#"+id {
		t.Errorf("after resume: to %s", got)
	}
}

// An ephemeral project's workers aren't shared with another machine: a
// worker has its project's name, so its card took the project's place
// there, which then showed as working on a task that was its worker's.
func TestWorkersAreNotSharedCards(t *testing.T) {
	h := newWorkerHarness(t, withMesh(strings.Replace(ephemeralMesh, "projects:", "hosts: { devbox: ssh://me@devbox }\nprojects:\n  trainer: { host: devbox }", 1)+"  trainer@devbox: [backend]\n"))
	h.b.SetRemote(&fakeRemote{})
	h.up("frontend")
	id := sendNoWait(h, "frontend", "backend", "add pagination")
	h.advance(2 * time.Second)
	if st := h.state("backend#" + id); st != state.Working {
		t.Fatalf("the worker is %s", st)
	}
	for _, owner := range []bool{false, true} {
		var names []string
		for _, c := range h.b.CardsFor("devbox", owner) {
			names = append(names, c.Name)
			if c.Kind != string(spec.KindProject) || c.State == state.Working {
				t.Errorf("owner %v: shared %+v", owner, c)
			}
		}
		slices.Sort(names)
		if want := map[bool][]string{false: {"backend"}, true: {"backend", "frontend", "infra"}}[owner]; !slices.Equal(names, want) {
			t.Errorf("owner %v: shared %v", owner, names)
		}
	}
	// An older agentyard there sends its workers' cards: the project's is kept.
	h.b.RemoteLinkChanged("devbox", true)
	h.b.RemoteCards("devbox", []RemoteCard{
		{Name: "trainer", Kind: "project", Harness: "claude", State: state.Stopped, Description: "Trains."},
		{Name: "trainer", Kind: "worker", Harness: "claude", State: state.Working, Task: "t-9", Description: "worker for task t-9 from x"},
	})
	if l := h.rlive("trainer@devbox"); l.State != state.Stopped {
		t.Errorf("trainer@devbox with a worker's card after its own: %+v", l)
	}
}
