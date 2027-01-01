package forms

import (
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/harness"
)

// The tabs of a form.
const (
	TabAgent = iota
	TabIsolation
	TabAccess
	TabTools
	TabAdvanced
)

// Form is an agent's settings while they're edited, a new agent's or one
// that exists. "" is a setting left out, so the project's .agentyard.yaml or
// the mesh's defaults apply.
type Form struct {
	a *app.App
	// Machine is the one the agent is on; Tab the page shown.
	Machine *Machine
	Tab     *ui.Signal[int]

	Harness, Model, Description, Instructions *ui.Signal[string]
	Lifecycle, Inbound, IdleTimeout, Approval *ui.Signal[string]
	Check, ShellStart                         *ui.Signal[string]
	SubagentIdle, SubagentsUp                 *ui.Signal[string] // of its subagents
	CPUs, Memory, Permissions, Isolation      *ui.Signal[string]
	Auth, APIKey, KeyAt, Python, Init         *ui.Signal[string]
	Egress, Reads, SSHKeys, SSHHosts, Ports   *ui.Signal[[]string]
	Allow, Toolchains                         *ui.Signal[[]string]
	Coordinates                               *ui.Signal[[]string] // an orchestrator's projects
	folderless                                bool                 // an orchestrator's, or a scratch agent's
	leads                                     *ui.Signal[bool]     // the first of those
	ownBrowser                                *ui.Signal[bool]     // its browser has a profile of its own: the app's to keep
	hadBrowser                                bool
	useSSH, hasTools, tookKey                 *ui.Signal[bool]
	more                                      *ui.Signal[bool] // a new agent's "More options" show
	mounts                                    *ui.Signal[[]*mount]
	servers                                   *ui.Signal[[]*server]
	models                                    *app.Load[[]core.Choice]
	modelsOf                                  *ui.Signal[[2]string]
	ssh                                       *app.Load[core.SSHStatus]
	agent                                     *ui.Signal[string] // its address, "" a new one's
	main                                      *core.Agent        // the agent it's a subagent of, or nil
	from                                      core.Settings      // as opened, for what isn't edited here
	was                                       core.Settings      // as opened, to know what changed
	layers                                    *ui.Signal[[]string]
	spots                                     map[any]ui.Element
	loginAt                                   ui.Element // the Login part, as last built
}

// New makes an empty form; Open fills it. Make one with the feature: its
// signals outlive the dialog.
func New(a *app.App) *Form {
	text := func() *ui.Signal[string] { return ui.NewSignal("") }
	list := func() *ui.Signal[[]string] { return ui.NewSignalFunc([]string(nil), nil) }
	return &Form{
		a: a, spots: map[any]ui.Element{}, Machine: NewMachine(a), Tab: ui.NewSignal(0),
		Harness: text(), Model: text(), Description: text(), Instructions: text(),
		Lifecycle: text(), Inbound: text(), IdleTimeout: text(), Approval: text(), Check: text(), ShellStart: text(),
		SubagentIdle: text(), SubagentsUp: text(),
		CPUs: text(), Memory: text(), Permissions: text(), Isolation: text(),
		Auth: text(), APIKey: text(), KeyAt: ui.NewSignal(keyThere), Python: text(), Init: text(),
		Egress: list(), Reads: list(), SSHKeys: list(), SSHHosts: list(), Ports: list(),
		Allow: list(), Toolchains: list(), Coordinates: list(), layers: list(),
		useSSH: ui.NewSignal(false), hasTools: ui.NewSignal(false), tookKey: ui.NewSignal(false), more: ui.NewSignal(false),
		mounts: ui.NewSignalFunc([]*mount(nil), nil), servers: ui.NewSignalFunc([]*server(nil), nil),
		models:   app.NewLoad(a, func() ([]core.Choice, error) { return nil, nil }),
		modelsOf: ui.NewSignal([2]string{}),
		ssh:      app.NewLoad(a, func() (core.SSHStatus, error) { return core.SSHStatus{}, nil }),
		agent:    text(), ownBrowser: ui.NewSignal(false), leads: ui.NewSignal(false),
	}
}

// Open fills the form with an agent's settings, on the first tab. agent is
// its address, "" for a new one; host its machine, "" this one, which is
// asked anew what it offers.
func (f *Form) Open(agent, host string, v core.Settings) {
	f.agent.Set(agent)
	f.Tab.Set(TabAgent)
	f.more.Set(false)
	f.Machine.At(host)
	f.hadBrowser = agent != "" && f.a.BrowserProfile(agent) != ""
	f.ownBrowser.Set(f.hadBrowser)
	f.from = v
	f.folderless = v.Coordinates != nil || v.Scratch
	f.Machine.boxed = f.folderless
	f.leads.Set(v.Coordinates != nil)
	f.Coordinates.Set(slices.Clone(v.Coordinates))
	f.Harness.Set(v.Harness)
	f.Model.Set(v.Model)
	f.Description.Set(v.Description)
	f.Instructions.Set(v.Instructions)
	f.Lifecycle.Set(v.Lifecycle)
	f.Inbound.Set(v.Inbound)
	f.IdleTimeout.Set(v.IdleTimeout)
	f.Check.Set(v.Check)
	f.ShellStart.Set("")
	if v.ShellStart != nil {
		f.ShellStart.Set(*v.ShellStart)
	}
	f.SubagentIdle.Set("")
	f.SubagentsUp.Set("")
	if v.SubagentIdle != nil && v.SubagentsUp != nil {
		f.SubagentIdle.Set(*v.SubagentIdle)
		f.SubagentsUp.Set(*v.SubagentsUp)
	}
	f.Approval.Set(v.Approval)
	f.CPUs.Set(v.CPUs)
	f.Memory.Set(v.Memory)
	f.Permissions.Set(v.Permissions)
	f.Isolation.Set(v.Isolation)
	f.Auth.Set(v.Auth)
	f.tookKey.Set(RawKey(v.APIKey))
	if f.tookKey.Peek() {
		v.APIKey = ""
	}
	f.APIKey.Set(v.APIKey)
	f.KeyAt.Set(keyThere)
	if v.KeyHere || v.Auth != "api_key" { // without one, the form offers this computer first
		f.KeyAt.Set(keyHere)
	}
	f.Python.Set(v.Python)
	f.Init.Set(strings.Join(v.Init, "\n"))
	f.Egress.Set(slices.Clone(v.Egress))
	f.Reads.Set(slices.Clone(v.Reads))
	f.SSHKeys.Set(slices.Clone(v.SSHKeys))
	f.SSHHosts.Set(slices.Clone(v.SSHHosts))
	f.useSSH.Set(len(v.SSHKeys) > 0)
	f.Ports.Set(slices.Clone(v.Ports))
	f.Allow.Set(slices.Clone(v.Allow))
	f.hasTools.Set(v.Toolchains != nil)
	f.Toolchains.Set(slices.Clone(v.Toolchains))
	f.layers.Set(slices.Clone(v.Layers))
	var ms []*mount
	for _, x := range v.Mounts {
		ms = append(ms, newMount(x))
	}
	f.mounts.Set(ms)
	var ss []*server
	for _, x := range v.MCP {
		ss = append(ss, newServer(x))
	}
	f.servers.Set(ss)
	f.was = f.Settings()
}

// Suggest chooses the harness that a new agent's form starts with, which
// doesn't count as a change of the user's.
func (f *Form) Suggest(harness string) {
	f.Harness.Set(harness)
	f.was.Harness = harness
}

// SignedIn is the harness to suggest for a new agent on a machine: "" (the
// default) when that has a login there or none has, unless the user doesn't
// have that one. first are those to look
// at before the machine's own order: the ones its other agents run.
func SignedIn(m core.Machine, first ...string) string {
	usable := func(h string) bool { l := LoginOf(m, h); return l != nil && (l.Here || l.Forwarding) }
	gone := harness.Shelved(m.DefaultHarness) // the user doesn't have it
	if l := LoginOf(m, ""); !gone && (l == nil || !l.Known || usable("")) {
		return ""
	}
	for _, c := range m.Harnesses {
		first = append(first, c.ID)
	}
	for _, h := range first {
		if usable(h) {
			return h
		}
	}
	if gone && len(m.Harnesses) > 0 {
		return m.Harnesses[0].ID
	}
	return ""
}

// Carry takes over what a new agent's other form has that goes for any agent,
// so that choosing another kind of agent doesn't start over. It isn't a change
// of the user's unless it was one there.
func (f *Form) Carry(from *Form) {
	fresh := !from.Changed() && !f.Changed()
	if h := from.Harness.Peek(); h != "" {
		f.Harness.Set(h)
	}
	f.Model.Set(from.Model.Peek())
	f.Description.Set(from.Description.Peek())
	f.ownBrowser.Set(from.ownBrowser.Peek())
	if from.Machine.host.Peek() == f.Machine.host.Peek() { // another machine has its own logins and sandboxes
		if iso := from.Isolation.Peek(); iso != "" && iso != "none" {
			f.Isolation.Set(iso)
		}
		f.Auth.Set(from.Auth.Peek())
		f.APIKey.Set(from.APIKey.Peek())
		f.KeyAt.Set(from.KeyAt.Peek())
	}
	if fresh {
		f.was = f.Settings()
	}
}

