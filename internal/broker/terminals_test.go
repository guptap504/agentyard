package broker

import (
	"slices"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

func (h *harness) terminals(addr string) wire.Terminals {
	h.t.Helper()
	x, err := h.b.Terminals(h.t.Context(), addr)
	if err != nil {
		h.t.Fatal(err)
	}
	return x
}

// An agent that's removed takes its terminals and its Rex session with it,
// whether it runs, was stopped before or is starting, and whichever daemon
// started it; a stop alone leaves them.
func TestRemovalClosesTerminals(t *testing.T) {
	for name, first := range map[string]func(h *harness) error{
		"running":    func(*harness) error { return nil },
		"stopped":    func(h *harness) error { return h.b.Stop("backend") },
		"new daemon": func(h *harness) error { h.restartBroker(); return nil },
		"stopped before a new daemon": func(h *harness) error {
			err := h.b.Stop("backend")
			h.restartBroker()
			return err
		},
		"out of mesh.yaml already": func(h *harness) error {
			h.b.SetMesh(parseMesh(h.t, h.root, "version: 1\nprojects: { infra: { path: $ROOT/infra } }\n"))
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withStore())
			h.up("backend")
			h.up("infra")
			if x := h.terminals("backend"); x.Open != 0 {
				t.Fatalf("its own pane counts: %+v", x)
			}
			var mine []string
			for range 2 {
				o, err := h.b.OpenWindow("backend", WindowSpec{Host: true})
				if err != nil {
					t.Fatal(err)
				}
				mine = append(mine, o.Block.ID)
			}
			h.rex.Foreground(mine[0], "vim")
			theirs, err := h.b.OpenWindow("infra", WindowSpec{Host: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := first(h); err != nil {
				t.Fatal(err)
			}
			if x := h.terminals("backend"); x.Open != 2 || !slices.Equal(x.Programs, []string{"vim"}) {
				t.Fatalf("terminals = %+v", x)
			}
			sid, _, _ := h.rex.FindSession(t.Context(), "backend")
			closed, err := h.b.StopAndClose(t.Context(), "backend")
			if err != nil || closed.Open != 2 {
				t.Fatalf("closed %+v, %v", closed, err)
			}
			if d := h.rex.Destroys(); !slices.Contains(d, sid) {
				t.Errorf("its Rex session %s is still there: destroyed %v", sid, d)
			}
			for _, blk := range mine {
				if !slices.Contains(h.rex.Closes(), blk) {
					t.Errorf("terminal %s is still open", blk)
				}
			}
			if x := h.terminals("infra"); x.Open != 1 || slices.Contains(h.rex.Closes(), theirs.Block.ID) {
				t.Errorf("another agent's terminal went with it: %+v", x)
			}
			h.advance(time.Second)
			if name == "out of mesh.yaml already" && h.b.Has("backend") {
				t.Error("it isn't forgotten")
			}
		})
	}
}

// Orchestrators share a session: one's removal closes its own terminals
// only, and leaves the session to the others.
func TestRemovalInASharedSession(t *testing.T) {
	h := newHarness(t, withMesh(`
version: 1
projects:
  infra: { path: $ROOT/infra }
orchestrator:
  lead: { coordinates: [infra] }
  second: { coordinates: [infra] }
`))
	h.up("lead")
	h.up("second")
	mine, err := h.b.OpenWindow("lead", WindowSpec{})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := h.b.OpenWindow("second", WindowSpec{})
	if err != nil {
		t.Fatal(err)
	}
	nobodys, err := h.rex.UserTab("mesh", true)
	if err != nil {
		t.Fatal(err)
	}
	if x := h.terminals("lead"); x.Open != 1 {
		t.Fatalf("lead's terminals = %+v", x)
	}
	if _, err := h.b.StopAndClose(t.Context(), "lead"); err != nil {
		t.Fatal(err)
	}
	if c := h.rex.Closes(); !slices.Contains(c, mine.Block.ID) || slices.Contains(c, theirs.Block.ID) || slices.Contains(c, nobodys.ID) {
		t.Errorf("closed %v; lead's is %s, second's %s, the user's %s", c, mine.Block.ID, theirs.Block.ID, nobodys.ID)
	}
	if d := h.rex.Destroys(); len(d) != 0 {
		t.Errorf("destroyed %v", d)
	}
}

// A session of its name on a server somebody named may be theirs.
func TestRemovalLeavesANamedServersSession(t *testing.T) {
	h := newHarness(t, func(_ *harness, c *Config) { c.Servers = &Servers{Own: "unix:///their.sock", Named: true} })
	if _, err := h.rex.NewSession(t.Context(), []string{"rex", "new", "backend", "--window", "mine", "--json"}); err != nil {
		t.Fatal(err)
	}
	if x := h.terminals("backend"); x.Open != 0 {
		t.Fatalf("terminals = %+v", x)
	}
	if _, err := h.b.StopAndClose(t.Context(), "backend"); err != nil {
		t.Fatal(err)
	}
	if c, d := h.rex.Closes(), h.rex.Destroys(); len(c)+len(d) != 0 {
		t.Errorf("closed %v, destroyed %v", c, d)
	}
}
