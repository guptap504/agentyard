package browser

import (
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/programs"
)

// versions is the browser's section of the settings: which version it and its
// ad blocker have. They're only on this computer.
func (b *browser) versions() {
	m := forms.NewMachine(b.a)
	b.a.Post(func() { m.At("") }) // not while the view is made
	kit.Section(icon.Globe, "Browser", "The browser beside your agents, and what blocks ads in it. They're kept up to date.", func() {
		kit.ErrorBox(func() string {
			if m.Err() == "" {
				return ""
			}
			return "Couldn't read which versions there are: " + m.Err()
		})
		programs.List(b.a, "", m, programs.Browses)
	})
}