// Move takes a new agent's form to another machine, and drops what belonged
// to the last one: its folders, keys and projects.
func (f *Form) Move(host string) {
	if f.Machine.host.Peek() == host {
		return
	}
	f.Machine.At(host)
	f.from.Host = host
	f.Reads.Set(nil)
	f.mounts.Set(nil)
	f.SSHKeys.Set(nil)
	f.useSSH.Set(false)
}

// Settings are what the form says now, in a handler.
func (f *Form) Settings() core.Settings {
	trim := func(x *ui.Signal[string]) string { return strings.TrimSpace(x.Peek()) }
	v := f.from
	v.Harness, v.Model, v.Description = f.Harness.Peek(), trim(f.Model), trim(f.Description)
	v.Instructions = f.Instructions.Peek()
	v.Lifecycle, v.Inbound = f.Lifecycle.Peek(), f.Inbound.Peek()
	v.IdleTimeout, v.Approval = trim(f.IdleTimeout), f.Approval.Peek()
	v.Check = trim(f.Check)
	if c := trim(f.ShellStart); c != "" || v.ShellStart != nil {
		v.ShellStart = &c
	}
	if v.SubagentIdle != nil && v.SubagentsUp != nil {
		idle, up := trim(f.SubagentIdle), trim(f.SubagentsUp)
		v.SubagentIdle, v.SubagentsUp = &idle, &up
	}
	v.CPUs, v.Memory = trim(f.CPUs), trim(f.Memory)
	v.Permissions, v.Isolation = f.Permissions.Peek(), f.Isolation.Peek()
	v.Auth, v.APIKey, v.KeyHere, v.Python = f.Auth.Peek(), "", false, f.Python.Peek()
	if v.Auth == "api_key" {
		v.APIKey, v.KeyHere = trim(f.APIKey), ui.Untrack(f.keptHere)
	}
	v.Init = steps(f.Init.Peek(), f.from.Init)
	v.Egress, v.Reads, v.Ports = slices.Clone(f.Egress.Peek()), slices.Clone(f.Reads.Peek()), slices.Clone(f.Ports.Peek())
	v.SSHKeys, v.SSHHosts = nil, slices.Clone(f.SSHHosts.Peek())
	if f.useSSH.Peek() {
		v.SSHKeys = slices.Clone(f.SSHKeys.Peek())
	}
	v.Allow = slices.Clone(f.Allow.Peek())
	v.Coordinates, v.Scratch = nil, f.folderless && !f.leads.Peek()
	if f.leads.Peek() {
		v.Coordinates = append([]string{}, f.Coordinates.Peek()...)
	}
	v.Toolchains = nil
	if f.hasTools.Peek() {
		v.Toolchains = append([]string{}, f.Toolchains.Peek()...)
	}
	v.Mounts, v.MCP = nil, nil
	for _, m := range f.mounts.Peek() {
		if x := m.value(); x.Path != "" || x.At != "" { // a row nothing was typed in isn't one
			v.Mounts = append(v.Mounts, x)
		}
	}
	for _, x := range f.servers.Peek() {
		v.MCP = append(v.MCP, x.value())
	}
	return v
}

// steps are the setup's, one per line of text. One of several lines, as
// mesh.yaml may have, stays one while its lines are as they were.
func steps(text string, had []string) []string {
	var out []string
	for text != "" {
		long := ""
		for _, h := range had {
			if rest, ok := strings.CutPrefix(text, h); ok && strings.Contains(h, "\n") && len(h) > len(long) && (rest == "" || rest[0] == '\n') {
				long = h
			}
		}
		if long != "" {
			out, text = append(out, long), strings.TrimPrefix(text[len(long):], "\n")
			continue
		}
		l, rest, _ := strings.Cut(text, "\n")
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
		text = rest
	}
	return out
}

// Save is Settings for saving over what Open read: with what the form held
// then, so that what's left alone isn't written.
func (f *Form) Save() core.Settings {
	v, was := f.Settings(), f.was
	v.Was = &was
	return v
}

// AddPort adds a port to publish, unsaved, unless it's there, and shows the
// tab it's on.
func (f *Form) AddPort(port int) {
	p := strconv.Itoa(port)
	if !slices.ContainsFunc(f.Ports.Peek(), func(x string) bool { return x == p || strings.HasSuffix(x, ":"+p) }) {
		f.Ports.Set(append(slices.Clone(f.Ports.Peek()), p))
	}
	f.Tab.Set(TabAccess)
}

// Changed says that something differs from what was opened, in a handler.
func (f *Form) Changed() bool {
	return f.ownBrowser.Peek() != f.hadBrowser || !reflect.DeepEqual(f.Settings(), f.was)
}

// OwnBrowser says that the agent's browser is to have a profile of its own
// (App.SetOwnBrowser, once the agent is there).
func (f *Form) OwnBrowser() bool { return f.ownBrowser.Peek() }

// spot has el, a control, take the keyboard when what it edits (a signal, a
// folder, a server) keeps the form from being saved. Call it in a view.
func (f *Form) spot(of any, el ui.Element) {
	f.spots[of] = el
	ui.OnCleanup(func() {
		if f.spots[of] == el {
			delete(f.spots, of)
		}
	})
}

// problem is the first thing that keeps the form from being saved, the tab
// it's on, and what there it's about, as in spots. It's followed.
func (f *Form) problem() (tab int, at any, why string) {
	m := f.Machine.Get()
	if NeedsLogin(m, f.Harness.Get(), f.Model.Get(), f.Auth.Get(), f.Machine.Loaded()) {
		return TabIsolation, f.Auth, "Choose how it logs in first."
	}
	if f.keyProblem() != "" {
		return TabIsolation, f.APIKey, "Say where its API key is kept first."
	}
	trim := func(x *ui.Signal[string]) string { return strings.TrimSpace(x.Get()) }
	switch {
	case strings.ContainsAny(trim(f.Model), " \t"):
		return TabAgent, f.Model, "Its model ID has a space in it."
	case f.Lifecycle.Get() != "resident" && durationProblem(trim(f.IdleTimeout)) != "":
		return TabAgent, f.IdleTimeout, "Its idle timeout isn't a duration such as 45m."
	case durationProblem(trim(f.SubagentIdle)) != "":
		return TabAgent, f.SubagentIdle, "When its subagents stop isn't a duration such as 15m."
	case countProblem(trim(f.SubagentsUp)) != "":
		return TabAgent, f.SubagentsUp, "How many of its subagents run at once isn't a number."
	}
	if f.iso() != "none" { // unused without a sandbox, and kept
		for i, x := range f.mounts.Get() {
			if f.mountProblem(i, x) != "" {
				return TabAccess, x, "One of its folders needs a look."
			}
		}
	}
	for _, x := range f.servers.Get() {
		if f.serverProblem(x) != "" {
			return TabTools, x, "One of its MCP servers needs a look."
		}
	}
	const numbers = "Its CPUs or memory need a look."
	if cpusProblem(trim(f.CPUs)) != "" {
		return TabAdvanced, f.CPUs, numbers
	}
	if memoryProblem(trim(f.Memory)) != "" {
		return TabAdvanced, f.Memory, numbers
	}
	return 0, nil, ""
}

// Blocked is why the form can't be saved yet, or "".
func (f *Form) Blocked() string { _, _, why := f.problem(); return why }

// Ready says, in a handler, that the form can be saved; when it can't it
// goes to what needs an answer.
func (f *Form) Ready() bool {
	type at struct {
		tab int
		of  any
		why string
	}
	p := ui.Untrack(func() at { t, of, why := f.problem(); return at{t, of, why} })
	if p.why != "" {
		f.goTo(p.tab, p.of)
		if p.tab == TabIsolation { // what's asked there is under the isolations, out of sight
			kit.NextFrame(func() { // once: the tab scrolls on from there
				if f.loginAt.Valid() {
					f.loginAt.ScrollIntoView(ui.ScrollIntoViewOptions{Align: s.Start})
				}
			})
		}
	}
	return p.why == ""
}

// goTo shows a tab and has what edits of (see spot) take the keyboard.
func (f *Form) goTo(tab int, of any) {
	f.Tab.Set(tab)
	if tab == TabAgent {
		f.more.Set(true)
	}
	f.a.Post(func() { // once the tab shows
		if el, ok := f.spots[of]; ok {
			el.Focus(ui.FocusOptions{FocusVisible: true})
		}
	})
}

// BlockedNote says in a footer why the form can't be saved; a click shows
// where.
func (f *Form) BlockedNote() {
	ui.Row().Style(kit.Row, kit.Grow).Children(func() {
		ui.Dynamic(func() {
			why := f.Blocked()
			if why == "" {
				return
			}
			ui.ButtonBase().Label(why).OnClick(func() { f.Ready() }).Style(kit.Row, s.Gap(6), s.FontSize(12), s.TextColor(kit.Amber), s.Radius(4), s.Hover(s.Underline(true))).Children(func() {
				ui.Icon(icon.AlertTriangle).Style(kit.I14)
				ui.Text(why)
			})
		})
	})
}

