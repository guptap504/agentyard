// Package tui is `smolmesh ui`: a terminal dashboard for the mesh. It
// shows every agent's state, the messages agents send each other, who may
// message whom, and the daemon's progress, and drives what the CLI does:
// add and configure projects, peer them, start, stop, restart, attach,
// accept or approve held tasks, pause, resume and kill.
//
// The UI knows nothing about daemons, files or Rex: it talks to a Backend,
// which internal/cli implements with the same code the commands run.
package tui

import (
	"context"
	"os/exec"
	"time"

	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/gitguard"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/wire"
)

// Backend is everything the UI reads and does.
type Backend interface {
	// Snapshot reads the mesh and, if the daemon runs, its live state.
	Snapshot(ctx context.Context) Snapshot
	// Events streams the daemon's progress events until ctx ends. It
	// fails when no daemon runs.
	Events(ctx context.Context) (<-chan progress.Event, error)
	// Log returns audit entries after the given id, oldest first, at most
	// limit (0: no limit), as sentences for people.
	Log(ctx context.Context, after int64, limit int) ([]LogLine, error)

	// Agents.
	Start(ctx context.Context, agents []string) (map[string]string, error) // none: every resident agent
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	ShowInRex(ctx context.Context, agent string) (string, error) // a note to show, such as a hint
	Down(ctx context.Context) error                              // every agent and the daemon
	RestartDaemon(ctx context.Context) (string, error)           // agents keep running
	// AttachCommand is `smolmesh attach`, to run on this terminal, and
	// after it exits, where the user left it (their last agent and window,
	// which they may have switched to while attached; zero if unknown).
	AttachCommand(req AttachRequest) (cmd *exec.Cmd, landed func() Spot)
	// Look reads an agent's windows and the last lines of one (window ""
	// = its own), for the preview. It starts nothing: a stopped agent has
	// no windows.
	Look(ctx context.Context, agent, window string, lines int) (Look, error)

	// Tasks and emergencies. An empty trace means every trace.
	Accept(ctx context.Context, task string) error
	Defer(ctx context.Context, task string) error
	Approve(ctx context.Context, task string) error
	Deny(ctx context.Context, task string) error
	Pause(ctx context.Context, trace string) ([]string, error)
	Resume(ctx context.Context, trace string) ([]string, error)
	Kill(ctx context.Context, trace string) ([]string, error)

	// Config (mesh.yaml).
	PlanAdd(ctx context.Context, req AddRequest) (AddPlan, error) // detection; writes nothing
	Add(ctx context.Context, plan AddPlan) error
	Settings(agent string) (Settings, error)
	SaveSettings(agent string, s Settings) error
	Peer(a, b string, oneWay bool) error
	Unpeer(a, b string, oneWay bool) error
	Remove(ctx context.Context, agent string) error
}

// Snapshot is the mesh as configured, plus the daemon's live view of it.
type Snapshot struct {
	At       time.Time
	MeshFile string // ~-abbreviated
	Home     string // the smolmesh home, ~-abbreviated
	// Err is why the mesh or the daemon couldn't be read; the rest is
	// what could be.
	Err      error
	Warnings []string

	Daemon *control.DaemonInfo // nil: no daemon runs
	// DaemonOlder: the daemon is another build than this UI (started
	// before an upgrade), so it may not know what the UI writes.
	DaemonOlder bool
	Cards       []registry.Card // every agent, in mesh order, workers last
	Live        map[string]registry.Live
	// Peers is who each agent may message, by address.
	Peers  map[string][]string
	Tasks  []wire.Task
	Paused *control.PauseInfo
	Links  []control.LinkInfo
	Git    []gitguard.Warning
}

// LogLine is one audit entry, worded as `smolmesh log` words it.
type LogLine struct {
	ID    int64
	At    time.Time
	Kind  string
	Agent string
	Task  string
	Trace string
	Who   string // "frontend → backend", or the agent
	What  string // "task created (826 bytes, waits)"
}

// AddRequest is the add form.
type AddRequest struct {
	Path, Name, Harness, Model string
	Peers                      []string
	Detect                     bool
}

// AddPlan is a worked-out add: what will be written.
type AddPlan struct {
	Request AddRequest
	Dir     string   // absolute
	Name    string   // the name it gets
	Already string   // the folder is already in the mesh under this name
	Found   []string // what detection found, such as "Go 1.27"
	Skipped string   // why detection didn't run
	Init    []string // the entry's init commands
	Egress  []string // the entry's egress hosts
	YAML    string   // the mesh.yaml entry, as it will be written
	Note    string   // anything else worth saying
	Opaque  any      // the backend's own plan
}

// Settings are a project's own keys in mesh.yaml: an empty value means the
// key isn't set, so the repo spec or the mesh defaults apply.
type Settings struct {
	Harness, Model, Description string
	Lifecycle                   string // resident | on-demand | ephemeral
	Inbound                     string // auto | ask | deny…
	IdleTimeout                 string // e.g. 30m
	Approval                    string // "", "true", "false"
	CPUs, Memory                string // as written
	Egress, Init                []string
	Remote                      bool // on another host: configured there

	// Access, tools and MCP (the app's settings; the dashboard's form keeps
	// them as loaded).
	Reads        []string // projects mounted read-only at /peers/<name>
	Ports        []string // "host:guest" or "port"
	Instructions string
	Permissions  string   // "" (unset: skip) | skip | default | allow
	Allow        []string // tool rules, for allow
	MCP          []MCPServer
}

// MCPServer is an agent-level MCP server: Command or URL.
type MCPServer struct {
	Name    string
	Command []string
	URL     string
	Env     map[string]string
}
