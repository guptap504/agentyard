package broker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

const checkMesh = `
projects:
  frontend: { path: $ROOT/frontend, check: npm test }
  backend:  { path: $ROOT/backend, check: "go vet ./... && go test ./..." }
  infra:    { path: $ROOT/infra }
orchestrator:
  lead: { coordinates: [frontend, backend] }
peers:
  frontend: [backend, infra]
  backend:  [frontend, infra]
`

func checked(t *testing.T, opts ...option) *harness {
	h := newHarness(t, append([]option{withMesh(checkMesh)}, opts...)...)
	h.up("frontend")
	h.up("backend")
	return h
}

func (h *harness) edit(project string) {
	h.t.Helper()
	f := filepath.Join(h.root, project, "work.txt")
	old, _ := os.ReadFile(f)
	if err := os.WriteFile(f, append(old, 'x'), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// done has to finish its task, having changed its project or not.
func (h *harness) done(to, id string, changed bool) {
	h.t.Helper()
	if st := h.taskView(id).Status; st != wire.TaskWorking {
		h.t.Fatalf("%s for %s is %s", id, to, st)
	}
	if changed {
		h.edit(to)
	}
	h.mustCall(to, wire.MethodReply, map[string]any{"task_id": id, "summary": "Did it."})
	h.stop(to, 0)
}

// part is from asking to for a change, which it makes, and reading the reply.
func (h *harness) part(from, to string, changed bool) string {
	h.t.Helper()
	id := sendNoWait(h, from, to, "change it")
	h.advance(3 * time.Second)
	h.done(to, id, changed)
	h.advance(3 * time.Second)
	h.stop(from, 0) // the turn the typed reply began
	return id
}

// tab is the check that runs in addr's session, or nil.
func (h *harness) tab(addr string) *tabCheck {
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	return h.b.agents[addr].check
}

// ran waits for addr's check, which must be the only one, and ends it.
func (h *harness) ran(addr string, code int, output ...string) {
	h.t.Helper()
	h.advance(8 * time.Second)
	c := h.tab(addr)
	if c == nil {
		h.t.Fatalf("no check runs in %s: %+v", addr, h.b.Tasks())
	}
	for _, o := range []string{"frontend", "backend"} {
		if o != addr && h.tab(o) != nil {
			h.t.Fatalf("two at once: %s and %s", addr, o)
		}
	}
	if output != nil {
		h.rex.SetOutput(c.block, output)
	}
	h.rex.ExitWith(c.block, code)
	h.advance(3 * time.Second)
}

func (h *harness) noCheck() {
	h.t.Helper()
	for range 30 {
		h.advance(2 * time.Second)
		for _, a := range []string{"frontend", "backend"} {
			if c := h.tab(a); c != nil {
				h.t.Fatalf("a check runs in %s: %s", a, c.command)
			}
		}
	}
}

func (h *harness) verdict(id, want string, notes ...string) {
	h.t.Helper()
	v := h.taskView(id)
	if v.Check != want {
		h.t.Fatalf("%s: check %q (%q), want %q", id, v.Check, v.CheckNote, want)
	}
	for _, n := range notes {
		if !strings.Contains(v.CheckNote, n) {
			h.t.Errorf("%s: note %q lacks %q", id, v.CheckNote, n)
		}
	}
}

// fixTask is the task a failed check gave addr, being worked on.
func (h *harness) fixTask(addr string) wire.Task {
	h.t.Helper()
	h.advance(3 * time.Second)
	for _, t := range h.b.Tasks() {
		if t.From == CheckSender && t.To == addr && t.Status == wire.TaskWorking {
			full, _ := h.b.TaskDetail(t.TaskID)
			return full
		}
	}
	h.t.Fatalf("no task from the check for %s: %+v", addr, h.b.Tasks())
	return wire.Task{}
}

// The parts are done: each project's check runs, one after the other, the
// asker's last, and the result is on the task.
func TestCheckPasses(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.ran("backend", 0)
	h.verdict(id, wire.CheckRunning)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed, "backend: go vet ./... && go test ./... passed\nfrontend: npm test passed")
	h.noCheck()
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	for _, a := range []string{"frontend", "backend"} {
		if o := h.b.agents[a].opened; len(o) != 0 {
			t.Errorf("%s still has %v", a, o)
		}
	}
}

func TestCheckArgv(t *testing.T) {
	for line, want := range map[string][]string{
		"npm test":              {"npm", "test"},
		"  make   check ":       {"make", "check"},
		"go vet && go test":     {"/bin/sh", "-c", "go vet && go test"},
		"CI=1 npm test":         {"/bin/sh", "-c", "CI=1 npm test"},
		"npm run -- --env=test": {"npm", "run", "--", "--env=test"},
		"echo 'a b'":            {"/bin/sh", "-c", "echo 'a b'"},
		"ls ~":                  {"/bin/sh", "-c", "ls ~"},
	} {
		if got := checkArgv(line, false); !slices.Equal(got, want) {
			t.Errorf("%q: %q", line, got)
		}
	}
	if got := checkArgv(`npm test && echo "ok"`, true); got[len(got)-1] != `npm test && echo "ok"` || got[0] != "cmd.exe" {
		t.Errorf("windows: %q", got)
	}
}

// What fails goes back to who asked, which has it fixed; everything runs
// again, and then it passes.
func TestCheckFailsThenFixed(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.ran("backend", 0)
	h.ran("frontend", 1, "FAIL users.test.js", "expected 200, got 404", "", "")
	h.verdict(id, wire.CheckFixing, "frontend: npm test failed (exit 1)")
	f := h.fixTask("frontend")
	for _, s := range []string{"backend: go vet ./... && go test ./... passed", "frontend: npm test failed (exit 1)", "expected 200, got 404"} {
		if !strings.Contains(f.Message, s) {
			t.Errorf("the task lacks %q:\n%s", s, f.Message)
		}
	}
	p := h.pastes("frontend")
	if last := p[len(p)-1]; !strings.Contains(last, "from agentyard check · task "+f.TaskID+"]") || !strings.Contains(last, "a2a_send_task") || strings.Contains(last, "commit SHA") {
		t.Errorf("typed %q", last)
	}
	// It has the other one fix it, as part of the same task.
	id2 := sendNoWait(h, "frontend", "backend", "the route is /v2/users")
	h.advance(3 * time.Second)
	h.done("backend", id2, true)
	h.noCheck() // frontend still works on it
	h.mustCall("frontend", wire.MethodReply, map[string]any{"task_id": f.TaskID, "summary": "Fixed the route."})
	h.stop("frontend", 0)
	h.advance(3 * time.Second)
	h.stop("frontend", 0) // the reply typed in
	h.ran("backend", 0)
	h.ran("frontend", 0)
	for _, x := range []string{id, id2, f.TaskID} {
		h.verdict(x, wire.CheckPassed)
	}
	h.noCheck()
}

// It's told twice, then it's left to the user; a new request starts anew.
func TestCheckGivesUp(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	for range checkRounds - 1 {
		h.ran("backend", 0)
		h.ran("frontend", 1)
		f := h.fixTask("frontend")
		h.verdict(id, wire.CheckFixing)
		h.done("frontend", f.TaskID, true)
	}
	h.ran("backend", 0)
	h.ran("frontend", 2)
	h.verdict(id, wire.CheckFailed, "exit 2")
	h.noCheck()
	n := len(h.b.Tasks())
	id = h.part("frontend", "backend", true)
	h.ran("backend", 0)
	h.ran("frontend", 1)
	h.verdict(id, wire.CheckFixing)
	if got := len(h.b.Tasks()); got != n+2 {
		t.Errorf("%d tasks, want %d", got, n+2)
	}
}

// Nothing changed after a failed check: it isn't run again.
func TestCheckLeftAlone(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.ran("backend", 1)
	h.ran("frontend", 0)
	f := h.fixTask("frontend")
	h.done("frontend", f.TaskID, false)
	h.noCheck()
	h.verdict(id, wire.CheckFailed, "backend: go vet", "Nothing was changed after that.")
	h.verdict(f.TaskID, wire.CheckFailed)
}

// You cancel what it was told: that's the end of it.
func TestCheckFixCancelled(t *testing.T) {
	h := checked(t)
	h.part("frontend", "backend", true)
	h.ran("backend", 1)
	h.ran("frontend", 0)
	f := h.fixTask("frontend")
	h.b.mu.Lock()
	h.b.cancelLocked(h.b.tasks[f.TaskID], "cancelled by you")
	h.b.mu.Unlock()
	h.stop("frontend", 0)
	h.edit("frontend")
	h.noCheck()
}

// Questions change nothing, and a project without a check has none to run;
// what it changed is checked where it's used.
func TestCheckOnlyWhatChanged(t *testing.T) {
	h := checked(t)
	q := h.part("frontend", "backend", false)
	h.noCheck()
	h.verdict(q, "")
	h.up("infra")
	id := h.part("frontend", "infra", true)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed, "frontend: npm test passed")
	h.verdict(q, "")
}