// Options change what Tabs shows.
type Options struct {
	// Lead is first on the first tab: a new agent's folder and name, with
	// Harness. The tab's rest is then folded under "More options".
	Lead func()
	// Peers and Tools are in there, before and after who the agent is, and
	// Set says in a few words what's chosen in them.
	Peers, Tools func()
	Set          func() []string
	// Asks says that Tools needs an answer.
	Asks func() bool
}

// PickHarness is the field of which coding agent it is, for a Lead.
func (f *Form) PickHarness() { f.harness() }

// Tabs shows every setting. Call it once, in a view.
func (f *Form) Tabs(o Options) {
	f.Machine.Follow()
	attention := func() bool {
		return f.keyProblem() != "" || NeedsLogin(f.Machine.Get(), f.Harness.Get(), f.Model.Get(), f.Auth.Get(), f.Machine.Loaded())
	}
	at := func(tab int, also func() bool) func() bool {
		return func() bool { t, _, why := f.problem(); return why != "" && t == tab || also != nil && also() }
	}
	page := func(fn func()) func() {
		return func() { ui.Column().Style(kit.Wide, s.Gap(24)).Children(fn) }
	}
	kit.Tabs(f.Tab, "Settings", []kit.Tab{
		{Label: "Agent", Icon: icon.Agent, Mark: at(TabAgent, nil), View: page(func() {
			if o.Lead == nil {
				f.agentTab(o)
				return
			}
			o.Lead()
			f.moreOptions(o)
		})},
		{Label: "Isolation & login", Icon: icon.Isolation, Mark: at(TabIsolation, attention), View: page(func() {
			if f.folderless {
				f.Contained("It has no folder to work in, so it always runs in a sandbox of its own. A change takes effect on its next start.", InPlaceOfFolder)
				return
			}
			f.IsolationAndLogin()
		})},
		{Label: "Access", Icon: icon.Network, Mark: at(TabAccess, nil), View: page(f.accessTab)},
		{Label: "Tools & MCP", Icon: icon.Wrench, Mark: at(TabTools, nil), Count: func() int { return len(f.servers.Get()) }, View: page(f.toolsTab)},
		{Label: "Advanced", Icon: icon.SlidersHorizontal, Mark: at(TabAdvanced, nil), View: page(func() { f.advancedTab() })},
	})
}

// Who are the two fields of who the agent is, for a form without Tabs.
func (f *Form) Who() { f.harness(); f.model() }

// IsolationAndLogin are the two choices every form shows: what contains the
// agent and where its login comes from.
func (f *Form) IsolationAndLogin() {
	f.bounds("What contains the agent. It takes effect on its next start.", "", false)
}

// Contained is IsolationAndLogin for an agent that always has a sandbox: why
// says so. folder is what the sandbox gets in place of "its project folder".
func (f *Form) Contained(why, folder string) { f.bounds(why, folder, true) }

func (f *Form) bounds(hint, folder string, contained bool) {
	section(icon.Isolation, "Isolation", hint, nil, func() { f.isolation(folder, contained) })
	at := section(icon.Credentials, "Login", "How the agent signs in to its model, whatever its isolation.", func() bool {
		return NeedsLogin(f.Machine.Get(), f.Harness.Get(), f.Model.Get(), f.Auth.Get(), f.Machine.Loaded())
	}, func() { f.login(true) })
	f.loginAt = at
	ui.OnCleanup(func() { // the form outlives its dialog, and the window: it mustn't hold them
		if f.loginAt == at {
			f.loginAt = ui.Element{}
		}
	})
}

// Summary says in a line how the agent runs and logs in, with the way to
// change it.
func (f *Form) Summary() {
	ui.Row().Role(ui.RoleGroup).Label("How it runs").Style(box, kit.Row, s.Gap(12), s.Padding(8, 12)).Children(func() {
		ui.Dynamic(func() {
			if !f.Machine.Loaded() {
				if f.Machine.Err() != "" {
					ui.Text("What "+Where(f.Machine.Host())+" offers couldn't be read: "+f.Machine.Err()).Style(kit.Grow, s.FontSize(12), s.TextColor(kit.Red), s.MaxLines(3)).TooltipTruncated().Selectable()
				} else {
					ui.Column().Style(kit.Grow).Children(func() { loading(f.Machine) })
				}
				return
			}
			m := f.Machine.Get()
			iso := IsolationOf(m, f.Isolation.Get())
			colour := s.Palette.TextMuted
			if iso == "none" {
				colour = kit.Amber
			}
			name := IsolationName(m, iso)
			if f.Isolation.Get() == "" {
				name += " (automatic)"
			}
			login, warn := "Login: "+LoginSource(m, f.Harness.Get(), f.Model.Get(), f.Auth.Get()), s.Palette.TextMuted
			if NeedsLogin(m, f.Harness.Get(), f.Model.Get(), f.Auth.Get(), true) {
				login, warn = "Login: none found, choose one", kit.Amber
			} else if SignsIn(m, f.Harness.Get(), f.Model.Get(), f.Auth.Get()) {
				warn = kit.Sky
			}
			ui.Column().Style(kit.Grow, s.Gap(4)).Children(func() {
				line(IsolationIcon(iso), colour, "Isolation: "+name)
				line(icon.Credentials, warn, login)
				if FreeModel(m, f.Harness.Get(), f.Model.Get(), f.Auth.Get()) {
					ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(6)).Children(func() {
						line(icon.Brain, kit.Amber, "No model chosen: "+HarnessName(m, f.Harness.Get())+" may take a free one, which doesn't use this login.")
						kit.Button(kit.Outline, kit.XS, nil, "Choose a model", func() { f.goTo(TabAgent, f.Model) })
					})
				}
			})
		})
		kit.Button(kit.Outline, kit.SM, nil, "Change", func() { f.Tab.Set(TabIsolation) })
	})
}

// ---- the agent

func pick(first string, more ...kit.Option) func() []kit.Option {
	out := append([]kit.Option{{Label: "Default", Detail: first, Icon: icon.Sparkles}}, more...)
	return func() []kit.Option { return out }
}

// noWorkers says why a sandbox can't give each task a fresh copy, "" when it
// can.
func noWorkers(iso string) string {
	switch iso {
	case "gvisor":
		return "a gVisor sandbox can't: each task's fresh clone needs a microVM"
	case "devcontainer":
		return "a dev container can't: each task's fresh clone needs a microVM"
	}
	return ""
}

// iso is the isolation the agent gets, followed.
func (f *Form) iso() string { return IsolationOf(f.Machine.Get(), f.Isolation.Get()) }

// IsolationBadge says it beside the agent's name; nothing until the machine
// has answered.
func (f *Form) IsolationBadge() {
	ui.Dynamic(func() {
		if !f.Machine.Loaded() {
			return
		}
		tone := kit.Neutral
		if f.iso() == "none" {
			tone = kit.Warn
		}
		kit.Badge(tone, IsolationName(f.Machine.Get(), f.iso()))
	})
}

// Box is what a start makes anew for the agent: a VM, a container, a sandbox.
func (f *Form) Box() string {
	return cmpOr(map[string]string{"gvisor": "sandbox", "devcontainer": "container"}[f.iso()], "VM")
}

// only says that a setting needs a sandbox, when the agent has none.
func (f *Form) only(why string) func() string {
	return func() string {
		if f.iso() == "none" {
			return why
		}
		return ""
	}
}

// moreOptions folds what a new agent has defaults for, and says in a line
// what's set there. It opens by itself when something in it needs an answer.
func (f *Form) moreOptions(o Options) {
	ui.Watch(func() bool {
		t, _, why := f.problem()
		return why != "" && t == TabAgent || f.runsProblem() != "" || o.Asks != nil && o.Asks()
	}, func(asks, _ bool) {
		if asks {
			f.more.Set(true)
		}
	})
	set := func() string {
		if f.more.Get() {
			return ""
		}
		said := f.whoSet()
		if o.Set != nil {
			said = append(o.Set(), said...)
		}
		return Upper(strings.Join(append(said, f.workSet()...), " · "))
	}
	ui.Column().Style(kit.Wide, s.Gap(24)).Children(func() {
		ui.ButtonBase().Label("More options").Expanded(f.more.Get).OnClick(func() { f.more.Set(!f.more.Peek()) }).
			Style(kit.Row, kit.Wide, s.Justify(s.Start), s.Gap(6), s.Height(32), s.Radius(6), s.FontSize(14), s.FontWeight(s.Medium), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
			ui.Show(f.more.Get, func() { ui.Icon(icon.ChevronDown).Style(kit.I14, kit.Muted) }, func() { ui.Icon(icon.ChevronRight).Style(kit.I14, kit.Muted) })
			ui.Text("More options")
			ui.Text(set).Style(kit.Grow, s.MinWidth(0), s.MaxLines(1), s.FontWeight(s.Regular), s.FontSize(12), kit.Muted, s.MarginLeft(6)).TooltipTruncated()
		})
		ui.Show(f.more.Get, func() { ui.Column().Style(kit.Wide, s.Gap(24)).Children(func() { f.agentTab(o) }) })
	})
}

