package agent

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
)

// phase is what the page of an agent with no session open here is about.
type phase int

const (
	stopped  phase = iota // or failed: Start
	away                  // it runs on another machine: opening it connects
	starting              // or restarting
	opening               // it runs already
)

func phaseOf(x *core.Agent, o app.Open) phase {
	switch {
	case x.State == state.Starting || x.State == state.Building:
		return starting
	case o.Opening && x.Running:
		return opening
	case o.Opening:
		return starting
	case x.Running:
		return away
	}
	return stopped
}

// page is what shows in place of the terminal while the agent has no session
// open here: what it is, why it stopped, and a button to start it; while it
// starts, the daemon's steps as they come.
func (v *view) page(agent string) {
	a := v.a
	ui.Show(func() bool { return a.Agent(agent) != nil && a.Tabs(agent).Shown() == "" }, func() {
		now := func() phase {
			x := a.Agent(agent)
			if x == nil {
				return stopped
			}
			return phaseOf(x, a.Tabs(agent))
		}
		busy := func() bool { p := now(); return p == starting || p == opening }
		failed := func() bool { x := a.Agent(agent); return x != nil && x.State == state.Error }
		steps := func() []progress.Event { return recent(a.Progress.Get(), agent) }
		kit.Scroll(func() {
			ui.Column().Style(kit.Wide, s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(40)).Children(func() {
				ui.Column().Style(kit.Wide, s.MaxWidth(576), s.Align(s.Center)).Children(func() {
					ui.Show(func() bool { return !busy() && !failed() }, func() {
						kit.Art("resting", 96).Style(s.Margin(0, 0, 24, 0))
					})
					v.who(agent)
					ui.Show(func() bool { return !busy() }, func() {
						v.whyNot(agent)
						v.loginNote(agent)
						v.heldNote(agent)
					})
					ui.DynamicOn(now, func(p phase) {
						if p == starting || p == opening {
							return
						}
						word := "Start "
						if p == away {
							word = "Open "
						}
						start := kit.KeyButton(kit.Default, kit.MD, icon.Play, word+nameOf(a.PeekAgent(agent), agent), "↵", func() { a.Open(agent) })
						a.TakeFocus(start.Valid, func() bool { start.Focus(); return true })
						where := app.OfAgent(a, agent, elsewhere)
						ui.Show(func() bool { return where() != "" }, func() {
							ui.Text(where).Style(kit.Small, s.TextAlign(s.Center), s.Margin(12, 0, 0, 0))
						})
					})
					ui.Show(func() bool { return busy() || len(steps()) > 0 }, func() {
						ui.Column().Style(kit.Wide, s.Margin(24, 0, 0, 0), s.Gap(8)).Children(func() {
							ui.Row().Style(kit.Row, s.Gap(8), s.FontSize(14), s.FontWeight(s.Medium)).Children(func() {
								ui.Show(busy, func() { kit.Spinner(16) })
								ui.Text(func() string {
									all := steps()
									switch {
									case now() == opening:
										return "Opening its windows…"
									case busy():
										return "Starting…"
									case len(all) > 0 && all[0].Step == progress.StepSpec:
										return "Since it last started"
									}
									return "Recently"
								}).Role(ui.RoleStatus)
							})
							v.steps(steps, func() bool { return now() == starting })
							ui.Show(func() bool { return now() == starting }, func() {
								ui.Text("A first start sets the agent up once. In a sandbox that takes a few minutes, on a small server up to ten; later starts take about a second. It goes on when you leave this page.").Style(kit.Small, s.Margin(4, 0, 0, 0))
							})
						})
					})
				})
			})
		})
	})
}

func nameOf(x *core.Agent, address string) string {
	if x == nil {
		return address
	}
	return x.Name
}

