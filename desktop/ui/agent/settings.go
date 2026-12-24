package agent

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// The tabs of the settings sheet.
const (
	tabAgent = iota
	tabIsolation
	tabAccess
	tabTools
	tabAdvanced
)

// sheet is the settings of one agent while its sheet is open. It edits the
// agent's own keys in mesh.yaml: an empty field leaves the key unset, so the
// repo's .agentyard.yaml or the mesh defaults apply.
type sheet struct {
	a     *app.App
	agent string
	port  int // to add to its ports, unsaved
	read  *app.Load[core.Settings]
	save  *app.Call
	tab   *ui.Signal[int]
	form  *ui.Signal[*form] // nil until its settings are read
}

// form is what's edited.
type form struct {
	was core.Settings
	m   *setup

	harness, model, description, instructions *ui.Signal[string]
	lifecycle, idle, inbound, approval        *ui.Signal[string]
	isolation, auth, apiKey                   *ui.Signal[string]
	egress, reads, ports                      *ui.Signal[[]string]
	folders                                   folders
	sshKeys, sshHosts                         *ui.Signal[[]string]
	permissions                               *ui.Signal[string]
	allow                                     *ui.Signal[[]string]
	mcp                                       servers
	cpus, memory, python, init                *ui.Signal[string]
	toolchains                                *ui.Signal[[]string]
}

func newForm(a *app.App, st core.Settings, port int) *form {
	t := ui.NewSignal[string]
	f := &form{was: st, m: newSetup(a, st.Host),
		harness: t(st.Harness), model: t(st.Model), description: t(st.Description), instructions: t(st.Instructions),
		lifecycle: t(st.Lifecycle), idle: t(st.IdleTimeout), inbound: t(st.Inbound), approval: t(st.Approval),
		isolation: t(st.Isolation), auth: t(st.Auth), apiKey: t(st.APIKey),
		egress: slice(st.Egress), reads: slice(st.Reads), ports: slice(st.Ports), folders: newFolders(st.Mounts),
		sshKeys: slice(st.SSHKeys), sshHosts: slice(st.SSHHosts), permissions: t(st.Permissions), allow: slice(st.Allow), mcp: newServers(st.MCP),
		cpus: t(st.CPUs), memory: t(st.Memory), python: t(st.Python), init: t(strings.Join(st.Init, "\n")), toolchains: slice(st.Toolchains)}
	if p := strconv.Itoa(port); port != 0 && !slices.ContainsFunc(st.Ports, func(x string) bool { return x == p || strings.HasSuffix(x, ":"+p) }) {
		f.ports.Set(append(slices.Clone(st.Ports), p))
	}
	return f
}

// settings is what to save.
func (f *form) settings() core.Settings {
	st := f.was
	st.Harness, st.Model, st.Description, st.Instructions = f.harness.Get(), strings.TrimSpace(f.model.Get()), f.description.Get(), f.instructions.Get()
	st.Lifecycle, st.IdleTimeout, st.Inbound, st.Approval = f.lifecycle.Get(), strings.TrimSpace(f.idle.Get()), f.inbound.Get(), f.approval.Get()
	st.Isolation, st.Auth, st.APIKey = f.isolation.Get(), f.auth.Get(), ""
	if st.Auth == "api_key" {
		st.APIKey = strings.TrimSpace(f.apiKey.Get())
	}
	st.Egress, st.Reads, st.Ports, st.Mounts = f.egress.Get(), f.reads.Get(), f.ports.Get(), f.folders.get()
	st.SSHKeys, st.SSHHosts = f.sshKeys.Get(), f.sshHosts.Get()
	st.Permissions, st.Allow, st.MCP = f.permissions.Get(), f.allow.Get(), f.mcp.get()
	st.CPUs, st.Memory, st.Python = strings.TrimSpace(f.cpus.Get()), strings.TrimSpace(f.memory.Get()), f.python.Get()
	st.Init = nil
	for _, l := range strings.Split(f.init.Get(), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			st.Init = append(st.Init, l)
		}
	}
	if f.was.Toolchains != nil { // nil leaves them as they are
		st.Toolchains = f.toolchains.Get()
	}
	return st
}

func (f *form) iso() string { return f.m.isolation(f.isolation.Get()) }

