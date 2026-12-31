package system

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

type phase int

const (
	asking phase = iota
	stopping
	stopped // the app quits in a moment
	failed
)

// stop is Stop agentyard…: the whole stop, unlike Quit, which leaves agents
// and the daemon running. Every agent here stops with its VM or sandbox, then
// the daemon and agentyard's own Rex server, as `agentyard down` does; then
// the app quits. Agents on other machines keep running.
func (d *daemon) stop() {
	a := d.a
	busy := func() bool { p := d.phase.Peek(); return p == stopping || p == stopped }
	ui.Watch(a.StopAgentyard.Get, func(on, _ bool) {
		if on && !busy() {
			d.phase.Set(asking)
			d.lines.Set(nil)
		} else if !on {
			a.DeleteData.Set(false)
		}
	})
	kept := "Their state is kept: they resume when started again."
	if a.Update.Peek().Store {
		kept = "Unless you delete it below, their state is kept: they resume when started again."
	}
	kit.Dialog{
		Title: "Stop agentyard?",
		Description: "Every agent on this machine stops with its VM or sandbox, then the daemon and agentyard's own Rex server, and the app quits. " +
			kept + " Quit, instead, leaves them running.",
		Width: 448,
		Keep:  busy,
		Body: func() {
			ui.DynamicOn(func() bool { return d.phase.Get() == asking }, func(ask bool) {
				if ask {
					d.whatStops()
				} else {
					d.stops()
				}
			})
		},
		Footer: func() {
			ui.DynamicOn(d.phase.Get, func(p phase) {
				switch p {
				case asking:
					kit.Button(kit.Outline, kit.MD, nil, "Cancel", func() { a.StopAgentyard.Set(false) }).AutoFocus()
					ui.DynamicOn(a.DeleteData.Get, func(all bool) {
						label := "Stop agentyard"
						if all {
							label = "Stop and delete its data"
						}
						kit.Button(kit.Danger, kit.MD, nil, label, d.stopNow)
					})
				case stopping, stopped:
					if p == stopping { // it may hang
						kit.Button(kit.Outline, kit.MD, nil, "Stop waiting", d.a.Core.StopWaiting)
					}
					kit.BusyButton(kit.Danger, kit.MD, nil, "Stopping", ui.NewSignal(true), nil)
				case failed:
					kit.Button(kit.Outline, kit.MD, nil, "Close", func() { a.StopAgentyard.Set(false) }).AutoFocus()
					kit.Button(kit.Danger, kit.MD, nil, "Try again", d.stopNow)
				}
			})
		},
	}.Show(a.StopAgentyard)
}

// whatStops says what a stop ends, as the mesh is now.
func (d *daemon) whatStops() {
	snap := d.a.Snap.Get
	ui.DynamicOn(func() string { return strings.Join(here(snap()), "\n") }, func(list string) {
		if list == "" {
			ui.Text("No agent runs on this machine.").Style(kit.Muted)
			return
		}
		ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
			ui.Text("Stopping:").Style(kit.Small)
			for _, x := range strings.Split(list, "\n") {
				name, st, _ := strings.Cut(x, " ")
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6), s.PaddingLeft(4)).Children(func() {
					ui.Text(name).Style(kit.One).TooltipTruncated() // a name can be wider than the dialog
					ui.Text(st).Style(kit.Small, s.NoShrink(true))
				})
			}
		})
	})
	line := func(text func() string, look ...s.Attr) {
		ui.Show(func() bool { return text() != "" }, func() { ui.Text(text).Style(look...) })
	}
	line(func() string { return failing(snap()) }, s.TextColor(kit.Amber))
	line(func() string { return elsewhere(snap()) }, kit.Small)
	if d.a.Update.Peek().Store { // its uninstall can't ask
		kit.Checkbox(d.a.DeleteData, "Also delete agentyard's data", "Agents' history, the logins agentyard keeps, the browser's tabs and sign-ins, tasks and settings: they can't be brought back. Your projects stay. Windows' list of apps opens after, to uninstall agentyard.")
	}
}

// stops is the stop under way, line by line.
func (d *daemon) stops() {
	ui.Show(func() bool { return d.phase.Get() == stopping }, func() {
		kit.Progress("Stopping agentyard", func() float64 { return -1 })
	})
	ui.Show(func() bool { return len(d.lines.Get()) > 0 }, func() {
		ui.Text(func() string { return strings.Join(d.lines.Get(), "\n") }).Role(ui.RoleLog).Style(kit.Wide, kit.Mono, kit.Small).Selectable()
	})
	ui.DynamicOn(d.phase.Get, func(p phase) {
		switch p {
		case stopped:
			ui.Text("agentyard stopped. The app quits now.").Role(ui.RoleStatus)
		case failed:
			ui.Text("Not everything stopped: " + d.why.Peek()).Role(ui.RoleAlert).Style(s.TextColor(kit.Red)).Selectable()
		}
	})
}

// stopNow asks about files that aren't saved, which the quit at the end would
// lose, before it stops anything.
func (d *daemon) stopNow() {
	run := func() {
		d.lines.Set(nil)
		d.phase.Set(stopping)
		stop := d.a.Core.StopAgentyard
		if d.a.DeleteData.Peek() {
			d.a.Engine().Close() // Windows deletes nothing that's open
			stop = d.a.Core.StopAndDelete
		}
		app.Go(d.a, func() (struct{}, error) { return struct{}{}, stop() }, func(_ struct{}, err error) {
			if err != nil {
				why := err.Error()
				if d.a.DeleteData.Peek() {
					why += ". The browser is closed until agentyard is opened again."
				}
				d.notStopped(why)
				return
			}
			d.phase.Set(stopped)
		})
	}
	d.asked = false
	if d.a.MayQuit(func() { d.asked = true; run() }) {
		run()
	}
}

// notStopped is a stop that failed: the app stays, so the answer about files
// that aren't saved doesn't count for the next quit.
func (d *daemon) notStopped(why string) {
	if d.asked {
		d.asked = false
		d.a.MayQuit(func() {})
	}
	d.why.Set(why)
	d.phase.Set(failed)
}

// here are this machine's agents that run, each with its state.
func here(m core.Snapshot) []string {
	var out []string
	for _, x := range m.Agents {
		if x.Host == nil && (x.Running || x.State != state.Stopped && x.State != state.Unknown) {
			out = append(out, x.Address+" "+string(x.State))
		}
	}
	return out
}

func elsewhere(m core.Snapshot) string {
	var out []string
	for _, x := range m.Agents {
		if x.Host != nil && x.Running {
			out = append(out, strings.TrimSuffix(x.Address, "@"+*x.Host)+" on "+*x.Host)
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "Agents on other machines keep running: " + strings.Join(out, ", ") + "."
}

// failing says which open tasks to this machine's agents a stop fails.
func failing(m core.Snapshot) string {
	var out []string
	for _, t := range m.Tasks {
		if !strings.Contains(t.To, "@") && (t.Status == wire.TaskSubmitted || t.Status == wire.TaskWorking || t.Status == wire.TaskAwaitingApproval) {
			out = append(out, fmt.Sprintf("%s (to %s)", t.TaskID, t.To))
		}
	}
	switch len(out) {
	case 0:
		return ""
	case 1:
		return "1 open task fails back to its sender as “stopped by user”: " + out[0] + "."
	}
	return fmt.Sprintf("%d open tasks fail back to their senders as “stopped by user”: %s.", len(out), strings.Join(out, ", "))
}
