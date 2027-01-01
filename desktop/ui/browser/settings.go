package browser

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/programs"
)

// settings has the versions of the browser and of its ad blocker, which are
// only on this computer.
func (b *browser) settings() {
	m := forms.NewMachine(b.a)
	b.a.Post(func() { m.At("") }) // not while the view is made
	some := func() bool {
		if m.Err() != "" {
			return true
		}
		return len(programs.Of(programs.Browses, b.a.Snap.Get().Versions))+len(programs.Of(programs.Browses, m.Get().Available)) > 0
	}
	ui.Show(some, func() {
		kit.Section(icon.Globe, "Browser", "The browser beside your agents, and what blocks ads in it. They're kept up to date.", func() {
			kit.ErrorBox(func() string {
				if m.Err() == "" {
					return ""
				}
				return "Couldn't read which versions there are: " + m.Err()
			})
			forms.Facts(96, func() { programs.Show(b.a, "", m, programs.Browses) })
		})
	})
}