// who is the agent's name, what it's for and its folder.
func (v *view) who(agent string) {
	a := v.a
	ui.Row().Style(kit.Row, s.Gap(8), s.Margin(0, 0, 4, 0)).Children(func() {
		app.StateDot(10, app.OfAgent(a, agent, func(x *core.Agent) state.State { return x.State }))
		ui.Text(app.OfAgent(a, agent, func(x *core.Agent) string { return x.Name })).Role(ui.RoleHeading).Style(s.FontSize(18), s.FontWeight(s.Semibold))
	})
	ui.Text(app.OfAgent(a, agent, func(x *core.Agent) string {
		return app.Subtitle(a.Snap.Get(), *x, "the harness's default model")
	})).Style(kit.Wide, s.MaxLines(6), s.FontSize(14), kit.Muted, s.TextAlign(s.Center)).TooltipTruncated()
	path := app.OfAgent(a, agent, func(x *core.Agent) string {
		if x.Path == nil {
			return ""
		}
		return *x.Path
	})
	ui.Show(func() bool { return path() != "" }, func() {
		ui.Text(path).Style(kit.Wide, kit.Mono, s.FontSize(12), kit.Muted, s.TextAlign(s.Center)).Selectable()
	})
	ui.Box().Style(s.Height(24))
}

// whyNot is what keeps it from running: its last start's error, opening it,
// or this computer's own setup.
func (v *view) whyNot(agent string) {
	a := v.a
	ui.Column().Style(kit.Wide, s.Gap(16)).Children(func() {
		text := func(fn func() string) {
			ui.Show(func() bool { return fn() != "" }, func() {
				ui.Column().Style(kit.Wide, s.Margin(0, 0, 16, 0)).Children(func() { kit.ErrorBox(fn) })
			})
		}
		text(app.OfAgent(a, agent, func(x *core.Agent) string {
			switch {
			case x.State != state.Error, ofLogin(x): // loginNote says it
				return ""
			case x.StartError != "" && strings.Contains(a.Tabs(agent).Error, x.StartError):
				return "" // said below, with what to do about it
			case x.StartError != "":
				return x.StartError
			case x.StateReason != nil:
				return strings.ReplaceAll(*x.StateReason, "_", " ")
			}
			return ""
		}))
		text(func() string {
			o, x := a.Tabs(agent), a.Agent(agent)
			if x != nil && x.State == state.Error && ofLogin(x) && x.StartError != "" && strings.Contains(o.Error, x.StartError) {
				return "" // loginNote says it
			}
			return o.Error
		})
		ui.DynamicOn(func() [2]string {
			m := a.Snap.Get()
			switch {
			case m.Daemon != nil:
				return [2]string{}
			case m.DaemonStartError != "":
				return [2]string{"bad", m.DaemonStartError}
			case m.DaemonSetup != "":
				return [2]string{"setup", m.DaemonSetup}
			case m.DaemonStarting:
				return [2]string{"starting"}
			}
			return [2]string{}
		}, func(d [2]string) {
			if d[0] == "" {
				return
			}
			ui.Column().Style(kit.Wide, s.Margin(0, 0, 16, 0)).Children(func() {
				switch d[0] {
				case "bad":
					kit.Note(kit.Bad, icon.TriangleAlert, "agentyard's daemon didn't start", d[1])
				case "setup":
					kit.Note(kit.Info, icon.Hourglass, "Setting up this computer first", d[1])
				default:
					kit.Note(kit.Info, icon.Hourglass, "agentyard's daemon is starting", "")
				}
			})
		})
	})
}

// elsewhere says where an agent of another machine runs.
func elsewhere(x *core.Agent) string {
	h := app.Host(x.Card)
	if h == "" {
		return ""
	}
	t := x.Name + " runs on " + h + ": it starts there, and its terminal comes here over ssh."
	if x.Running {
		t = x.Name + " runs on " + h + ": its terminal comes here over ssh."
	}
	if x.State == state.Unknown && x.StateReason != nil && *x.StateReason == "link_down" {
		t += " " + h + " isn't connected right now, so its state isn't known; starting it connects."
	}
	return t
}

