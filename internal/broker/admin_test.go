package broker

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/guptap504/agentyard/internal/testkit"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/wire"
)

// fakeAdmin records what it's asked to do.
type fakeAdmin struct {
	added func(wire.AddSubagentParams) // what adding one does to the mesh
	mu    sync.Mutex
	did   []string
	fail  error
	open  wire.Terminals
}

func (f *fakeAdmin) log(format string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, fmt.Sprintf(format, args...))
	return f.fail
}

func (f *fakeAdmin) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.did...)
}

func (f *fakeAdmin) Start(_ context.Context, a string) (string, error) {
	return "starting", f.log("start %s", a)
}
func (f *fakeAdmin) Stop(_ context.Context, a string) error    { return f.log("stop %s", a) }
func (f *fakeAdmin) Restart(_ context.Context, a string) error { return f.log("restart %s", a) }
func (f *fakeAdmin) AddAgent(_ context.Context, p wire.AddAgentParams) (string, error) {
	return or(p.Name, "docs"), f.log("add %s %s", p.Kind, or(p.Path, strings.Join(p.Coordinates, ",")))
}
func (f *fakeAdmin) AddSubagent(_ context.Context, p wire.AddSubagentParams) (string, error) {
	if f.added != nil {
		f.added(p)
	}
	return p.Agent + "/" + p.Name, f.log("subagent %s %s %s", p.Agent, p.Name, p.Harness)
}
func (f *fakeAdmin) Inspect(_ context.Context, a string) (any, error) {
	return map[string]any{"state": "idle"}, f.log("inspect %s", a)
}
func (f *fakeAdmin) Tasks(_ context.Context, of []string, finished bool) (any, error) {
	return map[string]any{"tasks": nil}, f.log("tasks %v %v", of, finished)
}
func (f *fakeAdmin) Activity(_ context.Context, of []string, limit int) (any, error) {
	return map[string]any{"activity": nil}, f.log("activity %v %d", of, limit)
}
func (f *fakeAdmin) Machine(_ context.Context, p wire.MachineParams) (any, error) {
	return map[string]any{"platform": "macOS"}, f.log("machine %s", p.Host)
}
func (f *fakeAdmin) SetVersion(_ context.Context, p wire.VersionParams) error {
	return f.log("version %s", p.What())
}
func (f *fakeAdmin) RemoveAgent(_ context.Context, a string, purge bool) error {
	return f.log("remove %s purge=%v", a, purge)
}
func (f *fakeAdmin) Terminals(context.Context, string) (wire.Terminals, error) { return f.open, nil }
func (f *fakeAdmin) Settings(_ context.Context, a string) (json.RawMessage, error) {
	return json.RawMessage(`{"model":null}`), f.log("settings %s", a)
}
func (f *fakeAdmin) SetSettings(_ context.Context, a string, ch map[string]json.RawMessage) error {
	return f.log("set %s %d", a, len(ch))
}
func (f *fakeAdmin) Link(a, b string, one bool) error   { return f.log("link %s %s %v", a, b, one) }
func (f *fakeAdmin) Unlink(a, b string, one bool) error { return f.log("unlink %s %s %v", a, b, one) }
func (f *fakeAdmin) ReadTab(_ context.Context, p wire.TabParams) (wire.TabsResult, error) {
	return wire.TabsResult{Agent: p.Agent}, f.log("read_tab %s %s by %s", p.Agent, p.Tab, p.By)
}
func (f *fakeAdmin) OpenTab(_ context.Context, p wire.TabParams) (wire.Tab, error) {
	return wire.Tab{ID: "w9", Label: "shell", OpenedBy: p.By}, f.log("open_tab %s by %s", p.Agent, p.By)
}
func (f *fakeAdmin) CloseTab(_ context.Context, p wire.TabParams) (wire.Tab, error) {
	return wire.Tab{ID: p.Tab, Label: p.Tab}, f.log("close_tab %s %s by %s", p.Agent, p.Tab, p.By)
}

func withAdmin(f *fakeAdmin) option { return func(_ *harness, c *Config) { c.Admin = f } }

