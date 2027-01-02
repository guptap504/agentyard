package machines

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
)

type state int

const (
	running state = iota
	failed
	stopped
	done
)

// job is one setting up of a machine, or an update. It goes on without its
// dialog, until it's stopped or the app quits.
type job struct {
	name, target string
	args         []string
	space        string // core.HostRequest.Space
	update       bool
	state        *ui.Signal[state]
	steps        *ui.Signal[forms.Steps]
	err          *ui.Signal[string]
	machine      *forms.Machine // what it offers, once it's done
	began        time.Time
	cancel       context.CancelFunc
}

func (j *job) title() string {
	switch j.state.Get() {
	case running:
		if j.update {
			return "Updating " + j.name
		}
		return "Setting up " + j.name
	case done:
		if j.update {
			return j.name + " is up to date"
		}
		return j.name + " is set up"
	case stopped:
		return "Stopped: " + j.name + " isn't finished"
	}
	if j.update {
		return j.name + " wasn't updated"
	}
	return j.name + " isn't set up"
}

// jobOf is the machine's job, or nil.
func (f *feature) jobOf(name string) *job {
	for _, j := range f.jobs.Peek() {
		if j.name == name {
			return j
		}
	}
	return nil
}

// settingUp: a job of the machine's runs.
func (f *feature) settingUp(name string) bool {
	return slices.ContainsFunc(f.jobs.Get(), func(j *job) bool { return j.name == name && j.state.Get() == running })
}

func (f *feature) drop(j *job) {
	f.jobs.Set(slices.DeleteFunc(slices.Clone(f.jobs.Peek()), func(x *job) bool { return x == j }))
}

// run sets a machine up. One under way for it goes on instead: a machine has
// one job.
func (f *feature) run(name, target string, args []string, space string, update bool) *job {
	old := f.jobOf(name)
	if old != nil {
		if old.state.Peek() == running {
			return old
		}
		f.drop(old)
	}
	delete(f.gones, name)
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{name: name, target: target, args: args, space: space, update: update, state: ui.NewSignal(running), steps: ui.NewSignalFunc(forms.Steps(nil), nil),
		err: ui.NewSignal(""), machine: forms.NewMachine(f.a), began: time.Now(), cancel: cancel}
	f.jobs.Set(append(slices.Clone(f.jobs.Peek()), j))
	app.Go(f.a, func() (core.Machine, error) { return f.a.Core.AddHost(ctx, name, target, args, space) }, func(m core.Machine, err error) {
		cut := ctx.Err() != nil
		cancel()
		f.hosts.Reload()
		show := func() { f.add.show(j) }
		showing := f.add.job.Peek() == j
		switch {
		case err != nil && (cut || errors.Is(err, context.Canceled)):
			j.state.Set(stopped)
		case err != nil:
			j.err.Set(err.Error())
			j.state.Set(failed)
			if !showing {
				what, _ := explain(err.Error(), target)
				f.a.ToastGo(ui.Toast{ID: "machine:" + name, Type: "error", Title: ui.Untrack(j.title), Description: or(what, err.Error()), Timeout: -1, Action: "Show", OnAction: show})
			}
		default:
			m.Host = name
			j.machine.Set(m)
			j.state.Set(done)
			if !showing {
				f.a.ToastGo(ui.Toast{ID: "machine:" + name, Type: "success", Title: ui.Untrack(j.title), Action: "Show", OnAction: show})
			}
		}
	})
	return j
}

