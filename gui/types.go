package main

import (
	"time"

	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/gitguard"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/ui"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// What the frontend sees. These mirror internal/tui's types, with JSON
// names, so the generated TypeScript reads the same way everywhere.

// Info is about the app itself.
type Info struct {
	Version  string `json:"version"`
	CLI      string `json:"cli"`       // the smolmesh binary the app drives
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
}

func eventOf(e progress.Event) Event {
	return Event{Time: e.Time, Agent: e.Agent, Op: string(e.Op), Step: e.Step, Status: string(e.Status),
		Msg: e.Msg, Detail: e.Detail, ElapsedMs: e.Elapsed.Milliseconds()}
}

// LogLine is one audit entry, worded as `smolmesh log` words it.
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
type AddRequest struct {
	Path    string   `json:"path"`
	Name    string   `json:"name"`
	Harness string   `json:"harness"`
	Model   string   `json:"model"`
	Peers   []string `json:"peers"`
	Detect  bool     `json:"detect"`
}

// AddPlan is what adding the project will write. Token names it for Add.
type AddPlan struct {
	Token   string   `json:"token"`
	Dir     string   `json:"dir"`
	Name    string   `json:"name"`
	Already string   `json:"already"` // the folder is already in the mesh under this name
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
	Remote      bool     `json:"remote"` // on another host: configured there

	Reads        []string    `json:"reads"` // projects mounted read-only at /peers/<name>
	Ports        []string    `json:"ports"` // "host:guest" or "port"
	Instructions string      `json:"instructions"`
	Permissions  string      `json:"permissions"` // "" (skip) | skip | default | allow
	Allow        []string    `json:"allow"`       // tool rules, for allow
	MCP          []MCPServer `json:"mcp"`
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
		Egress: s.Egress, Init: s.Init, Remote: s.Remote,
		Reads: s.Reads, Ports: s.Ports, Instructions: s.Instructions, Permissions: s.Permissions, Allow: s.Allow,
		MCP: []MCPServer{}}
	for _, m := range s.MCP {
		out.MCP = append(out.MCP, MCPServer{Name: m.Name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	return out
}

func (s Settings) tui() ui.Settings {
	out := ui.Settings{Harness: s.Harness, Model: s.Model, Description: s.Description, Lifecycle: s.Lifecycle,
		Inbound: s.Inbound, IdleTimeout: s.IdleTimeout, Approval: s.Approval, CPUs: s.CPUs, Memory: s.Memory,
		Egress: s.Egress, Init: s.Init, Remote: s.Remote,
		Reads: s.Reads, Ports: s.Ports, Instructions: s.Instructions, Permissions: s.Permissions, Allow: s.Allow}
	for _, m := range s.MCP {
		out.MCP = append(out.MCP, ui.MCPServer{Name: m.Name, Command: m.Command, URL: m.URL, Env: m.Env})
	}
	return out
}
