package main

import (
	"maps"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// What the frontend sees. These mirror internal/tui's types, with JSON
// names, so the generated TypeScript reads the same way everywhere.

// Info is about the app itself.
type Info struct {
	Version  string `json:"version"`
	CLI      string `json:"cli"`       // the agentyard binary the app drives
	CLIBuild string `json:"cli_build"` // its build ID
	OS       string `json:"os"`        // darwin, linux, windows
}

// Snapshot is the mesh and the daemon's live view of it.
type Snapshot struct {
	At          time.Time           `json:"at"`
	MeshFile    string              `json:"mesh_file"`
	Home        string              `json:"home"`
	Error       string              `json:"error"` // why the mesh or the daemon couldn't be read
	Warnings    []string            `json:"warnings"`
	Daemon      *control.DaemonInfo `json:"daemon"` // null: no daemon runs
	DaemonOlder bool                `json:"daemon_older"`
	// DaemonStarting: the app is starting the daemon (it does when it opens
	// and none runs); DaemonStartError: why that failed.
	DaemonStarting   bool   `json:"daemon_starting"`
	DaemonStartError string `json:"daemon_start_error"`
	// DaemonSetup: what setting up this machine is doing now, before the
	// daemon's first start (downloading smolvm or Rex).
	DaemonSetup string              `json:"daemon_setup,omitempty"`
	Agents      []Agent             `json:"agents"`
	Peers       map[string][]string `json:"peers"` // who each agent may message
	Tasks       []wire.Task         `json:"tasks"`
	Paused      *control.PauseInfo  `json:"paused"`
	Links       []control.LinkInfo  `json:"links"`
	Git         []gitguard.Warning  `json:"git"`
	Update      UpdateInfo          `json:"update"` // the app's self-updater
}

// Agent is one agent: its card, plus what the app adds.
type Agent struct {
	registry.Card
	Running bool `json:"running"` // has a session to show
	// Unseen: it finished (working → idle) while you weren't looking at it.
	Unseen bool `json:"unseen"`
	// Attention says why it needs you ("" = it doesn't): blocked, or
	// tasks waiting for your accept or approval.
	Attention string `json:"attention"`
}

// Window is one of an agent's windows: a tab.
type Window struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Active bool   `json:"active"`
	Agent  bool   `json:"agent"` // the agent's own window (its harness)
}

// Target is an open agent's windows.
type Target struct {
	Agent   string   `json:"agent"`
	Windows []Window `json:"windows"`
	Started bool     `json:"started"` // opening it started the agent
}

// Event is one step of the daemon's progress (starts, builds, recovery).
type Event struct {
	Time      time.Time      `json:"time"`
	Agent     string         `json:"agent"`
	Op        string         `json:"op"`
	Step      string         `json:"step"`
	Status    string         `json:"status"` // start, ok, fail, info, skip
	Msg       string         `json:"msg"`
	Detail    map[string]any `json:"detail"`
	ElapsedMs int64          `json:"elapsed_ms"`
	// Bytes is a download's progress, on its ticks (status info).
	Bytes *progress.Bytes `json:"bytes,omitempty"`
}

func eventOf(e progress.Event) Event {
	return Event{Time: e.Time, Agent: e.Agent, Op: string(e.Op), Step: e.Step, Status: string(e.Status),
		Msg: e.Msg, Detail: e.Detail, ElapsedMs: e.Elapsed.Milliseconds(), Bytes: e.Bytes}
}