// jobCard is a job in the list of machines, while its dialog is closed too.
func (f *feature) jobCard(j *job) {
	kit.Card(func() {
		ui.Row().Role(ui.RoleGroup).Label("Setup of "+j.name).Style(kit.Row, kit.Wide, s.Gap(10)).Children(func() {
			ui.Dynamic(func() {
				switch j.state.Get() {
				case running:
					kit.Spinner(16)
				case done:
					ui.Icon(icon.Check).Style(kit.I16, s.TextColor(kit.Green))
				default:
					ui.Icon(icon.CircleAlert).Style(kit.I16, s.TextColor(kit.Red))
				}
			})
			ui.Column().Style(kit.Grow).Children(func() {
				ui.Text(j.title).Role(ui.RoleStatus).Style(s.FontSize(14), s.FontWeight(s.Medium))
				ui.Text(func() string {
					l := j.steps.Get()
					switch {
					case j.state.Get() == failed:
						what, _ := explain(j.err.Get(), j.target)
						return or(what, j.err.Get())
					case j.state.Get() == stopped:
						return "Steps already done are skipped when it runs again."
					case j.state.Get() == done:
						return "This computer links to it."
					case len(l) == 0:
						return "Connecting to " + j.target + "…"
					}
					return forms.Upper(l[len(l)-1].Msg)
				}).Style(kit.One, kit.Small)
			})
			kit.Button(kit.Outline, kit.XS, nil, "Show", func() { f.add.show(j) }).Label("Show the setup of " + j.name)
			ui.Show(func() bool { return j.state.Get() != running }, func() {
				kit.IconButton(kit.XS, icon.X, "Dismiss the setup of "+j.name, "", func() { f.drop(j) })
			})
		})
	})
}

// ---- the dialog

// adding is the dialog: the form, then a job.
type adding struct {
	f                 *feature
	open              *ui.Signal[bool]
	job               *ui.Signal[*job] // the one shown; nil the form
	target, name, key *ui.Signal[string]
	args              []string         // of the request, when no key file is given
	own               *ui.Signal[bool] // use the agentyard that's there already
	known             *app.Load[[]core.SSHTarget]
}

func newAdding(f *feature) *adding {
	return &adding{f: f, open: ui.NewSignal(false), job: ui.NewSignal[*job](nil), target: ui.NewSignal(""), name: ui.NewSignal(""), key: ui.NewSignal(""), own: ui.NewSignal(false),
		known: app.NewLoad(f.a, func() ([]core.SSHTarget, error) { return f.a.Core.SSHTargets(), nil })}
}

// asked is a request to open it.
func (d *adding) asked(q *app.AddMachine) {
	if j := d.f.jobOf(q.Name); j != nil && q.Name != "" && (j.state.Peek() == running || !q.Update) {
		d.job.Set(j)
		return
	}
	if h, ok := ui.Untrack(func() core.Host { return d.f.at(q.Name) }), q.Update && q.Target == ""; ok {
		q = &app.AddMachine{Name: h.Name, Target: h.Target, SSHArgs: h.SSHArgs, Update: true}
	}
	if q.Update && q.Name != "" && q.Target != "" {
		d.job.Set(d.f.run(q.Name, q.Target, q.SSHArgs, q.Space, true))
		return
	}
	d.job.Set(nil)
	d.target.Set(q.Target)
	d.name.Set(q.Name)
	d.key.Set("")
	d.args = q.SSHArgs
	d.own.Set(false)
	d.known.Reload()
	d.f.hosts.Reload()
}

func (d *adding) show(j *job) { d.f.a.AddMachine.Set(&app.AddMachine{Name: j.name}) }

// nameOf makes a machine's name of an ssh host.
func nameOf(target string) string {
	host := strings.TrimSpace(target)
	host = host[strings.LastIndexByte(host, '@')+1:]
	if i := strings.IndexAny(host, ".:"); i >= 0 {
		host = host[:i]
	}
	return config.SanitizeName(host)
}

func (d *adding) wanted() string { return or(strings.TrimSpace(d.name.Get()), nameOf(d.target.Get())) }

func (d *adding) targetProblem() string {
	t := strings.TrimSpace(d.target.Get())
	switch {
	case strings.ContainsAny(t, " \t'\""):
		return "An ssh host has no spaces or quotes: write user@host, or a Host from ~/.ssh/config."
	case strings.HasPrefix(t, "-"):
		return "Write user@host, or a Host from ~/.ssh/config."
	}
	return ""
}

