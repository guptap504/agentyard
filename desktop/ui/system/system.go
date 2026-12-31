// Package system is agentyard itself, on this machine: its daemon at the
// sidebar's foot, stopping everything (stop.go), and the shortcuts sheet.
//
// The rest of it is elsewhere: updates and keeping awake in package shell and
// settings, macOS's permissions in package machines.
package system

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	d := newDaemon(a)
	return app.Feature{
		Name:        "system",
		AppMenu:     d.menu,
		SidebarFoot: d.foot,
		Overlay: func() {
			d.stop()
			q, mod := ui.NewSignal(""), "ctrl"
			if a.Keys.Mac {
				mod = "cmd"
			}
			ui.Watch(a.Shortcuts.Get, func(on, _ bool) {
				if on {
					q.Set("")
				}
			})
			kit.Dialog{Title: "Keyboard shortcuts", Description: "They work in a terminal too: the app takes them before the program does.", Width: 768, Height: 720,
				Under: func() { kit.SearchFirst(q, "Search shortcuts", "Search, like “new shell” or “"+mod+" left”") },
				Body:  func() { shortcuts(a, q) }}.Show(a.Shortcuts)
		},
		Commands: d.commands,
		Start: func() {
			app.On(a, d.setupStep)
			app.On(a, func(e core.Stopping) { d.lines.Set(append(slices.Clone(d.lines.Peek()), e.Line)) })
		},
	}
}

// shortcuts is every key, the features' own after the app's, or those that a
// search finds.
func shortcuts(a *app.App, q *ui.Signal[string]) {
	all := a.Keys.Sheet()
	for _, f := range a.Features {
		if f.Sheet != nil {
			all = append(all, f.Sheet()...)
		}
	}
	col := func(gs []keys.Group) {
		ui.Column().Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Gap(20)).Children(func() {
			for _, g := range gs {
				ui.Column().Style(kit.Wide).Children(func() {
					ui.Text(g.Title).Role(ui.RoleHeading).Style(kit.Small, s.FontWeight(s.Medium), s.PaddingBottom(4))
					for i, it := range g.Items {
						line(it, i > 0)
					}
				})
			}
		})
	}
	ui.DynamicOn(func() string { return strings.TrimSpace(q.Get()) }, func(q string) {
		if q != "" {
			found := keys.Search(all, q)
			if len(found) == 0 {
				ui.Text("No shortcut found for “"+q+"”.").Style(kit.Wide, s.FontSize(14), kit.Muted, s.Padding(8, 0))
				return
			}
			col(found)
			return
		}
		ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(32)).Children(func() {
			// Halves as even as the groups allow.
			total, left, at := 0, 0, 0
			for _, g := range all {
				total += len(g.Items) + 1
			}
			for at < len(all) && 2*left+len(all[at].Items)+1 <= total {
				left += len(all[at].Items) + 1
				at++
			}
			col(all[:at])
			col(all[at:])
		})
	})
}

func line(it keys.Item, rule bool) {
	size := float32(14)
	if len(it.Keys) == 0 {
		size = 12
	}
	top := float32(0)
	if rule {
		top = 1
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(12), s.Padding(6, 0), s.BorderWidth(top, 0, 0, 0), s.BorderColor(kit.Hairline)).Children(func() {
		ui.Text(it.Text).Style(kit.Grow, s.FontSize(size))
		ui.Row().Style(kit.Row, s.Gap(4), s.NoShrink(true)).Children(func() {
			for _, k := range it.Keys {
				kit.Kbd(k)
			}
		})
	})
}