// strip is the bar under the header while the agent runs an older spec: what
// changed, and what applying it takes. Usually that's a harness restart in
// the same VM; a new VM only when its template or VM settings changed, which
// ends what runs in it, so that's spelt out.
func (v *view) strip(agent string) {
	v.heldStrip(agent)
	v.loginStrip(agent)
	type change struct{ what, vm, harness string }
	ui.DynamicOn(app.OfAgent(v.a, agent, func(x *core.Agent) change {
		if x.Stale == nil || !*x.Stale || !x.Running {
			return change{}
		}
		what := strings.Join(x.Changes, ", ")
		if what == "" {
			what = "its spec"
		}
		return change{what, x.NewVM, x.Harness}
	}), func(c change) {
		if c == (change{}) {
			return
		}
		tone, button := kit.Info, "Restart "+c.harness
		then := "A restart applies it: " + c.harness + " restarts with its conversation, and the VM keeps running with its shells."
		if c.vm != "" {
			tone, button = kit.Warn, "Restart with a new VM…"
			then = "Applying it needs a new VM, because " + c.vm + ": its shells close and anything installed outside /workspace is lost."
		}
		kit.Strip(tone, func() {
			ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
				ui.Row().Style(kit.Row, s.Gap(4), s.Align(s.Start), kit.Wide).Children(func() {
					ui.Text("Changed since it started:").Style(s.FontWeight(s.Medium), s.NoShrink(true))
					ui.Text(c.what).Style(kit.Mono, kit.Grow, s.MaxLines(3)).TooltipTruncated()
				})
				ui.Text(then).Style(s.Opacity(0.8), s.MaxLines(4)).TooltipTruncated()
			})
			kit.Button(kit.Outline, kit.XS, icon.RotateCw, button, func() { v.restart(agent) })
		})
	})
}

// recent is the agent's progress since its last start began.
func recent(all []progress.Event, agent string) []progress.Event {
	var mine []progress.Event
	for _, e := range all {
		if e.Agent != agent || strings.HasPrefix(e.Step, "task.") || e.Step == progress.StepState || e.Verbose() || e.Op == progress.OpCanvas {
			continue
		}
		if e.Step == progress.StepSpec {
			mine = nil
		}
		mine = append(mine, e)
	}
	return mine[max(0, len(mine)-40):]
}

// line is a step as it's shown.
type line struct {
	progress.Event
	at  int
	bar bool // it's under way and counts no bytes
}

// lines leaves out what a later line stands for: a step's start and its
// downloads, once it ended.
func lines(all []progress.Event, live bool) []line {
	var out []line
	for i, e := range all {
		if (e.Tick() || e.Status == progress.Start) && slices.ContainsFunc(all[i+1:], func(l progress.Event) bool {
			return l.Step == e.Step && !l.Tick() && (e.Tick() || l.Status == progress.OK || l.Status == progress.Fail)
		}) {
			continue
		}
		out = append(out, line{Event: e, at: i})
	}
	if n := len(out); live && n > 0 && out[n-1].Status == progress.Start {
		out[n-1].bar = true
	}
	return out
}

// steps lists a start's steps. A download shows as a bar with its bytes until
// its step ends.
func (v *view) steps(all func() []progress.Event, live func() bool) {
	ui.Column().Role(ui.RoleList).Label("Steps").Style(kit.Wide, s.Gap(4), s.FontSize(12)).Children(func() {
		ui.For(func() []line { return lines(all(), live()) }, func(l line) string {
			if l.Tick() {
				return fmt.Sprint(l.at, l.Step)
			}
			return fmt.Sprint(l.at, l.Step, l.Status, l.Msg, l.bar)
		}, func(l line) {
			if l.Tick() {
				v.download(l.Event, func() progress.Event { // the latest tick stands in its place
					for _, e := range all() {
						if e.Step == l.Step && e.Tick() {
							l.Event = e
						}
					}
					return l.Event
				})
				return
			}
			mark, look, words := "·", kit.Muted, s.Attr{}
			switch l.Status {
			case progress.OK:
				mark, look = "✓", s.TextColor(kit.Green)
			case progress.Fail:
				mark, look, words = "✗", s.TextColor(kit.Red), s.TextColor(kit.Red)
			case progress.Start:
				mark, look = "›", s.TextColor(kit.Sky)
			}
			ui.Column().Role(ui.RoleListItem).Style(kit.Wide, s.Gap(4)).Children(func() {
				ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(8), kit.Mono).Children(func() {
					ui.Text(mark).Style(s.Width(12), s.NoShrink(true), s.TextAlign(s.Center), look)
					ui.Text(kit.Calm(plain(l.Event))).Style(kit.Grow, words).Selectable()
					if l.bar {
						v.clock(l.Event)
					}
					if l.Elapsed > 0 {
						ui.Text(took(l.Elapsed)).Style(kit.Muted, s.NoShrink(true), s.SingleLine(true))
					}
				})
				if l.bar {
					ui.Row().Style(kit.Wide, s.PaddingLeft(20)).Children(func() { kit.Progress(plain(l.Event), func() float64 { return -1 }) })
				}
			})
		})
	})
}