// whoSet and workSet say what's chosen under "Who it is" and "How it takes
// work".
func (f *Form) whoSet() []string {
	var out []string
	if m := strings.TrimSpace(f.Model.Get()); m != "" {
		out = append(out, "model "+m)
	}
	if strings.TrimSpace(f.Description.Get()) != "" {
		out = append(out, "a description")
	}
	if strings.TrimSpace(f.Instructions.Get()) != "" {
		out = append(out, "instructions")
	}
	if strings.TrimSpace(f.ShellStart.Get()) != "" {
		out = append(out, "start commands")
	}
	return out
}

func (f *Form) workSet() []string {
	var out []string
	add := func(x string) {
		if x != "" {
			out = append(out, x)
		}
	}
	add(map[string]string{"resident": "always on", "on-demand": "on demand", "ephemeral": "a fresh VM for each task"}[f.Lifecycle.Get()])
	if t := strings.TrimSpace(f.IdleTimeout.Get()); t != "" && f.Lifecycle.Get() != "resident" {
		add("stops after " + t + " idle")
	}
	add(map[string]string{"auto": "takes tasks at once", "ask": "asks before a task", "queue": "tasks wait till you've left"}[f.Inbound.Get()])
	add(map[string]string{"true": "you approve each task", "false": "tasks need no approval"}[f.Approval.Get()])
	if c := strings.TrimSpace(f.Check.Get()); c != "" {
		add("checked with " + c)
	}
	return out
}

// runsProblem is why it can't run as chosen where it's contained now.
func (f *Form) runsProblem() string {
	if f.Lifecycle.Get() != "ephemeral" {
		return ""
	}
	if why := noWorkers(f.iso()); why != "" {
		return "Ephemeral: " + why + ". Pick another, or a microVM."
	}
	return ""
}

func (f *Form) agentTab(o Options) {
	if o.Peers != nil {
		o.Peers()
	}
	if f.folderless {
		f.whatItIs()
		ui.Show(f.leads.Get, f.Coordinated)
	}
	about, instructions := "what this project is", "Extra text for its system prompt. The repo's own instructions are still read as usual."
	if f.folderless {
		about, instructions = "what it's for", "Extra text for its system prompt."
	}
	kit.Section(icon.Agent, "Who it is", "", func() {
		if o.Lead == nil {
			f.harness()
		}
		f.model()
		kit.Field{Label: "Description", Icon: icon.FileText, Hint: "Shown to other agents in their peer list, so they know what to ask it."}.Show(func() {
			kit.TextField(f.Description, "Description", about)
		})
		kit.Field{Label: "Instructions", Icon: icon.MessageSquareText, Hint: instructions}.Show(func() {
			kit.TextArea(f.Instructions, "Instructions", "e.g. Run make test before you reply.", 3)
		})
		f.shellStart()
	})
	if o.Tools != nil {
		o.Tools()
	}
	always := kit.Option{Value: "resident", Label: "Always on", Detail: "never stopped for being idle; Start the always-on agents starts them all (lifecycle: resident)", Icon: icon.Power}
	onDemand := kit.Option{Value: "on-demand", Label: "On demand", Detail: "starts when a task arrives; stops after its idle timeout", Icon: icon.Zap}
	kit.Section(icon.Messages, "How it takes work", "", func() {
		kit.Field{Label: "Runs", Icon: icon.Power, Error: f.runsProblem}.Show(func() {
			kit.Select(f.Lifecycle, "Runs", func() []kit.Option {
				if f.folderless {
					return pick("on demand, unless your defaults say otherwise", always, onDemand)()
				}
				return pick("on demand, unless the project or your defaults say otherwise", always, onDemand,
					kit.Option{Value: "ephemeral", Label: "Ephemeral", Detail: "a fresh VM and clone for each task, thrown away after (VM only)", Icon: icon.Worker, Disabled: noWorkers(f.iso())},
				)()
			})
		})
		ui.Show(func() bool { return f.Lifecycle.Get() != "resident" }, func() {
			f.typed(f.IdleTimeout, "Idle timeout", icon.Timer, "Default: it isn't stopped, unless your defaults say when", "Stop it after this long with nothing to do. Type another, e.g. 90m.", durationProblem, nil,
				kit.Option{Value: "15m", Label: "15 minutes"}, kit.Option{Value: "30m", Label: "30 minutes"}, kit.Option{Value: "1h", Label: "1 hour"}, kit.Option{Value: "4h", Label: "4 hours"})
		})
		kit.Field{Label: "New tasks", Icon: icon.Task}.Show(func() {
			kit.Select(f.Inbound, "New tasks", pick("automatic, unless your defaults say otherwise",
				kit.Option{Value: "auto", Label: "Automatic", Detail: "tasks are typed in, unless you're using its window", Icon: icon.Send},
				kit.Option{Value: "ask", Label: "Ask me", Detail: "while you're at its window, a task waits for you to accept it", Icon: icon.Hand},
				kit.Option{Value: "queue", Label: "Queue", Detail: "tasks wait until you've left its window", Icon: icon.ListOrdered}))
		})
		kit.Field{Label: "Approval", Icon: icon.Approval}.Show(func() {
			kit.Select(f.Approval, "Approval", pick("no approval, unless your defaults say otherwise",
				kit.Option{Value: "false", Label: "No approval", Detail: "tasks sent to it go straight in", Icon: icon.Zap},
				kit.Option{Value: "true", Label: "Approve each task", Detail: "every task sent to it waits for you in Messages", Icon: icon.Approval}))
		})
		if !f.folderless {
			ui.Show(func() bool { return f.Lifecycle.Get() != "ephemeral" }, func() {
				kit.Field{Label: "Check", Icon: icon.CircleCheck, Hint: "The command that says if this project works. When agents did a piece of work together, agentyard runs it in each project that changed, and what fails goes back to be fixed."}.Show(func() {
					kit.TextField(f.Check, "Check", "e.g. npm test")
				})
			})
		}
	})
	ui.DynamicOn(func() bool { return f.agent.Get() != "" && f.Lifecycle.Get() != "ephemeral" }, func(has bool) {
		if has {
			f.subagents()
		}
	})
}

// subagents is how long its subagents stay, and how many.
func (f *Form) subagents() {
	old := func() string {
		if f.from.SubagentIdle == nil {
			return "Update agentyard on " + Where(f.Machine.Host()) + " to set this."
		}
		return ""
	}
	kit.Section(icon.Subagent, "Its subagents", "", func() {
		f.typed(f.SubagentIdle, "Stop after", icon.Timer, "Default: 5 minutes, unless your defaults say otherwise", "One with nothing to do for this long stops, and takes no memory. Its next message starts it again, in the same conversation. One that's on screen stays. Type another, e.g. 90m.", durationProblem, old,
			kit.Option{Value: "5m", Label: "5 minutes"}, kit.Option{Value: "15m", Label: "15 minutes"}, kit.Option{Value: "30m", Label: "30 minutes"}, kit.Option{Value: "1h", Label: "1 hour"}, kit.Option{Value: "off", Label: "Never"})
		f.typed(f.SubagentsUp, "Running at once", icon.Subagent, "Default: no limit, unless your defaults say otherwise", "When that many have work, a message for another waits for one to be done. With no limit, one waits only while the computer is short of memory. Those you start yourself don't wait. Type another number.", countProblem, old,
			kit.Option{Value: "1", Label: "1"}, kit.Option{Value: "2", Label: "2"}, kit.Option{Value: "3", Label: "3"}, kit.Option{Value: "5", Label: "5"}, kit.Option{Value: "10", Label: "10"})
	})
}

// shellStart is the commands its shells start with.
func (f *Form) shellStart() {
	windows := func() bool { return f.iso() == "none" && f.Machine.Get().OS == "windows" }
	kit.Field{Label: "Start commands", Icon: icon.SquareTerminal, HintOf: func() string {
		where := "in its sandbox's bash"
		if windows() {
			where = "in PowerShell"
		} else if f.iso() == "none" {
			where = "in your own shell (fish needs activate.fish)"
		}
		if !f.folderless {
			where += ", in the project's folder"
		}
		return "Run " + where + ", as the agent starts and as each of its tabs opens. A change applies from its next start, and in new tabs."
	}, Why: func() string {
		if f.agent.Get() != "" && f.from.ShellStart == nil {
			return "Update agentyard on " + Where(f.Machine.Host()) + " to set these."
		}
		return ""
	}}.Show(func() {
		ui.DynamicOn(windows, func(win bool) {
			eg := "source .venv/bin/activate"
			if win {
				eg = `.venv\Scripts\Activate.ps1`
			}
			kit.TextArea(f.ShellStart, "Start commands", eg, 3).Style(kit.Mono, s.FontSize(12))
		})
	})
}

