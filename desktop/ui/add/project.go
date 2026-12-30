package add

import (
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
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
	"github.com/guptap504/agentyard/internal/control"
)

// project is the dialog that adds one: a folder with its agent's settings,
// then what that writes, then it's written and started.
type project struct {
	a          *app.App
	open       *ui.Signal[bool]
	form       *forms.Form
	path, name *ui.Signal[string]
	peers      *ui.Signal[[]string]
	found      *app.Load[map[string]string]
	suggested  string // the harness the form chose by itself
	touched    bool   // the toolchains are the user's own, no longer the folder's
	plan       *ui.Signal[core.AddPlan]
	fresh      *ui.Signal[bool] // plan came on screen this moment
	req        core.AddRequest  // plan's
	set        core.Settings    // the form's, as of plan
	check      *app.Call
	adding     *ui.Signal[bool] // check is Add's, which goes on if there's nothing to ask
	tried      core.AddPlan     // the last one whose adding failed: the same form takes it again, as it may have been added
	stopped    bool             // the review came up by itself: something in it is to be answered
	job        *job
	run        int    // counts openings: an answer for an earlier one is late
	shut       func() // closes the dialog without asking
	userHome   string
}

func newProject(a *app.App) *project {
	home, _ := os.UserHomeDir()
	return &project{a: a, open: ui.NewSignal(false), form: forms.New(a), path: ui.NewSignal(""), name: ui.NewSignal(""),
		peers: ui.NewSignalFunc([]string(nil), nil), plan: ui.NewSignalFunc(core.AddPlan{}, nil), fresh: ui.NewSignal(false),
		found: app.NewLoad(a, func() (map[string]string, error) { return nil, nil }), check: a.NewCall(), adding: ui.NewSignal(false), job: newJob(), userHome: home}
}

// job is one writing of a project, which outlives the dialog it began in.
type job struct {
	busy *ui.Signal[bool]
	err  *ui.Signal[string]
}

func newJob() *job { return &job{ui.NewSignal(false), ui.NewSignal("")} }

// reset is a fresh form for a machine.
func (p *project) reset(host string) {
	p.run++
	p.path.Set("")
	p.name.Set("")
	p.peers.Set(nil)
	p.touched, p.suggested = false, ""
	p.plan.Set(core.AddPlan{})
	p.tried = core.AddPlan{}
	p.check.Reset()
	p.job = newJob() // one still adding goes on by itself
	p.form.Open("", host, core.Settings{Host: host})
	p.look()
}

// look reads what the folder's files call for, to tick it.
func (p *project) look() {
	host, dir := ui.Untrack(p.form.Machine.Host), strings.TrimSpace(p.path.Peek())
	p.found.Fetch(func() (map[string]string, error) {
		if dir == "" {
			return nil, nil
		}
		got, err := p.a.Core.Toolchains(host, dir)
		out := map[string]string{}
		for _, t := range got {
			out[t.Key] = t.From
		}
		return out, err
	})
}

// move is another machine: nothing of the last one stays.
func (p *project) move(host string) {
	if ui.Untrack(p.form.Machine.Host) == host {
		return
	}
	if p.suggested != "" && p.form.Harness.Peek() == p.suggested { // of this computer's logins
		p.form.Suggest("")
	}
	p.suggested = ""
	p.form.Move(host)
	p.form.Isolation.Set("")
	p.path.Set("")
	p.peers.Set(nil)
	p.touched = false
	p.check.Reset()
	p.look()
}

func (p *project) host() string { return p.form.Machine.Host() }

// fromFolder is the name the folder gives, as the backend makes it.
func (p *project) fromFolder() string {
	if t := strings.TrimSpace(p.path.Get()); t != "~" {
		return config.SanitizeName(forms.Base(t))
	}
	return ""
}

func (p *project) nameProblem() string {
	want := strings.TrimSpace(p.name.Get())
	if want == "" {
		want = p.fromFolder()
	}
	if want == "" {
		if strings.TrimSpace(p.path.Get()) != "" {
			return "The folder's name has no letters or digits to make a name of: give it one."
		}
		return ""
	}
	return nameProblem(p.a.Snap.Get(), want, p.host())
}

// kept says why a new agent can't have a name that is well formed
// (config.NewName), or "".
func kept(name string) string {
	switch {
	case config.NewName(name) == nil:
		return ""
	case name == config.OrchestratorSession:
		return "agentyard keeps the name " + name + " for itself: give this one another, such as " + name + "-app."
	}
	return "Two dashes in a row are kept for a project's workers: use one."
}

