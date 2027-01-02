package machines

import (
	"context"
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// macOS lets an agent without isolation record the screen or control other
// apps by the app it answers to: every agent runs in a terminal of agentyard's
// Rex server, which answers to the app that started the daemon that started
// it. The grant goes to that app, and only by hand.

type permission struct {
	id          native.Permission
	label, what string
	on          func(core.MacPermissions) bool
}

var permissions = []permission{
	{native.ScreenRecording, "Screen Recording", "screenshots and recording the screen", func(p core.MacPermissions) bool { return p.ScreenRecording }},
	{native.Accessibility, "Accessibility", "clicking and typing in other apps", func(p core.MacPermissions) bool { return p.Accessibility }},
}

// mac is the fact of this computer's page about them; nothing off macOS.
func (f *feature) mac() {
	a := f.a
	load := app.NewLoad(a, a.Core.MacPermissions)
	forms.Now(load.Reload)
	open, byHand, guide := ui.NewSignal(false), ui.NewSignal(false), a.NewCall()
	ctx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop) // leaving the view closes the guide
	ui.Show(func() bool { return load.Value.Get() != nil || load.Err.Get() != "" }, func() {
		fact("Permissions", false, func() {
			ui.Column().Style(kit.Wide, s.Align(s.Start)).Children(func() {
				ui.Dynamic(func() {
					if e := load.Err.Get(); e != "" {
						ui.Text("Screen Recording and Accessibility couldn't be read: "+e).Style(kit.Wide, s.TextColor(kit.Red)).Selectable()
					}
					p := load.Value.Get()
					if p == nil {
						return
					}
					name := or(p.Name, "the app")
					text, on := summary(*p)
					co := ui.CollapsibleBase(open)
					co.Trigger.Label(text).Style(kit.Row, s.Gap(6), s.Radius(6), kit.Muted, s.Hover(s.TextColor(s.Palette.Text))).Children(func() {
						if on {
							ui.Icon(icon.ShieldCheck).Style(kit.I14, s.TextColor(kit.Green))
						} else {
							ui.Icon(icon.ShieldAlert).Style(kit.I14, s.TextColor(kit.Amber))
						}
						ui.Text(text).Style(s.Shrink(1), s.MinWidth(0))
						ui.Icon(icon.ChevronDown).Style(kit.I12)
					})
					co.Panel(func(el ui.Element) {
						el.Style(kit.Wide, s.Gap(10), s.Padding(8, 0, 0, 0))
						ui.Text(who(*p, name)).Style(kit.Small).Selectable()
						if p.Error != "" {
							ui.Text(p.Error).Style(s.FontSize(12), s.TextColor(kit.Red)).Selectable()
						}
						if p.App != "" {
							f.grant(ctx, *p, name, load, byHand, guide)
						}
						kit.Note(kit.Warn, icon.ShieldAlert, "", "Once on, every agent without isolation, and anything else "+name+" runs, can see your screen or control your Mac.")
					})
				})
			})
		})
	})
}

func summary(p core.MacPermissions) (text string, on bool) {
	if !p.Checked {
		return "Screen Recording and Accessibility: added by hand, for agents without isolation", false
	}
	var off []string
	for _, x := range permissions {
		if !x.on(p) {
			off = append(off, x.label)
		}
	}
	if len(off) == 0 {
		return "Screen Recording and Accessibility: on for agents without isolation (via " + or(p.Name, "the app") + ")", true
	}
	return strings.Join(off, " and ") + ": off for agents without isolation", false
}

// who says which app gets them, and why that one.
func who(p core.MacPermissions, name string) string {
	switch {
	case p.App != "" && p.Rex:
		return "For computer use or screenshots by an agent without isolation. Every agent runs in a terminal of agentyard's Rex server, and macOS judges them all as the app that started it: here " + name +
			", which started the daemon that started the server. The server keeps running across daemon restarts and keeps that app; to change it, run agentyard down and start agentyard from the app you want. macOS never asks for these two on its own, so " + name +
			" has to be added to each list. The agents' own programs and Rex don't need adding. Agents in a sandbox run Linux and can't use them."
	case p.Rex:
		return "agentyard's Rex server wasn't started from an app that agentyard knows of (launchd, ssh or another program started it), so macOS may have no app to give these to. Run agentyard down, then start agentyard from this app or with agentyard up in a terminal app; then add that app to each list."
	case p.App != "":
		return "For computer use or screenshots by an agent without isolation. macOS gives these to the app that started agentyard's daemon, here " + name +
			": the daemon, Rex and every agent in it, with all they run, share its permissions. macOS never asks for these two on its own, so " + name +
			" has to be added to each list. The agents' own programs and Rex don't need adding. Agents in a sandbox run Linux and can't use them."
	}
	return "agentyard's daemon wasn't started from an app (launchd or ssh started it), so macOS has no app to give these to, and agents without isolation can't have them. Quit the daemon and start it from this app, or with agentyard up in a terminal app; then add that app to each list."
}