func (d *adding) nameProblem() string {
	name := d.wanted()
	if strings.TrimSpace(d.target.Get()) == "" && name == "" {
		return ""
	}
	switch {
	case config.ValidName(name) != nil:
		return "The name is lowercase letters, digits and dashes, at most 40."
	case name == "local":
		return "local means this computer: give it another name."
	}
	// An agent's, on this computer or any machine: name@name reads as one
	// thing, and the backend refuses it.
	for _, x := range app.Whole(d.f.a.Snap.Get().Agents) {
		if x.Name != name {
			continue
		}
		if h := app.Host(x.Card); h != "" {
			return name + " is already an agent's name on " + h + ": give the machine another."
		}
		return name + " is already an agent's name here: give the machine another."
	}
	for _, h := range d.f.hosts.Value.Get() {
		if h.Name == name && h.Target != strings.TrimSpace(d.target.Get()) {
			return name + " is another machine here already: give this one another name."
		}
	}
	return ""
}

func (d *adding) submit() {
	target := strings.TrimSpace(d.target.Peek())
	if target == "" || ui.Untrack(d.targetProblem) != "" || ui.Untrack(d.nameProblem) != "" {
		return
	}
	args := d.args
	if k := strings.TrimSpace(d.key.Peek()); k != "" {
		args = []string{"-i", k}
	}
	space := ""
	if d.own.Peek() {
		space = core.OwnAgentyard
	}
	d.job.Set(d.f.run(ui.Untrack(d.wanted), target, args, space, false))
}

func (d *adding) dialog() {
	a := d.f.a
	ui.Watch(a.AddMachine.Get, func(q, _ *app.AddMachine) {
		if q != nil {
			d.asked(q)
		}
		d.open.Set(q != nil)
	})
	ui.Watch(d.open.Get, func(on, was bool) {
		if on || !was {
			return
		}
		a.AddMachine.Set(nil)
		if j := d.job.Peek(); j != nil && j.state.Peek() == done {
			d.f.drop(j)
		}
		d.job.Set(nil)
	})
	kit.Dialog{Title: "Add a machine", Icon: icon.Machine, Width: 680, TitleOf: func() string {
		if j := d.job.Get(); j != nil {
			return j.title()
		}
		return "Add a machine"
	}, DescriptionOf: func() string {
		if j := d.job.Get(); j != nil && j.update {
			return "Copies this build of agentyard to " + j.name + " again and re-runs its setup. Its agents and settings stay."
		}
		return "Another computer for agents, over ssh: a dev box, a cloud VM, a server. Set up as your user there, never as root."
	}, Body: func() {
		ui.DynamicOn(d.job.Get, func(j *job) {
			if j == nil {
				d.form()
			} else {
				d.progress(j)
			}
		})
	}, Footer: d.footer}.Show(d.open)
}

