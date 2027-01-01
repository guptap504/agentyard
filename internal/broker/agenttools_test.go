package broker

import (
	"context"
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// mcpHello is a session's MCP server saying hello, with the tools it has (none:
// one from before they were asked for).
func (h *harness) mcpHello(addr string, tools ...string) *wire.Writer {
	h.t.Helper()
	here, there := net.Pipe()
	h.t.Cleanup(func() { here.Close() })
	go h.b.ServeConn(context.Background(), strings.Split(addr, "/")[0], there)
	w := wire.NewWriter(here)
	m, _ := wire.NewRequest(json.RawMessage("1"), wire.MethodHello, wire.HelloParams{Proto: wire.Proto, Role: wire.RoleMCP, AgentHint: addr, Tools: tools})
	w.Send(m)
	if got, err := wire.NewReader(here).Next(); err != nil || got.Error != nil {
		h.t.Fatal(got, err)
	}
	return w
}

// A session keeps the tools it began with, so after an update its brief says
// which it lacks, until it starts again.
func TestBriefAfterAnUpdate(t *testing.T) {
	old := func(bool, bool) []string { return []string{"a2a_send_task", "agentyard_restart"} }
	more := func(orch, sub bool) []string {
		if sub {
			return old(orch, sub)
		}
		return append(old(orch, sub), "agentyard_add_subagent")
	}
	h := newHarness(t, withStore(), withMesh(subMesh), func(_ *harness, c *Config) { c.Tools = old })
	const lacks, maybe = "you don't have agentyard_add_subagent yet", "If a tool named here is missing"
	want := func(when, addr, has string, hasnt ...string) {
		t.Helper()
		b := h.briefOf(addr)
		if has != "" && (!strings.Contains(b, has) || !strings.Contains(b, "agentyard_restart for yourself once")) {
			t.Errorf("%s: %s's brief lacks %q: %s", when, addr, has, b)
		}
		for _, n := range hasnt {
			if strings.Contains(b, n) {
				t.Errorf("%s: %s's brief has %q: %s", when, addr, n, b)
			}
		}
	}
	h.up("backend")
	h.up("backend/review")
	h.up("frontend")
	want("as started", "backend", "", lacks, maybe)

	h.cfg.Tools = more
	h.restartBroker()
	want("updated", "backend", lacks, maybe)
	want("updated", "backend/review", "", lacks, maybe)
	h.mcpHello("backend") // an older server says nothing of its tools
	want("heard", "backend", lacks, maybe)
	if err := h.b.Restart("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(3 * time.Second)
	want("restarted", "backend", "", lacks, maybe)
	want("not restarted", "frontend", lacks, maybe)
	// Its harness was ended and started again in its tab: a new server.
	h.mcpHello("frontend", more(false, false)...)
	want("with a new server", "frontend", "", lacks, maybe)

	// One that began before this was kept.
	h.b.mu.Lock()
	h.b.agents["frontend"].offers = nil
	h.b.mu.Unlock()
	want("not known", "frontend", maybe, lacks)
}

// A failed tool call is in the log and in Activity, also one the broker never
// got; the log has some of them already, and a loop isn't all told.
func TestToolFailed(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withMesh(subMesh))
	w := h.mcpHello("backend/review")
	fail := func(p wire.ToolFailedParams) {
		t.Helper()
		n, _ := wire.NewNotification(wire.MethodToolFailed, p)
		if err := w.Send(n); err != nil {
			t.Fatal(err)
		}
	}
	news := func() (out []string) {
		for _, e := range log.takeAll("backend/review") {
			if e.Op == progress.OpTool {
				if e.Spawn() || e.Final() || e.Verbose() {
					t.Errorf("%+v", e)
				}
				out = append(out, e.Msg)
			}
		}
		return out
	}
	until := func(n int) (got []string) {
		t.Helper()
		for range 400 {
			if got = append(got, news()...); len(got) >= n {
				return got
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%d of %d: %q", len(got), n, got)
		return nil
	}
	fail(wire.ToolFailedParams{})
	fail(wire.ToolFailedParams{Tool: "agentyard_add_subagent", Error: "unknown tool\n\x1b[31m" + strings.Repeat("x", 900)})
	fail(wire.ToolFailedParams{Tool: wire.MethodConnectorUse, Error: "no such note", Answered: true})
	fail(wire.ToolFailedParams{Tool: wire.MethodSendTask, Error: "no peer nobody", Answered: true})
	got := until(3)
	if len(got) != 3 || !strings.HasPrefix(got[0], "agentyard_add_subagent failed: unknown tool") || len(got[0]) > 400 || strings.Contains(got[0], "\x1b") || got[2] != "a2a_send_task failed: no peer nobody" {
		t.Errorf("%q", got)
	}
	es := h.audited("tool_failed")
	if len(es) != 2 || es[0].Agent != "backend/review" {
		t.Errorf("the log: %+v", es)
	}
	for range 50 {
		fail(wire.ToolFailedParams{Tool: "x", Error: "again"})
	}
	until(maxFailed - 3)
	time.Sleep(50 * time.Millisecond)
	if more := news(); len(more) > 0 {
		t.Errorf("%d more of a loop", len(more))
	}
	h.advance(2 * time.Minute)
	fail(wire.ToolFailedParams{Tool: "y", Error: "later"})
	if got := until(1); got[0] != "y failed: later" {
		t.Errorf("%q", got)
	}
}

// Who commits in a folder that several share.
func TestWhoCommits(t *testing.T) {
	h := newHarness(t, withMesh(subMesh))
	for _, c := range []struct{ from, to, want, not string }{
		{"frontend", "backend", "commit on your current branch", "Don't commit"},
		{"frontend", "backend/review", "commit only your own, by name", "Don't commit"},
		{"backend", "backend/review", "Don't commit, unless this asks you to: `backend` does that", "put the commit SHA"},
		{"backend/review", "backend/tests", "Don't commit, unless", "put the commit SHA"},
		{"backend/review", "backend", "commit on your current branch", "Don't commit"},
	} {
		id := sendNoWait(h, c.from, c.to, "look")
		h.b.mu.Lock()
		got := h.b.taskDelivery(h.b.tasks[id], "").text
		h.b.mu.Unlock()
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%s → %s: %s", c.from, c.to, got)
		}
	}
}

// A port is one agent's news: of the one whose tab it's in, and else the main
// agent's, or the first that runs.
func TestWhosePort(t *testing.T) {
	h := newHarness(t, withHost(), withMesh(subMesh))
	whose := func(port int) (out []string) {
		t.Helper()
		for _, addr := range []string{"backend", "backend/review", "backend/tests"} {
			st, err := h.b.TabState(t.Context(), addr)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range st.Ports {
				if p.Port == port && st.Running && !p.Other {
					out = append(out, addr)
				}
			}
		}
		return out
	}
	is := func(port int, want string) {
		t.Helper()
		if got := strings.Join(whose(port), " "); got != want {
			t.Errorf("port %d is %q's, want %q", port, got, want)
		}
	}
	r, x := h.up("backend/review"), h.up("backend/tests")
	h.rex.Listen(r.block, driver.ListenPort{Port: 4000, Address: "127.0.0.1"})
	h.rex.Listen(x.block, driver.ListenPort{Port: 4001, Address: "127.0.0.1"})
	tab := func(label string, port int) {
		t.Helper()
		o, err := h.b.OpenWindow("backend/tests", WindowSpec{Label: label, By: "backend/tests"})
		if err != nil {
			t.Fatal(err)
		}
		h.advance(time.Second)
		h.rex.Listen(o.Block.ID, driver.ListenPort{Port: port, Address: "127.0.0.1"})
		h.advance(time.Second)
	}
	tab("dev", 4002)
	is(4000, "backend/review")
	is(4001, "backend/tests")
	is(4002, "backend/review") // no main agent runs, and one of them has it
	h.up("backend")
	h.advance(time.Second)
	is(4000, "backend/review")
	is(4002, "backend")
}

// An agent on the bare machine is told what its harness's own sandbox stops,
// if it runs commands in one.
func TestBriefOfItsOwnSandbox(t *testing.T) {
	const mesh = `
version: 1
projects:
  asks: { path: $ROOT/frontend, harness: agy }
  skips: { path: $ROOT/backend, harness: agy, permissions: skip }
  other: { path: $ROOT/infra }
`
	brief := func(h *harness, addr string) string {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return h.b.brief(h.b.agents[addr])
	}
	const note = "run it with BypassSandbox from the first try"
	h := newHarness(t, withHost(), withMesh(mesh))
	for addr, want := range map[string]bool{"asks": runtime.GOOS != "windows", "skips": false, "other": false} {
		if b := brief(h, addr); strings.Contains(b, note) != want {
			t.Errorf("%s: %s", addr, b)
		}
	}
	h = newHarness(t, withMesh(mesh)) // agentyard's sandbox is around it
	if b := brief(h, "asks"); strings.Contains(b, note) {
		t.Errorf("in a VM: %s", b)
	}
}
