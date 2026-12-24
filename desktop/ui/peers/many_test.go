package peers_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/state"
)

// Five hundred agents, each linked to three, don't hold the page up.
func TestManyAgents(t *testing.T) {
	const n = 500
	m := coretest.Sample()
	c := m.Snap.Cards[1]
	m.Snap.Cards, m.Snap.Peers = nil, map[string][]string{}
	at := func(i int) string { return fmt.Sprintf("p%03d", i%n) }
	for i := range n {
		c.Name, c.Address, c.State = at(i), at(i), state.Idle
		m.Snap.Cards = append(m.Snap.Cards, c)
		m.Snap.Peers[at(i)] = []string{at(i + 1), at(i + 2), at(i + 3)}
	}
	r := uitest.New(t, uitest.Options{Mesh: m})
	t0 := time.Now()
	r.App.Show(app.View{Kind: app.Peers})
	r.Frame()
	open := time.Since(t0)
	r.Settle()
	r.Has("1500 links among 500 agents", "p000 may send p001 tasks")
	t0 = time.Now()
	r.Daemon.SetState("p007", state.Working, "")
	r.Refresh()
	t.Logf("open %v, refresh %v", open, time.Since(t0))
	if open > 3*time.Second {
		t.Errorf("the page took %v", open)
	}
}