// blocked is what must be answered before it can be saved, and on which tab.
func (f *form) blocked() (string, int) {
	switch {
	case f.m.asksForLogin(f.harness.Get(), f.auth.Get()):
		return "Choose how it logs in first.", tabIsolation
	case f.auth.Get() == "api_key" && keyRefProblem(f.apiKey.Get()) != "":
		return "Say where its API key is kept first.", tabIsolation
	case f.iso() != "none" && f.folders.wrong() != "":
		return "A folder's place in the sandbox won't do.", tabAccess
	case modelProblem(f.model.Get()) != "" || durationProblem(strings.TrimSpace(f.idle.Get())) != "":
		return "Something on the Agent tab won't do.", tabAgent
	case numberProblem(strings.TrimSpace(f.cpus.Get()), "x") != "" || numberProblem(strings.TrimSpace(f.memory.Get()), "x") != "":
		return "CPUs and memory are whole numbers.", tabAdvanced
	}
	return "", 0
}

// settings is the sheet, for whichever agent the app asks.
func (v *view) settings() {
	a := v.a
	now := ui.NewSignal[*sheet](nil) // kept as it closes, for its way out
	open := follow(func() bool { return a.AgentSettings.Get() != nil }, func(on bool) {
		if !on {
			a.AgentSettings.Set(nil)
		}
	})
	ui.Watch(a.AgentSettings.Get, func(at, _ *app.AgentSettings) {
		if at != nil {
			now.Set(newSheet(a, *at))
		}
	})
	with := func(fn func(*sheet)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(x *sheet) {
				if x != nil {
					fn(x)
				}
			})
		}
	}
	kit.Dialog{Title: "Agent settings", Width: 680,
		Heading: with((*sheet).heading),
		Body:    with((*sheet).body),
		Pinned:  with((*sheet).pinned),
		Footer:  with((*sheet).footer),
	}.Sheet(open)
}

func newSheet(a *app.App, at app.AgentSettings) *sheet {
	x := &sheet{a: a, agent: at.Agent, port: at.Port, save: a.NewCall(), tab: ui.NewSignal(0), form: ui.NewSignal[*form](nil)}
	if at.Port != 0 {
		x.tab.Set(tabAccess)
	}
	x.read = app.NewLoad(a, func() (core.Settings, error) {
		st, err := a.Core.Settings(at.Agent)
		if err == nil && !st.Remote {
			a.Post(func() {
				f := newForm(a, st, at.Port)
				x.form.Set(f)
				f.m.read()
			})
		}
		return st, err
	})
	x.read.Reload()
	return x
}

func (x *sheet) close() { x.a.AgentSettings.Set(nil) }

func (x *sheet) send() {
	f := x.form.Peek()
	if f == nil {
		return
	}
	var why string
	var tab int
	ui.Untrack(func() bool { why, tab = f.blocked(); return true })
	if why != "" {
		x.tab.Set(tab)
		return
	}
	st := ui.Untrack(f.settings)
	x.save.Run(func() error { return x.a.Core.SaveSettings(x.agent, st) }, func() {
		if at := x.a.AgentSettings.Peek(); at != nil && at.Agent == x.agent {
			x.close() // a running agent's page says what changed, and offers the restart
		}
	})
}

func (x *sheet) heading() {
	ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
		ui.Icon(icon.SlidersHorizontal).Style(kit.I16, kit.Muted)
		ui.Text(x.agent).Role(ui.RoleHeading).Style(s.FontSize(16), s.FontWeight(s.Medium), kit.One)
		ui.DynamicOn(func() [2]string {
			f := x.form.Get()
			if f == nil || !f.m.ready() {
				return [2]string{}
			}
			return [2]string{f.iso(), f.m.sandbox(f.iso()).Label}
		}, func(iso [2]string) {
			if iso[0] == "" {
				return
			}
			look := s.Of(s.Background(kit.Accent), kit.Muted)
			if iso[0] == "none" {
				look = s.Of(s.Background(s.Hex("#f59e0b26")), s.TextColor(kit.Amber))
			}
			ui.Row().Style(kit.Row, s.Gap(4), s.Padding(2, 8), s.Radius(999), s.FontSize(11), s.NoShrink(true), look).Children(func() {
				ui.Icon(isolationIcon(iso[0])).Style(kit.I12)
				ui.Text(iso[1])
			})
		})
	})
	ui.DynamicOn(x.form.Get, func(f *form) {
		if f == nil {
			return
		}
		file := "mesh.yaml"
		if m := x.a.Snap.Peek(); m.MeshFile != "" {
			file = m.MeshFile
		}
		if f.was.Host != "" {
			file = f.was.Host + "'s mesh.yaml"
		}
		ui.Text("Its own keys in "+file+`. "Default" leaves a key unset, so the project's .agentyard.yaml or your mesh defaults apply.`).Style(s.FontSize(14), kit.Muted)
	})
}