// No check: set anywhere: nothing is looked at.
func TestCheckDormant(t *testing.T) {
	h := pair(t)
	id := h.part("frontend", "backend", true)
	h.noCheck()
	h.verdict(id, "")
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	if by := h.b.tasks[id].checkBy; by != "" {
		t.Errorf("checkBy %q", by)
	}
}

// What an agent asked of others on the way belongs to who asked it: it's
// checked once, when all of it is done.
func TestCheckAcrossAChain(t *testing.T) {
	h := checked(t)
	h.up("infra")
	outer := sendNoWait(h, "frontend", "backend", "add users")
	h.advance(3 * time.Second)
	inner := sendNoWait(h, "backend", "infra", "add a table")
	h.advance(3 * time.Second)
	h.done("infra", inner, true)
	h.noCheck()
	h.done("backend", outer, true)
	h.advance(3 * time.Second)
	h.stop("backend", 0)
	h.stop("frontend", 0)
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(outer, wire.CheckPassed)
	h.verdict(inner, wire.CheckPassed)
	h.noCheck()
}

// From you: what the agent asked of others is still checked, for it.
func TestCheckAfterYourTask(t *testing.T) {
	h := checked(t)
	mine, err := h.b.SendFromUser("frontend", "add a page")
	if err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	id := sendNoWait(h, "frontend", "backend", "add a route")
	h.advance(3 * time.Second)
	h.done("backend", id, true)
	h.advance(3 * time.Second)
	h.noCheck() // yours isn't done
	h.done("frontend", mine.TaskID, true)
	h.advance(3 * time.Second)
	h.stop("frontend", 0)
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed)
	h.verdict(mine.TaskID, "")
}

