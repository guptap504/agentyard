// Package machines is the Machines view: this computer and the ones linked
// over ssh.
//
//   - The list (table.go) has a row for each: whether it's linked, what's
//     wrong, its agents, isolation and agentyard, and what's done most.
//   - A machine's page (page.go) has all there is to know and set of one, in
//     parts beside a list of them; some are other features'
//     (app.Feature.MachinePages).
//   - Setting a machine up, and updating one, is a job (job.go): it belongs to
//     the feature, not to its dialog, so closing that leaves it running.
//   - Setting up is as the user there: never root. What needs an administrator
//     is a command to copy.
//   - macOS's permissions for agents with no isolation are in mac.go. The guide
//     starts only on the user's click.
package machines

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
	"github.com/guptap504/agentyard/desktop/ui/machineterm"
	"github.com/guptap504/agentyard/internal/control"
	agent "github.com/guptap504/agentyard/internal/state"
)

type feature struct {
	a     *app.App
	hosts *app.Load[[]core.Host]
	jobs  *ui.Signal[[]*job]
	add   *adding
	gone  *removals
	offer map[string]*forms.Machine // what each offers, by name
	there map[string]bool           // machines whose agents log in there: the user's answer
	gones map[string]bool           // those removed here: the user knows
	terms *machineterm.View
}

// New is the feature.
func New(a *app.App) app.Feature {
	f := &feature{a: a, hosts: app.NewLoad(a, a.Core.Hosts), jobs: ui.NewSignalFunc([]*job(nil), nil), offer: map[string]*forms.Machine{}, there: map[string]bool{}, gones: map[string]bool{}}
	f.add, f.gone, f.terms = newAdding(f), newRemovals(f), machineterm.New(a)
	return app.Feature{
		Name:         "machines",
		Screens:      map[app.Kind]app.Screen{app.Machines: {Title: "Machines", Header: f.header, Body: f.view}, app.Machine: {Title: "Machine", Header: f.pageHeader, Body: f.page}, app.Shell: {Title: "Shell", Header: f.shellHeader, Body: f.shells}},
		MachinePages: map[app.Entry]func(string){app.Overview: f.overview, app.Programs: f.programs},
		Overlay:      func() { f.add.dialog(); f.gone.dialog() },
		Problems: func() (out []app.Note) {
			for _, l := range a.Snap.Get().Links {
				show := func() { a.ShowMachine(l.Host, app.Overview) }
				switch {
				case !l.Up && l.Dials:
					out = append(out, app.Note{ID: "link:" + l.Host, Icon: icon.Machine, Title: l.Host + " isn't linked", Detail: kit.Calm(l.LastError), At: l.Since, Action: "Open", Run: show})
				case l.Up && l.Outdated:
					out = append(out, app.Note{ID: "build:" + l.Host, Icon: icon.Machine, Title: l.Host + " runs another agentyard than this app", Detail: "Update it, so that all that's new works there.", Action: "Open", Run: show})
				}
			}
			return out
		},
		Start: func() {
			app.On(a, func(e core.HostProgress) {
				for _, j := range f.jobs.Peek() {
					if j.name == e.Host && j.state.Peek() == running {
						j.steps.Set(j.steps.Peek().With(e.Event))
					}
				}
				for _, r := range f.gone.all.Peek() {
					if r.name == e.Host && r.state.Peek() == removing {
						r.steps.Set(r.steps.Peek().With(e.Event))
					}
				}
			})
		},
		Commands: func() []app.Command {
			out := []app.Command{{ID: "add-machine", Group: "agentyard", Title: "Add a machine…", Words: "host ssh remote", Icon: icon.AddMachine, Run: f.open}}
			for _, g := range app.Groups(a.Snap.Peek()) {
				for _, v := range app.MachineViews {
					out = append(out, app.Command{ID: "machine:" + g.Host + ":" + string(v.Entry), Group: "Machines", Title: called(core.Host{Name: g.Host}) + ": " + v.Title, Words: "machine " + v.Words, Icon: v.Icon,
						Run: func() { a.ShowMachine(g.Host, v.Entry) }})
				}
				out = append(out, app.Command{ID: "machine-shell:" + g.Host, Group: "Machines", Title: called(core.Host{Name: g.Host}) + ": Shell", Words: "terminal command line ssh", Icon: icon.SquareTerminal, Run: func() { a.ShowShell(g.Host) }})
				if g.Host != "" {
					out = append(out, app.Command{ID: "machine-remove:" + g.Host, Group: "Machines", Title: "Remove the machine " + g.Host + "…", Words: "delete host", Icon: icon.Trash2, Run: func() { f.remove(ui.Untrack(func() core.Host { return f.at(g.Host) })) }})
				}
			}
			return out
		},
	}
}

