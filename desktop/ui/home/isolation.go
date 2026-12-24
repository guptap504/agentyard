package home

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

func sandbox(m core.Machine, id string) core.Sandbox {
	for _, b := range m.Sandboxes {
		if b.ID == id {
			return b
		}
	}
	return core.Sandbox{ID: id, Label: id}
}

// unisolated says that agents here run as the user, and what an admin could
// do about it, the strongest first. agentyard runs none of it.
func unisolated(a *app.App, machine *app.Load[core.Machine]) {
	ui.DynamicOn(func() string { return key(machine.Value.Get()) }, func(string) {
		m := machine.Value.Peek()
		var steps []core.Sandbox
		for _, b := range m.Sandboxes {
			// A dev container is an agent's own choice, never the default.
			if !b.Available && b.Upgrade != nil && b.ID != "devcontainer" {
				steps = append(steps, b)
			}
		}
		body := "Each one runs as you, and can read and change everything your account can"
		if why := sandbox(m, "vm").Why; why != "" {
			body += " (" + why + ")"
		}
		body += "."
		if len(steps) > 0 {
			body += " One admin command would give them a sandbox:"
		}
		ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
			kit.Note(kit.Warn, icon.Unisolated, "Agents on this machine run without isolation", body)
			for i, b := range steps {
				if i == 0 {
					head := "How to get " + b.Label + " on this computer"
					if len(steps) > 1 {
						head += " (strongest)"
					}
					kit.Note(kit.Info, icon.CircleHelp, head, "", func() { step(a, m, b, machine) })
					continue
				}
				// The others stay one line until opened.
				open := ui.NewSignal(false)
				kit.Note(kit.Info, icon.CircleHelp, "", "", func() {
					ui.ButtonBase().Label("Or: how to get "+b.Label).Expanded(open).OnClick(func() { open.Set(!open.Peek()) }).Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(8), s.Radius(4)).Children(func() {
						ui.Text("Or: how to get "+b.Label+" on this computer").Style(kit.Grow, s.FontSize(14), s.FontWeight(s.Medium))
						ui.Show(func() bool { return !open.Get() }, func() { ui.Text("show the command").Style(s.Opacity(0.7)) })
					})
					ui.Show(open, func() { step(a, m, b, machine) })
				})
			}
		})
	})
}

// key is what the note shows of a machine.
func key(m core.Machine) string {
	out := m.Default
	for _, b := range m.Sandboxes {
		out += "\x00" + b.ID + b.Why
		if b.Upgrade != nil {
			out += b.Upgrade.Command
		}
	}
	return out
}

func step(a *app.App, m core.Machine, b core.Sandbox, machine *app.Load[core.Machine]) {
	u, n := b.Upgrade, 0
	line := func(text string) {
		n++
		ui.Text(strconv.Itoa(n) + ". " + text).Style(s.FontWeight(s.Medium))
	}
	why := ""
	if b.Why != "" {
		why = strings.ToUpper(b.Why[:1]) + b.Why[1:] + ". "
	}
	if u.Gives != "" {
		why += "This gives " + u.Gives + "."
	}
	if why != "" {
		ui.Text(why).Selectable()
	}
	where := ""
	if m.OS == "windows" {
		where = ", in a Command Prompt opened with Run as administrator"
	}
	line("Someone with admin rights runs this once on this computer" + where + ":")
	kit.CodeBox(u.Command)
	if u.Relogin {
		line("Log out and back in: the group only applies from the next login.")
	}
	if u.Restart {
		line("Restart this computer: it takes effect after a restart.")
	}
	check := a.NewCall()
	ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(8)).Children(func() {
		line("Then:")
		kit.BusyButton(kit.Outline, kit.XS, icon.RefreshCw, "Check again", check.Busy, func() {
			check.Run(func() error { _, err := a.Core.Recheck(); return err }, machine.Reload)
		})
		ui.Text("sets this computer up again and restarts the daemon; running agents keep going.").Style(s.Opacity(0.8))
	})
	kit.ErrorBox(check.Err.Get)
	ui.Text("agentyard never runs admin commands itself.").Style(s.Opacity(0.7))
}
