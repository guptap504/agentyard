package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

// Placeholder stands where a feature that isn't built yet goes.
func Placeholder(name, what string) ui.Element {
	return ui.Column().Style(s.Grow(1), Wide, s.Align(s.Center), s.Justify(s.Center), s.Gap(8), s.Padding(24)).Children(func() {
		ui.Icon(icon.CircleDashed).Style(Square(20), Muted)
		ui.Text(name).Style(s.FontSize(14), s.FontWeight(s.Medium))
		ui.Text(what).Style(Small, s.MaxWidth(420), s.TextAlign(s.Center))
	})
}