// It waits for the last of several parts, and for whoever works.
func TestCheckWaits(t *testing.T) {
	h := checked(t)
	h.up("infra")
	a := sendNoWait(h, "frontend", "backend", "one")
	b := sendNoWait(h, "frontend", "infra", "two")
	h.b.Approve(b)
	h.advance(3 * time.Second)
	h.done("backend", a, true)
	h.advance(3 * time.Second)
	h.stop("frontend", 0)
	h.noCheck()
	h.done("infra", b, true)
	h.advance(3 * time.Second)
	h.stop("frontend", 0)
	h.human("backend", "meanwhile, tidy up")
	h.noCheck()
	h.stop("backend", 0)
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(a, wire.CheckPassed)
	h.verdict(b, wire.CheckPassed)
}

// Background work that never ends (a dev server) holds it for a while only.
func TestCheckBesideADevServer(t *testing.T) {
	h := checked(t)
	id := sendNoWait(h, "frontend", "backend", "change it")
	h.advance(3 * time.Second)
	h.edit("backend")
	h.mustCall("backend", wire.MethodReply, map[string]any{"task_id": id, "summary": "Did it."})
	h.stop("backend", 1)
	h.advance(3 * time.Second)
	h.stop("frontend", 0)
	h.noCheck()
	h.advance(checkWaiting)
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed)
}