func (f *feature) open() { f.a.AddMachine.Set(&app.AddMachine{}) }

func (f *feature) header() {
	ui.Text("Machines").Role(ui.RoleHeading).Style(kit.One, s.FontSize(14), s.FontWeight(s.Semibold), s.NoShrink(true))
	ui.Text("where agents run: this computer, and others over ssh").Style(kit.One, kit.Grow, kit.Small)
}

// follows reads the list of machines again as one is added, removed or linked
// in. Call it in a view.
func (f *feature) follows() {
	ui.Watch(func() string {
		var names []string
		for _, l := range f.a.Snap.Get().Links {
			names = append(names, l.Host)
		}
		return strings.Join(names, ",")
	}, func(string, string) { f.hosts.Reload() })
}

func (f *feature) view() {
	f.follows()
	kit.PageOf(1080, 12, func() {
		f.unlisted()
		ui.For(f.jobs, func(j *job) *job { return j }, f.jobCard)
		f.list()
		ui.Show(func() bool { return f.hosts.Ready.Get() && len(f.hosts.Value.Get()) == 0 }, func() {
			kit.Empty("machines", "No other machines yet",
				"Add a dev box, a cloud VM or a server you can ssh to. agentyard sets it up as your user there, with no root, and agents on either machine can then work with each other. Add › Machine… is in the menu at the top right.")
		})
	})
}

// unlisted says why the list of machines isn't what it is now.
func (f *feature) unlisted() {
	kit.ErrorBox(func() string {
		if e := f.hosts.Err.Get(); e != "" {
			return "The list of machines couldn't be read: " + e
		}
		return ""
	})
}

// of is what a machine ("" this one) offers, one for its row and its page.
func (f *feature) of(host string) *forms.Machine {
	if f.offer[host] == nil {
		f.offer[host] = forms.NewMachine(f.a)
	}
	return f.offer[host]
}

// follow reads what a machine offers, and again once it's linked anew or has
// another agentyard. Call it in a view.
func (f *feature) follow(host string) *forms.Machine {
	m := f.of(host)
	read := func() {
		if m.Ready() {
			m.Reload() // what's known shows till then
		} else {
			m.At(host)
		}
	}
	if host == "" {
		forms.Now(read)
		m.Follow()
		return m
	}
	ui.Watch(func() string { l, _ := f.link(host); return strconv.FormatBool(l.Up) + l.Build + l.Version }, func(string, string) {
		if ui.Untrack(func() bool { return f.up(host) }) {
			read()
		}
	})
	return m
}

// up says that a machine can be asked.
func (f *feature) up(host string) bool {
	l, _ := f.link(host)
	return host == "" || l.Up
}

// stronger says what would isolate the machine's agents better, or "".
func stronger(v core.Machine) string {
	if all := forms.Upgrades(v, false); len(all) > 0 {
		t := all[0].Label + " needs one administrator's step"
		if n := len(all) - 1; n > 0 {
			t += " (or " + kit.Plural(n, "other choice") + ")"
		}
		return t
	}
	if why := forms.Missing(v); why != "" {
		return forms.IsolationName(v, "vm") + " isn't usable: " + why
	}
	return ""
}