// One with no projects is told how to get some, sees every agent, and asks
// the user for the first as for any other. It manages none until then.
func TestOrchestratorOfNoProjects(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f))
	was := "coordinates: [frontend, backend]"
	if !strings.Contains(testMesh, was) {
		t.Fatalf("the test's mesh has no %q", was)
	}
	h.b.SetMesh(parseMesh(t, h.root, strings.Replace(testMesh, was, "coordinates: []", 1)))
	raw, _ := json.Marshal(map[string]any{"source": "startup"})
	res, err := h.b.Hook("lead", wire.HookParams{Event: "SessionStart", Input: raw}, h.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"You have no projects yet", "agentyard_add_agent", "agentyard_link", "You also manage agentyard for the user", "a2a_reply"} {
		if !strings.Contains(res.Stdout, want) {
			t.Errorf("its brief lacks %q:\n%s", want, res.Stdout)
		}
	}
	if strings.Contains(res.Stdout, "no one to delegate to") {
		t.Errorf("its brief says it's no use:\n%s", res.Stdout)
	}
	if s := fmt.Sprint(h.mustCall("lead", wire.MethodStatus, nil)); !strings.Contains(s, "frontend") || !strings.Contains(s, "infra") {
		t.Errorf("status = %s", s)
	}
	if _, err := h.call("lead", wire.MethodStop, map[string]any{"agent": "backend", "reason": "r"}); err == nil || !strings.Contains(err.Error(), "Yours: none") {
		t.Errorf("stopping one that isn't its own: %v", err)
	}
	r := h.mustCall("lead", wire.MethodLink, map[string]any{"from": "lead", "to": "backend", "one_way": true, "reason": "take it on"})
	if r["status"] != wire.TaskAwaitingApproval {
		t.Errorf("link = %v", r)
	}
	if got := f.calls(); len(got) != 0 {
		t.Errorf("done without the user: %v", got)
	}
}

// An orchestrator manages the projects it coordinates and agentyard
// itself; a project agent manages only itself (TestAdminSelf), and
// nobody changes its own settings.
func TestAdminWho(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f))
	for _, tc := range []struct{ caller, method, agent, want string }{
		{"frontend", wire.MethodStop, "backend", "you may stop only yourself"},
		{"frontend", wire.MethodStatus, "", "only for orchestrators"},
		{"frontend", wire.MethodReadTab, "backend", "you may read tab only yourself"},
		{"lead", wire.MethodStop, "infra", `"infra" isn't one of your projects`},
		{"lead", wire.MethodReadTab, "infra", `"infra" isn't one of your projects`},
		{"lead", wire.MethodStart, "lead", "you're running already"},
		{"lead", wire.MethodSetSettings, "lead", "can't change the settings of yourself"},
	} {
		_, err := h.call(tc.caller, tc.method, map[string]any{"agent": tc.agent, "reason": "r", "settings": map[string]any{"model": "x"}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s %s: %v, want %q", tc.caller, tc.method, tc.agent, err, tc.want)
		}
	}
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("refused calls reached Admin: %v", got)
	}
	r := h.mustCall("lead", wire.MethodStop, map[string]any{"agent": "backend", "reason": "free memory for the build"})
	if r["ok"] != true || !strings.Contains(fmt.Sprint(r["did"]), "stopped backend") {
		t.Errorf("stop = %v", r)
	}
	// A new folder, and a link beyond its own projects, widen what it
	// reaches: they wait for the user. A link between two of its own is
	// its to make.
	for _, c := range []struct {
		method string
		args   map[string]any
		want   string
	}{
		{wire.MethodAddAgent, map[string]any{"path": h.root + "/docs", "reason": "docs site"}, "its agent gets that folder, read-write, and becomes one of lead's projects"},
		{wire.MethodLink, map[string]any{"from": "frontend", "to": "infra", "reason": "deploys"}, "link: frontend may send tasks to infra"},
		{wire.MethodLink, map[string]any{"from": "lead", "to": "infra", "one_way": true, "reason": "deploys"}, "infra becomes one of lead's projects"},
	} {
		r := h.mustCall("lead", c.method, c.args)
		id, _ := r["task_id"].(string)
		td, err := h.b.TaskDetail(id)
		if r["status"] != wire.TaskAwaitingApproval || err != nil || !strings.Contains(td.Message, c.want) {
			t.Errorf("%s %v = %v, task %q", c.method, c.args, r, td.Message)
		}
	}
	h.mustCall("lead", wire.MethodLink, map[string]any{"from": "frontend", "to": "backend", "reason": "API changes"})
	h.mustCall("lead", wire.MethodLink, map[string]any{"from": "lead", "to": "frontend", "one_way": true, "reason": "already mine"})
	want := []string{"stop backend", "link frontend backend false", "link lead frontend true"}
	if got := f.calls(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("Admin got %q, want %q", got, want)
	}
	es, _ := h.aud.Query(context.Background(), audit.Filter{Kind: "orchestrator_action"})
	if len(es) != 3 || es[0].Agent != "lead" || es[0].Detail["reason"] != "free memory for the build" || es[0].Detail["target"] != "backend" {
		t.Errorf("audit = %+v", es)
	}
	st := h.mustCall("lead", wire.MethodStatus, nil)
	if fmt.Sprint(st["yours"]) != "[frontend backend]" {
		t.Errorf("status yours = %v", st["yours"])
	}
}

