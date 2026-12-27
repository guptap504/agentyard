package broker

// TestITEphemeral runs an ephemeral project's worker on the real drivers
// (smolvm, a throwaway Rex server), with a shell script in place of the
// harness (no Claude): a task gets its worker, whose git clone --shared is
// /workspace in a new VM; the script commits there; the worker's reply is
// held until its turn ends; then git bundle in the VM, verify and fetch on
// the host land agentyard/<task> in the project, and the worker's VM,
// clone, state and socket are removed. It needs AGENTYARD_IT=1, smolvm, rex
// and a template: AGENTYARD_IT_TEMPLATE (copied with cp -c, so no build and
// no new storage seed), else one in the shared IT home.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

func TestITEphemeral(t *testing.T) {
	testkit.RequireIT(t)
	itLauncher(t)
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	const project = "sm-it-eph" // its workers' VMs are sm-it-eph-t-N
	if free, err := disk.Free(os.TempDir()); err == nil && free < 5*disk.GB/2 {
		t.Skipf("only %s free: a worker VM needs 2.5 GB here", disk.Human(free))
	}
	dir, err := os.MkdirTemp("/tmp", "smie-") // short: the worker's socket path must fit in 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	home, _ := filepath.EvalSymlinks(dir)
	t.Cleanup(func() { os.RemoveAll(home) })
	ws := filepath.Join(home, "ws")
	gitRepo(t, ws)
	os.MkdirAll(filepath.Join(home, "guest"), 0o700)
	os.MkdirAll(filepath.Join(home, "secrets"), 0o700)
	os.WriteFile(filepath.Join(home, "secrets", "claude-access-token"), []byte("not-a-token\n"), 0o600) // smolvm wants the file; nothing reads it
	yaml := "projects:\n  " + project + ": { path: " + ws + ", lifecycle: ephemeral, ephemeral: { max_parallel: 1 } }\n" +
		"a2a:\n  listen: 127.0.0.1:7997\n  token: env:SM_IT_EPH_TOKEN\n  clients:\n    it: { peers: [" + project + "] }\n"
	mesh, err := config.ParseMesh("mesh.yaml", []byte(yaml), os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	ps, err := spec.Resolve(mesh, project)
	if err != nil {
		t.Fatal(err)
	}
	p, err := spec.PlanSpawn(ps.ForTask("t-1"), spec.Env{Dir: home, TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(p.Template.Path), 0o700)
	if src := os.Getenv("AGENTYARD_IT_TEMPLATE"); src != "" {
		if out, err := exec.Command("cp", "-c", src, p.Template.Path).CombinedOutput(); err != nil {
			t.Fatalf("cp -c %s: %v %s", src, err, out)
		}
	} else {
		itTemplate(t, p.Template)
	}
	vmName := spec.WorkerVM(project, "t-1")
	vm := smolvm.New(home)
	t.Cleanup(func() {
		if m, _ := vm.Machine(context.Background(), vmName); m.Exists {
			t.Errorf("%s was left: deleting it", vmName)
			vm.Delete(context.Background(), vmName)
		}
	})
	rx := startITRex(t)
	aud, err := audit.Open(filepath.Join(home, "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { aud.Close() })

	var mu sync.Mutex
	var events []progress.Event
	sink := progress.SinkFunc(func(e progress.Event) {
		mu.Lock()
		events = append(events, e)
		mu.Unlock()
	})
	// The harness: commit in /workspace, then draw Claude's empty input box
	// and wait at it, input not echoed.
	script := `cd /workspace && echo "made in the VM" > from-vm.txt && git add from-vm.txt && git commit -qm "worker: from the VM" >/dev/null && stty -echo; ` +
		`r=$(printf '%.0s─' $(seq 60)); printf '\033[2J\033[H%s\n❯ \n%s\n  ⏵⏵ bypass permissions on\033[2;3H' "$r" "$r"; exec sleep 600`
	launch := func(argv []string) []string {
		if i := slices.Index(argv, "claude"); i > 0 {
			return append(append([]string(nil), argv[:i]...), "sh", "-c", script)
		}
		return argv
	}
	b, err := New(Config{Dir: home, Mesh: mesh, TZ: "UTC", VM: vm, Rex: rex.New(rex.WithServer(rx.addr)), Templates: &template.Builder{VM: vm},
		Harness: &fake.Harness{}, Audit: aud, LaunchArgv: launch, Progress: sink})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)

	git := func(dir string, args ...string) string {
		out, _ := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		return strings.TrimSpace(string(out))
	}
	base := git(ws, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main // the user's uncommitted edit\n"), 0o644)
	clone := spec.WorkerClone(home, project, "t-1")
	worker := spec.WorkerAddress(project, "t-1")
	step := map[string]time.Duration{}
	t0 := time.Now()
	mark := func(name string) {
		step[name] = time.Since(t0)
		t.Logf("%-28s %6s", name, step[name].Round(time.Millisecond))
	}

	task, err := b.SendExternal(config.A2APrincipalPrefix+"it", project, "add from-vm.txt", "")
	if err != nil || task.TaskID != "t-1" {
		t.Fatalf("send: %+v %v", task, err)
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, e := range events {
			t.Logf("  %s %-8s %-12s %-5s %s %v", e.Time.Format("15:04:05.000"), e.Op, e.Step, e.Status, e.Msg, e.Detail)
		}
	})
	itWait(t, 30*time.Second, func() bool { return git(clone, "rev-parse", "--abbrev-ref", "HEAD") == "agentyard/t-1" })
	mark("clone made")
	itWait(t, 3*time.Minute, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		w := b.agents[worker]
		return w != nil && w.block.ID != ""
	})
	mark("worker VM + window up")
	b.Hook(worker, wire.HookParams{Event: "SessionStart", Input: []byte(`{"source":"startup"}`)}, time.Now())
	// The task is typed in once its box is up; the harness's hook confirms it.
	var header string
	itWait(t, time.Minute, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		if d := b.agents[worker].inflight; d != nil {
			header = d.header
		}
		return header != ""
	})
	mark("task typed in")
	prompt, _ := json.Marshal(map[string]string{"prompt": header + " add from-vm.txt"})
	b.Hook(worker, wire.HookParams{Event: "UserPromptSubmit", Input: prompt}, time.Now())
	itWait(t, time.Minute, func() bool { c := git(clone, "rev-parse", "agentyard/t-1"); return c != "" && c != base })
	mark("committed in the VM")
	made := git(clone, "rev-parse", "agentyard/t-1")

	raw, _ := json.Marshal(map[string]any{"task_id": "t-1", "summary": "added from-vm.txt", "artifacts": map[string]any{"files": []string{"from-vm.txt"}}})
	res, err := b.Call(context.Background(), worker, wire.MethodReply, raw, nil)
	if err != nil || !strings.Contains(res.(wire.ReplyResult).Note, "agentyard/t-1") {
		t.Fatalf("reply: %+v %v", res, err)
	}
	if _, err := b.Call(context.Background(), worker, wire.MethodSendTask, json.RawMessage(`{"peer":"x","message":"y"}`), nil); err == nil {
		t.Error("a worker sent a task")
	}
	b.Hook(worker, wire.HookParams{Event: "Stop", Input: []byte(`{}`)}, time.Now())
	tReply := time.Now()
	var got wire.Task
	itWait(t, 2*time.Minute, func() bool {
		got, _, _ = b.ExternalTask(config.A2APrincipalPrefix+"it", "t-1")
		return got.Status != wire.TaskWorking && got.Status != wire.TaskSubmitted
	})
	step["land (turn end → reply)"] = time.Since(tReply)
	mark("landed + replied")
	if got.Status != wire.TaskCompleted || got.Artifacts == nil || got.Artifacts.Branch != "agentyard/t-1" || got.Artifacts.Commit != made {
		t.Fatalf("task = %+v %+v", got, got.Artifacts)
	}
	if b := git(ws, "rev-parse", "refs/heads/agentyard/t-1"); b != made {
		t.Errorf("project branch = %s, want %s", b, made)
	}
	if git(ws, "rev-parse", "HEAD") != base || git(ws, "rev-parse", "--abbrev-ref", "HEAD") != "main" {
		t.Error("the project's HEAD moved")
	}
	if c, _ := os.ReadFile(filepath.Join(ws, "main.go")); !strings.Contains(string(c), "uncommitted edit") || exists(filepath.Join(ws, "from-vm.txt")) {
		t.Error("the user's checkout was written")
	}
	if show := git(ws, "show", "agentyard/t-1:from-vm.txt"); show != "made in the VM" {
		t.Errorf("from-vm.txt on the branch = %q", show)
	}
	itWait(t, time.Minute, func() bool {
		m, _ := vm.Machine(context.Background(), vmName)
		return !m.Exists && !b.Has(worker)
	})
	mark("cleaned up")
	for _, p := range []string{clone, spec.WorkerOut(home, project, "t-1"), spec.WorkerStateDir(home, project, "t-1"), spec.WorkerSocket(home, project, "t-1")} {
		if exists(p) {
			t.Errorf("%s is left", p)
		}
	}
	mu.Lock()
	for _, e := range events {
		if e.Agent == worker && (e.Status == progress.OK || e.Status == progress.Fail) && e.Step != "" {
			t.Logf("  event %-10s %-6s %6s  %s", e.Step, e.Status, e.Elapsed.Round(time.Millisecond), e.Msg)
		}
	}
	mu.Unlock()
}