var orchestratorSays = regexp.MustCompile(`^.*? is an orchestrator: `)

func (x *sheet) body() {
	ui.DynamicOn(func() string {
		switch {
		case x.form.Get() != nil:
			return "form"
		case x.read.Err.Get() != "":
			return "failed"
		case x.read.Ready.Get() && x.read.Value.Get().Remote:
			return "away"
		}
		return "reading"
	}, func(what string) {
		switch what {
		case "reading":
			ui.Row().Role(ui.RoleStatus).Label("Reading its settings").Children(func() { kit.Spinner(18) })
		case "failed":
			// An orchestrator has no entry of its own: what core says is
			// where its settings are, not that something broke.
			why := x.read.Err.Peek()
			if g := x.a.PeekAgent(x.agent); g != nil && g.Kind == "orchestrator" {
				kit.Note(kit.Info, icon.SlidersHorizontal, x.agent+" is an orchestrator", upper(orchestratorSays.ReplaceAllString(why, ""))+".")
				return
			}
			kit.ErrorBox(func() string { return why })
		case "away":
			host := x.read.Value.Peek().Host
			if host == "" {
				host = "another machine"
			}
			kit.Note(kit.Info, icon.Globe, x.agent+" runs on "+host+", which isn't linked now", "Its settings are in that machine's mesh.yaml: they show here while it's linked (Machines says why it isn't).")
		case "form":
			x.fields(x.form.Peek())
		}
	})
}

func (x *sheet) pinned() {
	ui.Show(func() bool { return x.save.Err.Get() != "" }, func() {
		ui.ScrollView().Style(kit.Wide, s.MaxHeight(160), s.NoShrink(true), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Column().Style(kit.Wide, s.Padding(12, 16)).Children(func() { kit.ErrorBox(x.save.Err.Get) })
		})
	})
}

func (x *sheet) footer() {
	ui.DynamicOn(func() string {
		switch {
		case x.form.Get() != nil:
			return "form"
		case x.read.Ready.Get() || x.read.Err.Get() != "":
			return "only close"
		}
		return ""
	}, func(what string) {
		if what == "only close" {
			kit.Button(kit.Default, kit.MD, nil, "Close", x.close)
			return
		}
		f := x.form.Peek()
		why := func() string {
			if f == nil {
				return ""
			}
			t, _ := f.blocked()
			return t
		}
		ui.DynamicOn(why, func(t string) {
			if t == "" {
				return
			}
			ui.ButtonBase().Label(t).Style(kit.Row, s.Gap(6), s.FontSize(12), s.TextColor(kit.Amber), s.Radius(4)).OnClick(x.send).Children(func() {
				ui.Icon(icon.AlertTriangle).Style(kit.I14)
				ui.Text(t)
			})
			ui.Box().Style(kit.Grow)
		})
		kit.Button(kit.Ghost, kit.MD, nil, "Cancel", x.close)
		kit.BusyButton(kit.Default, kit.MD, nil, "Save", x.save.Busy, x.send).Disabled(func() bool { return f == nil || x.save.Busy.Get() || why() != "" })
	})
}

// ---- its fields

func box(iso string) string {
	switch iso {
	case "devcontainer":
		return "container"
	case "gvisor":
		return "sandbox"
	}
	return "VM"
}

