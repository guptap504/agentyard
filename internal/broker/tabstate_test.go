package broker

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// What Rex says about a tab (the program in front, its progress, a bell,
// the ports its programs listen on) and what the sandbox's relay says
// listens in the VM show in TabState, by window, and each burst of
// changes is one verbose cue (StepTabState), never a notification.
func TestTabState(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log), withMesh(`
version: 1
projects:
  backend: { path: $ROOT/backend, ports: ["8080:3000"] }
  frontend: { path: $ROOT/frontend }
`))
	c := h.up("backend")
	h.up("frontend")
	h.advance(time.Second)
	cues := func(agent string) int {
		n := 0
		for _, e := range log.takeAll(agent) {
			if e.Step != progress.StepTabState {
				continue
			}
			if e.Op != progress.OpTabs || !e.Verbose() || e.Spawn() || e.Final() {
				t.Errorf("cue = %+v", e)
			}
			n++
		}
		return n
	}
	cues("backend")
	cues("frontend")
	ctx := context.Background()

	o, err := h.b.OpenWindow("backend", WindowSpec{Label: "dev", By: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	dev := o.Block
	h.advance(time.Second)
	cues("backend")

	h.rex.Foreground(dev.ID, "vim")
	h.rex.ProgressReport(dev.ID, "set", 40)
	h.rex.ProgressReport(dev.ID, "set", 60)
	h.rex.Bell(dev.ID)
	h.rex.Listen(c.block, driver.ListenPort{Port: 5173, Address: "127.0.0.1", Process: "vite"})
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("a burst: %d cues", n)
	}
	if n := cues("frontend"); n != 0 {
		t.Errorf("frontend's tabs didn't change: %d cues", n)
	}
	h.b.OnSandboxPorts("backend-agent", []driver.ListenPort{{Port: 3000, Address: "0.0.0.0", Process: "node"}, {Port: 5173, Address: "127.0.0.1", Process: "vite"}})
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("the sandbox's ports: %d cues", n)
	}

	st, err := h.b.TabState(ctx, "backend")
	if err != nil {
		t.Fatal(err)
	}
	win := map[string]string{} // block → window
	for _, w := range h.layout("backend") {
		for _, blk := range w.Blocks {
			win[blk] = w.ID
		}
	}
	if !st.Running || st.Isolation != "vm" || len(st.Tabs) != 2 {
		t.Fatalf("state = %+v", st)
	}
	for _, ti := range st.Tabs {
		switch ti.Window {
		case win[dev.ID]:
			if ti.Program != "vim" || ti.Progress == nil || *ti.Progress != (wire.TabProgress{State: "set", Percent: 60}) || ti.Bells != 1 || len(ti.Ports) != 0 {
				t.Errorf("dev = %+v", ti)
			}
		case win[c.block]:
			if ti.Program != "" || ti.Progress != nil || !slices.Equal(ti.Ports, []int{5173}) {
				t.Errorf("agent's tab = %+v", ti)
			}
		default:
			t.Errorf("tab %+v", ti)
		}
	}
	want := []wire.Port{
		{Port: 3000, Address: "0.0.0.0", Process: "node", Sandbox: true, Published: 8080},
		{Port: 5173, Address: "127.0.0.1", Process: "vite", Window: win[c.block]}, // Rex saw it in the agent's tab, on the host
	}
	if !slices.Equal(st.Ports, want) {
		t.Errorf("ports = %+v\nwant %+v", st.Ports, want)
	}

	// The shell back in front, the bar removed, the port closed.
	h.rex.Foreground(dev.ID, "")
	h.rex.ProgressReport(dev.ID, "remove", -1)
	h.rex.Listen(c.block)
	h.b.OnSandboxPorts("backend-agent", nil)
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("clearing: %d cues", n)
	}
	st, _ = h.b.TabState(ctx, "backend")
	if len(st.Ports) != 0 {
		t.Errorf("ports after = %+v", st.Ports)
	}
	for _, ti := range st.Tabs {
		if ti.Program != "" || ti.Progress != nil {
			t.Errorf("tab after = %+v", ti)
		}
	}
	// A closed tab takes its state with it.
	if _, err := h.b.CloseTab(ctx, wire.TabParams{Agent: "backend", Tab: dev.Window, By: "backend"}); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	st, _ = h.b.TabState(ctx, "backend")
	for _, ti := range st.Tabs {
		if ti.Window == win[dev.ID] {
			t.Errorf("closed tab still has state: %+v", ti)
		}
	}
	if _, err := h.b.TabState(ctx, "nobody"); err == nil || !strings.Contains(err.Error(), "no local agent") {
		t.Errorf("unknown agent: %v", err)
	}
}

// After a daemon restart the broker reads what its agents' tabs show now
// (the program in front, the ports), since Rex's events say only what
// changes.
func TestTabStateSeeded(t *testing.T) {
	h := newHarness(t, withStore())
	c := h.up("backend")
	h.rex.Listen(c.block, driver.ListenPort{Port: 4000, Address: "::", Process: "python3"})
	h.rex.Foreground(c.block, "python3")
	h.restartBroker()
	h.advance(3 * time.Second)
	st, err := h.b.TabState(context.Background(), "backend")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Ports) != 1 || st.Ports[0].Port != 4000 || st.Ports[0].Process != "python3" {
		t.Fatalf("ports after a restart = %+v", st.Ports)
	}
	if len(st.Tabs) == 0 || st.Tabs[0].Program != "python3" {
		t.Fatalf("tabs after a restart = %+v", st.Tabs)
	}
}