// Every agent may stop and restart itself, after answering, and use its
// own tabs: read any, open them, and close the ones agents opened.
func TestAdminSelf(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f))
	h.up("frontend")
	r := h.mustCall("frontend", wire.MethodRestart, map[string]any{"reason": "pick up the new MCP server"})
	if r["ok"] != true || !strings.Contains(fmt.Sprint(r["did"]), "restarting you in a few seconds") {
		t.Fatalf("restart = %v", r)
	}
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("restarted before answering: %v", got)
	}
	h.advance(selfDelay)
	if got := f.calls(); fmt.Sprint(got) != "[restart frontend]" {
		t.Fatalf("Admin got %v", got)
	}

	// Tabs: the agent's own, and one it opens.
	read := func() map[string]any { return h.mustCall("frontend", wire.MethodReadTab, map[string]any{}) }
	tabs := func(r map[string]any) []any { v, _ := r["tabs"].([]any); return v }
	if r := read(); len(tabs(r)) != 1 || tabs(r)[0].(map[string]any)["agent"] != true {
		t.Fatalf("tabs = %v", r)
	}
	o := h.mustCall("frontend", wire.MethodOpenTab, map[string]any{"command": []string{"npm", "run", "dev"}, "label": "dev", "reason": "dev server"})
	tab, _ := o["tab"].(map[string]any)
	if tab["label"] != "dev" || tab["opened_by"] != "frontend" || tab["id"] == "" {
		t.Fatalf("open = %v", o)
	}
	var block string
	for _, w := range h.layout("frontend") {
		if w.ID == tab["id"] {
			block = w.Blocks[0]
		}
	}
	out := make([]string, 100)
	for i := range out {
		out[i] = fmt.Sprintf("line %d", i+1)
	}
	h.rex.SetOutput(block, append(out, "", ""))
	r = h.mustCall("frontend", wire.MethodReadTab, map[string]any{"tab": "dev", "lines": 3, "scroll": 10})
	if fmt.Sprint(r["lines"]) != "[line 88 line 89 line 90]" || r["earlier"] != true {
		t.Fatalf("read = %v", r)
	}
	r = h.mustCall("frontend", wire.MethodReadTab, map[string]any{"tab": tab["id"], "lines": 400, "scroll": 98})
	if fmt.Sprint(r["lines"]) != "[line 1 line 2]" || r["earlier"] != false {
		t.Fatalf("read from the top = %v", r)
	}
	// Its own tab isn't for closing, nor a tab the user opened.
	own := tabs(read())[0].(map[string]any)["id"]
	if _, err := h.call("frontend", wire.MethodCloseTab, map[string]any{"tab": own, "reason": "r"}); err == nil || !strings.Contains(err.Error(), "own tab") {
		t.Errorf("closing its own tab: %v", err)
	}
	mine, err := h.b.OpenWindow("frontend", WindowSpec{Label: "nvim"})
	if err != nil {
		t.Fatal(err)
	}
	_ = mine
	if _, err := h.call("frontend", wire.MethodCloseTab, map[string]any{"tab": "nvim", "reason": "r"}); err == nil || !strings.Contains(err.Error(), "the user opened") {
		t.Errorf("closing the user's tab: %v", err)
	}
	h.mustCall("frontend", wire.MethodCloseTab, map[string]any{"tab": "dev", "reason": "done with it"})
	if n := len(tabs(read())); n != 2 {
		t.Errorf("after closing dev: %d tabs", n)
	}
	// An orchestrator reads its projects' tabs.
	h.up("backend")
	if r := h.mustCall("lead", wire.MethodReadTab, map[string]any{"agent": "backend"}); len(tabs(r)) != 1 {
		t.Errorf("lead reading backend = %v", r)
	}
}

