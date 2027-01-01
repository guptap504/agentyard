package agent

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
)

// sub is what a subagent has of its own, in a sheet: a new one's, or one's that
// exists. The rest is its main agent's.
type sub struct {
	a     *app.App
	main  string // its main agent
	agent string // its address, "" for a new one
	name  *ui.Signal[string]
	form  *forms.Form
	fresh *ui.Signal[string] // its session: "" its main agent's
	count *ui.Signal[string] // its instances: "" one
	read  *app.Load[core.Subagent]
	save  *app.Call
	was   core.Subagent
}

// subs is the sheet, for a new one or whichever the app asks.
func (v *view) subs() {
	a := v.a
	now := ui.NewSignal[*sub](nil) // kept as it closes, for its way out
	open := ui.NewSignal(false)
	ui.Watch(a.AddSubagent.Get, func(main, _ string) {
		if x := a.PeekAgent(main); x != nil {
			now.Set(newSub(a, *x, ""))
			open.Set(true)
		}
	})
	ui.Watch(a.AgentSettings.Get, func(at, _ *app.AgentSettings) {
		if at == nil || !isSub(at.Agent) {
			return
		}
		if x := a.PeekAgent(app.MainOf(at.Agent)); x != nil {
			now.Set(newSub(a, *x, app.FirstOf(at.Agent)))
			open.Set(true)
		}
	})
	ui.Watch(open.Get, func(on, _ bool) {
		if on {
			return
		}
		a.AddSubagent.Set("")
		if at := a.AgentSettings.Peek(); at != nil && isSub(at.Agent) {
			a.AgentSettings.Set(nil)
		}
	})
	with := func(fn func(*sub)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(x *sub) {
				if x != nil {
					fn(x)
				}
			})
		}
	}
	keep, shut := forms.Keep(a, open, "Discard this subagent's settings?", "What you changed isn't kept.", func() bool {
		x := now.Peek()
		return x != nil && !x.save.Busy.Peek() && x.changed()
	})
	kit.Dialog{Title: "Subagent", Width: 620, Keep: keep, Icon: icon.Subagent,
		TitleOf: func() string {
			if x := now.Get(); x == nil || x.agent == "" {
				return "Add a subagent"
			}
			return now.Get().agent
		},
		DescriptionOf: func() string {
			x := now.Get()
			if x == nil {
				return ""
			}
			return "Another agent in " + x.main + ", with a conversation of its own. It shares " + x.main + "'s folder, sandbox, logins and permissions. " + x.main + " and every agent linked with it can send it work."
		},
		Body: with((*sub).body),
		Pinned: with(func(x *sub) {
			ui.Show(func() bool { return x.save.Err.Get() != "" }, func() {
				ui.Column().Style(kit.Wide, s.Padding(12, 16)).Children(func() { kit.ErrorBox(x.save.Err.Get) })
			})
		}),
		Footer: with(func(x *sub) { x.footer(open, shut) }),
	}.Sheet(open)
}

func isSub(addr string) bool { return config.SubOf(addr) != "" }

func newSub(a *app.App, main core.Agent, agent string) *sub {
	x := &sub{a: a, main: main.Address, agent: agent, name: ui.NewSignal(""), form: forms.New(a), fresh: ui.NewSignal(""), count: ui.NewSignal(""), save: a.NewCall()}
	fill := func(f core.Subagent) {
		x.was = f
		x.form.OpenSub(main, f)
		x.fresh.Set(f.Session)
		x.count.Set("")
		if f.Instances > 1 {
			x.count.Set(strconv.Itoa(f.Instances))
		}
	}
	x.read = app.NewLoad(a, func() (core.Subagent, error) {
		if agent == "" {
			return core.Subagent{}, nil
		}
		f, err := a.Core.Subagent(agent)
		if err == nil {
			a.Post(func() { fill(f) })
		}
		return f, err
	})
	fill(core.Subagent{})
	if agent != "" {
		x.read.Reload()
	}
	return x
}

func (x *sub) value() core.Subagent {
	f := x.form.Sub()
	f.Name, f.Session = x.was.Name, x.fresh.Peek()
	if n, err := strconv.Atoi(strings.TrimSpace(x.count.Peek())); err == nil && n > 1 {
		f.Instances = n
	}
	return f
}

func (x *sub) changed() bool {
	return x.value() != x.was || strings.TrimSpace(x.name.Peek()) != ""
}

// problem is why it can't be saved. It's followed.
func (x *sub) problem() string {
	if x.agent == "" {
		name := strings.TrimSpace(x.name.Get())
		m := x.a.Snap.Get()
		switch {
		case name == "":
			return "Give it a name."
		case config.NewName(name) != nil:
			return forms.Upper(config.NewName(name).Error()) + "."
		case slices.ContainsFunc(app.SubsOf(m, x.main), func(y core.Agent) bool { return y.Name == name }):
			return x.main + " has a subagent called " + name + " already."
		}
	}
	if p := manyProblem(strings.TrimSpace(x.count.Get())); p != "" {
		return p
	}
	return x.form.SubProblem()
}

