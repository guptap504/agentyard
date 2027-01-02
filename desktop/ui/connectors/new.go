package connectors

// A new account: of what, chosen among the connectors that are here and those
// that people share, or something of the user's own.

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/shelf"
	lua "github.com/guptap504/agentyard/internal/connectors"
)

// own is the menu of the ways to add a connector that nobody shares.
func (v *view) own(size kit.Size) {
	then := func(fn func()) func() {
		return func() { v.picking.Set(false); fn() }
	}
	kit.Button(kit.Outline, size, icon.Plug, "Add your own", func() {}).Menu(kit.Menu(func() []kit.MenuItem {
		return []kit.MenuItem{
			{Text: "Add an MCP server…", Run: then(func() { v.serving.Set(true) })},
			{Text: "Write a connector…", Run: then(func() { v.naming.Set(true) })},
			{Text: "From a file…", Run: then(v.pick)},
		}
	}))
}

// service is what an account can be of.
type service struct {
	Name, Title, About string
	Here               bool
}

// services are they, those that are here first.
func (v *view) services() (out []service) {
	for _, x := range v.all.Value.Get().Plugins {
		// Without a sign-in, a second is as the first.
		if x.Broken == "" && (x.Sign.Kind != lua.SignNone || len(v.users(x.Name)) == 0) {
			out = append(out, service{x.Name, x.Title, x.About, true})
		}
	}
	for _, p := range v.plugins.Value.Get().List {
		if !p.Newer && !v.has(p.Name) {
			out = append(out, service{p.Name, p.Title, p.About, false})
		}
	}
	find := v.findNew.Get()
	return slices.DeleteFunc(out, func(x service) bool { return !shelf.Matches(find, x.Name, x.Title, x.About) })
}

func (v *view) newDialog() {
	ui.Watch(v.picking.Get, func(on, _ bool) {
		if !on {
			v.findNew.Set("")
		}
	})
	kit.Dialog{Title: "Add an account on " + forms.Where(v.host), Icon: icon.Plug, Width: 560, Height: 560,
		Description: "Choose the service. Your sign-in is kept on " + forms.Where(v.host) + ", and agents never see it.",
		Under:       func() { kit.SearchFirst(v.findNew, "Search the services", "Search the services") },
		Body: func() {
			v.wentWrong()
			ui.Show(func() bool {
				return len(v.services()) == 0 && v.plugins.Ready.Get()
			}, func() {
				ui.Text(func() string {
					if strings.TrimSpace(v.findNew.Get()) == "" {
						return "There's nothing to choose from yet."
					}
					return "No service matches."
				}).Style(kit.Muted, s.FontSize(14))
			})
			ui.Show(func() bool { return !v.plugins.Ready.Get() && v.plugins.Err.Get() == "" }, func() { kit.Spinner(18) })
			ui.Column().Role(ui.RoleGroup).Label("Services").Style(kit.Wide, s.Gap(2)).Children(func() {
				ui.For(v.services, func(x service) service { return x }, func(x service) {
					ui.ButtonBase().Label("An account of "+x.Title).OnClick(func() {
						v.picking.Set(false)
						if x.Here {
							v.another(x.Name, x.Title)
						} else {
							v.look(x.Name)
						}
					}).Style(kit.Row, kit.Wide, s.Justify(s.Start), s.NoShrink(true), s.MinHeight(48), s.Gap(12), s.Padding(6, 10), s.Radius(8), s.Hover(s.Background(kit.Accent))).Children(func() {
						ui.Icon(icon.Plug).Style(kit.I16, kit.Muted, s.NoShrink(true))
						ui.Column().Style(kit.Grow, s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(kit.Visible(x.Title)).Style(s.FontSize(14), s.FontWeight(s.Medium), kit.One)
							ui.Text(kit.Visible(x.About)).Style(kit.Small, kit.One).TooltipTruncated()
						})
						if x.Here {
							kit.Badge(kit.Neutral, "Installed")
						}
					})
				})
			})
		},
		Footer: func() {
			v.own(kit.MD)
			ui.Box().Style(kit.Grow)
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { v.picking.Set(false) })
		},
	}.Show(v.picking)
}