func (f *feature) link(host string) (l control.LinkInfo, ok bool) {
	for _, l := range f.a.Snap.Get().Links {
		if l.Host == host {
			return l, true
		}
	}
	return l, false
}

// login says whose logins agents on a machine use; bad: it has none yet.
func login(h core.Host, v core.Machine, loaded bool) (text string, bad bool) {
	switch by, _ := lentBy(v); {
	case by != "" && h.Space != "":
		return by + "'s", false
	case by != "":
		return "Its own, else " + by + "'s", false
	case h.Space != "" && h.ForwardLogin:
		return "This computer's", false
	case h.Space != "":
		return "Each agent's own: this computer's aren't used there", false
	case h.ForwardLogin:
		return "Its own, else this computer's", false
	case !loaded:
		return "Its own", false
	}
	var have []string
	for _, l := range v.Logins {
		if l.Here {
			have = append(have, forms.HarnessName(v, l.Harness))
		}
	}
	if len(have) == 0 {
		return "None yet: sign in below", true
	}
	return "Its own, for " + strings.Join(have, ", "), false
}

func (f *feature) update(h core.Host) {
	f.a.AddMachine.Set(&app.AddMachine{Name: h.Name, Target: h.Target, SSHArgs: h.SSHArgs, Update: true})
}

// agentsOn are those that run on a machine, and those of them listed here.
func (f *feature) agentsOn(h core.Host) (all, known []string, running int) {
	for _, x := range app.Whole(f.a.Snap.Get().Agents) {
		if app.Host(x.Card) == h.Name && x.InstanceOf == "" {
			known = append(known, x.Address)
			if x.State != agent.Stopped && x.State != agent.Error {
				running++
			}
		}
	}
	all = slices.Clone(known)
	for _, x := range h.Agents {
		if !slices.Contains(all, x) {
			all = append(all, x)
		}
	}
	return all, known, running
}

func (f *feature) remove(h core.Host) {
	if h.Space != "" {
		f.a.RemoveMachine.Set(h.Name)
		return
	}
	gone := ""
	if len(h.Agents) > 0 {
		gone = ", with " + strings.Join(h.Agents, ", ") + " and who they may message"
	}
	copies := ""
	if h.ForwardLogin {
		copies = " It deletes its copies of this computer's logins and keys now, and agents that use them can't go on."
		if l, _ := f.link(h.Name); !l.Up {
			copies = " It isn't linked now, so its copies of this computer's logins and keys stay until its agents no longer use them: link it first to have them deleted."
		}
	}
	file := or(f.a.Snap.Peek().MeshFile, "mesh.yaml")
	f.a.Confirm(app.Confirm{Title: "Remove " + h.Name + "?", Action: "Remove", Danger: true,
		Body: "This computer stops linking to " + h.Name + ", and " + file + " forgets it" + gone + ". Nothing changes on " + h.Name + ": its agentyard, agents and files stay there." + copies + " Add it again any time.",
		Run: func() {
			f.a.Act("Removing "+h.Name, func() error { _, err := f.a.Core.RemoveHost(h.Name, false); return err }, func() {
				f.left(h.Name)
				f.hosts.Reload()
			})
		}})
}

// left notes that a machine was removed here.
func (f *feature) left(name string) {
	delete(f.there, name)
	f.gones[name] = true
}

// ---- words

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Outdated says how a machine's agentyard differs from this app's.
func Outdated(l control.LinkInfo, mine string) string {
	older, newer := l.Version == "", false
	if !older {
		c := compare(l.Version, mine)
		older, newer = c < 0, c > 0
	}
	v := ""
	if l.Version != "" {
		v = " (" + l.Version + ")"
	}
	switch {
	case older:
		return l.Host + " runs an older agentyard" + v + " than this app"
	case newer:
		return l.Host + " runs a newer agentyard" + v + " than this app"
	}
	return l.Host + " runs another build of agentyard than this app"
}