// A failure while its agent is at work again says nothing: it runs once more
// after that. A pass counts.
func TestCheckDisturbed(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.advance(8 * time.Second)
	c := h.tab("backend")
	h.human("backend", "change something else")
	h.advance(3 * time.Second)
	h.rex.ExitWith(c.block, 1)
	h.noCheckFor(20 * time.Second)
	h.verdict(id, wire.CheckRunning)
	h.stop("backend", 0)
	h.advance(8 * time.Second)
	c = h.tab("backend")
	h.human("backend", "and this") // a whole turn, over before the check is
	h.advance(3 * time.Second)
	h.stop("backend", 0)
	h.advance(10 * time.Second)
	h.rex.ExitWith(c.block, 1)
	h.advance(3 * time.Second)
	h.verdict(id, wire.CheckRunning)
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed)
	if n := len(h.b.Tasks()); n != 1 {
		t.Errorf("%d tasks", n)
	}
}

func (h *harness) noCheckFor(d time.Duration) {
	h.t.Helper()
	h.advance(3 * time.Second)
	for range int(d / time.Second) {
		h.advance(time.Second)
		if h.tab("backend") != nil {
			h.t.Fatal("a check runs while its agent works")
		}
	}
}

// One that never ends is stopped and counts as failed.
func TestCheckTooLong(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.advance(8 * time.Second)
	c := h.tab("backend")
	h.advance(checkLimit + 5*time.Second)
	if p, err := h.rex.Process(context.Background(), "", c.block); err == nil {
		t.Errorf("it still runs: %+v", p)
	}
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckFixing, "it still ran after 30m")
}

// What can't run is said, and fails nothing.
func TestCheckCantRun(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.advance(8 * time.Second)
	h.rex.CloseByUser(h.tab("backend").block)
	h.advance(3 * time.Second)
	if err := h.b.Stop("frontend"); err != nil {
		t.Fatal(err)
	}
	h.advance(10 * time.Second)
	h.verdict(id, wire.CheckNotRun, "backend: go vet", "its tab was closed", "frontend: npm test didn't run: it isn't running")
	h.noCheck()

	h.up("frontend")
	id = h.part("frontend", "backend", true)
	h.advance(8 * time.Second)
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed, "didn't run", "frontend: npm test passed")
}

// The user pauses everything: no check starts.
func TestCheckPaused(t *testing.T) {
	h := checked(t)
	id := h.part("frontend", "backend", true)
	h.b.Pause("")
	h.noCheck()
	h.b.Resume("")
	h.ran("backend", 0)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed)
}

// A restart in the middle: it starts over, in one tab, with the rounds kept.
func TestCheckRestart(t *testing.T) {
	h := checked(t, withStore())
	id := h.part("frontend", "backend", true)
	h.advance(8 * time.Second)
	old := h.tab("backend").block
	h.restartBroker()
	h.hookAt("backend", "Stop", map[string]any{})
	h.hookAt("frontend", "Stop", map[string]any{})
	h.advance(8 * time.Second)
	c := h.tab("backend")
	if c == nil || c.block == old {
		t.Fatalf("after the restart: %+v", c)
	}
	if _, err := h.rex.Process(context.Background(), "", old); err == nil {
		t.Error("the old tab is still there")
	}
	h.ran("backend", 0)
	h.ran("frontend", 1)
	f := h.fixTask("frontend")
	h.restartBroker()
	h.b.mu.Lock()
	x := h.b.tasks[f.TaskID]
	if x.round != 1 || !slices.Equal(x.checked, []string{"backend", "frontend"}) || !slices.Equal(x.checkOf, []string{id}) {
		t.Errorf("kept %+v", x)
	}
	h.b.mu.Unlock()
	h.verdict(id, wire.CheckFixing)
}

// The tab a check ran in isn't one to bring back with the agent.
func TestCheckTabNotSaved(t *testing.T) {
	h := checked(t)
	h.part("frontend", "backend", true)
	h.ran("backend", 1) // its tab stays, to read
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.b.mu.Lock()
	defer h.b.mu.Unlock()
	if s := h.b.agents["backend"].saved; s != nil {
		for _, x := range s.Tabs {
			if x.Label == checkTab {
				t.Errorf("saved %+v", x)
			}
		}
	}
}

