// Package ui is what a user interface drives: the Backend the desktop app
// (desktop/) reads the mesh from and acts through. internal/cli implements it
// with the same code the commands run, so a UI adds no second way of
// doing anything.
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/versions"
	"time"

	"github.com/guptap504/agentyard/internal/backup"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/report"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Backend is everything a UI reads and does.
type Backend interface {
	// Snapshot reads the mesh and, if the daemon runs, its live state.
	Snapshot(ctx context.Context) Snapshot
	// Events streams the daemon's progress events until ctx ends. It
	// fails when no daemon runs.
	Events(ctx context.Context) (<-chan progress.Event, error)
	// Log returns audit entries after the given id, oldest first, at most
	// limit (0: no limit), as sentences for people.
	Log(ctx context.Context, after int64, limit int) ([]LogLine, error)

	// Report is what's known for a report of a problem; from is "app" or
	// "cli".
	Report(ctx context.Context, from string) *report.Facts

	// Agents.
	Start(ctx context.Context, agents []string) (map[string]string, error) // none: every resident agent
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	// RepoSpec is what a project's repo spec (.agentyard.yaml) asks for
	// beyond what the user approved: no start or restart applies it until
	// RepoAnswer says yes to what they were shown (spec.AskIDs). With a
	// daemon too old to be asked, which approves at a start, it's an error
	// if there's anything it could approve; restart: before a restart.
	RepoSpec(ctx context.Context, agent string, restart bool) (spec.RepoReview, error)
	RepoAnswer(ctx context.Context, agent string, allow bool, shown []string) (spec.RepoReview, error)
	// SignIn looks at the login an agent (or a harness by itself) would
	// start with, and runs the harness's own sign-in on that machine in a
	// terminal of its own (SignInTerminal shows it). An older daemon:
	// ErrOlderSignIn.
	SignIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error)
	// MachineShells lists, opens or closes the shells of a machine itself,
	// which are no agent's. An older daemon: ErrOlderShells.
	MachineShells(ctx context.Context, p control.MachineShellsParams) (control.MachineShells, error)
	// OwnLogin has agent sign in to harness itself, in its window, from its
	// next start: auth.<harness>.mode login in its mesh.yaml.
	OwnLogin(agent, harness string) error
	// MoveFolder says where agent's project folder is now, after it was moved
	// (path: in mesh.yaml). For this machine's agents.
	MoveFolder(agent, dir string) error
	// Down is agentyard's whole stop (agentyard down): every local agent
	// with its VM or sandbox, the daemon, agentyard's own Rex server. say
	// gets a line for each thing stopped.
	Down(ctx context.Context, say func(string)) error
	// Purge is Down, by force where it's needed, and then removes this
	// agentyard home: for an install whose uninstall can't (the Microsoft
	// Store's).
	Purge(ctx context.Context, say func(string)) error
	RestartDaemon(ctx context.Context) (string, error) // agents keep running
	// Recheck sets this machine up again (after an admin step), restarts
	// the daemon, and says what changed.
	Recheck(ctx context.Context) (string, error)
	// Look reads an agent's windows and the last lines of one (window ""
	// = its own), for the preview. It starts nothing: a stopped agent has
	// no windows.
	Look(ctx context.Context, agent, window string, lines int) (Look, error)
	// CanvasLoad reads an agent's canvas through the daemon, made safe to
	// show; CanvasSave merges the app's elements (JSON, deleted ones
	// included) and new image files (JSON by id) into it and returns it
	// merged. An agent's change to it comes as a progress event, op
	// canvas.
	CanvasLoad(ctx context.Context, agent string) (control.CanvasScene, error)
	CanvasSave(ctx context.Context, agent, elements, files string) (control.CanvasScene, error)
	// Results lists what agents published on every machine, reads a part of
	// one's file, notes that it was seen, or deletes it. A change comes as a
	// progress event, op result.
	Results(ctx context.Context, p control.ResultsParams) (control.ResultsAnswer, error)
	// Schedules lists and changes the tasks agents are given again and again.
	Schedules(ctx context.Context, p control.SchedulesParams) (control.SchedulesAnswer, error)
	// Connectors sets up the services agents use, on this machine: the
	// sign-ins, which agent may do what, and the user's own scripts.
	Connectors(ctx context.Context, p control.ConnectorsParams) (control.ConnectorsAnswer, error)
	// Harnesses sets up the coding agents that the user has: which, and at
	// which version, on all their machines.
	Harnesses(ctx context.Context, p control.HarnessesParams) (control.HarnessesAnswer, error)
	// FileList, FileRead, FileWrite and FileStat are the editor's: a
	// project's files through the daemon (on its machine, over the link),
	// by a path relative to its folder, with forward slashes. The daemon
	// keeps every path inside the folder, and the agent needn't run. A
	// write with base (the file's stat when it was read) is refused, with
	// Conflict, if the file changed on disk since. What's read with look is
	// another branch or worktree of the project's repo, in its folder's
	// place ("" the folder itself; vcs.Look): to look at, at any time.
	FileList(ctx context.Context, agent, look, path string) (control.FileList, error)
	FileRead(ctx context.Context, agent, look, path string) (control.FileContent, error)
	FileWrite(ctx context.Context, agent, path, content string, base *control.FileStat) (control.FileWritten, error)
	FileStat(ctx context.Context, agent, look, path string) (control.FileStat, error)
	// FilePart reads up to most bytes (0: as many as a message takes) of a
	// file of any kind from off on, or says that it's a folder.
	FilePart(ctx context.Context, agent, path string, off int64, most int) (control.FilePart, error)
	// FileNames is every file of a project, less what git ignores, to go
	// to one by its name.
	FileNames(ctx context.Context, agent, look string) (control.FileNames, error)
	// FileSearch finds a text in those files, on the project's machine:
	// the first lines that have it, in the files' order. session is the
	// asker's own name for its searches: each ends the one before it, and
	// one with a query too short to search for only does that. fresh has
	// the files listed anew, not as they were seconds ago.
	FileSearch(ctx context.Context, agent, look string, q control.FileQuery, session string, fresh bool) (control.FileFound, error)
	// GitStatus, GitDiff and GitDo are the git pane's: a project's repo,
	// through the daemon (git on the machine its folder is on, over the
	// link for another), never git in its sandbox. GitDo is one write
	// (control.GitStage and the rest), refused while the agent isn't idle;
	// it returns the repo after it. A status with Places is what there is to
	// look at.
	GitStatus(ctx context.Context, agent string, p control.GitStatusParams) (control.GitStatus, error)
	GitDiff(ctx context.Context, agent string, p control.GitDiffParams) (control.GitDiff, error)
	GitDo(ctx context.Context, agent string, p control.GitDoParams) (control.GitStatus, error)
	// Keys says you typed in an agent's own window; ended: the last key
	// sent or cleared its input (Enter, Ctrl-C). It's how agentyard knows
	// you're at the pane and what you left unsent, without reading the
	// screen. Best effort: a failure changes nothing.
	Keys(ctx context.Context, agent string, ended bool) error
	// TabState is what shows on an agent's tabs (the program in front,
	// progress, bells) and the ports its programs listen on, with this
	// machine's forwards to them; a progress event, step ports.changed,
	// says it changed. Forward opens (open) or closes this machine's
	// forward to one of them: the user's click, never an agent's.
	// SetForwardPorts writes defaults.forward_ports (auto or ask).
	TabState(ctx context.Context, agent string) (wire.TabState, error)
	Forward(ctx context.Context, agent string, port int, open bool) (wire.TabState, error)
	SetForwardPorts(ctx context.Context, mode string) error

	// Tasks and emergencies. An empty trace means every trace.
	Accept(ctx context.Context, task string) error
	Defer(ctx context.Context, task string) error
	// SendNow types a queued message in now, whatever its agent is doing;
	// the note says what it still waits for.
	SendNow(ctx context.Context, task string) (note string, err error)
	Approve(ctx context.Context, task string) error
	Deny(ctx context.Context, task string) error
	Pause(ctx context.Context, trace string) ([]string, error)
	Resume(ctx context.Context, trace string) ([]string, error)
	Kill(ctx context.Context, trace string) ([]string, error)
	// The task list: one task in full (its whole message and reply),
	// removing finished ones (none: every finished one; kept says why
	// some stay), and a task of the user's own for an agent.
	Task(ctx context.Context, id string) (wire.Task, error)
	Forget(ctx context.Context, ids []string) (removed, kept []string, err error)
	Send(ctx context.Context, to, message string) (wire.Task, error)

	// Config (mesh.yaml).
	PlanAdd(ctx context.Context, req AddRequest) (AddPlan, error) // detection; writes nothing
	// Toolchains are the ones a folder's files show it uses, to start
	// the add dialog's choice with (host "" = this machine).
	Toolchains(ctx context.Context, host, path string) ([]detect.Found, error)
	// Dirs are a folder's subfolders on a machine ("" = this one), to pick
	// a project folder where there's no file dialog.
	Dirs(ctx context.Context, host, path string) (Dirs, error)
	Add(ctx context.Context, plan AddPlan) error
	Settings(agent string) (Settings, error)
	SaveSettings(agent string, s Settings) error
	// Subagent is what the subagent at an address (web/review) has of its
	// own, "" where it follows its agent; SaveSubagent writes that, for a new
	// one with add.
	Subagent(agent string) (config.SubagentFields, error)
	SaveSubagent(agent string, f config.SubagentFields, add bool) error
	Peer(a, b string, oneWay bool) error
	Unpeer(a, b string, oneWay bool) error
	// AllowLinks writes in host's mesh.yaml that it allows links, each from
	// an address here to another: a task between two machines needs both
	// to. self is this machine's name there.
	AllowLinks(ctx context.Context, host, self string, links [][2]string) error
	// Remove stops an agent, closes its terminals and takes it out of the
	// mesh; purge also deletes its sandbox and saved state, never its
	// folder. Removal says what that is, before it.
	Remove(ctx context.Context, agent string, purge bool) error
	Removal(ctx context.Context, agent string) (Removal, error)
	// AddOrchestrator writes a new orchestrator into mesh.yaml and starts
	// it.
	AddOrchestrator(ctx context.Context, req OrchestratorRequest) error
	// MacPermissions is what macOS lets agents without isolation on this
	// Mac do (Screen Recording, Accessibility), and the app it judges
	// them by. nil off macOS.
	MacPermissions(ctx context.Context) (*macperm.Status, error)
	// SSHStatus is host's ("" this machine's) SSH agent and its keys, and
	// whether hosts have known host keys: for an agent's SSH setting.
	SSHStatus(ctx context.Context, host string, hosts []string) (*sshagent.Status, error)
	// Machine is what a machine offers an agent ("" = this one): its
	// sandboxes, logins, harnesses and models, for the setup forms'
	// choices.
	Machine(ctx context.Context, host string) (Machine, error)
	// Models asks harness on host ("" = this machine) which models it can
	// use, now: its own binary with the user's own login there. Its
	// default isn't in them.
	Models(ctx context.Context, host, harness string) ([]Choice, error)
	// InstallVersion gets version ("": the newest that works) of harness,
	// one of host's Machine.Available, before an agent needs it, and returns
	// once it's there: until then Available says how far it is.
	// RemoveVersion removes one that no agent uses (Status.Removable).
	InstallVersion(ctx context.Context, host, harness, version string) error
	RemoveVersion(ctx context.Context, host, harness string) error
	// CheckVersions has host ("" = this machine) look for newer versions of
	// its agents' harnesses now, and try them: Machine.Versions says how
	// that goes.
	CheckVersions(ctx context.Context, host string) error
	// UseVersion has the agents of host stay on version of harness, one of
	// its Machine.Versions' Choices, from their next start; "" follows the
	// newest that works again.
	UseVersion(ctx context.Context, host, harness, version string) error
	// InstallBrowser has the daemon get the browser pane's engine onto this
	// machine and check it, if it isn't there; say gets each step, and how a
	// download goes, in plain words. It ends with ctx.
	InstallBrowser(ctx context.Context, say func(string)) error
	// Browse has do do the agents' browser tools, each call in a goroutine of
	// its own, until ctx ends or the daemon goes away.
	Browse(ctx context.Context, do func(context.Context, wire.BrowseCall) wire.BrowseAnswer) error
	// BrowserInstalled is the engine that a browser starts with now: its
	// folder, which holds browsercheck.Framework, and version. It's from disk,
	// and quick.
	BrowserInstalled() (dir, version string, ok bool)
	// AdBlockerInstalled is the folder of the browser's ad blocker. It's got
	// and removed as a version is (InstallVersion of setup.AdBlocker).
	AdBlockerInstalled() (dir string, ok bool)
	// Backup is agentyard's settings, to save in a file, with the app's own
	// choices beside them. ImportPlan says what importing one changes here,
	// and Import does it: takeID when this computer takes the place of the
	// one it's from (package backup). app is kept with what it replaces.
	Backup(app json.RawMessage) (*backup.Backup, error)
	ImportPlan(ctx context.Context, b *backup.Backup) (backup.Plan, error)
	Import(ctx context.Context, b *backup.Backup, takeID bool, app json.RawMessage) (backup.Done, error)
	// ForwardLogin turns forwarding this machine's logins to a host
	// on or off (hosts.<host>.forward_login).
	ForwardLogin(host string, on bool) error
	// DefaultIsolation chooses what agents on a machine ("" this one) run in
	// whose own settings don't say, from their next start: "" is its best.
	DefaultIsolation(ctx context.Context, host, isolation string) error
	// UseLogins has agents on a host use this machine's logins from now on,
	// where it had lent another computer's (Login.LentBy).
	UseLogins(ctx context.Context, host string) error

	// Other machines (hosts: in mesh.yaml).
	Hosts() ([]Host, error)
	// SSHTargets are the servers named in ~/.ssh/config, to choose from.
	SSHTargets() []SSHTarget
	// AddHost is agentyard host add: over ssh, as the user there, it puts
	// this agentyard there, runs setup and adds the host to both machines'
	// mesh.yaml. Again for a host that's there updates it, keeping its
	// login forwarding. step gets each step as it happens.
	AddHost(ctx context.Context, req HostRequest, step func(progress.Event)) (Machine, error)
	// RemoveHost deletes a machine's space (Host.Space) with everything in
	// it, and takes the machine out of mesh.yaml with what names its agents
	// here; it returns those places. A machine without a space keeps
	// everything. here: only this computer's side, as the machine can't be
	// reached. It can be run again after it failed. HostRemoval says what
	// that is, before it.
	RemoveHost(ctx context.Context, name string, here bool, step func(progress.Event)) ([]string, error)
	HostRemoval(ctx context.Context, name string) (HostRemoval, error)
}