// Removing a project closes its terminals: with one of the user's open, it's
// theirs to approve; with only tabs that agents opened, it isn't.
func TestAdminRemoveClosesTerminals(t *testing.T) {
	f := &fakeAdmin{open: wire.Terminals{Open: 3, ByAgents: 1, Programs: []string{"vim"}}}
	h := newHarness(t, withAdmin(f), withStore())
	h.up("lead")
	h.stop("lead", 0)
	call := map[string]any{"agent": "infra", "reason": "done with it"}
	r := h.mustCall("lead", wire.MethodRemoveProject, call)
	id, _ := r["task_id"].(string)
	if r["status"] != wire.TaskAwaitingApproval || len(f.calls()) != 0 {
		t.Fatalf("remove = %v, Admin %v", r, f.calls())
	}
	if td, err := h.b.TaskDetail(id); err != nil || !strings.Contains(td.Message, "closes your 2 open terminals there (running vim)") {
		t.Fatalf("held task = %+v, %v", td, err)
	}
	if err := h.b.Approve(id); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return slices.Equal(f.calls(), []string{"remove infra purge=false"}) })

	f = &fakeAdmin{open: wire.Terminals{Open: 1, ByAgents: 1}}
	h = newHarness(t, withAdmin(f))
	h.up("lead")
	h.stop("lead", 0)
	if h.mustCall("lead", wire.MethodRemoveProject, call); !slices.Equal(f.calls(), []string{"remove infra purge=false"}) {
		t.Errorf("Admin %v", f.calls())
	}
}

// What can't be undone waits for the user: approving runs it and types
// the result into the orchestrator; denying tells it so.
func TestAdminApproval(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f), withStore())
	h.up("lead")
	h.stop("lead", 0)
	r := h.mustCall("lead", wire.MethodRemoveAgent, map[string]any{"agent": "infra", "purge": true, "reason": "replaced by terraform cloud"})
	id, _ := r["task_id"].(string)
	if r["status"] != wire.TaskAwaitingApproval || id == "" || len(f.calls()) != 0 {
		t.Fatalf("purge = %v, Admin %v", r, f.calls())
	}
	td, err := h.b.TaskDetail(id)
	if err != nil || td.To != UserSender || td.Held != "approval" || !strings.Contains(td.Message, "delete its VM, logins and history") || !strings.Contains(td.Message, "replaced by terraform cloud") {
		t.Fatalf("held task = %+v, %v", td, err)
	}
	if err := h.b.Approve(id); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		td, _ = h.b.TaskDetail(id)
		if td.Status == wire.TaskCompleted || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := f.calls(); len(got) != 1 || got[0] != "remove infra purge=true" || td.Status != wire.TaskCompleted {
		t.Fatalf("after approve: %v, task %s", got, td.Status)
	}
	h.advance(3 * time.Second)
	if p := h.pastes("lead"); len(p) != 1 || !strings.Contains(p[0], "[a2a reply · from the user · task "+id+"]") || !strings.Contains(p[0], "deleted its VM") {
		t.Fatalf("lead got %q", p)
	}

	// Denied: nothing runs, and lead is told not to try another way.
	h.stop("lead", 0)
	r = h.mustCall("lead", wire.MethodAddProject, map[string]any{"path": h.root + "/scratch", "isolation": "none", "reason": "quick script"})
	id2, _ := r["task_id"].(string)
	if err := h.b.Deny(id2); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	if p := h.pastes("lead"); len(p) != 2 || !strings.Contains(p[1], "the user denied it") || len(f.calls()) != 1 {
		t.Fatalf("after deny: %q, Admin %v", p, f.calls())
	}
}