// An idle timeout doesn't stop an agent whose check runs, or comes next.
func TestCheckKeepsItUp(t *testing.T) {
	h := newHarness(t, withMesh(strings.Replace(checkMesh, "projects:", "defaults: { idle_timeout: 20s }\nprojects:", 1)))
	h.up("frontend")
	id := h.part2("frontend", "backend")
	h.advance(8 * time.Second)
	if h.tab("backend") == nil {
		t.Fatal("no check")
	}
	h.advance(5 * time.Minute)
	h.ran("backend", 0)
	h.advance(5 * time.Minute)
	h.ran("frontend", 0)
	h.verdict(id, wire.CheckPassed)
}

// part2 is part for a target the message starts.
func (h *harness) part2(from, to string) string {
	h.t.Helper()
	id := sendNoWait(h, from, to, "change it")
	h.advance(10 * time.Second)
	h.done(to, id, true)
	h.advance(3 * time.Second)
	h.stop(from, 0)
	return id
}

// Another machine's project: it's asked again until it's done. What it can't
// be asked is left out.
func TestCheckAfar(t *testing.T) {
	var asked []FarCheck
	answer, fail := FarChecked{}, error(nil)
	h := newHarness(t, withMesh(strings.Replace(remoteMesh, "$ROOT/backend }", "$ROOT/backend, check: make check }", 1)), func(_ *harness, c *Config) {
		c.CheckFar = func(_ context.Context, host string, ask FarCheck) (FarChecked, error) {
			if host != "devbox" {
				t.Errorf("asked %s", host)
			}
			asked = append(asked, ask)
			return answer, fail
		}
	})
	r := &fakeRemote{}
	h.b.SetRemote(r)
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)
	n := 0
	far := func() string {
		id := sendNoWait(h, "backend", "trainer@devbox", "train it")
		eventually(t, "the task on the link", func() bool { return len(r.snapshot().tasks) > n })
		n++
		their := fmt.Sprintf("t-%d", 70+n)
		h.b.RemoteAcked("devbox", id, their)
		if err := h.b.RemoteReply("devbox", RemoteReply{TaskID: id, RemoteID: their, Status: wire.TaskCompleted, Summary: "Done.", Artifacts: &wire.Artifacts{Commit: "abc"}}); err != nil {
			t.Fatal(err)
		}
		h.advance(3 * time.Second)
		h.stop("backend", 0)
		return id
	}
	answer = FarChecked{State: "busy"}
	id := far()
	h.advance(20 * time.Second)
	answer = FarChecked{State: wire.CheckRunning, Changed: true, Command: "pytest"}
	h.advance(20 * time.Second)
	h.verdict(id, wire.CheckRunning)
	fail = errors.New("the link is down")
	h.advance(time.Minute)
	fail, answer = nil, FarChecked{State: wire.CheckFailed, Changed: true, Command: "pytest", Why: "exit 1", Lines: []string{"1 failed"}}
	h.advance(3 * time.Second)
	for _, a := range asked {
		if a.Task != "t-71" || a.Agent != "" || a.Run != asked[0].Run {
			t.Errorf("asked %+v", a)
		}
	}
	h.ran2("backend", 0)
	h.verdict(id, wire.CheckFixing, "trainer@devbox: pytest failed (exit 1)\nbackend: make check passed")
	f := h.fixTask("backend")
	asked, answer = nil, FarChecked{State: wire.CheckPassed, Command: "pytest"}
	h.done("backend", f.TaskID, true)
	h.ran2("backend", 0) // it changed: both once more
	h.advance(5 * time.Second)
	if len(asked) != 1 || asked[0].Agent != "trainer" || asked[0].Task != "" {
		t.Errorf("asked %+v", asked)
	}
	h.verdict(id, wire.CheckPassed)

	// A question there: nothing here to check either.
	answer = FarChecked{}
	id = far()
	h.advance(20 * time.Second)
	h.verdict(id, "")
	// One that can't be asked: its reply says it changed something.
	fail = fmt.Errorf("%w: it's older", ErrNoFarCheck)
	id = far()
	h.ran2("backend", 0)
	h.verdict(id, wire.CheckPassed, "trainer@devbox: its check didn't run: ", "backend: make check passed")
	// Out of reach for good.
	fail = errors.New("the link is down")
	id = far()
	h.advance(checkFarFor + 10*time.Second)
	h.ran2("backend", 0)
	h.verdict(id, wire.CheckPassed, "the link is down")
}

