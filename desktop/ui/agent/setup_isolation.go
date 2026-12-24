package agent

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// card is one choice of a radio group drawn as a card.
type card struct {
	value        string
	icon         *ui.SVG
	label, badge string
	detail       string
	note         string // what to know before choosing it, in amber
	off          bool
	warn         bool // an amber choice: it isolates nothing
}

func (c card) show(v *ui.Signal[string]) ui.Element {
	tint := s.Of(s.Checked(s.BorderColor(s.Hex("#0ea5e9b3")), s.Background(s.Hex("#0ea5e91a"))))
	look := kit.Muted
	if c.warn {
		tint = s.Of(s.Checked(s.BorderColor(s.Hex("#f59e0bb3")), s.Background(s.Hex("#f59e0b1a"))))
		look = s.TextColor(kit.Amber)
	}
	return ui.RadioBase(v, c.value).Label(c.label).Description(c.detail).Disabled(c.off).
		Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(10), s.Padding(10, 12), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Hover(s.Background(kit.AccentHalf)), tint).Children(func() {
		ui.Icon(c.icon).Style(kit.I16, look, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
		ui.Column().Style(kit.Grow, s.Gap(3)).Children(func() {
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				ui.Text(c.label).Style(s.FontSize(14), s.FontWeight(s.Medium))
				if c.badge != "" {
					ui.Text(c.badge).Style(s.FontSize(11), s.Padding(1, 6), s.Radius(999), s.Background(kit.Accent), kit.Muted, kit.One)
				}
			})
			ui.Text(c.detail).Style(kit.Small)
			if c.note != "" {
				ui.Text(c.note).Style(s.FontSize(12), s.TextColor(kit.Amber))
			}
		})
		ui.Row().Style(kit.Row, s.Justify(s.Center), kit.Square(16), s.Radius(8), s.BorderWidth(1), s.NoShrink(true), s.Margin(2, 0, 0, 0), s.Dynamic(func() s.Attr {
			if v.Get() == c.value {
				return s.Of(s.BorderColor(s.Hex("#0ea5e9")), s.Background(s.Hex("#0ea5e9")))
			}
			return s.BorderColor(s.Palette.Border)
		})).Children(func() {
			ui.Show(func() bool { return v.Get() == c.value }, func() { kit.Dot(6, s.Hex("#ffffff")) })
		})
	})
}

// isolationPicker chooses how the agent is contained: Automatic (the
// machine's best), or one of its sandboxes. Unavailable ones say why and show
// the admin step that would make them available, which agentyard never runs.
// folder, unless "", names what the sandbox gets in place of "its project
// folder".
func isolationPicker(m *setup, harness, v *ui.Signal[string], folder string) {
	ui.DynamicOn(m.ready, func(ready bool) {
		if !ready {
			waiting(m)
			return
		}
		ui.DynamicOn(m.key, func(string) { // again only when it answers otherwise
			mc := m.load.Value.Peek()
			best := card{icon: icon.Wand2, label: "Automatic", detail: "The best " + m.here() + " has, unless your mesh defaults choose (a repo's .agentyard.yaml can't set isolation)."}
			if mc.Default != "" {
				best.badge = sandboxOf(mc, mc.Default).Label
			}
			cards := []card{best}
			for _, x := range mc.Sandboxes {
				c := card{value: x.ID, icon: isolationIcon(x.ID), label: x.Label, detail: x.Detail, warn: !x.Isolated, off: !x.Available}
				if folder != "" {
					c.detail = strings.ReplaceAll(c.detail, "its project folder", folder)
				}
				switch {
				case !x.Available:
					why := x.Why
					if why == "" {
						why = "not on this machine"
					}
					c.detail = "Unavailable: " + why + "."
					if x.Upgrade != nil {
						c.detail += " One admin command makes it available: see below."
					}
				case x.Warning != "":
					c.note = "Differs here: choose it to see how."
				}
				cards = append(cards, c)
			}
			ui.RadioGroup(func() {
				for two := range slices.Chunk(cards, 2) {
					ui.Row().Style(kit.Wide, s.Align(s.Stretch), s.Gap(8)).Children(func() {
						for _, c := range two {
							c.show(v).Style(s.Grow(1), s.Basis(0), s.MinWidth(0))
						}
						if len(two) == 1 {
							ui.Box().Style(s.Grow(1), s.Basis(0), s.Padding(0, 13)) // a card's own
						}
					})
				}
			}).Label("Isolation").Style(kit.Wide, s.Direction(s.Vertical), s.Gap(8))
			ui.DynamicOn(func() [2]string { return [2]string{v.Get(), m.harness(harness.Get())} }, func(at [2]string) {
				x := ui.Untrack(func() core.Sandbox { return m.sandbox(m.isolation(at[0])) })
				switch {
				case x.ID == "none":
					noIsolation(m, mc, at[0] == "", mc.Asks[at[1]])
				case x.Available && x.Warning != "":
					kit.Note(kit.Warn, icon.AlertTriangle, x.Label+" here works a little differently", x.Warning)
				}
			})
			adminSteps(m, mc)
		})
	})
}

