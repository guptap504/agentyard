package uitest

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/internal/state"
)

// Agents report what they do all the time: the row the keys are on stays,
// also when it's that agent's, and when the rows change places.
func TestSwitcherKeepsItsPlace(t *testing.T) {
	r := New(t)
	r.Press(keys.Agents)
	r.Settle()
	n := 0
	news := func() {
		n++
		r.Daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Cards {
				m.Snap.Cards[i].Description = new(fmt.Sprintf("did %d things", n))
			}
		})
		r.Until("the news", func() bool { return r.HasText(fmt.Sprintf("did %d things", n)) })
		r.Settle()
	}
	var went []string
	for range 5 {
		r.Key(0, ui.KeyDown)
		news()
		went = append(went, on(r))
	}
	for i, x := range went {
		if x == "" || i > 0 && x == went[i-1] {
			t.Fatalf("Down went to %q", went)
		}
	}
	r.Key(0, ui.KeyUp)
	news()
	if got := on(r); got != went[3] {
		t.Errorf("Up went to %q, not %q", got, went[3])
	}
}

// on is the row Enter takes.
func on(r *Rig) string {
	for _, x := range r.AccessAll() {
		if x.Role == ui.RoleListItem && x.Selected {
			return x.Name
		}
	}
	return ""
}

// An agent that goes to another group takes the keys' place with it, and a new
// search starts at its best row.
func TestSwitcherFollowsItsRow(t *testing.T) {
	r := New(t)
	r.Press(keys.Agents)
	r.Settle()
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyDown)
	was := on(r)
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if x := &m.Snap.Cards[i]; x.Address == was {
				x.State = state.Error
			} else {
				x.State = state.Idle
			}
		}
	})
	r.Until("another order", func() bool {
		for _, x := range r.AccessAll() {
			if x.Role == ui.RoleListItem {
				return x.Name == was
			}
		}
		return false
	})
	r.Settle()
	if got := on(r); got != was {
		t.Errorf("on %q, not %q", got, was)
	}
	r.Type("docs")
	r.Settle()
	if got := on(r); got != "docs" {
		t.Errorf("a search starts at %q", got)
	}
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if v := r.App.View.Peek(); v.Agent != "docs" {
		t.Errorf("went to %+v", v)
	}
}