// HostRemoval is what removing a machine deletes on it.
type HostRemoval struct {
	Space string // the folder there; "": nothing is deleted there
	// Unreachable is why the machine couldn't be asked; Command, typed
	// there, deletes the folder.
	Unreachable, Command string
	Gone                 bool     // the folder isn't there any more
	Shared               []string // other computers that use it too: it stays
	Agents               []RemovedAgent
	Sandboxes            []RemovedSandbox
	Logins               []string // harnesses whose login it has a copy of
	Bytes                int64    // of the folder
	Inside               []string // project folders inside it: they keep it from going
}

// RemovedAgent is an agent that goes with a machine.
type RemovedAgent struct {
	Name, Path string
	Running    bool
}

// RemovedSandbox is a VM, container or sandbox that does.
type RemovedSandbox struct {
	Agent, Name, Kind string
	Bytes             int64
}

// Host is another machine in mesh.yaml.
type Host struct {
	Name string
	// Target is what ssh connects to (user@host, or a ~/.ssh/config
	// alias); "" = it only links in, and this machine never dials it.
	Target       string
	SSHArgs      []string
	ForwardLogin bool
	Agents       []string // the entries here that run there (name@host)
	// Space is this computer's own folder there (~/.agentyard-…); "": its
	// agentyard is the account's own, ~/.agentyard.
	Space string
}