// compare orders two version stamps: releases (v0.10.0) by their numbers,
// development builds (20261220-dev) by their dates. 0: they can't be ordered.
func compare(a, b string) int {
	release := func(v string) []int {
		parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
		var out []int
		for _, p := range parts {
			n, err := strconv.Atoi(p)
			if err != nil || len(parts) != 3 {
				return nil
			}
			out = append(out, n)
		}
		return out
	}
	if x, y := release(a), release(b); x != nil && y != nil {
		return slices.Compare(x, y)
	}
	x, xdev := strings.CutSuffix(a, "-dev")
	y, ydev := strings.CutSuffix(b, "-dev")
	if xdev && ydev && len(x) == 8 && len(y) == 8 {
		return strings.Compare(x, y)
	}
	return 0
}

// explain puts an error of ssh's in words: what happened, and what to do.
// "", "" for one it doesn't know. target is what ssh connects to.
func explain(err, target string) (what, do string) {
	e := strings.ToLower(err)
	has := func(all ...string) bool {
		return slices.ContainsFunc(all, func(x string) bool { return strings.Contains(e, x) })
	}
	switch {
	case has("identification has changed"):
		return target + " isn't the machine it was: its host key changed.",
			"If it was reinstalled, that's why: remove its old key (ssh-keygen -R and its host name), then connect once in a terminal. If you don't know why, don't connect."
	case has("host key verification failed", "authenticity of host"):
		return "This computer doesn't know " + target + " yet.", "Connect to it once in a terminal, check its key and accept it. Then try again."
	case has("permission denied", "publickey", "too many authentication failures"):
		return target + " didn't let you in: ssh found no key it accepts.", "It has to work without a password prompt: check the user name, and that your key is in your ssh agent or ~/.ssh/config."
	case has("could not resolve", "name or service not known", "nodename nor servname", "no such host"):
		return "There's no machine called " + target + " that this computer can find.", "Check the spelling, or connect to the VPN it's on."
	case has("connection refused"):
		return target + " is there, but takes no ssh connections.", "Check that its ssh server runs, and on which port."
	case has("timed out", "timeout", "no route to host", "network is unreachable", "host is down", "deadline exceeded"):
		return target + " doesn't answer.", "Check that it's on, and that this computer is on its network or VPN."
	case has("connection reset", "connection closed", "broken pipe", "closed by remote host", "eof"):
		return "The connection to " + target + " broke.", "agentyard keeps trying. If it goes on, check the network, and that the machine isn't restarting."
	case has("no space left"):
		return "The disk of " + target + " is full.", "Free some room there, then try again."
	case has("command not found", "no such file or directory", "not recognized"):
		return "agentyard isn't on " + target + " any more, or not where it was.", "Update puts it there again; its agents and settings stay."
	}
	return "", ""
}

// trouble shows an error with what it means, what to do, and the ssh command
// that shows whether it's gone.
func trouble(err, target, name string, args []string) {
	what, do := explain(err, target)
	if what == "" {
		kit.ErrorBox(func() string { return err })
		return
	}
	kit.Note(kit.Bad, icon.CircleAlert, what, do, func() {
		if !strings.Contains(what, "disk") && !strings.Contains(what, "agentyard isn't") {
			ui.Text("In a terminal, this should print the machine's name without asking for anything:").Style(s.Opacity(0.9))
			kit.CodeBox(checkCommand(target, args))
		}
		ui.Text(err).Style(kit.Mono, s.FontSize(11), s.Opacity(0.75)).Selectable()
	})
}

// checkCommand is ssh as agentyard runs it, to try by hand.
func checkCommand(target string, args []string) string {
	out := []string{"ssh -o BatchMode=yes"}
	for _, x := range args {
		if strings.ContainsAny(x, " '\"$") {
			x = strconv.Quote(x)
		}
		out = append(out, x)
	}
	return strings.Join(append(out, target, "hostname"), " ")
}
