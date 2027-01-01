package system

import (
	"fmt"
	"math"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
)

// daemon is the daemon's part of the app: how it is, what's wrong with it,
// and what can be done about it.
type daemon struct {
	a       *app.App
	restart *app.Call
	resume  *app.Call
	setup   *ui.Signal[setup]
	rate    progress.Rate
	step    string // the one rate counts

	// Stopping everything (stop.go).
	phase *ui.Signal[phase]
	why   *ui.Signal[string]
	lines *ui.Signal[[]string]
	asked bool // the user let unsaved files go
}

// setup is the step this machine's first setup is on. done is below 0 for
// one that says no numbers.
type setup struct {
	msg, line string
	done      float64
}

func newDaemon(a *app.App) *daemon {
	return &daemon{a: a, restart: a.NewCall(), resume: a.NewCall(), setup: ui.NewSignal(setup{}),
		phase: ui.NewSignal(asking), why: ui.NewSignal(""), lines: ui.NewSignalFunc[[]string](nil, nil)}
}

func (d *daemon) setupStep(e core.Progress) {
	if e.Agent != core.SetupAgent || e.Op != progress.OpSetup || e.Status != progress.Start && !e.Tick() {
		return
	}
	st := setup{msg: upper(e.Msg), done: -1}
	if e.Bytes != nil {
		if d.step != e.Step {
			d.step, d.rate = e.Step, progress.Rate{}
		}
		st.line = progress.BytesLine(*e.Bytes, d.rate.Add(e.Time, e.Bytes.Done))
		if e.Bytes.Total > 0 {
			st.done = min(1, float64(e.Bytes.Done)/float64(e.Bytes.Total))
		}
	}
	d.setup.Set(st)
}

// again restarts the daemon, or starts it, from a box that shows its error.
func (d *daemon) again() {
	d.restart.Run(func() error { _, err := d.a.Core.RestartDaemon(); return err }, nil)
}

