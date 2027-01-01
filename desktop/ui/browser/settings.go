package browser

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/programs"
)

// settings has the versions of the browser and of its ad blocker, which are
// only on this computer.
func (b *browser) settings() {
	kit.Settings(b.versions)
}

func (b *browser) versions() {
	m := forms.NewMachine(b.a)
	b.a.Post(func() { m.At("") }) // not while the view is made
	kit.Alone("The browser beside your agents, and what blocks ads in it. They're kept up to date.", func() {
		ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
			kit.ErrorBox(func() string {
				if m.Err() == "" {
					return ""
				}
				return "Couldn't read which versions there are: " + m.Err()
			})
			forms.Facts(96, func() { programs.Show(b.a, "", m, programs.Browses, true) })
		})
	})
}
