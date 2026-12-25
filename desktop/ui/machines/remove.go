package machines

import (
	"context"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/disk"
)

// Removing a machine takes everything of this computer's there with it, so
// its dialog asks the machine what that is first. A machine whose agentyard is
// the account's own keeps everything: a plain question does.

type going int

const (
	asking going = iota
	asked
	removing
	unremoved // it failed
)

// removal is one machine's. It goes on without its dialog.
type removal struct {
	name  string
	state *ui.Signal[going]
	about *ui.Signal[core.HostRemoval]
	steps *ui.Signal[forms.Steps]
	err   *ui.Signal[string]
	here  bool // the last try was of this computer's side only
	stop  context.CancelFunc
}

type removals struct {
	f    *feature
	open *ui.Signal[bool]
	now  *ui.Signal[*removal] // the one shown
	all  *ui.Signal[[]*removal]
}

func newRemovals(f *feature) *removals {
	return &removals{f: f, open: ui.NewSignal(false), now: ui.NewSignal[*removal](nil), all: ui.NewSignalFunc([]*removal(nil), nil)}
}

// of is the machine's, while it's being removed.
func (d *removals) of(name string) *removal {
	for _, r := range d.all.Get() {
		if r.name == name {
			return r
		}
	}
	return nil
}

func (d *removals) under(name string) bool {
	r := d.of(name)
	return r != nil && r.state.Get() == removing
}

func (d *removals) drop(r *removal) {
	var out []*removal
	for _, x := range d.all.Peek() {
		if x != r {
			out = append(out, x)
		}
	}
	d.all.Set(out)
}

// ask asks the machine what would go.
func (d *removals) ask(r *removal) {
	r.stop()
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	r.stop = stop
	r.state.Set(asking)
	r.err.Set("")
	app.Go(d.f.a, func() (core.HostRemoval, error) { return d.f.a.Core.HostRemoval(ctx, r.name) }, func(v core.HostRemoval, err error) {
		stop()
		if err != nil {
			r.err.Set(err.Error())
			r.state.Set(unremoved)
			return
		}
		r.about.Set(v)
		r.state.Set(asked)
	})
}

// run removes it: all of it, or this computer's side.
func (d *removals) run(r *removal, here bool) {
	r.here = here
	r.steps.Set(nil)
	r.err.Set("")
	r.state.Set(removing)
	left := r.about.Peek()
	app.Go(d.f.a, func() (struct{}, error) { _, err := d.f.a.Core.RemoveHost(r.name, here); return struct{}{}, err }, func(_ struct{}, err error) {
		d.f.hosts.Reload()
		showing := d.now.Peek() == r && d.open.Peek()
		if err != nil {
			r.err.Set(err.Error())
			r.state.Set(unremoved)
			if !showing {
				d.f.a.ToastGo(ui.Toast{ID: "remove:" + r.name, Type: "error", Title: r.name + " isn't removed", Description: err.Error(), Timeout: -1, Action: "Show", OnAction: func() { d.f.a.RemoveMachine.Set(r.name) }})
			}
			return
		}
		d.drop(r)
		delete(d.f.there, r.name)
		t := ui.Toast{ID: "remove:" + r.name, Type: "success", Title: r.name + " is removed"}
		if here && left.Command != "" {
			t.Description, t.Timeout = left.Space+" is still on it. To delete it, run there: "+left.Command, -1
		}
		d.f.a.Toast(t)
		if showing {
			d.open.Set(false)
		}
	})
}

func (d *removals) dialog() {
	a := d.f.a
	ui.Watch(a.RemoveMachine.Get, func(name, _ string) {
		if name != "" {
			var r *removal
			for _, x := range d.all.Peek() {
				if x.name == name {
					r = x
				}
			}
			if r == nil {
				r = &removal{name: name, state: ui.NewSignal(asking), about: ui.NewSignalFunc(core.HostRemoval{}, nil), steps: ui.NewSignalFunc(forms.Steps(nil), nil), err: ui.NewSignal(""), stop: func() {}}
				d.all.Set(append(append([]*removal(nil), d.all.Peek()...), r))
			}
			d.now.Set(r)
			if r.state.Peek() != removing {
				d.ask(r)
			}
		}
		d.open.Set(name != "")
	})
	ui.Watch(d.open.Get, func(on, was bool) {
		if on || !was {
			return
		}
		a.RemoveMachine.Set("")
		if r := d.now.Peek(); r != nil && r.state.Peek() != removing {
			r.stop()
			d.drop(r)
		}
	})
	name := func() string {
		if r := d.now.Get(); r != nil {
			return r.name
		}
		return "the machine"
	}
	kit.Dialog{Title: "Remove a machine", Icon: icon.Trash2, Width: 560, TitleOf: func() string {
		if r := d.now.Get(); r != nil && r.state.Get() == removing {
			return "Removing " + r.name
		}
		return "Remove " + name() + "?"
	}, Body: func() {
		ui.DynamicOn(d.now.Get, func(r *removal) {
			if r != nil {
				d.body(r)
			}
		})
	}, Footer: func() {
		ui.DynamicOn(d.now.Get, func(r *removal) {
			if r != nil {
				d.footer(r)
			}
		})
	}}.Show(d.open)
}