// typed is a field with suggestions that takes other values.
func (f *Form) typed(v *ui.Signal[string], label string, ic *ui.SVG, empty, hint string, check func(string) string, why func() string, opts ...kit.Option) {
	kit.Field{Label: label, Icon: ic, Hint: hint, Why: why, Error: func() string { return check(strings.TrimSpace(v.Get())) }}.Show(func() {
		f.spot(v, kit.Combo(v, label, empty, func() []kit.Option {
			return append([]kit.Option{{Label: "Default", Detail: strings.TrimPrefix(empty, "Default: "), Icon: icon.Sparkles}}, opts...)
		}).Element)
	})
}

// ---- access

var hostsOffered = []string{"github.com", "registry.npmjs.org", "proxy.golang.org", "sum.golang.org", "pypi.org", "files.pythonhosted.org", "crates.io", "static.crates.io", "index.crates.io"}

// Browser is the choice of whose cookies and sign-ins its browser has, for a
// form without Tabs.
func (f *Form) Browser() {
	if f.a.CanOwnBrowser() {
		kit.Section(icon.Globe, "Browser", "", f.browser)
	}
}

func (f *Form) browser() {
	detail := "The pages you open in its browser have cookies, sign-ins and a history of their own, apart from the profile that agents' browsers share. They're deleted when you remove the agent."
	if f.agent.Peek() != "" {
		detail += " A change loads its open tabs again."
		if f.a.OwnBrowser(f.agent.Peek()) {
			detail += " While this is off, its own profile is kept."
		}
	}
	kit.Switch(f.ownBrowser, "A browser profile of its own", detail)
}

func (f *Form) accessTab() {
	const vmOnly = "Only in a sandbox."
	if f.a.CanOwnBrowser() {
		kit.Field{Label: "Browser", Icon: icon.Login}.Show(f.browser)
	}
	ui.Show(func() bool { return f.iso() == "none" }, func() {
		kit.Note(kit.Warn, icon.AlertTriangle, "These apply only in a sandbox",
			"With no isolation the agent reaches whatever your account can: any host, any folder, any port. They're kept for when it runs isolated again.")
	})
	reach := "Hosts it may reach, besides its model's API, the project's own list and what detection found."
	if f.folderless {
		reach = "Hosts it may reach, besides its model's API."
	}
	kit.Field{Label: "Network", Icon: icon.Globe, Why: f.only(vmOnly), Hint: reach}.Show(func() {
		kit.Chips{Values: f.Egress, Label: "Allowed hosts", Placeholder: "type a host, then Enter", Suggestions: func() []string { return hostsOffered }, Check: hostProblem}.Show()
	})
	if !f.folderless { // it asks its projects' agents
		kit.Field{Label: "Reads", Icon: icon.FolderSymlink, Why: f.only(vmOnly), Hint: "Other projects mounted read-only at /peers/<name>, to read their code without asking them. Its own folder is /workspace."}.Show(func() {
			ui.Show(func() bool { return len(f.others())+len(f.Reads.Get()) > 0 }, func() { kit.PickChips(f.Reads, "Reads", f.others) }, func() {
				ui.Text(func() string { return "No other projects on " + Where(f.Machine.Host()) + " yet." }).Style(kit.Muted, s.FontSize(14), s.Padding(6, 0))
			})
		})
	}
	kit.Field{Label: "Folders", Icon: icon.FolderTree, Why: f.only("With no isolation it already reaches your folders at their own paths."), HintOf: func() string {
		return "Folders of " + Where(f.Machine.Host()) + " it can use, at the path you choose inside the sandbox. Read-only unless you make one writable. A change applies at its next start, which recreates its " + f.Box() + "."
	}}.Show(f.folders)
	kit.Field{Label: "SSH", Icon: icon.KeyRound, Why: f.only("With no isolation it uses your SSH keys and settings directly."), Hint: "Lets it push and pull with git over SSH, using keys from your SSH agent without copying them in."}.Show(f.sshAccess)
	kit.Field{Label: "Ports", Icon: icon.SquareTerminal, Why: f.only(vmOnly), HintOf: func() string {
		return "Forwarded from " + Where(f.Machine.Host()) + " into the sandbox: 8080, or host:guest such as 5433:5432."
	}}.Show(func() {
		kit.Chips{Values: f.Ports, Label: "Ports", Placeholder: "8080 or 5433:5432", Check: portProblem}.Show()
	})
}

// others are the projects on the agent's machine but itself, followed.
func (f *Form) others() []string {
	var out []string
	for _, c := range app.Whole(f.a.Snap.Get().Agents) {
		if c.Kind == "project" && app.Host(c.Card) == f.Machine.Host() && c.Address != f.agent.Get() {
			out = append(out, c.Name)
		}
	}
	return out
}

// ---- tools

var rulesOffered = []string{"Read", "Edit", "Write", "Grep", "Glob", "WebFetch", "Bash(git status:*)", "Bash(git diff:*)"}

func (f *Form) toolsTab() {
	kit.Section(icon.Wrench, "Permissions", "", func() {
		ui.Text(func() string {
			t := "Whether it asks before using a tool."
			if file := f.Machine.Get().ProjectSettings; file != "" && !f.folderless {
				t += " The repo's own " + file + " applies as well."
			}
			return t
		}).Style(kit.Small)
		kit.Field{Label: "Tool use", Icon: icon.Hand}.Show(func() {
			kit.Select(f.Permissions, "Tool use", func() []kit.Option {
				d := kit.Option{Label: "Default: allow every tool", Detail: "the sandbox, its network allowlist and the checkpoints are the boundary", Icon: icon.Sparkles}
				if f.iso() == "none" {
					d.Label, d.Detail = "Default: auto", "it works without asking, and stops at what looks risky"
				}
				return []kit.Option{d,
					{Value: "auto", Label: "Auto", Detail: "it works without asking, and stops at what looks risky", Icon: icon.Sparkles},
					{Value: "skip", Label: "Allow every tool", Detail: "no prompts at all", Icon: icon.ShieldAlert},
					{Value: "default", Label: "Ask for each tool", Detail: "it asks you before each tool use, in its window", Icon: icon.Hand},
					{Value: "allow", Label: "Ask, except for some", Detail: "it asks, except for the tools you list", Icon: icon.ListChecks}}
			})
		})
		ui.Show(func() bool { return f.iso() == "none" && f.Permissions.Get() == "skip" }, func() {
			kit.Note(kit.Bad, icon.ShieldAlert, "It won't ask before anything", "With no isolation, it can run any command as you, without asking.")
		})
		ui.Show(func() bool { return f.Permissions.Get() == "allow" }, func() {
			kit.Field{Label: "Allowed tools", Icon: icon.ListChecks, Hint: "Permission rules as its agent writes them, such as Bash(go test:*), Read, Edit or mcp__github. Enter adds one."}.Show(func() {
				kit.Chips{Values: f.Allow, Label: "Allowed tools", Placeholder: "Bash(go test:*)", Spaces: true, Suggestions: func() []string { return rulesOffered }}.Show()
			})
		})
	})
	kit.Section(icon.Plug, "MCP servers", "", func() {
		ui.Text(func() string {
			t := "On top of the repo's own .mcp.json; agentyard's own (messages to peers) is always there. "
			if f.folderless {
				t = "agentyard's own (messages to its peers) is always there. "
			}
			if f.leads.Get() {
				t = "agentyard's own (its projects, and messages to them) is always there. "
			}
			if f.iso() == "none" {
				return t + "A command runs on " + Where(f.Machine.Host()) + ", as you."
			}
			return t + "A command runs inside the sandbox and a URL is reached from it, so allow what they need under Access, Network."
		}).Style(kit.Small)
		f.mcp()
	})
}

// ---- advanced

func cpusProblem(t string) string { return numberProblem("A whole number.")(t) }
func memoryProblem(t string) string {
	const why = "Memory in MiB, at least 256, e.g. 6144."
	if n, err := strconv.Atoi(t); err == nil && n < 256 {
		return why
	}
	return numberProblem(why)(t)
}