// SSHTarget is a server's name in ~/.ssh/config; nothing else in there is
// passed on.
type SSHTarget struct {
	Alias string
	Host  string // the mesh.yaml host it's already added as, if any
}

// Dirs is one folder's subfolders.
type Dirs struct {
	Path   string // ~-abbreviated
	Parent string // "" at the root
	Git    bool   // it's a git repository
	Dirs   []Dir
}

// Dir is a subfolder.
type Dir struct {
	Name string
	Git  bool
}

// HostRequest is the add-a-machine form.
type HostRequest struct {
	Name    string
	Target  string
	SSHArgs []string
	// Space is where agentyard goes there: "" a folder of this computer's
	// own (for a machine that's there, where it is now), OwnAgentyard, or
	// the ID of another computer's (OtherSpace).
	Space string
}

// OwnAgentyard is HostRequest.Space for the agentyard that's on the machine
// already: one person's two computers with the same agents.
const OwnAgentyard = "own"

// OtherSpace is another computer's folder on a machine.
type OtherSpace struct {
	ID     string
	Names  []string // of the computers that use it
	Used   time.Time
	Linked bool // one is linked to it now
}

// Machine is what one machine offers an agent.
type Machine struct {
	Host     string // "" = this machine
	Platform string // e.g. "macOS on arm64"
	OS       string // its GOOS: darwin, linux or windows
	// Sandboxes are the isolation levels, best first; Default is the ID an
	// agent with no isolation set gets: the one the user Chose for the
	// machine ("" none), else its Best. CanChoose: its agentyard takes that
	// choice.
	Sandboxes []Sandbox
	Default   string
	Chose     string
	Best      string
	CanChoose bool
	// Logins: per harness, whether this machine has a login agents can
	// reuse, and whether the one of the computer you work on can stand in.
	Logins []Login
	// Forwards, for another machine: this computer (ForwardFrom) forwards
	// its logins there, for the harnesses it has none of its own of.
	Forwards    bool
	ForwardFrom string
	Harnesses   []Choice
	// DefaultHarness is the harness an agent with none set gets; Runs
	// are the isolations each harness runs in, and SandboxLogin those
	// whose login made in a sandbox is kept.
	DefaultHarness string
	Runs           map[string][]string
	SandboxLogin   map[string]bool
	// SharedLogin says of a harness why, with no sandbox, a login made in
	// an agent's window isn't that agent's alone.
	SharedLogin map[string]string
	// Asks is when each harness that runs with no sandbox asks the user
	// there, if the agent's permissions aren't set ("X works in its auto mode…").
	Asks map[string]string
	// ProjectSettings is the default harness's project settings file.
	ProjectSettings string
	// Space is this computer's own folder on the machine, "" with none (see
	// Host.Space). Others are other computers' there, and Owner says that
	// the account's owner uses agentyard too.
	Space  string
	Others []OtherSpace
	Owner  bool
	// Versions are the harnesses' that its agents have (nil from an older
	// agentyard).
	Versions []versions.Status
	// Available are the others that it can have, installed or not (nil from
	// an older agentyard).
	Available []versions.Status
}