// plain says a start's step in words for the user: hashes, layers and the
// commands it runs are what the log has.
func plain(e progress.Event) string {
	msg := e.Msg
	switch e.Step {
	case progress.StepSpec:
		msg = theHash.ReplaceAllString(msg, "")
	case progress.StepTemplate:
		for _, w := range templateWords {
			msg = w.re.ReplaceAllString(msg, w.to)
		}
	case progress.StepTemplateStep:
		msg = strings.TrimPrefix(msg, "layer ")
		for _, w := range [][2]string{
			{"machine create", "make a microVM"}, {"machine start (runs init)", "install the agent and its tools"}, {"machine stop", "stop it"},
			{"machine update", "write its settings"}, {"pack create", "save it for every later start"}, {"machine delete", "clean up"},
		} {
			if at, ok := strings.CutSuffix(msg, w[0]); ok {
				return at + w[1]
			}
		}
	}
	return msg
}

var (
	theHash       = regexp.MustCompile(`, template [0-9a-f]{12}$`)
	templateWords = []struct {
		re *regexp.Regexp
		to string
	}{
		{regexp.MustCompile(`^building template [0-9a-f]{12}: it isn't there yet`), "making its sandbox"},
		{regexp.MustCompile(`^template [0-9a-f]{12} is cached; filling `), "installing "},
		{regexp.MustCompile(`^filling layer (.*) \([^ ]*\) from `), "$1 comes from "},
		{regexp.MustCompile(`^built template [0-9a-f]{12}`), "its sandbox is made"},
		{regexp.MustCompile(`^filled `), "installed "},
		{regexp.MustCompile(`^template [0-9a-f]{12} is cached`), "its sandbox is ready"},
		{regexp.MustCompile(`^no template: `), ""},
		{regexp.MustCompile(`^waiting for another build of template [0-9a-f]{12} to finish`), "another agent's start makes the same sandbox: waiting for it"},
		{regexp.MustCompile(`^another build made template [0-9a-f]{12} meanwhile`), "another agent's start made it meanwhile"},
		{regexp.MustCompile(`^waiting for another fill of layer (.*) to finish`), "another agent's start installs $1: waiting for it"},
	}
)

// clock counts how long the step under way takes.
func (v *view) clock(e progress.Event) {
	since, ok := v.began[e.Agent+"\x00"+e.Step+"\x00"+e.Msg]
	if !ok {
		since = time.Now()
	}
	text, open := ui.NewSignal(""), true
	ui.OnCleanup(func() { open = false })
	var tick func()
	tick = func() {
		if !open {
			return
		}
		if d := time.Since(since); d >= 2*time.Second {
			t := strconv.Itoa(int(d.Seconds())) + " s"
			if d >= time.Minute {
				t = took(d)
			}
			text.Set(t)
		}
		time.AfterFunc(time.Second, func() { v.a.Post(tick) })
	}
	tick()
	ui.Text(text.Get).Style(kit.Muted, s.NoShrink(true), s.SingleLine(true))
}

func (v *view) download(first progress.Event, now func() progress.Event) {
	what := func() string {
		e := now()
		return progress.BytesLine(*e.Bytes, v.speed[e.Agent+"\x00"+e.Step])
	}
	ui.Column().Role(ui.RoleListItem).Style(kit.Wide, s.Gap(4), s.Padding(2, 0, 2, 20)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Text(upper(first.Msg)).Style(kit.One, kit.Grow)
			ui.Text(what).Style(kit.Muted, s.NoShrink(true), s.SingleLine(true))
		})
		kit.Progress(first.Msg, func() float64 {
			if b := now().Bytes; b.Total > 0 {
				return min(1, float64(b.Done)/float64(b.Total))
			}
			return -1
		})
	})
}

func took(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%d ms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds())%60)
}

func upper(t string) string {
	if t == "" {
		return t
	}
	return strings.ToUpper(t[:1]) + t[1:]
}