func manyProblem(t string) string {
	if n, err := strconv.Atoi(t); t != "" && (err != nil || n < 1 || n > config.MaxInstances) {
		return "A whole number, from 1 to " + strconv.Itoa(config.MaxInstances) + "."
	}
	return ""
}

func (x *sub) ready() bool { return x.agent == "" || x.read.Ready.Get() && x.read.Err.Get() == "" }

func (x *sub) body() {
	ui.Show(func() bool { return x.read.Err.Get() != "" }, func() { kit.ErrorBox(x.read.Err.Get) })
	ui.Show(x.ready, func() {
		x.form.Machine.Follow()
		ui.Column().Style(kit.Wide, s.Gap(16)).Children(func() {
			if x.agent == "" {
				kit.Field{Label: "Name", Icon: icon.Tag, Error: func() string {
					if strings.TrimSpace(x.name.Get()) == "" {
						return ""
					}
					return x.problem()
				}, HintOf: func() string {
					name := strings.TrimSpace(x.name.Get())
					if name == "" {
						name = "review"
					}
					return "Agents send it work as " + config.SubAddress(x.main, name) + "."
				}}.Show(func() { kit.TextField(x.name, "Name", "e.g. review").AutoFocus() })
			}
			x.form.SubFields()
			kit.Field{Label: "Instances", Icon: icon.Subagent, Hint: "How many tasks it works on at once, each in a tab and a conversation of its own. More tasks wait for one of them.",
				Error: func() string { return manyProblem(strings.TrimSpace(x.count.Get())) }}.Show(func() {
				kit.Combo(x.count, "Instances", "1: one task at a time", func() []kit.Option {
					return []kit.Option{{Label: "1", Detail: "one task at a time, in a conversation that it keeps"}, {Value: "2", Label: "2"}, {Value: "3", Label: "3"}, {Value: "5", Label: "5"}, {Value: "10", Label: "10"}}
				})
			})
			many := func() bool { n, _ := strconv.Atoi(strings.TrimSpace(x.count.Get())); return n > 1 }
			ui.Show(many, func() {
				ui.Text("Each task begins a new conversation, so it has to say all there is to know. They share the folder: have each write files of its own.").Style(kit.Small)
			}, func() {
				kit.Field{Label: "Conversation", Icon: icon.Messages}.Show(func() {
					kit.Select(x.fresh, "Conversation", func() []kit.Option {
						return []kit.Option{{Label: "Default", Detail: "the same as " + x.main, Icon: icon.Sparkles},
							{Value: "resume", Label: "Goes on", Detail: "each start continues its last conversation", Icon: icon.Messages},
							{Value: "fresh", Label: "Starts anew", Detail: "each start is a new conversation", Icon: icon.RotateCw}}
					})
				})
			})
			ui.Text("It stops after a while with nothing to do, and starts again when it's sent something.").Style(kit.Small)
		})
	}, func() {
		ui.Show(func() bool { return x.read.Err.Get() == "" }, func() {
			ui.Row().Role(ui.RoleStatus).Label("Reading its settings").Children(func() { kit.Spinner(18) })
		})
	})
}

func (x *sub) footer(open *ui.Signal[bool], shut func()) {
	kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { open.Set(false) })
	label := "Save"
	if x.agent == "" {
		label = "Add and start"
	}
	kit.BusyButton(kit.Default, kit.MD, nil, label, x.save.Busy, func() { x.send(shut) }).
		Disabled(func() bool { return x.save.Busy.Get() || !x.ready() || x.problem() != "" })
}

func (x *sub) send(shut func()) {
	if x.save.Busy.Peek() || !ui.Untrack(x.ready) || ui.Untrack(x.problem) != "" {
		return
	}
	a, agent, add, f := x.a, x.agent, x.agent == "", x.value()
	if add {
		agent = config.SubAddress(x.main, strings.TrimSpace(x.name.Peek()))
	}
	x.save.Run(func() error { return a.Core.SaveSubagent(agent, f, add) }, func() {
		shut()
		if add {
			a.Fold(x.main, false)
			a.ShowAgent(agent)
			a.Open(agent)
		} else if y := a.PeekAgent(agent); y != nil && y.Running {
			a.Toast(ui.Toast{ID: "sub:" + agent, Type: "success", Title: "Saved " + agent, Description: "It takes effect on its next start.", Action: "Restart", OnAction: func() { a.Restart(agent) }})
		}
	})
}