// Sandbox is one isolation level (spec isolation: vm, gvisor or none).
type Sandbox struct {
	ID        string // vm | gvisor | devcontainer | none
	Label     string // "smolvm microVM"
	Detail    string // what it means, one sentence
	Available bool
	Why       string   // why it isn't available
	Upgrade   *Upgrade // the admin step that would make it available
	Isolated  bool     // false: the agent runs as the user
	Warning   string   // available, with a difference to know before choosing it
}

// Upgrade is an admin step agentyard shows and never runs.
type Upgrade struct {
	Command, Then string
	Gives         string // what it changes
	Relogin       bool   // it adds a group: only processes after the next login get it
	Restart       bool   // it applies after the machine restarts
}

// Login is one harness's login on a machine.
type Login struct {
	Harness string
	Here    bool // this machine has a login agents reuse
	Known   bool // Here was checked: false while the daemon that checks it isn't running
	// Forwarding: agents there use this computer's (a host only).
	Forwarding bool
	Detail     string // "Keychain login, expires 02:35", or that there's none and how to get one
	More       string // with none: where it was looked for (paths, errors)
	// CanForward: ForwardFrom has one that can stand in, for a machine with
	// none of its own.
	CanForward  bool
	ForwardFrom string
	// LentBy: agents there use the login of this other computer, which
	// forwards its own there too (then it's ForwardFrom, and Forwarding).
	LentBy   string
	Optional []string // harness.HostLogin.Optional: the models that may need none
	// Theirs, in a space: the account there is signed in. That's its
	// owner's login, which an agent uses only if its settings say so; Here
	// is false.
	Theirs bool
}