// grant is each permission with the way to turn it on: a guide beside the
// system's page, else by hand.
func (f *feature) grant(ctx context.Context, p core.MacPermissions, name string, load *app.Load[*core.MacPermissions], byHand *ui.Signal[bool], guide *app.Call) {
	a := f.a
	for _, x := range permissions {
		ui.Row().Role(ui.RoleGroup).Label(x.label).Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			on := p.Checked && x.on(p)
			if on {
				ui.Icon(icon.Check).Style(kit.I14, s.TextColor(kit.Green))
			} else {
				ui.Icon(icon.CircleDashed).Style(kit.I14, kit.Muted)
			}
			ui.Column().Style(kit.Grow).Children(func() {
				ui.Text(x.label).Style(s.FontSize(14))
				ui.Text("For " + x.what).Style(kit.Small)
			})
			if on {
				kit.Badge(kit.Good, "on")
				return
			}
			if p.Checked {
				kit.Badge(kit.Warn, "off")
			}
			kit.BusyButton(kit.Outline, kit.XS, nil, "Turn on…", guide.Busy, func() {
				var got core.Guided
				guide.Run(func() (err error) {
					got, err = a.Core.GuideMac(ctx, x.id)
					if errors.Is(err, context.Canceled) {
						err = nil
					}
					return err
				}, func() {
					if got.Manual {
						byHand.Set(true)
					}
					load.Reload()
				})
			}).Label("Turn on " + x.label)
		})
	}
	kit.ErrorBox(func() string { return guide.Err.Get() })
	co := ui.CollapsibleBase(byHand)
	co.Trigger.Label("Do it by hand").Style(kit.Row, s.Gap(4), s.FontSize(12), s.TextColor(kit.Sky), s.AlignSelf(s.Start), s.Hover(s.Underline(true))).Children(func() {
		ui.Text("Do it by hand")
		ui.Icon(icon.ChevronDown).Style(kit.I12)
	})
	co.Panel(func(el ui.Element) {
		el.Style(kit.Wide, s.Gap(8))
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(4)).Children(func() {
			ui.Text(p.App).Style(kit.Mono, kit.Small, kit.Grow).Selectable()
			kit.Button(kit.Ghost, kit.XS, icon.FolderSearch, "Show in Finder", func() { a.Act("Showing "+name, func() error { return a.Sys.Reveal(p.App) }) })
			kit.Button(kit.Ghost, kit.XS, icon.Copy, "Copy path", func() { a.Sys.Copy(p.App) })
		})
		for i, x := range permissions {
			ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(6), s.FontSize(12), kit.Muted).Children(func() {
				ui.Text(string(rune('1'+i)) + ".")
				ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
					forms.LinkButton("Open "+x.label, func() { a.Act("Opening System Settings", func() error { return a.Sys.OpenPrivacySettings(x.id) }) })
					ui.Text("For " + x.what + ": click +, choose " + name + " (or drag it in from Finder), and switch it on.")
				})
			})
		}
	})
	if p.AdHoc {
		kit.Note(kit.Warn, icon.ShieldAlert, "", name+" isn't signed with an Apple Developer ID, so macOS takes each update for a new app: its entry stays in the list, even switched on, but no longer counts. After an update, select "+name+" in each list, remove it with −, and add it again.")
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Text("A program that's already running may need a restart to get them.").Style(kit.Grow, kit.Small)
		kit.BusyButton(kit.Ghost, kit.XS, icon.RefreshCw, "Check again", load.Busy, load.Reload).Label("Check the permissions again")
	})
}