func (f *Form) advancedTab() {
	limits := func() string {
		switch f.iso() {
		case "none":
			return "Only in a VM."
		case "gvisor":
			return "Not enforced in gVisor."
		}
		return ""
	}
	ui.Dynamic(func() {
		switch f.iso() {
		case "none":
			kit.Note(kit.Warn, icon.AlertTriangle, "These apply only in a VM",
				"With no isolation the agent runs straight on its machine, with its own tools and all its CPUs and memory. They're kept for when it runs in a VM again.")
		case "gvisor":
			kit.Note(kit.Warn, icon.AlertTriangle, "CPUs and memory aren't enforced in a gVisor sandbox",
				"A rootless gVisor sandbox gets no cgroup of its own, so CPU and memory limits aren't enforced. They're kept for when it runs in a VM.")
		}
	})
	kit.Section(icon.Gauge, "VM resources", "Set when its VM is created.", func() {
		f.typed(f.CPUs, "CPUs", icon.Cpu, "Default: the VM's", "", cpusProblem, limits,
			kit.Option{Value: "1", Label: "1 CPU"}, kit.Option{Value: "2", Label: "2 CPUs"}, kit.Option{Value: "4", Label: "4 CPUs"}, kit.Option{Value: "8", Label: "8 CPUs"})
		f.typed(f.Memory, "Memory", icon.MemoryStick, "Default: the VM's", "In MiB.", memoryProblem, limits,
			kit.Option{Value: "2048", Label: "2 GiB"}, kit.Option{Value: "4096", Label: "4 GiB"}, kit.Option{Value: "8192", Label: "8 GiB"}, kit.Option{Value: "16384", Label: "16 GiB"})
	})
	ui.Show(f.hasTools.Get, func() {
		kit.Section(icon.Layers, "Toolchains", "What its sandbox gets, on top of git, curl, make and a C compiler. Saving another choice re-plans its tool layers and setup; its template rebuilds at the next start.", func() {
			f.ToolchainPicker("Only in a sandbox.", nil, nil)
			ui.Show(func() bool { return len(f.layers.Get()) > 0 }, func() {
				kit.Field{Label: "Layers", Icon: icon.Layers, Hint: "Shared and read-only: filled once, used by every agent that lists them."}.Show(func() {
					ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(4), s.Padding(4, 0, 0, 0)).Children(func() {
						ui.For(f.layers, func(x string) string { return x }, func(x string) { kit.Badge(kit.Neutral, x) })
					})
				})
			})
		})
	})
	kit.Section(icon.Hourglass, "Template setup", "", func() {
		kit.Field{Label: "Setup", Icon: icon.Clock, Why: f.only("Only in a VM."), Hint: "Shell commands run once, as root, when its template is built (debian:trixie). One per line."}.Show(func() {
			kit.TextArea(f.Init, "Setup", "apt-get install -y postgresql-client", 4).Style(kit.Mono, s.FontSize(12))
		})
	})
}

var toolchainDetail = map[string]string{
	"go": "go.mod's version, else the latest", "node": "with the project's npm, pnpm, yarn or bun", "python": "uv, pyenv or conda: choose below",
	"rust": "rustup, cargo, clippy, rustfmt", "ruby": "Debian's, with bundler", "java": "JDK 21, Maven for a pom.xml", "cmake": "CMake for C and C++",
}

// ToolchainPicker chooses Toolchains, and Python's environment. off says why
// they don't apply with no isolation; found, unless nil, is what the folder's
// files call for, by key with the file that says so, and unread why they
// couldn't be read. A new agent's form shows
// it with the folder.
func (f *Form) ToolchainPicker(off string, found func() map[string]string, unread func() string) {
	kit.Field{Label: "Toolchains", Icon: icon.PackageSearch, Why: f.only(off)}.Show(func() {
		ui.Box().Role(ui.RoleGroup).Label("Toolchains").Style(threeColumns).Children(func() {
			for _, t := range detect.Toolchains {
				f.toolchain(t, func() string {
					if found == nil {
						return ""
					}
					return found()[t.Key]
				})
			}
		})
		if unread != nil {
			ui.Dynamic(func() {
				if e := unread(); e != "" {
					ui.Text("What the folder's files call for couldn't be read, so choose here: "+e).Style(s.FontSize(12), s.TextColor(kit.Amber)).Selectable()
				}
			})
		}
	})
	ui.Show(func() bool { return slices.Contains(f.Toolchains.Get(), "python") }, func() {
		kit.Field{Label: "Python", Icon: icon.Boxes, Why: f.only(off), Hint: "Where its Python comes from. Changing it swaps its layers."}.Show(func() {
			kit.Select(f.Python, "Python environment", func() []kit.Option {
				return []kit.Option{{Label: "Automatic", Detail: "conda for an environment.yml, else uv", Icon: icon.Sparkles},
					{Value: "uv", Label: "uv", Detail: "a standalone CPython at the project's version, and uv for venvs and installs", Icon: icon.Zap},
					{Value: "pyenv", Label: "pyenv", Detail: "CPython built by pyenv, which .python-version files steer", Icon: icon.Layers},
					{Value: "conda", Label: "conda", Detail: "Miniforge (conda and mamba, conda-forge); environments go in the agent's home", Icon: icon.Boxes}}
			})
		})
	})
}

func (f *Form) toolchain(t detect.Toolchain, from func() string) {
	on := ui.NewSignal(slices.Contains(f.Toolchains.Peek(), t.Key))
	ui.Watch(func() bool { return slices.Contains(f.Toolchains.Get(), t.Key) }, func(v, _ bool) { on.Set(v) })
	ui.Watch(on.Get, func(v, _ bool) {
		have := f.Toolchains.Peek()
		if v == slices.Contains(have, t.Key) {
			return
		}
		rest := slices.DeleteFunc(slices.Clone(have), func(k string) bool { return k == t.Key })
		if v {
			rest = append(rest, t.Key)
		}
		f.Toolchains.Set(rest)
	})
	ui.Column().Style(box, s.Gap(4), s.Padding(8, 10), s.Dynamic(func() s.Attr {
		if on.Get() {
			return chosen
		}
		return s.Of()
	})).Children(func() {
		kit.Checkbox(on, t.Title, toolchainDetail[t.Key])
		ui.Dynamic(func() {
			if file := from(); file != "" {
				ui.Row().Style(s.PaddingLeft(24)).Children(func() { kit.Badge(kit.Good, "in "+file) })
			}
		})
	})
}

// ToolchainNames are toolchains for people: "Go, Python".
func ToolchainNames(keys []string) string {
	var out []string
	for _, k := range keys {
		name := k
		for _, t := range detect.Toolchains {
			if t.Key == k {
				name = t.Title
			}
		}
		out = append(out, name)
	}
	return cmpOr(strings.Join(out, ", "), "none")
}

// ---- shared folders

type mount struct {
	path, at *ui.Signal[string]
	writable *ui.Signal[bool]
}

func newMount(m core.Mount) *mount {
	return &mount{ui.NewSignal(m.Path), ui.NewSignal(m.At), ui.NewSignal(m.Writable)}
}

func (m *mount) value() core.Mount {
	return core.Mount{Path: strings.TrimSpace(m.path.Peek()), At: strings.TrimSpace(m.at.Peek()), Writable: m.writable.Peek()}
}

func (f *Form) mountProblem(i int, m *mount) string {
	p, at := strings.TrimSpace(m.path.Get()), strings.TrimSpace(m.at.Get())
	if p == "" && at == "" {
		return ""
	}
	if p == "" {
		return "Say which folder."
	}
	if at == "" {
		return "Say where it appears in the sandbox, such as /data."
	}
	if why := config.MountAtProblem(at); why != "" {
		return "At " + at + ": " + why + "."
	}
	for j, x := range f.mounts.Get() {
		if j != i && strings.TrimSpace(x.at.Get()) == at {
			return "At " + at + ": another folder is there."
		}
	}
	return ""
}

// secretFolders hold logins and keys.
var secretFolders = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".azure", ".netrc", ".config/gh", ".config/gcloud", "Library/Keychains"}

func holdsSecrets(p string) bool {
	p = "/" + strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/") + "/"
	return slices.ContainsFunc(secretFolders, func(x string) bool { return strings.Contains(p, "/"+x+"/") })
}