// LogLine is one audit entry, worded as `agentyard log` words it.
type LogLine struct {
	ID    int64     `json:"id"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Agent string    `json:"agent"`
	Task  string    `json:"task"`
	Trace string    `json:"trace"`
	Who   string    `json:"who"`
	What  string    `json:"what"`
}

// AddRequest is the add-project form.
// MacPermissions is what macOS lets agents without isolation on this Mac
// do. macOS judges them by the app that started agentyard's daemon (App,
// "" if none): the grants go to it, by hand.
type MacPermissions struct {
	App   string `json:"app"`
	Name  string `json:"name"`
	AdHoc bool   `json:"adHoc"` // not signed with a Developer ID: an update takes the grants away
	// Rex: the answers are from inside agentyard's Rex server (an agent's),
	// and App is the app that server answers to; false: the daemon's own.
	Rex bool `json:"rex"`
	// Checked: macOS answered (the daemon asked); else the two are unknown.
	Checked         bool   `json:"checked"`
	Accessibility   bool   `json:"accessibility"`
	ScreenRecording bool   `json:"screenRecording"`
	Error           string `json:"error"`
}

// OrchestratorRequest is a new orchestrator: its name, the projects it
// coordinates and manages, and its harness, model and isolation ("" for
// the mesh's defaults).
type OrchestratorRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Coordinates []string `json:"coordinates"`
	Harness     string   `json:"harness"`
	Model       string   `json:"model"`
	Isolation   string   `json:"isolation"`
}

type AddRequest struct {
	Host    string   `json:"host"` // the machine it's on ("" = this one)
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	Harness string   `json:"harness"`
	Model   string   `json:"model"`
	Peers   []string `json:"peers"`
	Detect  bool     `json:"detect"`
	// Isolation: "" (the machine's best) | vm | gvisor | devcontainer | none; Auth: "" |
	// reuse | forward | login (see Settings).
	Isolation string `json:"isolation"`
	Auth      string `json:"auth"`
	// Python: a Python project's environment, "" (detection picks: conda
	// for an environment.yml, else uv) | uv | pyenv | conda.
	Python string `json:"python"`
	// Toolchains are exactly the ones it gets (go, node, python, rust,
	// ruby, java, cmake): at the version the folder names, else agentyard's.
	Toolchains []string `json:"toolchains"`
}

// AddPlan is what adding the project will write. Token names it for Add.
type AddPlan struct {
	Token   string   `json:"token"`
	Dir     string   `json:"dir"`
	Name    string   `json:"name"`
	Found   []string `json:"found"`   // what detection found, such as "Go 1.27"
	Skipped string   `json:"skipped"` // why detection didn't run
	Init    []string `json:"init"`
	Egress  []string `json:"egress"`
	YAML    string   `json:"yaml"` // the mesh.yaml entry, as it will be written
	Note    string   `json:"note"`
}

// Settings are a project's own keys in mesh.yaml: empty means unset (the
// repo spec or the mesh defaults apply).
type Settings struct {
	Harness     string   `json:"harness"`
	Model       string   `json:"model"`
	Description string   `json:"description"`
	Lifecycle   string   `json:"lifecycle"` // resident | on-demand | ephemeral
	Inbound     string   `json:"inbound"`   // auto | ask | deny…
	IdleTimeout string   `json:"idle_timeout"`
	Approval    string   `json:"approval"` // "", "true", "false"
	CPUs        string   `json:"cpus"`
	Memory      string   `json:"memory"`
	Egress      []string `json:"egress"`
	Init        []string `json:"init"`
	Remote      bool     `json:"remote"` // on another host that can't be reached to set it
	Host        string   `json:"host"`   // the machine it's on and configured on ("" = this one)

	Reads  []string `json:"reads"`  // projects mounted read-only at /peers/<name>
	Mounts []Mount  `json:"mounts"` // folders of its machine, shared into its sandbox
	// SSHKeys are the fingerprints of the user's SSH keys it may use, for
	// logins to SSHHosts, through agentyard (none: SSH is off).
	SSHKeys      []string    `json:"ssh_keys"`
	SSHHosts     []string    `json:"ssh_hosts"`
	Ports        []string    `json:"ports"` // "host:guest" or "port"
	Instructions string      `json:"instructions"`
	Permissions  string      `json:"permissions"` // "" (skip) | skip | default | allow
	Allow        []string    `json:"allow"`       // tool rules, for allow
	MCP          []MCPServer `json:"mcp"`

	// Isolation: "" (the best this machine has) | vm | gvisor | devcontainer | none.
	Isolation string `json:"isolation"`
	// Auth: "" (reuse this machine's login) | reuse | forward (a
	// short-lived token from the machine you work on, never its refresh
	// token) | login (its own, made once in its window) | api_key (APIKey
	// is where the key is kept, such as keychain:anthropic-key).
	Auth   string `json:"auth"`
	APIKey string `json:"api_key"`

	// Layers are the tool layers detection wrote (read-only); Python is
	// the Python environment they give, "" for none (uv | pyenv | conda).
	// Saving another re-runs detection with it.
	Layers []string `json:"layers"`
	Python string   `json:"python"`
	// Toolchains are the ones it gets; saving another list re-plans them.
	Toolchains []string `json:"toolchains"`
	// Warnings are what `agentyard spec` warns of for it (read-only).
	Warnings []string `json:"warnings"`
}

// Machine is what one machine offers an agent: the setup forms' choices.
type Machine struct {
	Host      string              `json:"host"` // "" = this machine
	Platform  string              `json:"platform"`
	OS        string              `json:"os"`        // darwin, linux or windows
	Sandboxes []Sandbox           `json:"sandboxes"` // best first
	Default   string              `json:"default"`   // the isolation an agent with none set gets
	Logins    []Login             `json:"logins"`
	Harnesses []Choice            `json:"harnesses"`
	Models    map[string][]Choice `json:"models"` // by harness ID
	// The harnesses: the one an agent with none set gets, the isolations
	// each runs in, those whose login made in a sandbox is kept, the
	// sandbox paths they reserve, and the default's project settings file.
	DefaultHarness  string              `json:"default_harness"`
	Runs            map[string][]string `json:"runs"`
	SandboxLogin    map[string]bool     `json:"sandbox_login"`
	Asks            map[string]string   `json:"asks"` // how each unisolated harness asks before tools
	HarnessMounts   []string            `json:"harness_mounts"`
	ProjectSettings string              `json:"project_settings"`
}

// Sandbox is one isolation level.
type Sandbox struct {
	ID        string   `json:"id"` // vm | gvisor | devcontainer | none
	Label     string   `json:"label"`
	Detail    string   `json:"detail"`
	Available bool     `json:"available"`
	Why       string   `json:"why"`     // why it isn't available
	Upgrade   *Upgrade `json:"upgrade"` // the admin step that would make it available (agentyard never runs it)
	Isolated  bool     `json:"isolated"`
	Warning   string   `json:"warning"` // available, with a difference to know before choosing it
}

// Upgrade is an admin command to show, with what to do after it.
type Upgrade struct {
	Command string `json:"command"`
	Then    string `json:"then"`    // the CLI's words for what comes after
	Gives   string `json:"gives"`   // what it changes
	Relogin bool   `json:"relogin"` // it adds a group, which applies after the next login
	Restart bool   `json:"restart"` // it applies after the machine restarts
}

// Login is one harness's login on a machine.
type Login struct {
	Harness     string `json:"harness"`
	Here        bool   `json:"here"`  // the machine has a login agents reuse
	Known       bool   `json:"known"` // Here was checked (false: no daemon runs to check it)
	Detail      string `json:"detail"`
	CanForward  bool   `json:"can_forward"` // a short-lived token can come from ForwardFrom
	ForwardFrom string `json:"forward_from"`
	Forwarding  bool   `json:"forwarding"` // ForwardFrom forwards its login there (forward_login)
}

// Choice is one dropdown option.
type Choice struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Detail    string `json:"detail"`
	Available bool   `json:"available"`
	Why       string `json:"why"`
}

func machineOf(m ui.Machine) Machine {
	out := Machine{Host: m.Host, Platform: m.Platform, OS: m.OS, Default: m.Default, Sandboxes: []Sandbox{}, Logins: []Login{}, Harnesses: choicesOf(m.Harnesses), Models: map[string][]Choice{},
		DefaultHarness: m.DefaultHarness, Runs: map[string][]string{}, SandboxLogin: map[string]bool{}, Asks: map[string]string{}, HarnessMounts: append([]string{}, m.HarnessMounts...), ProjectSettings: m.ProjectSettings}
	for h, r := range m.Runs {
		out.Runs[h] = append([]string{}, r...)
	}
	maps.Copy(out.SandboxLogin, m.SandboxLogin)
	maps.Copy(out.Asks, m.Asks)
	for _, s := range m.Sandboxes {
		sb := Sandbox{ID: s.ID, Label: s.Label, Detail: s.Detail, Available: s.Available, Why: s.Why, Isolated: s.Isolated, Warning: s.Warning}
		if s.Upgrade != nil {
			sb.Upgrade = &Upgrade{Command: s.Upgrade.Command, Then: s.Upgrade.Then, Gives: s.Upgrade.Gives, Relogin: s.Upgrade.Relogin, Restart: s.Upgrade.Restart}
		}
		out.Sandboxes = append(out.Sandboxes, sb)
	}
	for _, l := range m.Logins {
		out.Logins = append(out.Logins, Login{Harness: l.Harness, Here: l.Here, Known: l.Known, Detail: l.Detail, CanForward: l.CanForward, ForwardFrom: l.ForwardFrom, Forwarding: l.Forwarding})
	}
	for h, cs := range m.Models {
		out.Models[h] = choicesOf(cs)
	}
	return out
}

func choicesOf(cs []ui.Choice) []Choice {
	out := []Choice{}
	for _, c := range cs {
		out = append(out, Choice{ID: c.ID, Label: c.Label, Detail: c.Detail, Available: c.Available, Why: c.Why})
	}
	return out
}

// Mount is a folder of the agent's machine shared into its sandbox: path
// there, at inside, read-only unless writable.
type Mount struct {
	Path     string `json:"path"`
	At       string `json:"at"`
	Writable bool   `json:"writable"`
}

// MCPServer is an agent-level MCP server: a command or a URL.
type MCPServer struct {
	Name    string            `json:"name"`
	Command []string          `json:"command"`
	URL     string            `json:"url"`
	Env     map[string]string `json:"env"`
}

func settingsOf(s ui.Settings) Settings {
	out := Settings{Harness: s.Harness, Model: s.Model, Description: s.Description, Lifecycle: s.Lifecycle,
		Inbound: s.Inbound, IdleTimeout: s.IdleTimeout, Approval: s.Approval, CPUs: s.CPUs, Memory: s.Memory,
		Egress: s.Egress, Init: s.Init, Remote: s.Remote, Host: s.Host,
		Reads: s.Reads, Ports: s.Ports, Instructions: s.Instructions, Permissions: s.Permissions, Allow: s.Allow,
		MCP: []MCPServer{}, Isolation: s.Isolation, Auth: s.Auth, APIKey: s.APIKey, Layers: s.Layers, Python: s.Python, Toolchains: s.Toolchains,
		Mounts: []Mount{}, SSHKeys: orEmpty(s.SSHKeys), SSHHosts: orEmpty(s.SSHHosts), Warnings: orEmpty(s.Warnings)}
	for _, m := range s.MCP {
		out.MCP = append(out.MCP, MCPServer{Name: m.Name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	for _, m := range s.Mounts {
		out.Mounts = append(out.Mounts, Mount{Path: m.Path, At: m.At, Writable: m.Writable})
	}
	return out
}

func (s Settings) tui() ui.Settings {
	out := ui.Settings{Harness: s.Harness, Model: s.Model, Description: s.Description, Lifecycle: s.Lifecycle,
		Inbound: s.Inbound, IdleTimeout: s.IdleTimeout, Approval: s.Approval, CPUs: s.CPUs, Memory: s.Memory,
		Egress: s.Egress, Init: s.Init, Remote: s.Remote, Host: s.Host,
		Reads: s.Reads, Ports: s.Ports, Instructions: s.Instructions, Permissions: s.Permissions, Allow: s.Allow,
		Isolation: s.Isolation, Auth: s.Auth, APIKey: s.APIKey, Python: s.Python, Toolchains: s.Toolchains,
		SSHKeys: s.SSHKeys, SSHHosts: s.SSHHosts}
	for _, m := range s.MCP {
		out.MCP = append(out.MCP, ui.MCPServer{Name: m.Name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	for _, m := range s.Mounts {
		out.Mounts = append(out.Mounts, ui.Mount{Path: m.Path, At: m.At, Writable: m.Writable})
	}
	return out
}

// Host is another machine in mesh.yaml.
type Host struct {
	Name         string   `json:"name"`
	Target       string   `json:"target"` // what ssh connects to; "" = it only links in
	SSHArgs      []string `json:"ssh_args"`
	ForwardLogin bool     `json:"forward_login"`
	Agents       []string `json:"agents"` // the entries here that run there
}

// SSHTarget is a Host alias from ~/.ssh/config.
type SSHTarget struct {
	Alias    string `json:"alias"`
	HostName string `json:"hostname"`
	User     string `json:"user"`
	Port     string `json:"port"`
	Host     string `json:"host"` // the machine it's already added as
}

// Dirs is one folder's subfolders, on some machine.
type Dirs struct {
	Path   string `json:"path"`   // ~-abbreviated
	Parent string `json:"parent"` // "" at the root
	Git    bool   `json:"git"`
	Dirs   []Dir  `json:"dirs"`
}

// Dir is a subfolder.
type Dir struct {
	Name string `json:"name"`
	Git  bool   `json:"git"`
}

// SSHStatus is a machine's SSH agent and the keys in it (public parts),
// and whether each host asked about has a known host key.
type SSHStatus struct {
	Agent string          `json:"agent"` // "" for none
	Error string          `json:"error"`
	Keys  []SSHKey        `json:"keys"`
	Known map[string]bool `json:"known"`
}

// SSHKey is one key in the SSH agent.
type SSHKey struct {
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	Comment     string `json:"comment"`
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