func (d *adding) form() {
	kit.Field{Label: "SSH host", Icon: icon.Terminal, Error: d.targetProblem, Hint: "Your ~/.ssh/config and ssh agent apply. It has to log in without a password prompt."}.Show(func() {
		kit.TextField(d.target, "SSH host", "devbox, or me@devbox.example.com").OnSubmit(d.submit).AutoFocus().Style(kit.Mono)
		ui.Show(func() bool { return len(d.offered()) > 0 }, func() {
			ui.Row().Role(ui.RoleGroup).Label("From ~/.ssh/config").Style(kit.Row, s.Wrap(true), s.Gap(6)).Children(func() {
				ui.For(d.offered, func(t core.SSHTarget) string { return t.Alias }, d.alias)
			})
			ui.Text(func() string {
				if n := len(d.known.Value.Get()); n > mostOffered {
					return "Servers named in ~/.ssh/config: " + kit.Thousands(n) + ", type to find one."
				}
				return "Servers named in ~/.ssh/config."
			}).Style(kit.Small, s.FontSize(11))
		})
	})
	kit.Field{Label: "Name", Icon: icon.Tag, Error: d.nameProblem, HintOf: func() string {
		return "How this app and agents address it: an agent there is name@" + or(d.wanted(), "machine") + "."
	}}.Show(func() {
		kit.TextField(d.name, "Name", "").OnSubmit(d.submit).Placeholder(func() string { return or(nameOf(d.target.Get()), "devbox") })
		ui.Text(func() string {
			if e := d.f.hosts.Err.Get(); e != "" {
				return "The machines you have couldn't be read, so a name that's taken shows only as it's added: " + e
			}
			return ""
		}).Style(s.FontSize(12), s.TextColor(kit.Amber)).Selectable().Hidden(func() bool { return d.f.hosts.Err.Get() == "" })
	})
	kit.Field{Label: "Key file", Icon: icon.Credentials, Hint: "Only if ssh doesn't find the key by itself. Where the file is, not what's in it."}.Show(func() {
		kit.TextField(d.key, "Key file", "optional: ~/.ssh/id_ed25519").OnSubmit(d.submit).Style(kit.Mono)
	})
	kit.Checkbox(d.own, "Use the agentyard that's already on that machine", "Only for your own other computer: its agents then show on both. Leave it off on a machine that's someone else's or shared.")
	kit.Note(kit.Info, icon.Info, "What it does there, as you", "", func() {
		where := ui.NewMemo(func() string {
			if d.own.Get() {
				return "Copies agentyard for that machine's system and processor to ~/.agentyard/bin, in place of the one there, and restarts it. Its agents keep running."
			}
			return "Makes a folder there that's yours alone (~/.agentyard- and six letters or digits), with an agentyard of its own. If its owner uses agentyard too, neither sees the other's agents. Removing the machine deletes that folder."
		})
		ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(6)).Children(func() {
			ui.Text("•")
			ui.Text(where.Get).Style(kit.Grow)
		})
		for _, t := range []string{
			"Sets up isolation under your home there: a smolvm microVM, else gVisor. If it can have neither, its agents run without isolation, and it says so. A few minutes the first time.",
			"Adds each machine to the other's mesh.yaml, so they link over ssh. Nothing listens on a port.",
			"If isolation there needs an administrator (the kvm group, say), it shows the command and runs nothing.",
		} {
			ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(6)).Children(func() {
				ui.Text("•")
				ui.Text(t).Style(kit.Grow)
			})
		}
	})
}

// mostOffered is how many of them show at once.
const mostOffered = 12

// offered are the servers to choose from: with many, those like what's typed.
func (d *adding) offered() []core.SSHTarget {
	all := d.known.Value.Get()
	if len(all) <= mostOffered {
		return all
	}
	q := strings.TrimSpace(d.target.Get())
	if i := slices.IndexFunc(all, func(t core.SSHTarget) bool { return t.Alias == q }); i >= 0 { // chosen: it and others stay in sight
		return slices.Concat(all[i:i+1], all[:i], all[i+1:])[:mostOffered]
	}
	all = kit.Ranked(all, q, func(t core.SSHTarget) string { return t.Alias })
	return all[:min(len(all), mostOffered)]
}

func (d *adding) alias(t core.SSHTarget) {
	tip := "ssh connects as ~/.ssh/config says"
	if t.Host != "" {
		tip = "Already added, as " + t.Host
	}
	b := ui.ButtonBase().Label("Use "+t.Alias).Disabled(t.Host != "").Checked(func() bool { return d.target.Get() == t.Alias }).OnClick(func() {
		d.target.Set(t.Alias)
		d.name.Set("")
	}).Style(kit.Row, s.Gap(6), s.Height(26), s.Padding(0, 8), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(12),
		s.Hover(s.Background(kit.AccentHalf)), s.Checked(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))).Children(func() {
		ui.Icon(icon.Machine).Style(kit.I12, kit.Muted)
		ui.Text(t.Alias).Style(kit.Mono, s.FontWeight(s.Medium))
		if t.Host != "" {
			ui.Text("added").Style(kit.One, kit.Muted)
		}
	})
	kit.Tip(b, tip, "")
}