// Base is a folder's name, of a path on any system.
func Base(p string) string {
	p = strings.TrimRight(strings.TrimSpace(p), `/\`)
	return p[strings.LastIndexAny(p, `/\`)+1:]
}

func (f *Form) folders() {
	local := func() bool { return f.Machine.Host() == "" }
	choose := func(m *mount) {
		app.Go(f.a, func() (string, error) { return f.a.Sys.PickFolder("A folder to share with the agent", "") }, func(p string, err error) {
			if err != nil {
				f.a.Fail("Choosing a folder", err)
			}
			if p == "" {
				return
			}
			if m == nil {
				m = newMount(core.Mount{})
				f.mounts.Set(append(slices.Clone(f.mounts.Peek()), m))
			}
			m.path.Set(p)
			if m.at.Peek() == "" {
				m.at.Set("/mnt/" + cmpOr(strings.TrimPrefix(Base(p), "."), "data"))
			}
		})
	}
	ui.Show(func() bool { return len(f.mounts.Get()) == 0 }, func() {
		none(icon.FolderPlus, "None yet: it sees only its own project, and the projects it reads.")
	})
	ui.For(f.mounts, func(m *mount) *mount { return m }, func(m *mount) {
		ui.Column().Role(ui.RoleGroup).Label("A shared folder").Style(box, s.Gap(4), s.Padding(8)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
				ui.Column().Style(kit.Grow).Children(func() {
					in := kit.TextField(m.path, "Folder to share", "")
					in.Placeholder(func() string {
						if local() {
							return "~/data"
						}
						return "a folder on " + f.Machine.Host()
					}).Style(kit.Mono, s.FontSize(12))
					f.spot(m, in.Element)
				})
				ui.Show(local, func() { kit.IconButton(kit.SM, icon.FolderOpen, "Choose the folder", "", func() { choose(m) }) })
				ui.Icon(icon.ArrowRight).Style(kit.I14, kit.Muted)
				ui.Column().Style(s.Width(140), s.NoShrink(true)).Children(func() {
					kit.TextField(m.at, "Where it appears in the sandbox", "/data").Style(kit.Mono, s.FontSize(12))
				})
				ui.Column().Style(s.Width(96), s.NoShrink(true)).Children(func() { kit.Checkbox(m.writable, "Writable", "") })
				kit.IconButton(kit.SM, icon.Trash2, "Remove the folder", "", func() {
					f.mounts.Set(slices.DeleteFunc(slices.Clone(f.mounts.Peek()), func(x *mount) bool { return x == m }))
				})
			})
			wrong(func() string { return f.mountProblem(slices.Index(f.mounts.Get(), m), m) })
		})
	})
	ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
		ui.Show(local, func() { kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "Choose a folder…", func() { choose(nil) }) })
		add := func() { f.mounts.Set(append(slices.Clone(f.mounts.Peek()), newMount(core.Mount{}))) }
		ui.Show(local, func() { kit.Button(kit.Ghost, kit.SM, icon.Plus, "Type a path", add) }, func() { kit.Button(kit.Outline, kit.SM, icon.Plus, "Add a folder", add) })
	})
	ui.Dynamic(func() {
		var secret []string
		writable := false
		for _, m := range f.mounts.Get() {
			if p := m.path.Get(); holdsSecrets(p) {
				secret = append(secret, p)
			}
			writable = m.writable.Get() || writable
		}
		if len(secret) > 0 {
			verb := " holds"
			if len(secret) > 1 {
				verb = " hold"
			}
			kit.Note(kit.Bad, icon.KeyRound, strings.Join(secret, ", ")+verb+" credentials",
				"The agent can read every key and token in it, and send them anywhere its network allows. agentyard keeps its own logins out of sandboxes; this hands yours in.")
		}
		if writable {
			kit.Note(kit.Warn, icon.PenLine, "Writable folders are your own files",
				"The agent can change or delete what's in them. They're outside its project, so git and its checkpoints don't cover them.")
		}
	})
}

// none is a list with nothing in it yet.
func none(ic *ui.SVG, text string) {
	ui.Column().Style(box, s.Align(s.Center), s.Gap(4), s.Padding(16), kit.Small).Children(func() {
		ui.Icon(ic).Style(s.Size(20, 20))
		ui.Text(text).Style(s.TextAlign(s.Center))
	})
}

// wrong shows a problem under what has it.
func wrong(text func() string) {
	ui.Show(func() bool { return text() != "" }, func() {
		ui.Text(text).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
	})
}

// ---- MCP servers

type server struct {
	name, kind, cmd, url *ui.Signal[string]
	maskCmd, maskURL     *ui.Signal[bool]
	env                  *ui.Signal[[]*variable]
	from                 core.MCPServer // as opened
}

// variable is of a server's environment. masked: its value was a key at some
// time, so the field stays masked however the name or the value is edited.
type variable struct {
	name, value *ui.Signal[string]
	masked      *ui.Signal[bool]
}

func newVariable(name, value string) *variable {
	return &variable{ui.NewSignal(name), ui.NewSignal(value), ui.NewSignal(hidden(name, value))}
}

// mask makes a field's mask, and keeps it on until the field is empty.
func mask(on *ui.Signal[bool], text *ui.Signal[string], secret func() bool) func() bool {
	ui.Watch(func() [2]bool { return [2]bool{secret(), text.Get() == ""} }, func(now, _ [2]bool) {
		switch {
		case now[0]:
			on.Set(true)
		case now[1]:
			on.Set(false)
		}
	})
	return func() bool { return on.Get() || secret() }
}

func newServer(x core.MCPServer) *server {
	v := &server{name: ui.NewSignal(x.Name), kind: ui.NewSignal("command"), cmd: ui.NewSignal(joinArgs(x.Command)), url: ui.NewSignal(x.URL), from: x,
		maskCmd: ui.NewSignal(false), maskURL: ui.NewSignal(false)}
	if x.URL != "" {
		v.kind.Set("url")
	}
	var env []*variable
	for _, k := range slices.Sorted(maps.Keys(x.Env)) {
		env = append(env, newVariable(k, x.Env[k]))
	}
	v.env = ui.NewSignalFunc(env, nil)
	return v
}

func (x *server) value() core.MCPServer {
	v := core.MCPServer{Name: strings.TrimSpace(x.name.Peek())}
	if x.kind.Peek() == "url" {
		v.URL = strings.TrimSpace(x.url.Peek())
	} else if cmd := x.cmd.Peek(); cmd == joinArgs(x.from.Command) {
		v.Command = x.from.Command
	} else {
		v.Command = splitArgs(cmd)
	}
	for _, e := range x.env.Peek() {
		if k := strings.TrimSpace(e.name.Peek()); k != "" {
			if v.Env == nil {
				v.Env = map[string]string{}
			}
			v.Env[k] = e.value.Peek()
		}
	}
	return v
}

// secret says that the server's own text has a key in it that wasn't there
// before.
func (x *server) secret() bool {
	if x.kind.Get() == "url" {
		if t := x.url.Get(); t != x.from.URL && secretText(t) {
			return true
		}
	} else if t := x.cmd.Get(); t != joinArgs(x.from.Command) && secretText(t) {
		return true
	}
	return slices.ContainsFunc(x.env.Get(), func(e *variable) bool {
		k, v := e.name.Get(), e.value.Get()
		old, had := x.from.Env[strings.TrimSpace(k)]
		return (!had || old != v) && hidden(k, v)
	})
}

// hidden says that a variable's value is a key, which no field shows.
func hidden(name, value string) bool {
	return secretVar(name, value) || !strings.HasPrefix(value, "$") && secretText(value)
}

// envProblem is what would lose a variable: no name, or another's.
func (x *server) envProblem() string {
	seen := map[string]bool{}
	for _, e := range x.env.Get() {
		k := strings.TrimSpace(e.name.Get())
		switch {
		case k == "" && e.value.Get() != "":
			return "Give each variable a name."
		case k != "" && seen[k]:
			return "Two variables are called " + k + "."
		case strings.ContainsAny(k, "= \t"):
			return "A variable's name can't have a space or = in it."
		}
		seen[k] = true
	}
	return ""
}

func (f *Form) serverProblem(x *server) string {
	name := strings.TrimSpace(x.name.Get())
	switch {
	case name == "":
		return "Give it a name."
	case x.kind.Get() == "url" && strings.TrimSpace(x.url.Get()) == "":
		return "Say which URL it's at."
	case x.kind.Get() != "url" && len(splitArgs(x.cmd.Get())) == 0:
		return "Say which command runs it."
	case slices.ContainsFunc(f.servers.Get(), func(y *server) bool { return y != x && strings.TrimSpace(y.name.Get()) == name }):
		return "Another server has this name."
	case x.envProblem() != "":
		return x.envProblem()
	case f.Machine.Host() != "" && x.secret():
		return "That looks like a key itself, and those never go to another machine. Leave it out here, and set it on that machine yourself."
	}
	return ""
}

func (f *Form) mcp() {
	ui.Show(func() bool { return len(f.servers.Get()) == 0 }, func() {
		none(icon.Plug, "No servers of its own yet: the repo's .mcp.json and agentyard's own still apply.")
	})
	ui.For(f.servers, func(x *server) *server { return x }, f.server)
	kit.Button(kit.Outline, kit.SM, icon.Plus, "Add a server", func() {
		f.servers.Set(append(slices.Clone(f.servers.Peek()), newServer(core.MCPServer{})))
	}).Style(s.AlignSelf(s.Start))
}

func (f *Form) server(x *server) {
	ui.Column().Role(ui.RoleGroup).Label("An MCP server").Style(box, s.Gap(10), s.Padding(12)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			ui.Icon(icon.Plug).Style(kit.I16, kit.Muted)
			ui.Column().Style(kit.Grow).Children(func() { f.spot(x, kit.TextField(x.name, "Server name", "name, e.g. github").Element) })
			kit.Segments(x.kind, "Command or URL", []kit.Option{{Value: "command", Label: "Command", Icon: icon.SquareTerminal}, {Value: "url", Label: "URL", Icon: icon.Globe}})
			kit.IconButton(kit.SM, icon.Trash2, "Remove this server", "", func() {
				f.servers.Set(slices.DeleteFunc(slices.Clone(f.servers.Peek()), func(y *server) bool { return y == x }))
			})
		})
		ui.Show(func() bool { return x.kind.Get() == "url" }, func() {
			kit.TextField(x.url, "URL", "https://mcp.example.com/mcp").Password(mask(x.maskURL, x.url, func() bool { return secretText(x.url.Get()) })).Style(kit.Mono, s.FontSize(12))
			ui.Text("If it wants a sign-in, or several agents use it, add it in Connectors instead: you sign in once, and no agent gets the sign-in.").Style(kit.Small)
		}, func() {
			kit.TextField(x.cmd, "Command", "npx -y @modelcontextprotocol/server-github").Password(mask(x.maskCmd, x.cmd, func() bool { return secretText(x.cmd.Get()) })).Style(kit.Mono, s.FontSize(12))
		})
		ui.For(x.env, func(e *variable) *variable { return e }, func(e *variable) {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
				ui.Column().Style(s.Width(160), s.NoShrink(true)).Children(func() {
					kit.TextField(e.name, "Variable name", "NAME").Style(kit.Mono, s.FontSize(12))
				})
				ui.Text("=").Style(kit.Muted)
				ui.Column().Style(kit.Grow).Children(func() {
					kit.TextField(e.value, "Value", "value").Password(mask(e.masked, e.value, func() bool { return hidden(e.name.Get(), e.value.Get()) })).Style(kit.Mono, s.FontSize(12))
				})
				kit.IconButton(kit.XS, icon.X, "Remove this variable", "", func() {
					x.env.Set(slices.DeleteFunc(slices.Clone(x.env.Peek()), func(y *variable) bool { return y == e }))
				})
			})
		})
		kit.Button(kit.Ghost, kit.XS, icon.Plus, "Environment variable", func() {
			x.env.Set(append(slices.Clone(x.env.Peek()), newVariable("", "")))
		}).Style(s.AlignSelf(s.Start))
		ui.Show(func() bool { return len(x.env.Get()) > 0 }, func() {
			ui.Text(func() string {
				if f.iso() == "none" {
					return "As the server sees them, on " + Where(f.Machine.Host()) + "."
				}
				return "As the server sees them, in the sandbox."
			}).Style(kit.Small)
		})
		ui.Show(func() bool { return f.Machine.Host() == "" && x.secret() }, func() {
			kit.Note(kit.Warn, icon.KeyRound, "This key goes into mesh.yaml as it is", "Anyone who can read that file can read the key.")
		})
		wrong(func() string { return f.serverProblem(x) })
	})
}

// splitArgs splits a command line on spaces, keeping 'quoted' words and
// "quoted" ones whole; in the latter \" and \\ are a quote and a backslash.
func splitArgs(line string) []string {
	var out []string
	var cur strings.Builder
	quote, word := rune(0), false
	rs := []rune(line)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '"' && r == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\'):
			i++
			cur.WriteRune(rs[i])
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote, word = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if word {
				out = append(out, cur.String())
				cur.Reset()
				word = false
			}
		default:
			cur.WriteRune(r)
			word = true
		}
	}
	if word {
		out = append(out, cur.String())
	}
	return out
}

// joinArgs writes words as a line that splitArgs splits into them.
func joinArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		switch {
		case a != "" && !strings.ContainsAny(a, " \t\n\"'"):
			out[i] = a
		case !strings.Contains(a, "'"):
			out[i] = "'" + a + "'"
		default:
			out[i] = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(a) + `"`
		}
	}
	return strings.Join(out, " ")
}