// Choice is one option of a dropdown.
type Choice struct {
	ID, Label, Detail string
	Available         bool
	Why               string // why it isn't available
}

// Snapshot is the mesh as configured, plus the daemon's live view of it.
type Snapshot struct {
	At       time.Time
	MeshFile string // ~-abbreviated
	Home     string // the agentyard home, ~-abbreviated
	// Err is why the mesh or the daemon couldn't be read; the rest is
	// what could be.
	Err      error
	Warnings []string

	Daemon *control.DaemonInfo // nil: no daemon runs
	// DaemonOlder: the daemon is another build than this UI (started
	// before an upgrade), so it may not know what the UI writes.
	DaemonOlder bool
	Cards       []registry.Card // every agent, in mesh order, workers last
	// Live is what the daemon says of each agent, also while mesh.yaml can't
	// be read.
	Live map[string]registry.Live
	// Peers is who each agent may message, by address.
	Peers  map[string][]string
	Tasks  []wire.Task
	Paused *control.PauseInfo
	Links  []control.LinkInfo
	Git    []gitguard.Warning
	// Versions are the harnesses' that this machine's agents have.
	Versions []versions.Status
}

// LogLine is one audit entry, worded as `agentyard log` words it.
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
	// Host is the machine the project is on ("" = this one): it's added
	// to that machine's mesh.yaml, and listed here as name@host.
	Host                       string
	Path, Name, Harness, Model string
	Peers                      []string
	Detect                     bool
	Isolation, Auth            string // as in Settings
	Python                     string // a Python project's environment: "" (detection picks), uv, pyenv or conda
	// Toolchains, when not nil, are exactly the ones it gets (go, node,
	// python, rust, ruby, java, cmake), each at the version the folder's
	// files name, else agentyard's pinned one. nil: what the folder has.
	Toolchains []string
}