func (x *sheet) fields(f *form) {
	if x.port != 0 {
		ui.DynamicOn(f.iso, func(iso string) {
			on := f.was.Host
			if on == "" {
				on = "this computer"
			}
			kit.Note(kit.Info, icon.Network, fmt.Sprintf("Port %d is added to Ports, under Access", x.port), "Nothing changes until you save, and saving changes nothing until a restart: "+x.agent+
				" then starts in a new "+box(iso)+" with it published on "+on+"'s localhost, so its shells close. Until then, Forward in its ports list reaches it without a restart.")
		})
	}
	if len(f.was.Warnings) > 0 { // what `agentyard spec` warns of
		kit.Note(kit.Warn, icon.AlertTriangle, "Before it starts", "", func() {
			for _, w := range f.was.Warnings {
				ui.Text(w).Selectable()
			}
		})
	}
	// Enter in a field saves, as in any form; what uses Enter itself (a
	// list, a text of several lines, a button) keeps it.
	ui.Column().Style(kit.Wide).OnKey(func(e ui.KeyEvent) bool {
		if e.Key == ui.KeyEnter && (e.Mods == 0 || e.Mods == ui.Cmd) {
			x.send()
			return true
		}
		return false
	}).Children(func() {
		by := func(fn func(iso string)) func() {
			return func() {
				ui.DynamicOn(f.iso, func(iso string) { ui.Column().Style(kit.Wide, s.Gap(24)).Children(func() { fn(iso) }) })
			}
		}
		kit.Tabs(x.tab, "Agent settings", []kit.Tab{
			{Label: "Agent", Icon: icon.Agent, View: by(f.agentTab)},
			{Label: "Isolation & login", Icon: icon.Isolation, View: func() { ui.Column().Style(kit.Wide, s.Gap(24)).Children(f.isolationTab) },
				Mark: func() bool { why, tab := f.blocked(); return why != "" && tab == tabIsolation }},
			{Label: "Access", Icon: icon.Network, View: by(func(iso string) { x.accessTab(f, iso) }),
				Mark: func() bool { why, tab := f.blocked(); return why != "" && tab == tabAccess }},
			{Label: "Tools & MCP", Icon: icon.Wrench, View: by(f.toolsTab), Count: func() int { return len(f.mcp.rows.Get()) }},
			{Label: "Advanced", Icon: icon.SlidersHorizontal, View: by(f.advancedTab)},
		})
	})
}

func options(o ...kit.Option) func() []kit.Option { return func() []kit.Option { return o } }

// sandboxLimits are what a dev container or a gVisor sandbox can't do.
func noWorkers(iso string) string {
	switch iso {
	case "devcontainer":
		return "a dev container can't: each task's fresh clone needs a microVM"
	case "gvisor":
		return "a gVisor sandbox can't: each task's fresh clone needs a microVM"
	}
	return ""
}

