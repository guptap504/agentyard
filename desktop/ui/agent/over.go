package agent

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

// over is what lies on the terminal on screen.
func (v *view) over(agent string) {
	a := v.a
	ui.DynamicOn(a.Term.Get, func(t *app.Term) {
		if t == nil {
			return
		}
		who := "A program in " + t.Agent
		for _, w := range a.PeekTabs(t.Agent).Windows {
			if w.ID == t.Window && w.Agent {
				who = t.Agent
			}
		}
		v.find.Over(a, t, who)
	})
}