// OrchestratorRequest is a new agent without a project folder: an
// orchestrator, which coordinates (and manages) the agents named, or a
// scratch agent, which manages none.
type OrchestratorRequest struct {
	Scratch                   bool
	Name, Description         string
	Coordinates               []string // project addresses
	Harness, Model, Isolation string   // "" = the mesh's defaults
	Auth, APIKey              string   // as in Settings
}

// AddPlan is a worked-out add: what will be written.
type AddPlan struct {
	Request AddRequest
	Dir     string   // absolute
	Name    string   // the name it gets
	Already string   // on another machine: the folder is this project's already, and adding only lists it here
	Found   []string // what detection found, such as "Go 1.27"
	Skipped string   // why detection didn't run
	Init    []string // the entry's init commands
	Egress  []string // the entry's egress hosts
	YAML    string   // the mesh.yaml entry, as it will be written
	Note    string   // anything else worth saying
	// Repo is what the folder's own repo spec asks for, which applies once
	// RepoAnswer says yes. nil: an agentyard on another machine too old to
	// say.
	Repo *spec.RepoReview
	// RepoErr is why the folder's repo spec can't be used: the agent won't
	// start until it's put right.
	RepoErr string
	Opaque  any // the backend's own plan
}

// Settings are a project's own keys in mesh.yaml: an empty value means the
// key isn't set, so the repo spec or the mesh defaults apply.
type Settings struct {
	Harness, Model, Description string
	Lifecycle                   string // resident | on-demand | ephemeral
	Inbound                     string // auto | ask | deny…
	IdleTimeout                 string // e.g. 30m
	Check                       string // the command that says if the project works, e.g. npm test
	// ShellStart are commands its shells and its harness start with, a line
	// each. nil: the agentyard on its machine is from before them.
	ShellStart *string `json:",omitempty"`
	// SubagentIdle is how long its subagents are idle before they're stopped
	// (off, 15m), and SubagentsUp how many run at once. nil, as for ShellStart.
	SubagentIdle, SubagentsUp *string `json:",omitempty"`

	Approval     string // "", "true", "false"
	CPUs, Memory string // as written
	Egress, Init []string
	Remote       bool   // on another host, which can't be reached to set it
	Host         string // the machine it's on and configured on ("" = this one)

	// Coordinates are an orchestrator's projects, maybe none. nil: it
	// isn't one.
	Coordinates []string `json:",omitzero"`
	// Scratch says it's a scratch agent, with no folder either. Saving it the
	// other way, with Coordinates to match, makes one the other.
	Scratch bool `json:",omitempty"`

	// Access, tools and MCP.
	Reads  []string // projects mounted read-only at /peers/<name>
	Mounts []Mount  // folders of its machine, shared into its sandbox
	// SSHKeys are the fingerprints of the user's SSH keys it may use, for
	// logins to SSHHosts, through agentyard (none: SSH is off).
	SSHKeys, SSHHosts []string
	Ports             []string // "host:guest" or "port"
	Instructions      string
	Permissions       string   // "" (unset: skip in a sandbox, auto with none) | skip | auto | default | allow
	Allow             []string // tool rules, for allow
	MCP               []MCPServer

	// Isolation: "" (the best this machine has) | vm | gvisor | devcontainer | none.
	Isolation string
	// Auth is how the harness logs in: "" (reuse this machine's login) |
	// reuse | forward (the login of the machine you work on; never a
	// refresh token) | login (its own, made once in its window)
	// | api_key (APIKey: a secret reference such as keychain:name).
	Auth, APIKey string
	// KeyHere, for an agent on another machine: APIKey is kept on this
	// computer, which reads it and forwards the key; else on that machine.
	KeyHere bool `json:",omitempty"`

	// Layers are the entry's tool layers (name@version), as detection
	// wrote them; read-only here. Python is the Python environment they
	// give ("" for none): a different one on save re-runs detection with
	// it, which swaps the layers.
	Layers []string
	Python string
	// Toolchains are the ones its layers and setup give (detect's keys).
	// Saving another list re-plans them: layers, setup lines and hosts.
	Toolchains []string
	// Warnings are what `agentyard spec` warns of for it (read-only): its
	// spec's and its start plan's, such as a login it can't use.
	Warnings []string

	// Was, for a save, is what the form held as it opened. A key the user
	// left alone isn't written then: an edit of mesh.yaml made meanwhile,
	// by hand or by another agentyard, stays.
	Was *Settings `json:",omitempty"`
}