func (f *form) agentTab(iso string) {
	kit.Section(icon.Agent, "Who it is", "", func() {
		kit.Field{Label: "Agent", Icon: icon.Harness, Error: func() string { return f.m.needsVM(f.harness.Get(), f.isolation.Get()) }}.Show(func() { harnessSelect(f.m, f.harness) })
		kit.Field{Label: "Model", Icon: icon.Brain, Hint: "Its own default. Choose another model to ask it what it can use with its login, or type a model ID.",
			Error: func() string { return modelProblem(f.model.Get()) }}.Show(func() { modelPicker(f.m, f.harness, f.model) })
		kit.Field{Label: "Description", Icon: icon.FileText, Hint: "Shown to other agents in their peer list, so they know what to ask it."}.Show(func() {
			kit.TextField(f.description, "Description", "what this project is")
		})
		kit.Field{Label: "Instructions", Icon: icon.MessageSquareText, Hint: "Extra system-prompt text for its work in the mesh. The repo's own instructions are still read as usual."}.Show(func() {
			kit.TextArea(f.instructions, "Instructions", "e.g. Run make test before you reply.", 3)
		})
	})
	kit.Section(icon.Messages, "How it takes work", "", func() {
		no := noWorkers(iso)
		kit.Field{Label: "Runs", Icon: icon.Power, Error: func() string {
			if no != "" && f.lifecycle.Get() == "ephemeral" {
				return "Ephemeral: " + no + ". Pick another, or a microVM."
			}
			return ""
		}}.Show(func() {
			kit.Select(f.lifecycle, "Lifecycle", options(
				kit.Option{Label: "Default", Detail: "the project's or mesh's setting, else on-demand", Icon: icon.Sparkles},
				kit.Option{Value: "resident", Label: "Resident", Detail: "starts with agentyard up and keeps running", Icon: icon.Power},
				kit.Option{Value: "on-demand", Label: "On demand", Detail: "starts when a task arrives; stops after its idle timeout", Icon: icon.Zap},
				kit.Option{Value: "ephemeral", Label: "Ephemeral", Detail: "a fresh VM and clone for each task, thrown away after (VM only)", Icon: icon.Worker, Disabled: no}))
		})
		ui.Show(func() bool { return f.lifecycle.Get() != "resident" }, func() {
			kit.Field{Label: "Idle timeout", Icon: icon.Timer, Hint: "Stop it after this long with nothing to do. Type another, e.g. 90m.",
				Error: func() string { return durationProblem(strings.TrimSpace(f.idle.Get())) }}.Show(func() {
				kit.Combo(f.idle, "Idle timeout", "Default: the mesh's setting, else it isn't stopped", options(kit.Option{Label: "Default", Detail: "the mesh's setting, else it isn't stopped"},
					kit.Option{Value: "15m", Label: "15 minutes"}, kit.Option{Value: "30m", Label: "30 minutes"}, kit.Option{Value: "1h", Label: "1 hour"}, kit.Option{Value: "4h", Label: "4 hours"}))
			})
		})
		kit.Field{Label: "New tasks", Icon: icon.Task}.Show(func() {
			kit.Select(f.inbound, "Inbound", options(
				kit.Option{Label: "Default", Detail: "the mesh's setting, else automatic", Icon: icon.Sparkles},
				kit.Option{Value: "auto", Label: "Automatic", Detail: "tasks are typed in, unless you're using its window", Icon: icon.Send},
				kit.Option{Value: "ask", Label: "Ask me", Detail: "while you're at its window, a task waits for you to accept it", Icon: icon.Hand},
				kit.Option{Value: "queue", Label: "Queue", Detail: "tasks wait until you've left its window", Icon: icon.ListOrdered}))
		})
		kit.Field{Label: "Approval", Icon: icon.Approval}.Show(func() {
			kit.Select(f.approval, "Approve tasks", options(
				kit.Option{Label: "Default", Detail: "the mesh's setting, else no approval", Icon: icon.Sparkles},
				kit.Option{Value: "false", Label: "No approval", Detail: "tasks sent to it go straight in", Icon: icon.Zap},
				kit.Option{Value: "true", Label: "Approve each task", Detail: "every task sent to it waits for you in Messages", Icon: icon.Approval}))
		})
	})
}

func (f *form) isolationTab() {
	kit.Section(icon.Isolation, "Isolation", "What contains the agent. It takes effect on its next start.", func() { isolationPicker(f.m, f.harness, f.isolation, "") })
	kit.Section(icon.Credentials, "Login", "How the agent signs in to its model, whatever its isolation.", func() {
		loginPicker(f.m, f.harness, f.auth, f.apiKey, func() bool { return f.iso() != "none" })
	})
	kit.ErrorBox(func() string {
		if e := f.m.load.Err.Get(); e != "" {
			return "What this machine offers couldn't be read: " + e
		}
		return ""
	})
}

const vmOnly = "VM only."

// when is why, where it applies.
func when(on bool, why string) func() string {
	return func() string {
		if on {
			return why
		}
		return ""
	}
}

var egressHosts = []string{"github.com", "registry.npmjs.org", "proxy.golang.org", "sum.golang.org", "pypi.org", "files.pythonhosted.org", "crates.io", "static.crates.io", "index.crates.io"}

