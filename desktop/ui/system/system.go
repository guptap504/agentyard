// Package system is agentyard itself: its daemon, stopping it, setting this
// computer up.
//
// STUB but for the shortcuts sheet. It must provide:
//   - SidebarFoot: whether the daemon runs, what's wrong with it (an older one
//     with its restart, mesh.yaml that didn't load, a start that failed), setup's
//     progress on the first start, delivery paused, and its menu.
//     (DaemonStatus.tsx, Download.tsx)
//   - Overlay: Stop agentyard… on App.StopAgentyard: what stops, then
//     core.StopAgentyard with its core.Stopping lines. (StopAgentyard.tsx)
//   - Commands: start the resident agents, pause and resume all delivery,
//     restart the daemon, stop agentyard. (Palette.tsx)
//
// Already built elsewhere: updates (MyGo's updater has its window; settings and
// the sidebar's line are the shell's), notifications (shell/notify.go), keeping
// awake.
package system

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{
		Name: "system",
		SidebarFoot: func() {
			ui.Row().Style(kit.Row, s.Gap(8), s.Padding(5, 8), kit.Small).Children(func() {
				ui.Box().Style(kit.Square(6), s.Radius(3), s.Margin(0, 4), s.NoShrink(true), s.Dynamic(func() s.Attr {
					if a.Snap.Get().Daemon != nil {
						return s.Background(kit.Green)
					}
					return s.Background(s.Palette.TextMuted)
				}))
				ui.Text(func() string {
					switch m := a.Snap.Get(); {
					case m.Daemon != nil:
						return "daemon running"
					case m.DaemonStarting:
						return "starting the daemon…"
					case m.DaemonStartError != "":
						return "the daemon didn't start"
					}
					return "daemon not running"
				}).Style(kit.One)
			})
		},
		Overlay: func() {
			kit.Dialog{Title: "Stop agentyard", Body: func() { kit.Placeholder("system", "Stopping agentyard will be here.") }}.Show(a.StopAgentyard)
			kit.Dialog{Title: "Keyboard shortcuts", Description: "They work in a terminal too: the app takes them before the program does.", Width: 768,
				Body: func() { shortcuts(a) }}.Show(a.Shortcuts)
		},
		Commands: func() []app.Command {
			return []app.Command{{ID: "stop", Group: "agentyard", Title: "Stop agentyard…", Words: "quit down shut", Icon: icon.Power, Run: func() { a.StopAgentyard.Set(true) }}}
		},
	}
}

// shortcuts is every key, the features' own after the app's.
func shortcuts(a *app.App) {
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