// Mount is a folder of the agent's machine shared into its sandbox: Path
// there (~ allowed), At inside, read-only unless Writable.
type Mount struct {
	Path     string `json:"path"`
	At       string `json:"at"`
	Writable bool   `json:"writable,omitempty"`
}

// MCPServer is an agent-level MCP server: Command or URL.
type MCPServer struct {
	Name    string
	Command []string
	URL     string
	Env     map[string]string
}

// ErrOlderSignIn is a daemon from before sign-ins.
var ErrOlderSignIn = errors.New("the running daemon is older than this agentyard and can't sign in: restart it (agentyard daemon restart; agents keep running)")

// ErrOlderShells is a daemon from before machines had shells of their own.
var ErrOlderShells = errors.New("the running daemon is older than this agentyard and opens no terminal: restart it (agentyard daemon restart; agents keep running)")

// Removal is what removing an agent takes with it.
type Removal struct {
	// Terminals are closed, with what runs in them.
	Terminals wire.Terminals `json:"terminals"`
	// Purge is what's deleted too if asked for (nil: agentyard keeps
	// nothing of it).
	Purge *Purge `json:"purge,omitempty"`
}

// Purge is what agentyard keeps of an agent besides its entry.
type Purge struct {
	Bytes    int64  `json:"bytes"`              // on disk, all of it
	Sandbox  string `json:"sandbox,omitempty"`  // "VM", "gVisor sandbox", "dev container"; "": it has none
	State    bool   `json:"state,omitempty"`    // its logins and conversation history
	Template bool   `json:"template,omitempty"` // the template it's made from, which no other agent uses
}