func (x *sheet) accessTab(f *form, iso string) {
	none, on := iso == "none", f.was.Host
	if on == "" {
		on = "this computer"
	}
	if none {
		kit.Note(kit.Warn, icon.AlertTriangle, "These apply only in a sandbox", "With no isolation the agent reaches whatever your account can: any host, any folder, any port. They're kept for when it runs isolated again.")
	}
	kit.Field{Label: "Network", Icon: icon.Globe, Why: when(none, vmOnly), Hint: "Hosts it may reach, besides its model's API, the project's own list and what detection found."}.Show(func() {
		kit.Chips{Values: f.egress, Label: "Allowed hosts", Placeholder: "type a host, then Enter", Suggestions: func() []string { return egressHosts }, Check: hostProblem}.Show()
	})
	others := func() []string {
		var out []string
		for _, p := range x.a.Snap.Get().Agents {
			if p.Kind == "project" && app.Host(p.Card) == f.was.Host && p.Address != x.agent && p.Name != x.agent {
				out = append(out, p.Name)
			}
		}
		return out
	}
	kit.Field{Label: "Reads", Icon: icon.FolderSymlink, Why: when(none, vmOnly),
		Hint: "Other projects mounted read-only at /peers/<name>, to read their code without asking them. Its own folder is /workspace."}.Show(func() {
		ui.Show(func() bool { return len(others()) == 0 && len(f.reads.Get()) == 0 }, func() {
			ui.Text("No other projects on "+on+" yet.").Style(kit.Small, s.Padding(6, 0))
		})
		kit.PickChips(f.reads, "Projects it reads", others)
	})
	kit.Field{Label: "Folders", Icon: icon.FolderTree, Why: when(none, "With no isolation it already reaches your folders at their own paths."),
		Hint: "Folders of " + on + " it can use, at the path you choose inside the sandbox. Read-only unless you make one writable. A change applies at its next start, which recreates its " + box(iso) + "."}.Show(func() { f.folders.edit(f.m) })
	kit.Field{Label: "SSH", Icon: icon.KeyRound, Why: when(none, "With no isolation it uses your SSH keys and settings directly."),
		Hint: "Lets it push and pull with git over SSH, using keys from your SSH agent without copying them in."}.Show(func() { sshAccess(f.m, f.sshKeys, f.sshHosts) })
	kit.Field{Label: "Ports", Icon: icon.SquareTerminal, Why: when(none, vmOnly), Hint: "Forwarded from " + on + " into the " + box(iso) + ": 8080, or host:guest such as 5433:5432."}.Show(func() {
		kit.Chips{Values: f.ports, Label: "Ports", Placeholder: "8080 or 5433:5432", Check: portProblem}.Show()
	})
}

var toolRules = []string{"Read", "Edit", "Write", "Grep", "Glob", "WebFetch", "Bash(git status:*)", "Bash(git diff:*)"}

func (f *form) toolsTab(iso string) {
	none := iso == "none"
	ui.DynamicOn(func() string { return f.m.get().ProjectSettings }, func(file string) {
		hint := "Whether it asks before using a tool."
		if file != "" {
			hint += " The repo's own " + file + " applies as well."
		}
		kit.Section(icon.Wrench, "Permissions", hint, func() {
			kit.Field{Label: "Tool use", Icon: icon.Hand}.Show(func() {
				usual := kit.Option{Label: "Default: allow every tool", Detail: "the sandbox, its network allowlist and the checkpoints are the boundary", Icon: icon.Sparkles}
				if none {
					usual.Label, usual.Detail = "Default: ask", "with no isolation it asks before each tool use"
				}
				kit.Select(f.permissions, "Permissions", options(usual,
					kit.Option{Value: "skip", Label: "Allow every tool", Detail: "no prompts at all", Icon: icon.ShieldAlert},
					kit.Option{Value: "default", Label: "Ask for each tool", Detail: "it asks you before each tool use, in its window", Icon: icon.Hand},
					kit.Option{Value: "allow", Label: "Ask, except for some", Detail: "it asks, except for the tools you list", Icon: icon.ListChecks}))
			})
			ui.DynamicOn(f.permissions.Get, func(p string) {
				switch {
				case p == "skip" && none:
					kit.Note(kit.Bad, icon.ShieldAlert, "It won't ask before anything", "With no isolation, it can run any command as you, without asking.")
				case p == "allow":
					kit.Field{Label: "Allowed tools", Icon: icon.ListChecks, Hint: "Permission rules, such as Bash(go test:*), Read, Edit or mcp__github. Enter adds one."}.Show(func() {
						kit.Chips{Values: f.allow, Label: "Allowed tools", Placeholder: "Bash(go test:*)", Spaces: true, Suggestions: func() []string { return toolRules }}.Show()
					})
				}
			})
		})
	})
	hint, where := "On top of the repo's own .mcp.json; agentyard's own (messages to peers) is always there. ", "in the "+box(iso)
	if none {
		hint, where = hint+"A command runs on this machine, as you.", "on this machine"
	} else {
		hint += "A command runs inside the " + box(iso) + " and a URL is reached from it, so allow what they need under Access → Network."
	}
	kit.Section(icon.Plug, "MCP servers", hint, func() { f.mcp.edit(func() string { return where }) })
}