// foot is the sidebar's: a box for each thing that's wrong, setup's progress,
// and the daemon's line, whose menu does the rest.
func (d *daemon) foot() {
	a := d.a
	snap := a.Snap.Get
	ui.Watch(func() bool { return snap().DaemonStarting }, func(on, _ bool) {
		if !on {
			d.setup.Set(setup{}) // the next start's steps are its own
		}
	})
	box := func(when func() bool, tone kit.Tone, title string, body func()) {
		ui.Show(when, func() {
			ui.Column().Style(kit.Wide, s.Padding(0, 4, 4, 4)).Children(func() { kit.Note(tone, nil, title, "", body) })
		})
	}
	text := func(get func() string, lines int) {
		kit.Tip(ui.Text(get).Style(s.Opacity(0.9), s.MaxLines(lines)).Selectable(), "", "")
	}
	button := func(label string) {
		kit.BusyButton(kit.Outline, kit.XS, icon.RotateCw, label, d.restart.Busy, d.again).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
	}

	box(func() bool { return snap().DaemonOlder }, kit.Warn, "The daemon is another version of agentyard", func() {
		ui.Text("It may not understand what this app writes. Restarting it keeps agents running.").Style(s.Opacity(0.9))
		ui.DynamicOn(d.restart.Err.Get, func(why string) {
			if why != "" {
				ui.Text(why).Role(ui.RoleAlert).Style(s.TextColor(kit.Red), s.MaxLines(6)).Selectable()
			}
		})
		button("Restart the daemon")
	})
	meshError := func() string {
		if x := snap().Daemon; x != nil {
			return x.MeshError
		}
		return ""
	}
	repoError := func() bool { x := snap().Daemon; return x != nil && x.RepoError }
	box(func() bool { return meshError() != "" && !repoError() }, kit.Bad, "mesh.yaml didn't load", func() {
		text(meshError, 8)
		ui.Text("The daemon keeps using the last good version.").Style(s.Opacity(0.7))
	})
	// An agent can write its project's .agentyard.yaml: don't send the user to theirs.
	box(func() bool { return meshError() != "" && repoError() }, kit.Warn, "An agent's settings didn't load", func() {
		text(meshError, 8)
		ui.Text("Your mesh.yaml is fine: a project's own .agentyard.yaml may not be.").Style(s.Opacity(0.7))
	})
	box(func() bool {
		m := snap()
		return a.Loaded.Get() && m.Daemon == nil && !m.DaemonStarting && m.DaemonStartError == "" && m.Error == ""
	}, kit.Neutral, "agentyard is stopped", func() {
		ui.Text("It stays so until you start it. That starts no agents: their tasks wait for them.").Style(s.Opacity(0.9))
		kit.BusyButton(kit.Outline, kit.XS, icon.Play, "Start agentyard", d.restart.Busy, func() {
			d.restart.Run(a.Core.StartDaemon, nil)
		}).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
	})
	storeError := func() string {
		if x := snap().Daemon; x != nil {
			return x.StoreError
		}
		return ""
	}
	box(func() bool { return storeError() != "" }, kit.Bad, "Tasks and the log can't be saved", func() {
		text(storeError, 6)
		ui.Text("The daemon keeps them in memory and tries again. Make room on the disk, and don't restart the daemon before this goes.").Style(s.Opacity(0.7))
	})
	box(func() bool { return snap().DaemonStartError != "" }, kit.Bad, "The daemon didn't start", func() {
		text(func() string {
			if e := d.restart.Err.Get(); e != "" {
				return e
			}
			return snap().DaemonStartError
		}, 12)
		button("Try again")
	})
	other := func() string {
		if m := snap(); m.DaemonStartError == "" && !m.DaemonStarting {
			return m.Error
		}
		return ""
	}
	ui.Show(func() bool { return other() != "" }, func() {
		ui.Text(other).Role(ui.RoleAlert).Style(kit.Wide, s.Padding(0, 8, 4, 8), s.FontSize(12), s.TextColor(kit.Red), s.MaxLines(8)).Selectable()
	})
	ui.Show(func() bool { return snap().DaemonStarting && d.setup.Get().msg != "" }, func() {
		ui.Column().Style(kit.Wide, s.Padding(0, 8, 4, 8), s.Gap(4), s.FontSize(12)).Children(func() {
			ui.Text(func() string {
				if st := d.setup.Get(); st.line == "" {
					return "Setting up: " + st.msg
				} else {
					return st.msg
				}
			}).Style(s.MaxLines(2))
			kit.Progress("Setting up this computer", func() float64 { return d.setup.Get().done })
			ui.Show(func() bool { return d.setup.Get().line != "" }, func() {
				ui.Text(func() string { return d.setup.Get().line }).Style(kit.Small)
			})
		})
	})
	ui.Show(func() bool { return paused(snap()) }, func() {
		ui.Column().Style(kit.Wide, s.Padding(0, 4, 4, 4)).Children(func() {
			ui.Column().Style(kit.Wide, s.Padding(4, 4, 4, 8), s.Radius(8), s.FontSize(12), s.Background(s.Hex("#0ea5e926")), s.TextColor(kit.Sky)).Children(func() {
				ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
					ui.Icon(icon.Pause).Style(kit.I14)
					ui.Text("Delivery paused").Style(kit.One, kit.Grow)
					kit.BusyButton(kit.Ghost, kit.XS, nil, "Resume", d.resume.Busy, func() {
						d.resume.Run(func() error { _, err := a.Core.Resume(""); return err }, nil)
					})
				})
				ui.DynamicOn(d.resume.Err.Get, func(why string) {
					if why != "" {
						ui.Text(why).Role(ui.RoleAlert).Style(s.TextColor(kit.Red), s.MaxLines(4)).Selectable()
					}
				})
			})
		})
	})

	minutes := kit.Minutes()
	now := func() string { minutes(); return daemonLine(snap(), time.Now()) }
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8), s.Padding(5, 8), kit.Small).Children(func() {
		ui.Row().Style(kit.Square(14), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Show(func() bool { return snap().DaemonStarting }, func() { kit.Spinner(12) }, func() {
				ui.Box().Style(kit.Square(6), s.Radius(3), s.Dynamic(func() s.Attr {
					if snap().Daemon != nil {
						return s.Background(kit.Green)
					}
					return s.Background(s.Palette.TextMuted)
				}))
			})
		})
		ui.Text(now).Style(kit.One)
		ui.Spacer()
		d.awake()
	}).Tooltip("The daemon is the part of agentyard that runs your agents in the background, also while this window is closed. Settings pauses, restarts or stops it.")
}

// awake is an icon while the app keeps this computer awake. It only says
// why: over it, and to a click.
func (d *daemon) awake() {
	ui.DynamicOn(func() string { return d.a.Awake.Get().Reason }, func(why string) {
		if why == "" {
			return
		}
		const what = "Keeping this computer awake"
		text := strings.TrimPrefix(why, "agentyard: ") + ". The screen stays on too."
		open := ui.NewSignal(false)
		b := ui.ButtonBase().Label(what).Description(text).Style(kit.Square(18), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(5), s.Hover(s.Background(kit.SidebarAccent), s.TextColor(s.Palette.Text))).
			OnClick(func() { open.Set(!open.Peek()) }).Children(func() { ui.Icon(icon.Coffee).Style(kit.I14) })
		kit.Popup(kit.Tip(b, what+": "+text, ""), open, 260, func() {
			ui.Text(what).Style(s.FontSize(12), s.FontWeight(s.Medium))
			ui.Text(text).Style(kit.Small)
		})
	})
}

func paused(m core.Snapshot) bool { return m.Paused != nil && m.Paused.All }