// The home folder, folders above it, and the hidden and Library folders
// in it are the user's to add.
func TestAdminAddableFolder(t *testing.T) {
	h := newHarness(t, withAdmin(&fakeAdmin{}))
	h.b.cfg.UserHome = testkit.Abs("/Users/you")
	local := map[string]bool{
		"/Users/you": false, "~": false, "/Users": false, "/": false, "~/.ssh": false, "/Users/you/.config/gh": false,
		"~/Library/Mobile Documents": false, "~/code/app": true, "/Users/you/code": true, "/srv/repo": true,
	}
	if runtime.GOOS == "windows" {
		local[`C:\`], local[`C:\Users`], local[`~\AppData\Roaming`], local[`C:\Users\you\code`] = false, false, false, true
	}
	for path, ok := range local {
		if err := h.b.addableFolder("", path); (err == nil) != ok {
			t.Errorf("%s: %v", path, err)
		}
	}
	// Another machine's folder, by its rules, whatever this one is.
	for path, ok := range map[string]bool{
		"~": false, "/home/you": false, "~/.aws": false, "~/src/api": true, "/home/you/src": true, "src": false,
		`C:\Users\you`: false, `C:\`: false, `C:\Users\you\src`: true, `~\src`: true, `~\.ssh`: false,
	} {
		if err := h.b.addableFolder("orb", path); (err == nil) != ok {
			t.Errorf("on orb %s: %v", path, err)
		}
	}
}

// layout is the windows of addr's session.
func (h *harness) layout(addr string) []driver.Window {
	h.t.Helper()
	ws, err := h.rex.Layout(context.Background(), h.claude(addr).session)
	if err != nil {
		h.t.Fatal(err)
	}
	return ws
}

// An orchestrator asks for agents with no folder too, for another version
// of a program, and by the names the tools had before.
func TestAdminAddAgent(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f), withStore())
	h.up("lead")
	for _, c := range []struct {
		method string
		args   map[string]any
		asks   string
		does   []string
	}{
		{wire.MethodAddAgent, map[string]any{"name": "notes"}, "add scratch agent notes: it has no folder, works in a sandbox of its own, and becomes one of lead's projects", []string{"add scratch ", "link lead notes true"}},
		{wire.MethodAddAgent, map[string]any{"kind": "scratch", "name": "tmp", "harness": "codex", "coordinate": false}, "add scratch agent tmp (codex)", []string{"add scratch "}},
		{wire.MethodAddAgent, map[string]any{"kind": "orchestrator", "name": "boss", "coordinates": []string{"backend", "infra"}}, "add orchestrator boss, in a sandbox of its own, which may manage backend, infra (start", []string{"add orchestrator backend,infra"}},
		{wire.MethodAddProject, map[string]any{"path": h.root + "/docs"}, "add project docs at", []string{"add project " + h.root + "/docs", "link lead docs true"}},
		{wire.MethodSetVersion, map[string]any{"program": "smolvm", "version": "2.1.0", "host": "devbox"}, "keep smolvm at 2.1.0 on devbox", []string{"version keep smolvm at 2.1.0 on devbox"}},
		{wire.MethodSetVersion, map[string]any{"program": "claude", "version": "2.1.0"}, "keep claude at 2.1.0 on this machine", []string{"version keep claude at 2.1.0 on this machine"}},
		{wire.MethodSetVersion, map[string]any{"program": "smolvm"}, "have smolvm at the newest version that works on this machine", []string{"version have smolvm at the newest version that works on this machine"}},
		{wire.MethodRemoveProject, map[string]any{"agent": "infra", "purge": true}, "remove infra and delete its VM", []string{"remove infra purge=true"}},
	} {
		before := len(f.calls())
		c.args["reason"] = "r"
		r := h.mustCall("lead", c.method, c.args)
		id, _ := r["task_id"].(string)
		td, err := h.b.TaskDetail(id)
		if r["status"] != wire.TaskAwaitingApproval || err != nil || !strings.Contains(td.Message, c.asks) || len(f.calls()) != before {
			t.Fatalf("%s %v = %v, task %q, did %q", c.method, c.args, r, td.Message, f.calls()[before:])
		}
		if err := h.b.Approve(id); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); td.Status != wire.TaskCompleted && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			td, _ = h.b.TaskDetail(id)
		}
		if got := f.calls()[before:]; td.Status != wire.TaskCompleted || !slices.Equal(got, c.does) {
			t.Errorf("%s %v: %s, did %q", c.method, c.args, td.Status, got)
		}
	}
	n := len(f.calls())
	for want, args := range map[string]map[string]any{
		"give it a name":                  {},
		"a project needs its folder":      {"kind": "project"},
		"has no folder":                   {"kind": "scratch", "name": "x", "path": "~/code"},
		"needs a sandbox":                 {"name": "x", "isolation": "none"},
		"only a project may be on":        {"name": "x", "host": "devbox"},
		"has no toolchains":               {"name": "x", "toolchains": []string{"go"}},
		"none of project, scratch":        {"kind": "worker", "name": "x"},
		"only an orchestrator coordinate": {"kind": "scratch", "name": "x", "coordinates": []string{"backend"}},
		"your home folder or above":       {"path": "/"},
	} {
		if want == "your home folder or above" {
			h.b.cfg.UserHome = testkit.Abs("/Users/you")
			args["path"] = testkit.Abs("/Users/you")
		}
		if _, err := h.call("lead", wire.MethodAddAgent, args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", args, err, want)
		}
	}
	if _, err := h.call("lead", wire.MethodSetVersion, map[string]any{}); err == nil || !strings.Contains(err.Error(), "name the program") {
		t.Error(err)
	}
	if got := f.calls()[n:]; len(got) != 0 {
		t.Errorf("refused, but did %q", got)
	}
	if m := h.mustCall("lead", wire.MethodMachine, map[string]any{"host": "devbox"}); m["platform"] != "macOS" {
		t.Errorf("machine = %v", m)
	}
	// What runs in its sandbox at the user's word waits for them.
	for _, k := range []string{"check", "shell_start"} {
		r := h.mustCall("lead", wire.MethodSetSettings, map[string]any{"agent": "backend", "settings": map[string]any{k: "make evil"}, "reason": "r"})
		if td, _ := h.b.TaskDetail(fmt.Sprint(r["task_id"])); r["status"] != wire.TaskAwaitingApproval || !strings.Contains(td.Message, "`make evil`") {
			t.Errorf("%s = %v, %q", k, r, td.Message)
		}
	}
	for _, m := range []string{wire.MethodAddAgent, wire.MethodAddProject, wire.MethodStatus, wire.MethodSetVersion} {
		if _, err := h.call("frontend", m, map[string]any{"name": "x"}); err == nil || !strings.Contains(err.Error(), "only for orchestrators") {
			t.Errorf("%s by a project's agent: %v", m, err)
		}
	}
}

// An orchestrator sees how it and its own agents do, and no others.
func TestAdminWatches(t *testing.T) {
	f := &fakeAdmin{}
	h := newHarness(t, withAdmin(f))
	h.up("lead")
	h.mustCall("lead", wire.MethodInspect, map[string]any{"agent": "backend"})
	h.mustCall("lead", wire.MethodInspect, map[string]any{"agent": "lead"})
	h.mustCall("lead", wire.MethodTasks, nil)
	h.mustCall("lead", wire.MethodTasks, map[string]any{"agent": "frontend", "finished": true})
	h.mustCall("lead", wire.MethodActivity, map[string]any{"limit": 5})
	want := []string{"inspect backend", "inspect lead", "tasks [frontend backend lead] false", "tasks [frontend] true", "activity [frontend backend lead] 5"}
	if got := f.calls(); !slices.Equal(got, want) {
		t.Errorf("Admin got %q, want %q", got, want)
	}
	for _, m := range []string{wire.MethodInspect, wire.MethodTasks, wire.MethodActivity} {
		if _, err := h.call("lead", m, map[string]any{"agent": "infra"}); err == nil || !strings.Contains(err.Error(), "isn't one of your projects") {
			t.Errorf("%s of another's: %v", m, err)
		}
		if _, err := h.call("frontend", m, map[string]any{"agent": "backend"}); err == nil || !strings.Contains(err.Error(), "only yourself") {
			t.Errorf("%s by a project's agent: %v", m, err)
		}
	}
	if _, err := h.call("lead", wire.MethodInspect, nil); err == nil || !strings.Contains(err.Error(), "name the agent") {
		t.Error(err)
	}
	if n := len(f.calls()); n != len(want) {
		t.Errorf("refused, but did %q", f.calls()[len(want):])
	}
	st := h.mustCall("lead", wire.MethodStatus, nil)
	n := 0.0
	for _, v := range st["summary"].(map[string]any) {
		n += v.(float64)
	}
	if int(n) != len(st["agents"].([]any)) || st["need_user"] == nil {
		t.Errorf("status = %v", st)
	}
}
