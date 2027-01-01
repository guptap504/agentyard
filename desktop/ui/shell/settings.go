package shell

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// settings is the list of the settings' sections, beside the one on screen:
// their icons alone where there's no room for both.
func (sh *Shell) settings(room ui.Reader[ui.Size]) {
	const least = 640
	a := sh.a
	wide := func() bool { w := room.Get().Width; return w == 0 || w >= least }
	ui.Column().Role(ui.RoleNavigation).Label("Settings").Style(s.NoShrink(true), s.Height(s.Fill), s.Gap(2), s.Padding(12, 8), s.BorderWidth(0, 1, 0, 0), s.BorderColor(kit.Hairline), s.Dynamic(func() s.Attr {
		if wide() {
			return s.Width(196)
		}
		return s.Width(49)
	})).Children(func() {
		for _, v := range app.SettingViews {
			b := ui.ButtonBase().Label(v.Title).Checked(func() bool { return a.View.Get().Kind == v.Kind }).OnClick(func() { a.Show(app.View{Kind: v.Kind}) }).
				Style(kit.Row, kit.Wide, s.Justify(s.Start), s.NoShrink(true), s.Height(32), s.Gap(8), s.Padding(0, 9), s.Radius(8), kit.Muted,
					s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)), s.Checked(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
				ui.Icon(v.Icon).Style(kit.I14)
				ui.Show(wide, func() { ui.Text(v.Title).Style(kit.One) })
			})
			b.Tooltip(func() string {
				if wide() {
					return ""
				}
				return v.Title
			})
		}
	})
}