// progress is a job: its steps, then what the machine offers or what went
// wrong.
func (d *adding) progress(j *job) {
	live := func() bool { return j.state.Get() == running }
	ui.Dynamic(func() {
		if l := j.steps.Get(); len(l) > 0 {
			l.Show(live())
		} else if live() {
			ui.Row().Style(kit.Row, s.Gap(8), kit.Muted, s.FontSize(14)).Children(func() {
				kit.Spinner(16)
				ui.Text("Connecting to " + j.target + "…")
			})
		}
	})
	ui.Show(live, func() {
		now := ui.NewSignal(time.Now())
		var tick *time.Timer
		var next func()
		next = func() {
			tick = time.AfterFunc(time.Second, func() { d.f.a.Post(func() { now.Set(time.Now()); next() }) })
		}
		next()
		ui.OnCleanup(func() { tick.Stop(); next = func() {} })
		ui.Text(func() string { return forms.Took(now.Get().Sub(j.began)) + " so far" }).Style(kit.Small)
		ui.Text("You can close this: it goes on, and the page of the machine shows how far it is. Quitting agentyard stops it; running it again carries on where it was.").Style(kit.Small)
	})
	ui.Dynamic(func() {
		switch j.state.Get() {
		case stopped:
			kit.Note(kit.Neutral, icon.Info, "Stopped", "Run it again to carry on: steps already done are skipped.")
		case failed:
			trouble(j.err.Get(), j.target, j.name, j.args)
		case done:
			ui.Row().Style(kit.Row, s.Gap(8), s.FontSize(14), s.FontWeight(s.Medium)).Children(func() {
				ui.Icon(icon.Check).Style(kit.I16, s.TextColor(kit.Green))
				ui.Text(j.name + " is set up (" + ui.Untrack(j.machine.Get).Platform + "), and this computer links to it.").Style(kit.Grow)
			})
			d.f.machine(j.machine)
		}
	})
}

func (d *adding) footer() {
	shut := func() { d.open.Set(false) }
	ui.Dynamic(func() {
		j := d.job.Get()
		if j == nil {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", shut)
			kit.Button(kit.Default, kit.MD, icon.AddMachine, "Set it up", d.submit).Disabled(func() bool {
				return strings.TrimSpace(d.target.Get()) == "" || d.targetProblem() != "" || d.nameProblem() != ""
			})
			return
		}
		switch j.state.Get() {
		case running:
			kit.Button(kit.Outline, kit.MD, icon.X, "Stop", j.cancel)
			kit.Button(kit.Default, kit.MD, nil, "Continue in the background", shut)
		case failed, stopped:
			if !j.update {
				kit.Button(kit.Ghost, kit.MD, icon.ArrowLeft, "Back", func() {
					d.target.Set(j.target)
					d.name.Set(j.name)
					d.args = j.args
					d.own.Set(j.space == core.OwnAgentyard)
					d.known.Reload()
					d.f.drop(j)
					d.job.Set(nil)
				})
				ui.Box().Style(kit.Grow)
			}
			kit.Button(kit.Ghost, kit.MD, nil, "Close", shut).Label("Close the setup")
			kit.Button(kit.Default, kit.MD, nil, "Try again", func() { d.job.Set(d.f.run(j.name, j.target, j.args, j.space, j.update)) })
		case done:
			if !j.update {
				kit.LongButton(kit.Outline, kit.MD, icon.AddProject, "Add a project on "+j.name, func() {
					shut()
					d.f.a.AddProject.Set(&app.AddProject{Host: j.name})
				})
			}
			kit.Button(kit.Default, kit.MD, nil, "Done", shut)
		}
	})
}
