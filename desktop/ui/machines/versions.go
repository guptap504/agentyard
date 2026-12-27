package machines

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/versions"
)

// versions are the coding agents, and the smolvm, that the machine host's
// ("" this one) agents run: which version, whether that's the newest, and a button that
// looks for newer ones now. A menu keeps agents on one version, or lets them
// follow the newest. Nothing for a machine without agents, or whose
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
		forms.Fact("Versions", func() {
			ui.For(all, func(v versions.Status) string {
				return v.Harness + "\x00" + v.Version + v.Text() + strings.Join(v.Choices, " ")
			}, func(v versions.Status) {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.Align(s.Start), s.Wrap(true)).Children(func() {
					if len(v.Choices) == 0 { // an agentyard that can't keep one
						ui.Text(v.Label + " " + harness.Plain(v.Version))
					} else {
						ui.Text(v.Label).Style(s.Width(110), s.Margin(7, 0, 0, 0))
						f.version(host, v, m)
					}
					ui.Dynamic(func() {
						text, look, top := v.Text(), kit.Muted, float32(0)
						if len(v.Choices) > 0 {
							top = 7 // beside the menu's text
						}
						switch {
						case call.Busy.Get() && v.State != versions.Checking:
							text = "checking"
						case v.State == versions.Refused:
							look = s.TextColor(kit.Amber)
						}
						t := ui.Text(text).Role(ui.RoleStatus).Style(look, kit.Grow, s.MinWidth(160), s.Margin(top, 0, 0, 0), s.MaxLines(4)).Selectable()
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
			b.Label("Look for newer versions on " + where)
			kit.Tip(b, "Newer ones are tried on that machine first. Agents get them at their next start or restart.", "")
			kit.ErrorBox(call.Err.Get)
		})
	})
}

// version is the menu of the versions that agents can use.
func (f *feature) version(host string, v versions.Status, m *forms.Machine) {
	call := f.a.NewCall()
	now := func() string {
		if v.Kept {
			return v.Version
		}
		return ""
	}
	pick := ui.NewSignal(now())
	ui.Watch(pick.Get, func(to, _ string) {
		if to == now() {
			return
		}
		call.Run(func() error {
			err := f.a.Core.UseVersion(host, v.Harness, to)
			if err != nil {
				f.a.Post(func() { pick.Set(now()) })
			}
			return err
		}, func() { m.Reload() })
	})
	where := forms.Here()
	if host != "" {
		where = host
	}
	ui.Column().Style(s.Width(230), s.Gap(4)).Children(func() {
		kit.Select(pick, v.Label+"'s version on "+where, func() []kit.Option {
			out := []kit.Option{{Label: "Newest that works", Detail: harness.Plain(v.Version)}}
			if v.Kept {
				out[0].Detail = "each new one is tried here first"
			}
			for _, c := range v.Choices {
				o := kit.Option{Value: c, Label: "Stay on " + harness.Plain(c)}
				if c == v.Version && !v.Kept {
					o.Detail = "the one agents use now"
				}
				out = append(out, o)
			}
			return out
		})
		kit.ErrorBox(call.Err.Get)
	})
}