// ran2 is ran in a mesh without frontend running.
func (h *harness) ran2(addr string, code int) {
	h.t.Helper()
	h.advance(8 * time.Second)
	c := h.tab(addr)
	if c == nil {
		h.t.Fatalf("no check runs in %s: %+v", addr, h.b.Tasks())
	}
	h.rex.ExitWith(c.block, code)
	h.advance(5 * time.Second)
}

// The other side of that: a check another machine asks for.
func TestCheckForHost(t *testing.T) {
	h := newHarness(t, withMesh(strings.Replace(remoteMesh, "$ROOT/backend }", "$ROOT/backend, check: make check }", 1)))
	h.b.SetRemote(&fakeRemote{})
	h.up("backend")
	h.b.RemoteLinkChanged("devbox", true)
	give := func(their string) string {
		id, _, err := h.b.RemoteTask("devbox", RemoteTask{ID: their, From: "trainer", To: "backend", Message: "change it", Trace: "tr-" + their, Hop: 1})
		if err != nil {
			t.Fatal(err)
		}
		h.advance(3 * time.Second)
		return id
	}
	ask := func(host string, a FarCheck, want FarChecked) {
		t.Helper()
		got, err := h.b.CheckForHost(host, a)
		if err != nil || got.State != want.State || got.Changed != want.Changed || want.Command != "" && got.Command != want.Command || want.Why != "" && got.Why != want.Why || !slices.Equal(got.Lines, want.Lines) {
			t.Fatalf("CheckForHost(%+v) = %+v, %v; want %+v", a, got, err, want)
		}
	}
	id := give("t-1")
	q := FarCheck{Run: "1", Task: id}
	ask("devbox", q, FarChecked{State: "busy"})
	ask("other", q, FarChecked{}) // not its task
	ask("devbox", FarCheck{Run: "1", Task: "t-99"}, FarChecked{})
	ask("devbox", FarCheck{Run: "1", Agent: "frontend"}, FarChecked{}) // has none
	ask("devbox", FarCheck{Run: "1", Agent: "nobody"}, FarChecked{})
	h.done("backend", id, true)
	h.advance(5 * time.Second)
	ask("devbox", q, FarChecked{State: wire.CheckRunning, Changed: true, Command: "make check"})
	ask("devbox", q, FarChecked{State: wire.CheckRunning})
	ask("devbox", FarCheck{Run: "2", Agent: "backend"}, FarChecked{State: "busy"}) // one at a time
	c := h.tab("backend")
	h.rex.SetOutput(c.block, []string{"boom"})
	h.rex.ExitWith(c.block, 2)
	bad := FarChecked{State: wire.CheckFailed, Command: "make check", Why: "exit 2", Lines: []string{"boom"}}
	ask("devbox", q, bad)
	ask("devbox", q, bad) // the answer got lost: the same one, not another run
	h.advance(5 * time.Second)
	ask("devbox", FarCheck{Run: "2", Agent: "backend"}, FarChecked{State: wire.CheckRunning})
	h.rex.ExitWith(h.tab("backend").block, 0)
	ask("devbox", FarCheck{Run: "2", Agent: "backend"}, FarChecked{State: wire.CheckPassed})

	id = give("t-2")
	h.done("backend", id, false)
	h.advance(5 * time.Second)
	ask("devbox", FarCheck{Run: "3", Task: id}, FarChecked{})
	// It asks, and never again: the tab doesn't stay for good.
	ask("devbox", FarCheck{Run: "4", Agent: "backend"}, FarChecked{State: wire.CheckRunning})
	h.advance(checkLimit + checkFarFor + 5*time.Second)
	if h.tab("backend") != nil {
		t.Error("a check nobody asks about is still held")
	}
}