func (d *removals) body(r *removal) {
	ui.Dynamic(func() {
		switch r.state.Get() {
		case asking:
			ui.Row().Style(kit.Row, s.Gap(8), kit.Muted, s.FontSize(14)).Children(func() {
				kit.Spinner(16)
				ui.Text("Asking " + r.name + " what's there…").Role(ui.RoleStatus)
			})
		case asked:
			d.what(r, r.about.Get())
		case removing:
			if l := r.steps.Get(); len(l) > 0 {
				l.Show(true)
			} else {
				ui.Row().Style(kit.Row, s.Gap(8), kit.Muted, s.FontSize(14)).Children(func() {
					kit.Spinner(16)
					ui.Text("Connecting to " + r.name + "…")
				})
			}
			ui.Text("You can close this: it goes on. If agentyard quits first, remove it again and it carries on where it was.").Style(kit.Small)
		case unremoved:
			if l := r.steps.Get(); len(l) > 0 {
				l.Show(false)
			}
			kit.Note(kit.Bad, icon.CircleAlert, r.name+" isn't removed", "It's still in your list. Trying again carries on where this stopped.", func() {
				ui.Text(r.err.Get()).Style(kit.Mono, s.FontSize(11), s.Opacity(0.75)).Selectable()
			})
		}
	})
}

// what says what goes.
func (d *removals) what(r *removal, v core.HostRemoval) {
	switch {
	case v.Unreachable != "":
		kit.Note(kit.Warn, icon.TriangleAlert, r.name+" can't be reached", "What's yours there can be deleted only while it's on and connected, so keep it here and remove it then. Or take it off this computer's list now: "+v.Space+" stays there with its agents and its copies of your logins, until someone runs this on "+r.name+":", func() {
			kit.CodeBox(v.Command)
			ui.Text(v.Unreachable).Style(kit.Mono, s.FontSize(11), s.Opacity(0.75)).Selectable()
		})
	case v.Gone:
		ui.Text(v.Space + " isn't on " + r.name + " any more, so only this computer's entry goes.").Style(s.FontSize(14))
	case len(v.Shared) > 0:
		ui.Text("This computer leaves " + v.Space + " on " + r.name + ". The folder stays, with its agents: " + strings.Join(v.Shared, ", ") + " uses it too.").Style(s.FontSize(14))
	default:
		ui.Text("This stops and deletes everything of yours on " + r.name + ". It can't be undone.").Style(s.FontSize(14))
		forms.Facts(96, func() {
			forms.Fact("Agents", func() {
				if len(v.Agents) == 0 {
					ui.Text("none").Style(kit.Muted)
				}
				for _, x := range v.Agents {
					t := x.Name
					if x.Running {
						t += " (running)"
					}
					ui.Text(t).Tooltip(x.Path)
				}
				if len(v.Agents) > 0 {
					ui.Text("With their conversations.").Style(kit.Small)
				}
			})
			if len(v.Sandboxes) > 0 {
				forms.Fact("Sandboxes", func() {
					for _, x := range v.Sandboxes {
						ui.Text(forms.Upper(x.Kind) + " of " + or(x.Agent, x.Name) + ", " + disk.Human(x.Bytes))
					}
				})
			}
			if len(v.Logins) > 0 {
				forms.Fact("Logins", func() {
					ui.Text("Its copies of your logins: " + strings.Join(v.Logins, ", "))
				})
			}
			forms.Fact("Folder", func() {
				ui.Text(v.Space+", "+disk.Human(v.Bytes)).Style(kit.Mono, s.FontSize(12)).Selectable()
			})
		})
		ui.Text("The agents' project folders stay as they are, and so does everything else on " + r.name + ".").Style(kit.Small)
		if len(v.Inside) > 0 {
			kit.Note(kit.Bad, icon.CircleAlert, "Move this out first", "A project folder is inside "+v.Space+" and would go with it: "+strings.Join(v.Inside, ", ")+".")
		}
	}
}

func (d *removals) footer(r *removal) {
	ui.Dynamic(func() {
		v := r.about.Get()
		shut := func() { d.open.Set(false) }
		switch r.state.Get() {
		case removing:
			kit.Button(kit.Default, kit.MD, nil, "Continue in the background", shut)
		case unremoved:
			kit.Button(kit.Ghost, kit.MD, nil, "Close", shut).Label("Close the removal")
			kit.Button(kit.Default, kit.MD, nil, "Try again", func() {
				if len(r.steps.Peek()) == 0 && !r.here { // it couldn't say what's there
					d.ask(r)
					return
				}
				d.run(r, r.here)
			})
		default:
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", shut)
			switch {
			case r.state.Get() == asking:
				kit.Button(kit.Danger, kit.MD, icon.Trash2, "Remove", func() {}).Disabled(true)
			case v.Unreachable != "":
				kit.Button(kit.Outline, kit.MD, nil, "Remove here only", func() { d.run(r, true) })
				kit.Button(kit.Default, kit.MD, icon.RefreshCw, "Try to reach it again", func() { d.ask(r) })
			case v.Gone || len(v.Shared) > 0:
				kit.Button(kit.Danger, kit.MD, icon.Trash2, "Remove", func() { d.run(r, false) })
			default:
				kit.Button(kit.Danger, kit.MD, icon.Trash2, "Delete it all", func() { d.run(r, false) }).Disabled(len(v.Inside) > 0)
			}
		}
	})
}