const noLimits = "A rootless gVisor sandbox gets no cgroup of its own, so CPU and memory limits aren't enforced"

func (f *form) advancedTab(iso string) {
	none, why := iso == "none", when(iso == "none", vmOnly)
	limits := why
	switch iso {
	case "none":
		kit.Note(kit.Warn, icon.AlertTriangle, "These apply only in a VM", "With no isolation the agent runs straight on this machine, with its own tools and all its CPUs and memory. They're kept for when it runs in a VM again.")
	case "gvisor":
		limits = when(true, "Not enforced in gVisor.")
		kit.Note(kit.Warn, icon.AlertTriangle, "Not enforced in a gVisor sandbox", noLimits+". They're kept for when it runs in a VM.")
	}
	kit.Section(icon.Gauge, "VM resources", "Set when its VM is created.", func() {
		kit.Field{Label: "CPUs", Icon: icon.Cpu, Why: limits, Error: func() string { return numberProblem(strings.TrimSpace(f.cpus.Get()), "A whole number.") }}.Show(func() {
			kit.Combo(f.cpus, "CPUs", "Default: the VM default", options(kit.Option{Label: "Default", Detail: "the VM default"},
				kit.Option{Value: "1", Label: "1 CPU"}, kit.Option{Value: "2", Label: "2 CPUs"}, kit.Option{Value: "4", Label: "4 CPUs"}, kit.Option{Value: "8", Label: "8 CPUs"}))
		})
		kit.Field{Label: "Memory", Icon: icon.MemoryStick, Why: limits, Hint: "In MiB.", Error: func() string { return numberProblem(strings.TrimSpace(f.memory.Get()), "Memory in MiB, e.g. 6144.") }}.Show(func() {
			opts := []kit.Option{{Label: "Default", Detail: "the VM default"}}
			for _, n := range []int{2048, 4096, 8192, 16384} {
				opts = append(opts, kit.Option{Value: strconv.Itoa(n), Label: fmt.Sprintf("%d GiB", n/1024), Detail: fmt.Sprintf("%d MiB", n)})
			}
			kit.Combo(f.memory, "Memory", "Default: the VM default", options(opts...))
		})
	})
	if f.was.Toolchains != nil {
		kit.Section(icon.Layers, "Toolchains", "What its sandbox gets, on top of git, curl, make and a C compiler. Saving another choice re-plans its tool layers and setup; its template rebuilds at the next start.", func() {
			kit.Field{Label: "Toolchains", Icon: icon.PackageSearch, Why: why}.Show(func() { toolchainPicker(f.toolchains, nil) })
			ui.Show(func() bool { return slices.Contains(f.toolchains.Get(), "python") }, func() {
				kit.Field{Label: "Python", Icon: icon.Boxes, Why: why, Hint: "Where its Python comes from. Changing it swaps its layers."}.Show(func() {
					kit.Select(f.python, "Python environment", options(pythons...))
				})
			})
			if len(f.was.Layers) > 0 {
				kit.Field{Label: "Layers", Icon: icon.Layers, Hint: "Shared and read-only: filled once, used by every agent that lists them."}.Show(func() {
					ui.Row().Style(kit.Row, s.Wrap(true), s.Gap(4), s.Padding(4, 0, 0, 0)).Children(func() {
						for _, l := range f.was.Layers {
							ui.Text(l).Style(kit.Mono, s.FontSize(12), s.Padding(2, 6), s.Radius(6), s.Background(kit.Accent))
						}
					})
				})
			}
		})
	}
	kit.Section(icon.Hourglass, "Template setup", "", func() {
		kit.Field{Label: "Setup", Icon: icon.Clock, Why: when(none, vmOnly), Hint: "Shell commands run once, as root, when its template is built (debian:trixie). One per line."}.Show(func() {
			kit.TextArea(f.init, "Setup", "apt-get install -y postgresql-client", 4).Style(kit.Mono, s.FontSize(12))
		})
	})
}
