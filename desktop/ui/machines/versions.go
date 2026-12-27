package machines

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/versions"
)

// versions are the coding agents that the machine host's ("" this one)
// agents run: which version, whether that's the newest, and a button that
// looks for newer ones now. Nothing for a machine without agents, or whose
// agentyard is too old to say.
func (f *feature) versions(host string, m *forms.Machine) {
	call := f.a.NewCall()
	all := func() []versions.Status {
		if host == "" {
			return f.a.Snap.Get().Versions
		}
		return m.Get().Versions
	}
	ui.Show(func() bool { return len(all()) > 0 }, func() {
		forms.Fact("Coding agents", func() {
			ui.For(all, func(v versions.Status) string { return v.Harness + "\x00" + v.Version + v.Text() }, func(v versions.Status) {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
					ui.Text(v.Label + " " + harness.Plain(v.Version))
					ui.Dynamic(func() {
						text, look := v.Text(), kit.Muted
						switch {
						case call.Busy.Get() && v.State != versions.Checking:
							text = "checking"
						case v.State == versions.Refused:
							look = s.TextColor(kit.Amber)
						}
						t := ui.Text(text).Role(ui.RoleStatus).Style(look, kit.Grow, s.MaxLines(4)).Selectable()
						if v.State == versions.Refused && v.Failed.Why != "" {
							kit.Tip(t, v.Failed.Why, "")
						}
					})
				})
			})
			b := kit.BusyButton(kit.Outline, kit.XS, icon.Update, "Check now", call.Busy, func() {
				call.Run(func() error { _, err := f.a.Core.CheckVersions(host); return err }, func() { m.Reload() })
			})
			where := forms.Here()
			if host != "" {
				where = host
			}
			b.Label("Look for newer coding agents on " + where)
			kit.Tip(b, "Newer ones are tried here first, with a stand-in for the model. Agents get them at their next start or restart.", "")
			kit.ErrorBox(call.Err.Get)
		})
	})
}