// waiting stands for what the machine hasn't said yet.
func waiting(m *setup) {
	ui.Show(func() bool { return m.load.Err.Get() == "" }, func() {
		ui.Row().Role(ui.RoleStatus).Style(kit.Row, s.Gap(8), kit.Small).Children(func() {
			kit.Spinner(14)
			ui.Text("Asking " + m.here() + " what it offers…")
		})
	})
}

// noIsolation says what an unisolated agent can do; asks is how its harness
// asks before tools.
func noIsolation(m *setup, mc core.Machine, automatic bool, asks string) {
	title := "No isolation"
	if automatic {
		title = "Automatic means no isolation here"
	}
	if asks == "" {
		asks = "Its harness asks before it uses tools"
	}
	kit.Note(kit.Warn, icon.AlertTriangle, title, "The agent runs as you: it can read and change everything your account can, on this machine and anywhere your account reaches.", func() {
		ui.Text(asks + ", unless its permissions are set to skip.").Style(s.Opacity(0.9))
		if automatic && len(upgrades(mc)) > 0 {
			ui.Text("An admin command below would isolate it.").Style(s.FontWeight(s.Medium))
		}
	})
}

// upgrades are the sandboxes an admin step would make available, the
// strongest first.
func upgrades(mc core.Machine) []core.Sandbox {
	return slices.DeleteFunc(slices.Clone(mc.Sandboxes), func(x core.Sandbox) bool { return x.Available || x.Upgrade == nil })
}

// adminSteps says, for each sandbox an admin could make available, the exact
// command to copy, what to do after it, and a button that checks again (on
// this machine) or the command that does (on another). agentyard never runs
// any of it.
func adminSteps(m *setup, mc core.Machine) {
	all := upgrades(mc)
	for i, x := range all {
		title := "How to get " + x.Label + " on " + m.here()
		if i == 0 {
			if len(all) > 1 {
				title += " (strongest)"
			}
			kit.Note(kit.Info, icon.CircleHelp, title, "", func() { adminStep(m, mc, x) })
			continue
		}
		open := ui.NewSignal(false) // the others stay one line until opened
		kit.Note(kit.Info, icon.CircleHelp, "", "", func() {
			co := ui.CollapsibleBase(open)
			co.Trigger.Label("Or: "+title).Style(kit.Row, kit.Wide, s.Gap(8), s.Radius(4)).Children(func() {
				ui.Text("Or: "+title).Style(kit.Grow, s.FontSize(14), s.FontWeight(s.Medium))
				ui.Show(open, func() {}, func() { ui.Text("show the command").Style(s.Opacity(0.7)) })
			})
			co.Panel(func(ui.Element) { adminStep(m, mc, x) })
		})
	}
}

func adminStep(m *setup, mc core.Machine, x core.Sandbox) {
	u, windows, n := x.Upgrade, mc.OS == "windows", 0
	ui.Column().Style(kit.Wide, s.Gap(6)).Children(func() {
		say := func(t string) {
			n++
			ui.Text(string(rune('0'+n)) + ". " + t).Style(s.FontWeight(s.Medium))
		}
		var why []string
		if x.Why != "" {
			why = append(why, upper(x.Why)+".")
		}
		if u.Gives != "" {
			why = append(why, "This gives "+u.Gives+".")
		}
		if len(why) > 0 {
			ui.Text(strings.Join(why, " "))
		}
		once := "Someone with admin rights runs this once on " + m.here()
		if windows {
			once += ", in a Command Prompt opened with Run as administrator"
		}
		say(once + ":")
		kit.CodeBox(u.Command)
		if u.Relogin {
			again := "Log out and back in"
			if m.host != "" {
				again += " (a new ssh session to " + m.host + ")"
			}
			say(again + ": the group only applies from the next login.")
		}
		if u.Restart {
			say("Restart " + m.here() + ": it takes effect after a restart.")
		}
		if m.host != "" {
			bin, on := "~/.agentyard/bin/agentyard", "Then, on "+m.host
			if windows {
				bin, on = `%USERPROFILE%\.agentyard\bin\agentyard.exe`, on+" (a Command Prompt, no admin)"
			}
			say(on + ", set it up again and restart its daemon:")
			kit.CodeBox(bin + " setup && " + bin + " daemon restart")
		} else {
			say("Then check again: it sets " + m.here() + " up again and restarts the daemon; running agents keep going.")
			call, said := m.a.NewCall(), ui.NewSignal("")
			ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
				kit.BusyButton(kit.Outline, kit.XS, icon.RefreshCw, "Check again", call.Busy, func() {
					msg := ""
					call.Run(func() (err error) {
						msg, err = m.a.Core.Recheck()
						return err
					}, func() {
						said.Set(upper(msg))
						m.read()
					})
				})
				ui.Text(said).Role(ui.RoleStatus).Style(kit.Grow)
			})
			kit.ErrorBox(call.Err.Get)
		}
		ui.Text("agentyard never runs admin commands itself.").Style(s.Opacity(0.7))
	})
}