// ---- SSH

func (f *Form) sshAccess() {
	m := f.Machine
	host := m.Host
	reload := func() {
		h, hosts := m.host.Peek(), slices.Clone(f.SSHHosts.Peek())
		f.ssh.Fetch(func() (core.SSHStatus, error) {
			st, err := f.a.Core.SSHStatus(h, hosts)
			if st == nil {
				return core.SSHStatus{}, err
			}
			return *st, err
		})
	}
	kit.Switch(f.useSSH, "Use my SSH keys, for git over SSH", "")
	ui.Watch(func() string {
		if !f.useSSH.Get() {
			return ""
		}
		return "on " + host() + " " + strings.Join(f.SSHHosts.Get(), ",")
	}, func(on, was string) {
		if on == "" {
			return
		}
		if was == "" && len(f.SSHHosts.Peek()) == 0 && len(f.SSHKeys.Peek()) == 0 {
			f.SSHHosts.Set([]string{"github.com"})
			return // it comes here again
		}
		reload()
	})
	ui.Show(f.useSSH, func() {
		ui.Dynamic(func() {
			kit.Note(kit.Info, icon.ShieldCheck, "", "Your private keys stay on "+Where(host())+". agentyard signs the logins it makes, with the keys you pick and only to the servers below, while it runs. Each use shows in Activity.")
		})
		ui.Dynamic(func() {
			if e := f.ssh.Err.Get(); e != "" {
				kit.Note(kit.Warn, icon.TriangleAlert, "Couldn't ask about SSH", Upper(e))
				return
			}
			if f.ssh.Ready.Get() {
				f.sshKeys(f.ssh.Value.Get(), Where(host()), m.Get().OS)
			}
		})
		ui.Column().Style(kit.Wide, s.Gap(4)).Children(func() {
			ui.Text("Servers it may log in to").Style(kit.Small)
			kit.Chips{Values: f.SSHHosts, Label: "SSH servers", Placeholder: "a server, such as github.com",
				Suggestions: func() []string { return []string{"github.com", "gitlab.com", "bitbucket.org"} }, Check: hostProblem}.Show()
		})
		ui.Dynamic(func() {
			st, hosts := f.ssh.Value.Get(), f.SSHHosts.Get()
			if !f.ssh.Ready.Get() || len(hosts) == 0 {
				return
			}
			var unknown []string
			for _, h := range hosts {
				if known, ok := st.Known[h]; ok && !known {
					unknown = append(unknown, h)
				}
			}
			if len(unknown) == 0 {
				line(icon.Check, s.Palette.TextMuted, "Host keys known for "+strings.Join(hosts, ", "))
				return
			}
			kit.Note(kit.Warn, icon.TriangleAlert, "agentyard doesn't know "+strings.Join(unknown, ", ")+"'s host key",
				"So it can't check it's talking to the real server. Connect once from "+Where(host())+", and accept the key if it's right:",
				func() { kit.CodeBox("ssh -T git@" + unknown[0]) })
		})
		kit.BusyButton(kit.Ghost, kit.SM, icon.RefreshCw, "Check SSH again", f.ssh.Busy, reload).Style(s.AlignSelf(s.Start))
	})
}

func keyType(t string) string {
	t = strings.TrimPrefix(t, "ssh-")
	if n, ok := strings.CutPrefix(t, "ecdsa-sha2-nistp"); ok {
		t = "ecdsa " + n
	}
	if n, ok := strings.CutPrefix(t, "sk-"); ok {
		t = "security key " + n
	}
	return t
}

func (f *Form) sshKeys(st core.SSHStatus, where, os string) {
	add := "ssh-add ~/.ssh/id_ed25519"
	switch os {
	case "darwin":
		add = "ssh-add --apple-use-keychain ~/.ssh/id_ed25519"
	case "windows":
		add = `ssh-add $env:USERPROFILE\.ssh\id_ed25519`
	}
	switch {
	case st.Agent == "" && os == "windows":
		kit.Note(kit.Warn, icon.TriangleAlert, "No SSH agent on "+where, "Windows' OpenSSH agent isn't running. Starting it is an administrator's step, in a PowerShell opened with Run as administrator:", func() {
			kit.CodeBox("Get-Service ssh-agent | Set-Service -StartupType Automatic -PassThru | Start-Service")
			ui.Text("Then add your key:")
			kit.CodeBox(add)
		})
	case st.Agent == "":
		kit.Note(kit.Warn, icon.TriangleAlert, "No SSH agent on "+where, "Your account has no SSH agent running. Start one, add your key, then check again.")
	case st.Error != "":
		kit.Note(kit.Warn, icon.TriangleAlert, "The SSH agent didn't answer", st.Error)
	case len(st.Keys) == 0:
		kit.Note(kit.Warn, icon.KeyRound, "Your SSH agent has no keys", "Add the key you use for git, then check again:", func() { kit.CodeBox(add) })
	}
	if len(st.Keys) > 0 {
		ui.Column().Role(ui.RoleGroup).Label("Keys it may use").Style(box, s.Gap(8), s.Padding(10)).Children(func() {
			for _, k := range st.Keys {
				on := ui.NewSignal(slices.Contains(ui.Untrack(f.SSHKeys.Get), k.Fingerprint))
				ui.Watch(on.Get, func(v, _ bool) {
					have := f.SSHKeys.Peek()
					if v == slices.Contains(have, k.Fingerprint) {
						return
					}
					rest := slices.DeleteFunc(slices.Clone(have), func(x string) bool { return x == k.Fingerprint })
					if v {
						rest = append(rest, k.Fingerprint)
					}
					f.SSHKeys.Set(rest)
				})
				kit.Checkbox(on, cmpOr(k.Comment, "(no comment)"), keyType(k.Type)+" · "+k.Fingerprint)
			}
		})
	}
	ui.Dynamic(func() {
		gone := slices.DeleteFunc(slices.Clone(f.SSHKeys.Get()), func(x string) bool {
			for _, k := range st.Keys {
				if k.Fingerprint == x {
					return true
				}
			}
			return false
		})
		if len(gone) == 0 {
			return
		}
		title, it := "Keys it may use aren't in your SSH agent now", "them"
		if len(gone) == 1 {
			title, it = "A key it may use isn't in your SSH agent now", "it"
		}
		kit.Note(kit.Warn, icon.TriangleAlert, title, strings.Join(gone, ", ")+". It can't use "+it+" until you add "+it+" again.", func() {
			LinkButton("Forget "+it, func() {
				f.SSHKeys.Set(slices.DeleteFunc(slices.Clone(f.SSHKeys.Peek()), func(x string) bool { return slices.Contains(gone, x) }))
			})
		})
	})
}