// daemonLine is the daemon's line.
func daemonLine(m core.Snapshot, now time.Time) string {
	switch {
	case m.Daemon != nil:
		return "daemon running · " + running(m.Daemon.Started, now)
	case m.DaemonStarting && m.DaemonSetup != "":
		return "setting up: " + m.DaemonSetup
	case m.DaemonStarting:
		return "starting the daemon…"
	}
	return "daemon not running"
}

// running is how long the daemon has run, to the minute: the line changes
// once in one.
func running(started, now time.Time) string {
	if !started.IsZero() && now.Sub(started) < 90*time.Second {
		return "just started"
	}
	return "up " + since(started, now)
}

func since(t, now time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := max(0, now.Sub(t).Seconds())
	n := func(per float64, unit string) string { return fmt.Sprintf("%.0f %s", math.Round(d/per), unit) }
	switch {
	case d < 90:
		return n(1, "s")
	case d < 90*60:
		return n(60, "min")
	case d < 36*3600:
		return n(3600, "h")
	}
	return n(24*3600, "d")
}

func upper(x string) string {
	if x == "" {
		return x
	}
	return strings.ToUpper(x[:1]) + x[1:]
}

// ---- what can be done

func (d *daemon) act(what string, work func() error) func() {
	return func() { d.a.Act(what, work) }
}

func (d *daemon) start() func() { return d.a.StartResidents }

func (d *daemon) pause() func() {
	return d.act("Pausing delivery", func() error { _, err := d.a.Core.Pause(""); return err })
}

func (d *daemon) resumeAll() func() {
	return d.act("Resuming delivery", func() error { _, err := d.a.Core.Resume(""); return err })
}

func (d *daemon) restartAll() func() {
	return d.act("Restarting the daemon", func() error { _, err := d.a.Core.RestartDaemon(); return err })
}

func (d *daemon) askStop() { d.a.StopAgentyard.Set(true) }

// menu is its part of the app's menu.
func (d *daemon) menu() []kit.MenuItem {
	a := d.a
	settings := a.MenuItem("Settings…", keys.Settings)
	settings.Checked, settings.Run = a.View.Peek().Kind.Setting(), a.ShowSettings // not Do, which leaves them
	out := []kit.MenuItem{
		settings, a.MenuItem("Keyboard shortcuts", keys.Shortcuts), {Text: "Report a problem…", Run: func() { a.ReportProblem(nil) }},
	}
	if a.Snap.Peek().Daemon == nil {
		return out
	}
	return append(out, kit.MenuItem{}, kit.MenuItem{Text: "Stop agentyard…", Danger: true, Run: d.askStop})
}

// background is its section of the settings.
func (d *daemon) background() {
	on := func() bool { return d.a.Snap.Get().Daemon != nil }
	minutes := kit.Minutes()
	line := func(text, detail, button string, do func()) {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(16)).Children(func() {
			ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
				ui.Text(text)
				ui.Text(detail).Style(kit.Small)
			})
			kit.Button(kit.Outline, kit.SM, nil, button, do).Style(s.NoShrink(true))
		})
	}
	kit.Alone("The daemon is the part of agentyard that runs your agents, also while this window is closed.", func() {
		ui.Text(func() string { minutes(); return upper(daemonLine(d.a.Snap.Get(), time.Now())) + "." }).Style(kit.Small)
		ui.Show(on, func() {
			ui.Show(func() bool { return paused(d.a.Snap.Get()) }, func() {
				line("Delivery is paused", "Messages to agents wait until you resume it.", "Resume all delivery", d.resumeAll())
			}, func() {
				line("Pause delivery", "Messages to all agents wait until you resume it. What they're doing goes on.", "Pause all delivery", d.pause())
			})
			line("Restart it", "Agents keep running.", "Restart the daemon", d.restartAll())
			line("Stop it", "All agents on this computer stop too, and the app quits.", "Stop agentyard…", d.askStop)
		}, func() {
			line("Start it", "With the agents that are always on.", "Start the always-on agents", d.start())
		})
	})
}

func (d *daemon) commands() []app.Command {
	m := d.a.Snap.Peek()
	var out []app.Command
	add := func(id, title, words string, ic *ui.SVG, run func()) {
		out = append(out, app.Command{ID: id, Group: "agentyard", Title: title, Words: words, Icon: ic, Run: run})
	}
	for i := range m.Agents {
		if x := &m.Agents[i]; x.Host == nil && x.Lifecycle == "resident" && !x.Running {
			add("start-residents", "Start the always-on agents", "up all resident", icon.Play, d.start())
			break
		}
	}
	if paused(m) {
		add("resume", "Resume all delivery", "unpause messages", icon.Play, d.resumeAll())
	} else {
		add("pause", "Pause all delivery", "messages hold", icon.Pause, d.pause())
	}
	add("restart-daemon", "Restart the daemon", "agents keep running", icon.RotateCw, d.restartAll())
	add("stop", "Stop agentyard…", "down daemon rex vms everything shut down quit", icon.Power, d.askStop)
	return out
}