// nameProblem says why an agent on host can't have a name, or "".
func nameProblem(snap core.Snapshot, name, host string) string {
	if config.ValidName(name) != nil {
		return "Lowercase letters, digits and dashes, up to 40, starting with a letter or digit."
	}
	if why := kept(name); why != "" {
		return why
	}
	for _, l := range snap.Links {
		if l.Host == name {
			return name + " is a machine's name: give the agent another, such as " + name + "-app."
		}
	}
	for _, x := range snap.Agents {
		if x.Name == name && app.Host(x.Card) == host {
			on := ""
			if host != "" {
				on = " on " + host
			}
			return name + " is already an agent" + on + ": give this one another name, such as " + name + "-2."
		}
	}
	return ""
}

// pathProblem says that the folder has an agent. It only compares texts: a
// folder on another machine is never looked for on this one.
func (p *project) pathProblem() string {
	dir := p.same(p.path.Get(), p.host())
	if dir == "" {
		return ""
	}
	for _, x := range p.a.Snap.Get().Agents {
		if x.Kind == "project" && x.Path != nil && app.Host(x.Card) == p.host() && p.same(*x.Path, p.host()) == dir {
			return "It's " + x.Name + "'s folder already, and a folder has one agent."
		}
	}
	return ""
}

func (p *project) same(dir, host string) string {
	dir = strings.TrimSpace(dir)
	if t := strings.TrimRight(dir, `/\`); t != "" {
		dir = t
	}
	if host == "" && p.userHome != "" {
		dir = config.AbbrevPath(dir, p.userHome)
	}
	return dir
}

// blocked is why it can't be added yet, on the first tab; the form's own
// problems are shown by it.
func (p *project) blocked() string {
	if strings.TrimSpace(p.path.Get()) == "" {
		return "Choose the project's folder."
	}
	if why := p.pathProblem(); why != "" {
		return why
	}
	return p.nameProblem()
}

func (p *project) planned() bool { return p.plan.Get().Token != "" }

// submit adds it, unless the folder asks for something the user hasn't seen:
// then that comes up first.
func (p *project) submit() { p.plannedFor(true) }

// plannedFor works out what adding writes, and adds it or shows it.
func (p *project) plannedFor(add bool) {
	if p.job.busy.Peek() || p.check.Busy.Peek() {
		return
	}
	if p.plan.Peek().Token != "" {
		p.write(p.plan.Peek(), false)
		return
	}
	if ui.Untrack(p.blocked) != "" {
		p.form.Tab.Set(forms.TabAgent)
		return
	}
	if !p.form.Ready() {
		return
	}
	v := p.form.Settings()
	r := core.AddRequest{Host: ui.Untrack(p.host), Path: strings.TrimSpace(p.path.Peek()), Name: strings.TrimSpace(p.name.Peek()), Harness: v.Harness, Model: v.Model,
		Detect: true, Isolation: v.Isolation, Auth: v.Auth, Toolchains: append([]string{}, p.form.Toolchains.Peek()...)}
	if r.Host == "" {
		r.Peers = slices.Clone(p.peers.Peek())
	}
	if v.Auth == "api_key" { // saved with the rest, once the entry is written
		r.Auth = ""
	}
	if slices.Contains(r.Toolchains, "python") {
		r.Python = v.Python
	}
	if add && p.tried.Token != "" && reflect.DeepEqual(r, p.req) && reflect.DeepEqual(v, p.set) {
		p.write(p.tried, false)
		return
	}
	run := p.run
	p.adding.Set(add)
	p.job.err.Set("")
	var got core.AddPlan
	p.check.Run(func() (err error) { got, err = p.a.Core.PlanAdd(r); return err }, func() {
		if run != p.run || !p.open.Peek() { // closed meanwhile: nothing is added
			return
		}
		if got.Already != "" { // its own there stay
			v = core.Settings{}
		}
		p.req, p.set = r, v
		if add && got.Already == "" && !asksNew(got) && got.RepoErr == "" && (got.Repo == nil || got.Repo.TooMuch == "") {
			p.write(got, false)
			return
		}
		p.stopped = add
		p.plan.Set(got)
		p.a.Fresh(p.fresh)
	})
}

// write adds it and saves its other settings. It goes on when the dialog
// closes; then a message says how it ended, and the view stays as it is.
// allow: the user says yes to what the review showed that the folder's own
// .agentyard.yaml asks for.
func (p *project) write(plan core.AddPlan, allow bool) {
	a, run, set, j := p.a, p.run, p.set, p.job
	if j.busy.Peek() {
		return
	}
	name := plan.Name
	if p.req.Host != "" {
		name += "@" + p.req.Host
	}
	ownBrowser := p.form.OwnBrowser()
	j.busy.Set(true)
	j.err.Set("")
	var saved error
	app.Go(a, func() (struct{}, error) {
		if err := a.Core.Add(plan.Token); err != nil {
			return struct{}{}, err
		}
		if len(extras(set)) > 0 {
			var cur core.Settings
			if cur, saved = a.Core.Settings(name); saved == nil {
				was, next := cur, merged(cur, set)
				next.Was = &was
				saved = a.Core.SaveSettings(name, next)
				if saved == nil && cur.ShellStart == nil && next.ShellStart != nil {
					saved = errors.New("The agentyard there is too old for start commands: update it.")
				}
			}
		}
		if saved == nil && asksNew(plan) {
			// If this fails, or the file asks for something else by now, the
			// start asks, or goes without.
			_, _ = a.Core.RepoAnswer(name, allow, *plan.Repo)
		}
		return struct{}{}, nil
	}, func(_ struct{}, err error) {
		j.busy.Set(false)
		showing := run == p.run && p.open.Peek()
		if err == nil && plan.Already == "" {
			a.SetOwnBrowser(name, ownBrowser)
		}
		switch {
		case err != nil && showing:
			p.tried = plan
			j.err.Set(err.Error())
			return
		case err != nil:
			a.Fail("Adding "+name, err)
			return
		case showing:
			p.shut()
			a.ShowAgent(name)
		}
		switch {
		case saved != nil:
			// Not started without them: they may be what keeps it in.
			a.ToastGo(ui.Toast{ID: "add:" + name, Type: "error", Title: "Added " + name + ", but its other settings weren't saved",
				Description: saved.Error() + " It hasn't been started: set them in its settings first.", Timeout: -1, Action: "Settings",
				OnAction: func() { a.AgentSettings.Set(&app.AgentSettings{Agent: name}) }})
		case plan.Already != "": // it runs, or not, as it did
			if !showing {
				a.ToastGo(ui.Toast{ID: "add:" + name, Type: "success", Title: name + " is listed here now", Action: "Show", OnAction: func() { a.ShowAgent(name) }})
			}
		case showing:
			a.Open(name) // its page shows the start, step by step
		default:
			a.Act("Starting "+name, func() error { _, err := a.Core.Start(name); return err }, func() {
				a.ToastGo(ui.Toast{ID: "add:" + name, Type: "success", Title: "Added " + name + ": it's starting", Action: "Show", OnAction: func() { a.ShowAgent(name) }})
			})
		}
	})
}

// extras are the settings that adding doesn't carry, for people: they're
// saved onto the new entry once it's written.
func extras(v core.Settings) []string {
	var out []string
	text := func(t, label string) {
		if t != "" {
			out = append(out, label)
		}
	}
	list := func(n int, label string) {
		if n > 0 {
			out = append(out, label+" ("+strconv.Itoa(n)+")")
		}
	}
	text(v.Description, "description")
	text(strings.TrimSpace(v.Instructions), "instructions")
	text(v.Lifecycle, "how it runs")
	text(v.IdleTimeout, "idle timeout")
	text(v.Inbound, "new tasks")
	text(v.Check, "check")
	if v.ShellStart != nil {
		text(*v.ShellStart, "start commands")
	}
	text(v.Approval, "approval")
	if v.Auth == "api_key" {
		out = append(out, "where its API key is")
	}
	list(len(v.Egress), "network hosts")
	list(len(v.Reads), "reads")
	list(len(v.Mounts), "folders")
	list(len(v.SSHKeys), "SSH keys")
	list(len(v.Ports), "ports")
	text(v.Permissions, "permissions")
	list(len(v.Allow), "allowed tools")
	list(len(v.MCP), "MCP servers")
	text(v.CPUs, "CPUs")
	text(v.Memory, "memory")
	list(len(v.Init), "setup steps")
	return out
}

// merged is the entry written with the form's other settings on top. Lists
// join what detection found, so its setup and hosts stay.
func merged(cur, v core.Settings) core.Settings {
	put := func(to *string, x string) {
		if x != "" {
			*to = x
		}
	}
	put(&cur.Description, v.Description)
	put(&cur.Instructions, v.Instructions)
	put(&cur.Lifecycle, v.Lifecycle)
	put(&cur.IdleTimeout, v.IdleTimeout)
	put(&cur.Inbound, v.Inbound)
	put(&cur.Check, v.Check)
	if v.ShellStart != nil && *v.ShellStart != "" {
		cur.ShellStart = v.ShellStart
	}
	put(&cur.Approval, v.Approval)
	put(&cur.Permissions, v.Permissions)
	put(&cur.CPUs, v.CPUs)
	put(&cur.Memory, v.Memory)
	if v.Auth == "api_key" {
		cur.Auth, cur.APIKey, cur.KeyHere = v.Auth, v.APIKey, v.KeyHere
	}
	join := func(a, b []string) []string {
		out := slices.Clone(a)
		for _, x := range b {
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
		return out
	}
	cur.Egress, cur.Reads, cur.Ports = join(cur.Egress, v.Egress), join(cur.Reads, v.Reads), join(cur.Ports, v.Ports)
	cur.Allow, cur.Init = join(cur.Allow, v.Allow), join(cur.Init, v.Init)
	cur.Mounts = append(slices.Clone(cur.Mounts), v.Mounts...)
	cur.MCP = append(slices.Clone(cur.MCP), v.MCP...)
	if len(v.SSHKeys) > 0 {
		cur.SSHKeys, cur.SSHHosts = v.SSHKeys, v.SSHHosts
	}
	return cur
}

// ---- the dialog

func (p *project) dialog() {
	keep, shut := forms.Keep(p.a, p.open, "Discard this project's settings?", "What you chose for its agent isn't kept.", func() bool {
		return !p.job.busy.Peek() && (p.plan.Peek().Token != "" || p.form.Changed() || strings.TrimSpace(p.name.Peek()) != "")
	})
	p.shut = shut
	file := func() string {
		if h := p.host(); h != "" {
			return h + "'s mesh.yaml"
		}
		return meshFile(p.a.Snap.Get())
	}
	kit.Dialog{Title: "Add a project", Icon: icon.AddProject, Width: 780, Keep: keep, TitleOf: func() string {
		if p.planned() {
			return "Add " + config.Address{Name: p.plan.Get().Name, Host: p.host()}.String() + "?"
		}
		return "Add a project"
	}, DescriptionOf: func() string {
		if p.planned() {
			if p.stopped && asksNew(p.plan.Get()) {
				return "Its folder asks for more than your defaults allow. Nothing is added until you answer."
			}
			return "Nothing in the folder changes. All of it can be changed later in the agent's settings."
		}
		return "Its folder is all it needs: the rest has defaults, and can be changed later. Nothing in the folder changes."
	}, Body: func() {
		ui.Show(p.planned, func() { p.review(file) }, func() {
			p.form.Tabs(forms.Options{Lead: p.lead, Peers: p.peersField, Tools: p.tools, Set: p.chosen, Asks: func() bool { return p.found.Err.Get() != "" }})
		})
		p.follow()
	}, Footer: p.footer}.Show(p.open)
}

// follow keeps the toolchains ticked at what the folder has, until they're
// chosen by hand.
func (p *project) follow() {
	p.suggest()
	last := p.path.Peek()
	timer := (*time.Timer)(nil)
	ui.OnCleanup(func() {
		if timer != nil {
			timer.Stop()
		}
	})
	ui.Watch(p.path.Get, func(now, _ string) {
		if now == last {
			return
		}
		last = now
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(250*time.Millisecond, func() { p.a.Post(p.look) })
	})
	// What a check said, or will say, is of the folder and name it was asked
	// about.
	ui.Watch(func() string { return p.path.Get() + "\x00" + p.name.Get() }, func(_, _ string) { p.check.Reset(); p.job.err.Set("") })
	auto := []string(nil)
	ui.Watch(func() string { return strings.Join(slices.Sorted(maps.Keys(p.found.Value.Get())), ",") }, func(keys, _ string) {
		if p.touched {
			return
		}
		auto = nil
		if keys != "" {
			auto = strings.Split(keys, ",")
		}
		p.form.Toolchains.Set(auto)
	})
	ui.Watch(func() string { return strings.Join(slices.Sorted(slices.Values(p.form.Toolchains.Get())), ",") }, func(now, _ string) {
		p.touched = p.touched || now != strings.Join(auto, ",")
	})
}

func (p *project) lead() {
	kit.Section(icon.FolderOpen, "Project", "", func() {
		ui.Show(func() bool { return len(machines(p.a.Snap.Get())) > 0 }, func() {
			kit.Field{Label: "Machine", Icon: icon.Machine, HintOf: func() string {
				if h := p.host(); h != "" {
					return "The folder is on " + h + ", and so is the agent: it goes in " + h + "'s mesh.yaml, and shows here as name@" + h + "."
				}
				return "Where the folder is, and where its agent runs."
			}}.Show(p.machine)
		})
		kit.Field{Label: "Folder", Icon: icon.FolderOpen, Error: p.pathProblem, HintOf: func() string {
			if h := p.host(); h != "" {
				return "A folder on " + h + ". A git repository is best: agentyard checkpoints it."
			}
			return "A git repository is best: agentyard checkpoints it."
		}}.Show(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Column().Style(kit.Grow).Children(func() {
					in := kit.TextField(p.path, "Folder", "~/code/myproject").OnSubmit(p.submit)
					in.AutoFocus().Style(kit.Mono, s.FontSize(12))
				})
				ui.Show(func() bool { return p.host() == "" }, func() {
					kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "Choose…", p.pick)
				}, func() { browser(p.a, p.host, p.path) })
			})
		})
		kit.Field{Label: "Name", Icon: icon.Tag, Error: p.nameProblem, HintOf: func() string {
			if d := p.fromFolder(); d != "" && strings.TrimSpace(p.name.Get()) == "" {
				return "Left empty, it's " + d + ", from the folder. How other agents and the command line address it."
			}
			return "How other agents and the command line address it. Left empty: the folder's name."
		}}.Show(func() {
			kit.TextField(p.name, "Name", "").OnSubmit(p.submit).Placeholder(func() string {
				if d := p.fromFolder(); d != "" {
					return d
				}
				return "the folder's name"
			})
		})
		p.form.PickHarness()
		p.form.Summary()
	})
}

func (p *project) peersField() {
	ui.Show(func() bool { return p.host() == "" && len(p.others()) > 0 }, func() {
		kit.Field{Label: "Peers", Icon: icon.Peers, Hint: "It and these may message each other, both ways. Change it later in Peers."}.Show(func() {
			kit.PickChips(p.peers, "Peers", p.others)
		})
	})
}

// chosen says what's set among the peers and tools: "Go, from go.mod".
func (p *project) chosen() []string {
	var out []string
	if to := p.peers.Get(); len(to) > 0 && p.host() == "" {
		out = append(out, "messages "+strings.Join(to, ", "))
	}
	if forms.IsolationOf(p.form.Machine.Get(), p.form.Isolation.Get()) == "none" {
		return out // it uses its machine's own
	}
	found := p.found.Value.Get()
	for _, k := range slices.Sorted(slices.Values(p.form.Toolchains.Get())) {
		name := forms.ToolchainNames([]string{k})
		if from := found[k]; from != "" {
			name += ", from " + from
		}
		out = append(out, name)
	}
	return out
}

// tools are the languages its sandbox gets: ticked by what the folder has.
func (p *project) tools() {
	kit.Section(icon.PackageSearch, "Tools in its sandbox", "Ticked by what the folder's files call for.", func() {
		p.form.ToolchainPicker("With no isolation it uses its machine's own tools.", p.found.Value.Get, p.found.Err.Get)
	})
}

// suggest has the form start with a harness this computer is signed in to,
// when the default one has no login here and it hasn't been chosen.
func (p *project) suggest() {
	ui.Watch(func() string {
		m := p.form.Machine.Get()
		if !p.form.Machine.Loaded() || m.Host != "" {
			return ""
		}
		var run []string
		for _, x := range app.Listed(p.a.Snap.Get()) {
			if app.Host(x.Card) == "" {
				run = append(run, x.Harness)
			}
		}
		return forms.SignedIn(m, run...)
	}, func(h, _ string) {
		if h != "" && p.form.Harness.Peek() == "" && ui.Untrack(p.host) == "" {
			p.suggested = h
			p.form.Suggest(h)
		}
	})
}

// others are the agents a new one here may message.
func (p *project) others() []string {
	var out []string
	for _, x := range app.Listed(p.a.Snap.Get()) {
		if x.Kind != "worker" {
			out = append(out, x.Address)
		}
	}
	return out
}

func (p *project) pick() {
	run := p.run
	app.Go(p.a, func() (string, error) { return p.a.Sys.PickFolder("The project's folder", "") }, func(dir string, err error) {
		switch {
		case err != nil:
			p.a.Fail("Choosing a folder", err)
		case dir != "" && run == p.run:
			p.path.Set(dir)
		}
	})
}

// machine chooses where the project is.
func (p *project) machine() {
	at := ui.NewSignal("")
	ui.Watch(p.host, func(h, _ string) { at.Set(h) })
	ui.Watch(at.Get, func(h, _ string) { p.move(h) })
	ui.Dynamic(func() {
		all := append([]control.LinkInfo{{Up: true}}, machines(p.a.Snap.Get())...)
		ui.RadioGroup(func() {
			for _, l := range all {
				ic, label := icon.Machine, l.Host
				if l.Host == "" {
					ic, label = icon.ThisComputer, "This computer"
				}
				el := ui.RadioBase(at, l.Host).Label(label).Disabled(!l.Up).Style(kit.Row, s.Gap(6), s.Height(32), s.Padding(0, 10), s.Radius(8), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.FontSize(14),
					s.Hover(s.Background(kit.AccentHalf)), s.Checked(s.BorderColor(s.Hex("#0ea5e999")), s.Background(s.Hex("#0ea5e91a")))).Children(func() {
					ui.Icon(ic).Style(kit.I14, kit.Muted)
					ui.Text(label)
					if !l.Up {
						ui.Text("not linked").Style(kit.Small)
					}
				})
				if !l.Up {
					why := l.Host + " isn't linked"
					if l.LastError != "" {
						why += ": " + l.LastError
					}
					kit.Tip(el, why, "")
				}
			}
		}).Label("Machine").Style(kit.Row, s.Wrap(true), s.Gap(6))
	})
}

// review is what adding writes, before it does.
func (p *project) review(file func() string) {
	plan := p.plan.Peek()
	more := extras(p.set)
	ui.Dynamic(func() {
		m := p.form.Machine.Get()
		iso := forms.IsolationOf(m, p.set.Isolation)
		forms.Facts(136, func() {
			forms.Fact("Folder", func() { ui.Text(plan.Dir).Style(kit.Wide, kit.Mono, s.FontSize(12)).Selectable() })
			forms.Fact("Name", func() { ui.Text(plan.Name).Style(kit.Wide).Selectable() })
			if p.req.Host != "" {
				forms.Fact("Machine", func() { ui.Text(p.req.Host).Style(kit.Wide) })
			}
			if plan.Already != "" {
				return
			}
			forms.Fact("Agent", func() { ui.Text(forms.HarnessName(m, p.set.Harness)) })
			forms.Fact("Isolation", func() {
				name := forms.IsolationName(m, iso)
				if p.set.Isolation == "" {
					name += " (automatic)"
				}
				ui.Text(name)
			})
			forms.Fact("Login", func() { ui.Text(forms.Upper(forms.LoginSource(m, p.set.Harness, p.set.Model, p.set.Auth))) })
			forms.Fact("Toolchains", func() {
				switch {
				case iso == "none":
					ui.Text("Its machine's own (no isolation)")
				case len(plan.Found) > 0:
					ui.Text(strings.Join(plan.Found, ", ")).Style(kit.Wide)
				case plan.Skipped != "":
					ui.Text(plan.Skipped).Style(kit.Wide)
				default:
					ui.Text(forms.ToolchainNames(p.req.Toolchains)).Style(kit.Wide)
				}
			})
			if len(plan.Egress) > 0 {
				forms.Fact("Network", func() {
					ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(4)).Children(func() {
						for _, h := range plan.Egress {
							kit.Badge(kit.Neutral, h)
						}
					})
				})
			}
			if len(p.req.Peers) > 0 {
				forms.Fact("Peers", func() { ui.Text(strings.Join(p.req.Peers, ", ")).Style(kit.Wide) })
			}
			if len(more) > 0 {
				forms.Fact("Also", func() { ui.Text(forms.Upper(strings.Join(more, ", "))).Style(kit.Wide) })
			}
		})
		if iso == "none" && plan.Already == "" {
			forms.NoIsolation(m, p.set.Harness, p.set.Isolation == "")
		}
	})
	if plan.RepoErr != "" {
		kit.ErrorBox(func() string {
			return plan.Name + " won't start until its .agentyard.yaml is put right: " + plan.RepoErr
		})
	}
	if plan.Repo != nil && len(plan.Repo.Changes) > 0 {
		kit.Section(icon.ShieldAlert, "The folder's own .agentyard.yaml", "Whoever can write in the folder wrote it, and its agent can change it. What's marked applies only if you allow it.", func() {
			if plan.Repo.TooMuch != "" {
				kit.ErrorBox(func() string { return "It can't be allowed: " + plan.Repo.TooMuch })
			}
			forms.RepoChanges(*plan.Repo)
		})
	}
	if plan.Note != "" {
		ui.Text(plan.Note).Style(s.FontSize(14), kit.Muted).Selectable()
	}
	if plan.YAML != "" {
		ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
			then := ""
			if len(more) > 0 {
				then = ", then the settings under Also"
			}
			ui.Text(func() string { return "It adds this to " + file() + then + ":" }).Style(kit.Small)
			ui.Text(strings.TrimRight(plan.YAML, "\n")).Style(kit.Mono, kit.Wide, s.FontSize(12), s.Padding(12), s.Radius(8), s.Background(kit.AccentHalf)).Selectable()
		})
	}
}

func (p *project) footer() {
	j := p.job
	ui.Column().Style(kit.Wide, s.Gap(8)).Children(func() {
		kit.ErrorBox(func() string { return p.check.Err.Get() })
		kit.ErrorBox(func() string { return j.err.Get() })
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Show(p.planned, func() {
				kit.Button(kit.Ghost, kit.MD, icon.ArrowLeft, "Back", func() { p.plan.Set(core.AddPlan{}); j.err.Set("") }).Disabled(j.busy)
				ui.Text(func() string {
					if j.busy.Get() {
						if p.plan.Peek().Already != "" {
							return ""
						}
						return "You can close this: it's added and started all the same."
					}
					return ""
				}).Style(kit.Grow, kit.Small)
				if plan := p.plan.Peek(); asksNew(plan) {
					kit.Button(kit.Outline, kit.MD, nil, "Add without what it asks for", func() { p.write(plan, false) }).Disabled(j.busy)
					kit.BusyButton(kit.Default, kit.MD, nil, "Allow, add and start", j.busy, func() { p.write(plan, true) }).Disabled(func() bool { return j.busy.Get() || p.fresh.Get() })
				} else if plan.Already != "" {
					kit.BusyButton(kit.Default, kit.MD, nil, "List "+plan.Name+"@"+p.req.Host+" here", j.busy, p.submit)
				} else {
					kit.BusyButton(kit.Default, kit.MD, nil, "Add and start "+config.Address{Name: plan.Name, Host: p.req.Host}.String(), j.busy, p.submit)
				}
			}, func() {
				ui.Show(j.busy, func() {
					ui.Text("You can close this: it's added and started all the same.").Style(kit.Grow, kit.Small)
				}, func() {
					ui.Show(func() bool { return p.blocked() == "" }, p.form.BlockedNote, func() { ui.Box().Style(kit.Grow) })
				})
				kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { p.open.Set(false) })
				off := func() bool { return j.busy.Get() || p.check.Busy.Get() || p.blocked() != "" || p.form.Blocked() != "" }
				kit.Tip(kit.Button(kit.Outline, kit.MD, nil, "Review", func() { p.plannedFor(false) }).Disabled(off), "See what it adds, before it does", "")
				busy := ui.NewSignal(false)
				ui.Watch(func() bool { return j.busy.Get() || p.check.Busy.Get() && p.adding.Get() }, func(on, _ bool) { busy.Set(on) })
				kit.BusyButton(kit.Default, kit.MD, nil, "Add and start", busy, p.submit).Disabled(off)
			})
		})
	})
}

// asksNew says that the folder's own repo spec asks for what the user may
// allow.
func asksNew(p core.AddPlan) bool {
	return p.Repo != nil && len(p.Repo.Asks()) > 0 && p.Repo.TooMuch == ""
}

// machines are those that this computer keeps a link to.
func machines(snap core.Snapshot) []control.LinkInfo {
	return slices.DeleteFunc(slices.Clone(snap.Links), func(l control.LinkInfo) bool { return !l.Dials })
}

func meshFile(snap core.Snapshot) string {
	if snap.MeshFile == "" {
		return "mesh.yaml"
	}
	return snap.MeshFile
}
