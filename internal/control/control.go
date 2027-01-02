// Package control is the daemon's host control socket
// (<dir>/agentyardd.sock): the CLI's way to read live state (`list`,
// `list --watch`, `status`) and to hand over held messages (`accept`,
// `approve`, `deny`). It speaks the same newline-delimited JSON-RPC as the
// agent sockets (internal/wire).
package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/versions"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/gitguard"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Methods.
const (
	MethodLive    = "live"     // → map[address]registry.Live
	MethodWatch   = "watch"    // → a "changed" notification per change, until the connection closes
	MethodChanged = "changed"  // notification, daemon → CLI: Change
	MethodStatus  = "status"   // → Status
	MethodAccept  = "accept"   // TaskParams → {}
	MethodApprove = "approve"  // TaskParams → {}
	MethodDeny    = "deny"     // TaskParams → {}
	MethodEvents  = "events"   // AgentsParams → {} once subscribed; then an "event" notification per progress event, until the connection closes
	MethodDefer   = "defer"    // TaskParams → {} (a Deferrer daemon only)
	MethodSendNow = "send_now" // TaskParams → SentNow (a Deferrer daemon only)
	// MethodCheck is one host asking another for a project's check, over the
	// link only: broker.FarCheck → broker.FarChecked.
	MethodCheck  = "check"
	MethodPause  = "pause"  // TraceParams → TasksResult (an Emergency daemon only)
	MethodResume = "resume" // TraceParams → TasksResult
	MethodKill   = "kill"   // TraceParams → TasksResult
	MethodEvent  = "event"  // notification, daemon → CLI: progress.Event
	MethodTask   = "task"   // TaskParams → wire.Task in full (a Messenger daemon only)
	MethodForget = "forget" // ForgetParams → ForgetResult
	MethodSend   = "send"   // SendParams → wire.Task
	MethodManage = "manage" // ManageParams → the host's answer (a HostManager daemon only)

	// Lifecycle (a Lifecycle daemon only).
	MethodUp         = "up"          // AgentsParams → AgentsResult (empty: every resident agent)
	MethodDown       = "down"        // → AgentsResult; then the daemon exits
	MethodStop       = "stop"        // AgentParams → {}
	MethodRestart    = "restart"     // AgentParams → {}
	MethodOpen       = "open"        // AgentParams → OpenResult
	MethodShutdown   = "shutdown"    // → {}; the daemon exits, agents keep running
	MethodReset      = "reset"       // AgentParams → ResetResult (a Resetter daemon only)
	MethodShell      = "shell"       // ShellParams → ShellResult (a Sheller daemon only)
	MethodMachine    = "machine"     // MachineParams → MachineInfo (a Describer daemon only)
	MethodUseVersion = "use_version" // VersionsParams → {}: have agents stay on a version of a harness, or follow the newest again (a VersionChecker daemon only)
	MethodVersions   = "versions"    // VersionsParams → {}: look for newer versions of harnesses now (a VersionChecker daemon only)
	// MethodInstallBrowser → {}: get the browser pane's engine onto this
	// machine, with an "event" notification per step before the answer. It
	// ends if the caller goes away (a BrowserInstaller daemon only).
	MethodInstallBrowser = "install_browser"
	MethodModels         = "models"      // ModelsParams → ModelsResult (a ModelLister daemon only)
	MethodRepoSpec       = "repo_spec"   // AgentParams → spec.RepoReview (a RepoAsker daemon only)
	MethodSignIn         = "signin"      // SignInParams → SignInResult (a SignInner daemon only)
	MethodRepoAnswer     = "repo_answer" // RepoAnswerParams → spec.RepoReview (a RepoAsker daemon only)
	MethodTerminals      = "terminals"   // TerminalsParams → wire.Terminals (a Closer daemon only)
	MethodTabs           = "tabs"        // TabsParams → wire.TabsResult (read) or wire.Tab (open, close) (a Tabber daemon only)
)

// VersionsParams → {}: install one of MachineInfo.Available, answered once
// it's there and checked, or remove one that no agent uses (a
// VersionInstaller daemon only).
const MethodInstallVersion, MethodRemoveVersion = "install_version", "remove_version"

// SocketPath is the daemon's control socket.
func SocketPath(dir string) string { return filepath.Join(dir, "agentyardd.sock") }

// Change is one agent's new live state.
type Change struct {
	Agent string        `json:"agent"`
	Live  registry.Live `json:"live"`
}

// Status is `agentyard status`: every agent's live state and every task,
// and (from a Lifecycle daemon) the daemon itself.
type Status struct {
	Daemon *DaemonInfo              `json:"daemon,omitempty"`
	Live   map[string]registry.Live `json:"live"`
	Tasks  []wire.Task              `json:"tasks"`
	// Paused is what agentyard pause holds (nil: nothing, or an older
	// daemon).
	Paused *PauseInfo `json:"paused,omitempty"`
	// Kinds is each agent's kind: project or orchestrator.
	Kinds map[string]string `json:"kinds,omitempty"`
	// Lifecycles is each agent's lifecycle: resident, on-demand or ephemeral.
	Lifecycles map[string]string `json:"lifecycles,omitempty"`
	// Links are the daemon's links to other hosts (§7), by host name
	// (nil: no hosts:, or an older daemon).
	Links []LinkInfo `json:"links,omitempty"`
	// GitGuard is each project whose .git differs from the accepted
	// snapshot (step git.guard): changes named, values cut (nil: none, or
	// an older daemon).
	GitGuard []gitguard.Warning `json:"git_guard,omitempty"`
	// Versions are the harnesses' that this machine's agents have.
	Versions []versions.Status `json:"versions,omitempty"`
}

// LinkInfo is one link to another host.
type LinkInfo struct {
	Host      string    `json:"host"`
	URL       string    `json:"url,omitempty"` // "" = it only takes the host's links
	Dials     bool      `json:"dials"`
	Up        bool      `json:"up"`
	Since     time.Time `json:"since"`               // up since, or down since
	Direction string    `json:"direction,omitempty"` // dialed | accepted
	RTTMs     float64   `json:"rtt_ms,omitempty"`
	Outbox    int       `json:"outbox"`                 // durable messages waiting for the host's ack
	Oldest    time.Time `json:"oldest_queued,omitzero"` // the oldest of them
	LastError string    `json:"last_error,omitempty"`   // why it's down
	HostID    string    `json:"host_id,omitempty"`      // the host's agentyard home id
	Sessions  int       `json:"sessions"`               // sessions since the daemon started
	Resends   int64     `json:"resends"`                // durable messages sent again after a drop
	Self      string    `json:"self,omitempty"`         // this host's name, as it introduces itself
	// The host's agentyard, from its last hello ("": older than that).
	Build    string `json:"build,omitempty"`    // update.BuildID
	Version  string `json:"version,omitempty"`  // version stamp
	Platform string `json:"platform,omitempty"` // GOOS/GOARCH
	// Outdated: it isn't the build this computer's app would install
	// there (agentyard host add --update); set by the UI, not the daemon.
	Outdated bool `json:"outdated,omitempty"`
}

// Linker is a daemon with links to other hosts.
type Linker interface {
	Links() []LinkInfo
}

// PauseInfo is agentyard pause's hold: all delivery, and/or some traces.
type PauseInfo struct {
	All    bool     `json:"all"`
	Traces []string `json:"traces"`
}

// TraceParams names a trace; "" means every trace.
type TraceParams struct {
	Trace string `json:"trace,omitempty"`
}

// TasksResult lists the tasks a command acted on.
type TasksResult struct {
	Tasks []string `json:"tasks"`
}

// Emergency is a daemon with agentyard pause, resume and kill.
type Emergency interface {
	Pause(trace string) ([]string, error)
	Resume(trace string) ([]string, error)
	Kill(trace string) ([]string, error)
	PauseState() (all bool, traces []string)
}

// Deferrer is a daemon with agentyard defer, and Send now.
type Deferrer interface {
	Defer(task string) error
	SendNow(ctx context.Context, task string) (note string, err error)
}

// SentNow is what a queued message you had sent now still waits for, or what
// its agent does with it ("": it's in).
type SentNow struct {
	Note string `json:"note,omitempty"`
}

// Messenger is a daemon whose task list the user reads and writes: one
// task in full, removing finished ones, and sending one of their own.
type Messenger interface {
	TaskDetail(id string) (wire.Task, error)
	Forget(ids []string) (removed, kept []string)
	SendFromUser(to, message string) (wire.Task, error)
}

// ManageUseLogins is the HostManager method that has a host's agents use
// this machine's logins from now on, not another computer's.
const ManageUseLogins = "use_logins"

// HostManager is a daemon that manages agents on the hosts it dials for
// its user: Manage asks host's daemon (ManageRequest there) to add a
// project, list folders, remove an agent and the like.
type HostManager interface {
	Manage(ctx context.Context, host, method string, params json.RawMessage) (json.RawMessage, error)
}

// ManageParams is one such request: Host "" on the receiving side.
type ManageParams struct {
	Host   string          `json:"host,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// ForgetParams are the tasks to remove (none: every finished task).
type ForgetParams struct {
	TaskIDs []string `json:"task_ids,omitempty"`
}

// ForgetResult is what was removed, and why the rest stayed.
type ForgetResult struct {
	Removed []string `json:"removed"`
	Kept    []string `json:"kept,omitempty"`
}

// SendParams is a task from the user.
type SendParams struct {
	To      string `json:"to"`
	Message string `json:"message"`
}

// Kinder says each agent's kind, for status.
type Kinder interface {
	Kinds() map[string]string
}

// Lifecycler gives each agent's lifecycle, for status.
type Lifecycler interface {
	Lifecycles() map[string]string
}

// DaemonInfo describes the running daemon.
type DaemonInfo struct {
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Rex     string    `json:"rex"` // the Rex server agents run on (its address; "" from an older daemon: your default one)
	// RexServer is that server as the daemon last saw it, with the agents
	// still on another one (nil: an older daemon).
	RexServer *rexhome.Info `json:"rex_server,omitempty"`
	Login     time.Time     `json:"login_expires"` // the default harness's projected host login's expiry (zero if unknown)
	// LoginVia is the machine that login is forwarded from ("": this one's).
	LoginVia string `json:"login_via,omitempty"`
	// Logins are the other harnesses' projected host logins' expiries.
	Logins map[string]time.Time `json:"logins,omitempty"`
	// Reused says, per harness with several host logins, which of them
	// agents reuse now (provider and kind, never a secret), one line each.
	Reused    map[string][]string `json:"reused,omitempty"`
	Notice    string              `json:"notice,omitempty"`     // e.g. that a login needs its harness run on the host once (§11 decision 6)
	LastError string              `json:"last_error,omitempty"` // the last credentials check error
	// StoreError is why the log and the tasks' state can't be written now
	// (the disk is full): what's new is only in the daemon's memory.
	StoreError string `json:"store_error,omitempty"`
	// MeshError is why the last edit of mesh.yaml (or a repo's
	// .agentyard.yaml) didn't load: the daemon runs on the last good one.
	MeshError string `json:"mesh_error,omitempty"`
	// RepoError says that MeshError is about agents' settings alone:
	// mesh.yaml itself loaded.
	RepoError bool `json:"repo_error,omitempty"`
	// MeshLoaded is when the daemon last loaded mesh.yaml.
	MeshLoaded time.Time `json:"mesh_loaded,omitzero"`
	// A2A is the A2A HTTP endpoint (nil: off, or an older daemon).
	A2A *A2AInfo `json:"a2a,omitempty"`
	// Build is the daemon's build ID (update.BuildID; "" from a daemon older
	// than build IDs).
	Build string `json:"build,omitempty"`
}

// Older reports whether the daemon is a different build than mine (a
// client's update.BuildID): one that predates build IDs counts. A daemon from
// another build may not know what this one writes, e.g. a new mesh.yaml
// key, so the client says to restart it (agentyard daemon restart).
func (d *DaemonInfo) Older(mine string) bool {
	return d != nil && mine != "" && d.Build != mine
}

// A2AInfo is the A2A HTTP endpoint as the daemon runs it.
type A2AInfo struct {
	Listen  string   `json:"listen"`          // as configured
	URL     string   `json:"url"`             // where it's served ("" while not serving)
	Serving bool     `json:"serving"`         // the listener is open
	Error   string   `json:"error,omitempty"` // why it isn't serving
	Clients []string `json:"clients"`         // principals (http:<name>)
}

// AgentParams names one agent.
type AgentParams struct {
	Agent string `json:"agent"`
	// By is "agent" for a start or restart that isn't to approve anything
	// of the agent's repo spec. None does by now, but an agentyard from
	// before repo_spec takes one without it as a yes. Between daemons only.
	By string `json:"by,omitempty"`
	// Running, for open: only if the agent runs. An older daemon takes no
	// notice, and starts one that's stopped.
	Running bool `json:"running,omitempty"`
}

// AgentsParams names agents; none means the default set. By: see
// AgentParams.
type AgentsParams struct {
	Agents []string `json:"agents"`
	By     string   `json:"by,omitempty"`
}

// ByAgent is AgentParams.By for a start or restart an agent asked for.
const ByAgent = "agent"

// EventsParams subscribes to progress events (MethodEvents): the agents'
// (none: every agent's), first replaying the remembered ones from the last
// SinceMS milliseconds and/or the Last of them (both 0: no replay). A
// daemon without replay ignores the two.
type EventsParams struct {
	Agents  []string `json:"agents"`
	SinceMS int64    `json:"since_ms,omitempty"`
	Last    int      `json:"last,omitempty"`
}

// ResetResult is what `agentyard reset` did to the agent's tasks before its
// state was wiped.
type ResetResult struct {
	Failed    []string `json:"failed"`    // open tasks sent to it: failed back to their senders
	Cancelled []string `json:"cancelled"` // open tasks it sent: cancelled
	Dropped   []string `json:"dropped"`   // replies held for it: dropped
}

// AgentsResult is what a bulk command did, per agent.
type AgentsResult struct {
	Agents map[string]string `json:"agents"` // address → "started", "already running", "stopped", …
}

// OpenResult is the project's Rex session after `agentyard open`.
type OpenResult struct {
	Session   string   `json:"session"`    // label
	SessionID string   `json:"session_id"` // Rex ID
	Windows   []string `json:"windows"`    // window labels, agent first
	// AgentWindow is the agent's own window (Rex ID): another may have its
	// label. "" from an older daemon.
	AgentWindow string `json:"agent_window,omitempty"`
	Started     bool   `json:"started"` // this open started the agent (it was stopped)
	// NotRunning: it was to be opened only if it ran, and it doesn't.
	NotRunning bool `json:"not_running,omitempty"`
	// RexServer is the server the session is on (rex -S address): the
	// daemon's, under rex: vm the VM's (unix://…/rex/<project>.sock), or
	// the one an older agentyard started it on. "" from an older daemon:
	// the daemon's.
	RexServer string `json:"rex_server,omitempty"`
	// RemoteHost is the agent's host when it's on another one (§7): its
	// daemon opened the session there, on that host's Rex server.
	// RemoteURL is the host's ssh:// URL from hosts:.
	RemoteHost string `json:"remote_host,omitempty"`
	RemoteURL  string `json:"remote_url,omitempty"`
}

// ShellParams asks for a shell (or a command) in a project's session: in
// its VM, or with Host on the Mac in the project folder.
type ShellParams struct {
	Agent   string   `json:"agent"`
	Host    bool     `json:"host,omitempty"`
	Command []string `json:"command,omitempty"`  // empty: a login shell
	NoFocus bool     `json:"no_focus,omitempty"` // keep the session's active window
}

// ShellResult is the window `agentyard shell` opened.
type ShellResult struct {
	OpenResult
	Window   string `json:"window"`    // its label
	WindowID string `json:"window_id"` // Rex ID
	Block    string `json:"block"`     // Rex ID
	Host     bool   `json:"host"`      // on the Mac
}

// Lifecycle is what a full daemon adds: starting and stopping agents.
type Lifecycle interface {
	Info() DaemonInfo
	Up(ctx context.Context, agents []string) (map[string]string, error)
	Down(ctx context.Context) (map[string]string, error)
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	Open(ctx context.Context, agent string) (OpenResult, error)
	Shutdown()
}

// RunningOpener is what a daemon that opens an agent without ever starting
// it adds.
type RunningOpener interface {
	OpenRunning(ctx context.Context, agent string) (OpenResult, error)
}

// Progress is what a daemon that streams progress events adds.
type Progress interface {
	// SubscribeEvents returns the agents' events (none named: every
	// agent's) until cancel, which closes the channel.
	SubscribeEvents(agents []string) (<-chan progress.Event, func())
}

// Replayer is a Progress daemon that remembers recent events, so a
// subscription can start with them (`agentyard events --since 10m`).
type Replayer interface {
	SubscribeEventsReplay(agents []string, r progress.Replay) (<-chan progress.Event, func())
}

// Sheller is a daemon that opens shells in a project's session (agentyard
// shell).
type Sheller interface {
	Shell(ctx context.Context, p ShellParams) (ShellResult, error)
}

// TabsParams is one of the tab tools (agentyard_read_tab, _open_tab,
// _close_tab) on an agent's tabs: Action is read, open or close.
type TabsParams struct {
	Action string `json:"action"`
	wire.TabParams
}

// Tab actions.
const (
	TabRead  = "read"
	TabOpen  = "open"
	TabClose = "close"
)

// Tabber is a daemon that reads, opens and closes agents' tabs: its own
// agents', and a linked host's (asked over the link).
type Tabber interface {
	Tabs(ctx context.Context, p TabsParams) (any, error)
}

// TerminalsParams asks for the terminals an agent has open besides its
// harness's; Close also stops the agent and closes them, as its removal
// does.
type TerminalsParams struct {
	Agent string `json:"agent"`
	Close bool   `json:"close,omitempty"`
}

// Closer is a daemon that tells and closes its own agents' terminals.
type Closer interface {
	Terminals(ctx context.Context, p TerminalsParams) (wire.Terminals, error)
}

// Describer is a daemon that says what a machine offers agents: this one,
// or a linked host it dials (asked over the link).
type Describer interface {
	Machine(ctx context.Context, p MachineParams) (MachineInfo, error)
}

// MachineParams names the machine: empty for this one.
type MachineParams struct {
	Host string `json:"host,omitempty"`
	// MacPerms: also ask macOS what agents without isolation may do (this
	// machine only; a daemon without it leaves MachineInfo.MacPerms nil).
	MacPerms bool `json:"mac_perms,omitempty"`
	// SSH: also list the keys in this account's SSH agent, and say
	// whether SSHHosts have known host keys (MachineInfo.SSH; nil from a
	// daemon without it).
	SSH      bool     `json:"ssh,omitempty"`
	SSHHosts []string `json:"ssh_hosts,omitempty"`
}

// MachineInfo is what the setup forms show about a machine.
type MachineInfo struct {
	OS   string `json:"os"`   // GOOS
	Arch string `json:"arch"` // GOARCH
	// Manifest is its runtime/manifest.json (setup.Manifest), raw.
	Manifest json.RawMessage `json:"manifest,omitempty"`
	// DefaultLogin: it has a login of its own of the default harness, which
	// agents reuse. Logins says it for each; this is for an app from before
	// that, and keeps the name it has there.
	DefaultLogin bool   `json:"claude_login"`
	LoginDetail  string `json:"login_detail,omitempty"`
	// ForwardLogin: this machine forwards its logins to that host
	// (hosts.<host>.forward_login here); for a host only. Forwardable are
	// this machine's logins, and AnyLogin is whether that host's agentyard
	// takes any of them (one from before knows the default harness's sign-in only).
	ForwardLogin bool           `json:"forward_login,omitempty"`
	Forwardable  []HarnessLogin `json:"forwardable,omitempty"`
	AnyLogin     bool           `json:"any_login,omitempty"`
	// LoginsOf is, by harness, whose login agents on a host use that has
	// none of its own: another computer's that forwards its own there, or
	// "" for this one's. One nobody has used yet isn't in it.
	LoginsOf map[string]string `json:"logins_of,omitempty"`
	// Logins say, for every harness whose host login agents reuse,
	// whether the machine has one (nil from a daemon without them).
	Logins []HarnessLogin `json:"logins,omitempty"`
	// Harnesses are the coding agents that the machine has (nil from a daemon
	// that went by the list of the computer that asks).
	Harnesses []harness.Offer `json:"harnesses,omitempty"`
	// MacPerms is macOS's Screen Recording and Accessibility for agents
	// without isolation, asked for with MachineParams.MacPerms.
	MacPerms *macperm.Status `json:"mac_perms,omitempty"`
	// SSH is the machine's SSH agent and keys, asked for with
	// MachineParams.SSH.
	SSH *sshagent.Status `json:"ssh,omitempty"`
	// Isolation is what the user chose for its agents whose settings don't
	// say (defaults.isolation), "" for its best; nil from a daemon that
	// can't be told over a link.
	Isolation *string `json:"isolation,omitempty"`
	// Space is set for a machine whose agentyard is a space (config.Space).
	Space *SpaceInfo `json:"space,omitempty"`
	// Versions are the harnesses' that its agents have (nil from a daemon
	// that doesn't keep them).
	Versions []versions.Status `json:"versions,omitempty"`
	// Available are the others that it can have, installed or not (nil from
	// a daemon that installs none ahead of an agent).
	Available []versions.Status `json:"available,omitempty"`
}

// SpaceInfo is a space, and what else is on its account.
type SpaceInfo struct {
	ID     string             `json:"id"`
	Others []config.SpaceSeen `json:"others,omitempty"`
	Owner  bool               `json:"owner,omitempty"` // the account's owner has an agentyard there
}

// HarnessLogin is whether a machine has a harness's own login that its
// agents reuse, and what it is (never a secret).
type HarnessLogin struct {
	Harness string `json:"harness"`
	Here    bool   `json:"here"`
	Detail  string `json:"detail,omitempty"`
	// More, with no login, is where it was looked for: paths and errors.
	More string `json:"more,omitempty"`
	// Optional is harness.HostLogin.Optional: the models that may need none.
	Optional []string `json:"optional,omitempty"`
}

// RepoAsker is a daemon that starts nothing a project's repo spec
// (.agentyard.yaml) asks for beyond what you approved, says what that is,
// and takes your answer to it. No other call approves any of it.
type RepoAsker interface {
	RepoSpec(ctx context.Context, agent string) (spec.RepoReview, error)
	RepoAnswer(ctx context.Context, p RepoAnswerParams) (spec.RepoReview, error)
}

// SignInner is a daemon that says what's wrong with the login an agent
// would start with, and runs its harness's own sign-in for the user.
type SignInner interface {
	SignIn(ctx context.Context, p SignInParams) (SignInResult, error)
}

// SignInParams.Action.
const (
	SignInLook    = "look"    // what's wrong, and the sign-in that runs now
	SignInInstall = "install" // its harness's program, if it's missing
	SignInStart   = "start"   // run it, or join the one that runs
	SignInStatus  = "status"  // follow it: one nobody follows is ended after a while
	SignInSeen    = "seen"    // what the places it looks in are like, for telling that one changed
	SignInEnd     = "end"     // end it
)

// SignInParams names the agent the login is for, or a harness by itself,
// on Host (empty: this machine). Pick is the choice of signin.Need.Pick.
type SignInParams struct {
	Action  string `json:"action"`
	Agent   string `json:"agent,omitempty"`
	Harness string `json:"harness,omitempty"`
	Host    string `json:"host,omitempty"`
	Pick    string `json:"pick,omitempty"`
	// Again: the user says that the login there was refused, so a look says
	// that when nothing else is wrong with it.
	Again bool `json:"again,omitempty"`
	// Remote: the user is at another machine, so no browser of this one
	// helps them. The daemon asked sets it for a request over the link.
	Remote bool `json:"remote,omitempty"`
}

// SignInResult is what's wrong with the login (Need nil: nothing), and the
// sign-in under way (Run nil: none).
type SignInResult struct {
	Need *signin.Need `json:"need,omitempty"`
	Run  *SignInRun   `json:"run,omitempty"`
	// Seen changes as something is written where the login is looked for
	// (SignInSeen; "" can't be told).
	Seen string `json:"seen,omitempty"`
}

// SignInRun is a harness's sign-in in a terminal: a session of its own on
// the machine's Rex server. Never anything of the login.
type SignInRun struct {
	Harness string `json:"harness"`
	Label   string `json:"label"`
	Host    string `json:"host,omitempty"` // the machine it runs on ("": the one asked)
	Command string `json:"command"`
	Then    string `json:"then,omitempty"`

	RexServer string `json:"rex_server,omitempty"`
	Session   string `json:"session"`
	SessionID string `json:"session_id"`
	Window    string `json:"window"`

	// Exited: it's over. Found is the login that's there now, in words;
	// without it the program ended (with Code) and left none.
	Exited  bool      `json:"exited,omitempty"`
	Code    int       `json:"code,omitempty"`
	Found   string    `json:"found,omitempty"`
	EndedAt time.Time `json:"ended_at,omitzero"`
}

// RepoAnswerParams is your answer to what an agent's repo spec asks for:
// Shown is what you were shown of it (spec.AskIDs). If the file asks for
// anything else by now nothing changes, and the result says Changed.
type RepoAnswerParams struct {
	Agent string   `json:"agent"`
	Allow bool     `json:"allow"`
	Shown []string `json:"shown"`
}

// VersionChecker is a daemon that keeps harnesses at their newest version
// that works on its machine: it looks for newer ones now, and tries them.
type VersionChecker interface {
	CheckVersions(ctx context.Context, p VersionsParams) error
	// UseVersion has a machine's agents stay on p.Version of p.Harness, one
	// of its status's Choices; no version is the newest that works again.
	UseVersion(ctx context.Context, p VersionsParams) error
	// HarnessStatus is this machine's harnesses', now.
	HarnessStatus() []versions.Status
}

// VersionInstaller is a daemon that installs a coding agent or a tool
// before any agent needs it.
type VersionInstaller interface {
	// InstallVersion installs p.Version of p.Harness, one of its Choices;
	// no version is the newest that works. What it's at meanwhile is in
	// MachineInfo.Available.
	InstallVersion(ctx context.Context, p VersionsParams) error
	RemoveVersion(ctx context.Context, p VersionsParams) error
}

// VersionsParams names the machine (empty for this one) and the harness
// (empty: all that its agents have), and the version for
// MethodUseVersion and MethodInstallVersion.
type VersionsParams struct {
	Host    string `json:"host,omitempty"`
	Harness string `json:"harness,omitempty"`
	Version string `json:"version,omitempty"`
}

// BrowserInstaller is a daemon that installs the browser pane's engine for
// this machine's user, telling sink how it goes.
type BrowserInstaller interface {
	InstallBrowser(ctx context.Context, sink progress.Sink) error
}

// ModelLister is a daemon that asks a harness on a machine which models it
// can use: this one, or a linked host it dials (asked over the link).
type ModelLister interface {
	Models(ctx context.Context, p ModelsParams) (ModelsResult, error)
}

// ModelsParams names the harness, and the machine (empty for this one).
type ModelsParams struct {
	Host    string `json:"host,omitempty"`
	Harness string `json:"harness"`
}

// ModelsResult is what the harness listed, its own default left out.
type ModelsResult struct {
	Models []ModelInfo `json:"models"`
}

// ModelInfo is one model a harness can use.
type ModelInfo struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Resetter is a daemon that can forget an agent's tasks before `agentyard
// reset` wipes its state.
type Resetter interface {
	ResetAgent(ctx context.Context, agent string) (ResetResult, error)
}

// Reloader is a daemon that re-reads its config when it changed; the
// server calls ReloadConfig before each request, so a command never acts
// on an old mesh.yaml.
type Reloader interface {
	ReloadConfig()
}

// TaskParams names a task.
type TaskParams struct {
	TaskID string `json:"task_id"`
}

// Daemon is what the server needs from the broker.
type Daemon interface {
	Live(ctx context.Context) (map[string]registry.Live, error)
	Subscribe(fn func(addr string, l registry.Live)) (cancel func())
	Tasks() []wire.Task
	Accept(task string) error
	Approve(task string) error
	Deny(task string) error
}

// Serve answers control connections on ln until ctx ends.
func Serve(ctx context.Context, ln net.Listener, d Daemon) {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		go serveConn(ctx, c, d)
	}
}

func serveConn(ctx context.Context, c net.Conn, d Daemon) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-ctx.Done()
		// Its end first: on Windows a client was once left waiting for more
		// after a Close alone.
		if x, ok := c.(interface{ CloseWrite() error }); ok {
			_ = x.CloseWrite()
		}
		c.Close()
	}()
	r, w := wire.NewReader(c), wire.NewWriter(c)
	for {
		m, err := r.Next()
		if err != nil {
			if _, ok := errors.AsType[*wire.LineError](err); ok {
				continue
			}
			return
		}
		if !m.IsRequest() {
			continue
		}
		res, err := handle(ctx, d, w, m)
		if err != nil && ctx.Err() != nil {
			return // it failed of the daemon's end: with no answer the caller knows that (ErrCut)
		}
		if err != nil {
			w.Send(wire.NewError(m.ID, &wire.Error{Code: wire.CodeToolError, Message: err.Error()}))
			continue
		}
		if res == nil { // watch: no response, the stream runs until the connection ends
			continue
		}
		out, err := wire.NewResult(m.ID, res)
		if err != nil {
			out = wire.NewError(m.ID, &wire.Error{Code: wire.CodeInternal, Message: err.Error()})
		}
		w.Send(out)
	}
}

func handle(ctx context.Context, d Daemon, w *wire.Writer, m *wire.Message) (any, error) {
	if r, ok := d.(Reloader); ok {
		r.ReloadConfig()
	}
	switch m.Method {
	case MethodLive:
		return d.Live(ctx)
	case MethodStatus:
		live, err := d.Live(ctx)
		if err != nil {
			return nil, err
		}
		st := Status{Live: live, Tasks: d.Tasks()}
		if lc, ok := d.(Lifecycle); ok {
			info := lc.Info()
			st.Daemon = &info
		}
		if e, ok := d.(Emergency); ok {
			if all, traces := e.PauseState(); all || len(traces) > 0 {
				st.Paused = &PauseInfo{All: all, Traces: traces}
			}
		}
		if k, ok := d.(Kinder); ok {
			st.Kinds = k.Kinds()
			if lc, ok := d.(Lifecycler); ok {
				st.Lifecycles = lc.Lifecycles()
			}
		}
		if l, ok := d.(Linker); ok {
			st.Links = l.Links()
		}
		if v, ok := d.(VersionChecker); ok {
			st.Versions = v.HarnessStatus()
		}
		if g, ok := d.(GitGuard); ok {
			if ws := g.GitWarnings(); len(ws) > 0 {
				st.GitGuard = ws
			}
		}
		return st, nil
	case MethodWatch:
		stop := d.Subscribe(func(addr string, l registry.Live) {
			if n, err := wire.NewNotification(MethodChanged, Change{Agent: addr, Live: l}); err == nil {
				w.Send(n)
			}
		})
		go func() { <-ctx.Done(); stop() }()
		return nil, nil
	case MethodEvents:
		ps, ok := d.(Progress)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p EventsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		var events <-chan progress.Event
		var cancel func()
		if rp, ok := d.(Replayer); ok && (p.SinceMS > 0 || p.Last > 0) {
			r := progress.Replay{Last: p.Last}
			if p.SinceMS > 0 {
				r.Since = time.Now().Add(-time.Duration(p.SinceMS) * time.Millisecond)
			}
			events, cancel = rp.SubscribeEventsReplay(p.Agents, r)
		} else {
			events, cancel = ps.SubscribeEvents(p.Agents)
		}
		go func() {
			defer cancel()
			for {
				select {
				case <-ctx.Done():
					return
				case e, ok := <-events:
					if !ok {
						return
					}
					n, err := wire.NewNotification(MethodEvent, e)
					if err != nil {
						continue
					}
					if w.Send(n) != nil {
						return
					}
				}
			}
		}()
		return struct{}{}, nil
	case MethodAccept, MethodApprove, MethodDeny:
		var p TaskParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		f := map[string]func(string) error{MethodAccept: d.Accept, MethodApprove: d.Approve, MethodDeny: d.Deny}[m.Method]
		return struct{}{}, f(p.TaskID)
	case MethodDefer, MethodSendNow:
		df, ok := d.(Deferrer)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p TaskParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		if m.Method == MethodSendNow {
			note, err := df.SendNow(ctx, p.TaskID)
			return SentNow{note}, err
		}
		return struct{}{}, df.Defer(p.TaskID)
	case MethodManage:
		hm, ok := d.(HostManager)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p ManageParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return hm.Manage(ctx, p.Host, p.Method, p.Params)
	case MethodTask, MethodForget, MethodSend:
		ms, ok := d.(Messenger)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		switch m.Method {
		case MethodTask:
			var p TaskParams
			if err := m.DecodeParams(&p); err != nil {
				return nil, err
			}
			return ms.TaskDetail(p.TaskID)
		case MethodForget:
			var p ForgetParams
			if err := m.DecodeParams(&p); err != nil {
				return nil, err
			}
			removed, kept := ms.Forget(p.TaskIDs)
			if removed == nil {
				removed = []string{}
			}
			return ForgetResult{Removed: removed, Kept: kept}, nil
		default:
			var p SendParams
			if err := m.DecodeParams(&p); err != nil {
				return nil, err
			}
			return ms.SendFromUser(p.To, p.Message)
		}
	case MethodPause, MethodResume, MethodKill:
		e, ok := d.(Emergency)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p TraceParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		f := map[string]func(string) ([]string, error){MethodPause: e.Pause, MethodResume: e.Resume, MethodKill: e.Kill}[m.Method]
		ids, err := f(p.Trace)
		if ids == nil {
			ids = []string{}
		}
		return TasksResult{Tasks: ids}, err
	case MethodGitReview, MethodGitAccept:
		return handleGit(d, m)
	case MethodReset:
		rs, ok := d.(Resetter)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p AgentParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return rs.ResetAgent(ctx, p.Agent)
	case MethodShell:
		sh, ok := d.(Sheller)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p ShellParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return sh.Shell(ctx, p)
	case MethodTabs:
		tb, ok := d.(Tabber)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p TabsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return tb.Tabs(ctx, p)
	case MethodTerminals:
		cl, ok := d.(Closer)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p TerminalsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return cl.Terminals(ctx, p)
	case MethodSchedules:
		return handleSchedules(ctx, d, m.DecodeParams)
	case MethodMachineShells:
		return handleMachineShells(ctx, d, m.DecodeParams)
	case MethodResults:
		return handleResults(ctx, d, m.DecodeParams)
	case MethodHarnesses:
		return handleHarnesses(ctx, d, m.DecodeParams)
	case MethodConnectors:
		return handleConnectors(ctx, d, m.DecodeParams)
	case MethodCanvas:
		return handleCanvas(ctx, d, m.DecodeParams)
	case MethodFileList, MethodFileRead, MethodFileWrite, MethodFileStat, MethodFilePart, MethodFileNames, MethodFileSearch:
		return handleFiles(ctx, d, m.Method, m.DecodeParams)
	case MethodKeys:
		return handleKeys(ctx, d, m.DecodeParams)
	case MethodPrompt, MethodAnswerPrompt:
		return handlePrompt(ctx, d, m.Method, m.DecodeParams)
	case MethodGitStatus, MethodGitDiff, MethodGitDo:
		return handleGitPane(ctx, d, m.Method, m.DecodeParams)
	case MethodTabState, MethodForward:
		return handlePorts(ctx, d, m.Method, m.DecodeParams)
	case MethodMachine:
		de, ok := d.(Describer)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p MachineParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return de.Machine(ctx, p)
	case MethodSignIn:
		si, ok := d.(SignInner)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p SignInParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		p.Remote = false
		return si.SignIn(ctx, p)
	case MethodRepoSpec, MethodRepoAnswer:
		ra, ok := d.(RepoAsker)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p RepoAnswerParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		if m.Method == MethodRepoSpec {
			return ra.RepoSpec(ctx, p.Agent)
		}
		return ra.RepoAnswer(ctx, p)
	case MethodInstallVersion, MethodRemoveVersion:
		vi, ok := d.(VersionInstaller)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p VersionsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		if m.Method == MethodRemoveVersion {
			return struct{}{}, vi.RemoveVersion(ctx, p)
		}
		return struct{}{}, vi.InstallVersion(ctx, p)
	case MethodVersions, MethodUseVersion:
		vc, ok := d.(VersionChecker)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p VersionsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		if m.Method == MethodUseVersion {
			return struct{}{}, vc.UseVersion(ctx, p)
		}
		return struct{}{}, vc.CheckVersions(ctx, p)
	case MethodInstallBrowser:
		bi, ok := d.(BrowserInstaller)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		return struct{}{}, bi.InstallBrowser(ctx, progress.SinkFunc(func(e progress.Event) {
			if n, err := wire.NewNotification(MethodEvent, e); err == nil && w.Send(n) != nil {
				cancel() // whoever asked is gone
			}
		}))
	case MethodBrowse, MethodBrowsed:
		return handleBrowse(ctx, d, m, w)
	case MethodModels:
		ml, ok := d.(ModelLister)
		if !ok {
			return nil, fmt.Errorf("unknown method %s", m.Method)
		}
		var p ModelsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		return ml.Models(ctx, p)
	}
	lc, ok := d.(Lifecycle)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", m.Method)
	}
	switch m.Method {
	case MethodUp:
		var p AgentsParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		res, err := lc.Up(ctx, p.Agents)
		return AgentsResult{Agents: res}, err
	case MethodDown:
		res, err := lc.Down(ctx)
		return AgentsResult{Agents: res}, err
	case MethodStop, MethodRestart, MethodOpen:
		var p AgentParams
		if err := m.DecodeParams(&p); err != nil {
			return nil, err
		}
		switch m.Method {
		case MethodStop:
			return struct{}{}, lc.Stop(ctx, p.Agent)
		case MethodRestart:
			return struct{}{}, lc.Restart(ctx, p.Agent)
		}
		if ro, ok := d.(RunningOpener); ok && p.Running {
			return ro.OpenRunning(ctx, p.Agent)
		}
		return lc.Open(ctx, p.Agent)
	case MethodShutdown:
		lc.Shutdown()
		return struct{}{}, nil
	}
	return nil, fmt.Errorf("unknown method %s", m.Method)
}

// Client talks to a running daemon. It is a registry.Watcher.
type Client struct {
	dir string
	mu  sync.Mutex
	n   int

	answerIn, probeEvery time.Duration
}

// Dial checks that a daemon answers on dir's control socket. It returns
// registry.ErrNoDaemon when none does.
func Dial(ctx context.Context, dir string) (*Client, error) {
	c := &Client{dir: dir, answerIn: answerIn, probeEvery: probeEvery}
	conn, err := c.conn(ctx)
	if err != nil {
		return nil, err
	}
	conn.Close()
	return c, nil
}

func (c *Client) conn(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", SocketPath(c.dir))
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", registry.ErrNoDaemon, err)
	}
	return conn, nil
}

// ErrCut is a daemon that went away with a call unanswered: it may have done
// it or not.
var ErrCut = errors.New("the daemon stopped, or restarted, before it answered")

// ErrStuck is a daemon that takes connections and answers none: frozen, or
// hung.
var ErrStuck = errors.New("the agentyard daemon runs but doesn't answer: agentyard daemon restart (agents keep running)")

// ErrStranger is a socket where something else than a daemon answers.
var ErrStranger = errors.New("something that isn't an agentyard daemon answers at its socket")

// A daemon answers status at once. One that doesn't in answerIn is stuck;
// a longer request asks for it every probeEvery.
const answerIn, probeEvery = 8 * time.Second, 10 * time.Second

// call runs one request on its own connection. It ends with ErrStuck, however
// long the request may take, when the daemon stops answering.
func (c *Client) call(ctx context.Context, method string, params, result any) error {
	return c.follow(ctx, method, params, result, nil)
}

// follow is call for a request that tells on how it goes until it's answered
// (nil: nothing does).
func (c *Client) follow(ctx context.Context, method string, params, result any, on func(progress.Event)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if method == MethodStatus {
		defer time.AfterFunc(c.answerIn, func() { cancel(ErrStuck) }).Stop()
	} else {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(c.probeEvery):
				}
				if _, err := c.Status(ctx); errors.Is(err, ErrStuck) {
					cancel(ErrStuck)
				}
			}
		}()
	}
	err := c.request(ctx, method, params, result, on)
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func (c *Client) request(ctx context.Context, method string, params, result any, on func(progress.Event)) error {
	conn, err := c.conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	c.mu.Lock()
	c.n++
	id := c.n
	c.mu.Unlock()
	req, err := wire.NewRequest(id, method, params)
	if err != nil {
		return err
	}
	if err := wire.NewWriter(conn).Send(req); err != nil {
		return err
	}
	r := wire.NewReader(conn)
	for {
		m, err := r.Next()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if _, ok := errors.AsType[*wire.LineError](err); ok {
				return fmt.Errorf("%w (%s)", ErrStranger, SocketPath(c.dir))
			}
			if method == "status" { // asked all the time, and nothing is done by it
				return fmt.Errorf("the daemon stopped, or is restarting (%w)", err)
			}
			return fmt.Errorf("%w: see whether that was done before you do it again (%s: %w)", ErrCut, method, err)
		}
		if !m.IsResponse() {
			var e progress.Event
			if on != nil && m.Method == MethodEvent && m.DecodeParams(&e) == nil {
				on(e)
			}
			continue
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		if result == nil {
			return nil
		}
		if err := m.DecodeResult(result); err != nil {
			return fmt.Errorf("the agentyard daemon's answer to %s isn't one this version knows: agentyard daemon restart (%w)", method, err)
		}
		return nil
	}
}

// Live is every local agent's live state.
func (c *Client) Live(ctx context.Context) (map[string]registry.Live, error) {
	var live map[string]registry.Live
	err := c.call(ctx, MethodLive, nil, &live)
	return live, err
}

// Status is the daemon's live state and tasks.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var s Status
	err := c.call(ctx, MethodStatus, nil, &s)
	return s, err
}

// Accept, Approve and Deny act on a held task.
func (c *Client) Accept(ctx context.Context, task string) error {
	return c.call(ctx, MethodAccept, TaskParams{TaskID: task}, nil)
}

func (c *Client) Approve(ctx context.Context, task string) error {
	return c.call(ctx, MethodApprove, TaskParams{TaskID: task}, nil)
}

func (c *Client) Deny(ctx context.Context, task string) error {
	return c.call(ctx, MethodDeny, TaskParams{TaskID: task}, nil)
}

// Defer puts a task waiting for accept back in the queue (agentyard defer).
func (c *Client) Defer(ctx context.Context, task string) error {
	return c.call(ctx, MethodDefer, TaskParams{TaskID: task}, nil)
}

// SendNow types a queued message in now, whatever its agent is doing.
func (c *Client) SendNow(ctx context.Context, task string) (note string, err error) {
	var r SentNow
	err = c.call(ctx, MethodSendNow, TaskParams{TaskID: task}, &r)
	return r.Note, err
}

// Pause holds delivery in a trace, or ("") everywhere.
func (c *Client) Pause(ctx context.Context, trace string) ([]string, error) {
	return c.traceCall(ctx, MethodPause, trace)
}

// Resume releases what Pause held.
func (c *Client) Resume(ctx context.Context, trace string) ([]string, error) {
	return c.traceCall(ctx, MethodResume, trace)
}

// Task is one task in full.
func (c *Client) Task(ctx context.Context, id string) (wire.Task, error) {
	var t wire.Task
	err := c.call(ctx, MethodTask, TaskParams{TaskID: id}, &t)
	return t, err
}

// Forget removes finished tasks from the list (none: every finished one).
func (c *Client) Forget(ctx context.Context, ids []string) (ForgetResult, error) {
	var r ForgetResult
	err := c.call(ctx, MethodForget, ForgetParams{TaskIDs: ids}, &r)
	return r, err
}

// Send gives an agent a task from the user.
func (c *Client) Send(ctx context.Context, to, message string) (wire.Task, error) {
	var t wire.Task
	err := c.call(ctx, MethodSend, SendParams{To: to, Message: message}, &t)
	return t, err
}

// Manage asks host's daemon, through this one's link, to do method with
// params for its user, and decodes the answer into out (if non-nil).
func (c *Client) Manage(ctx context.Context, host, method string, params, out any) error {
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var res json.RawMessage
	if err := c.call(ctx, MethodManage, ManageParams{Host: host, Method: method, Params: raw}, &res); err != nil {
		return err
	}
	if out == nil || len(res) == 0 {
		return nil
	}
	return json.Unmarshal(res, out)
}

// Kill cancels the open tasks in a trace, or ("") every open task.
func (c *Client) Kill(ctx context.Context, trace string) ([]string, error) {
	return c.traceCall(ctx, MethodKill, trace)
}

func (c *Client) traceCall(ctx context.Context, method, trace string) ([]string, error) {
	var r TasksResult
	err := c.call(ctx, method, TraceParams{Trace: trace}, &r)
	return r.Tasks, err
}

// Up starts agents (none: every resident agent).
func (c *Client) Up(ctx context.Context, agents []string) (map[string]string, error) {
	var r AgentsResult
	err := c.call(ctx, MethodUp, AgentsParams{Agents: agents}, &r)
	return r.Agents, err
}

// Down stops every agent; the daemon then exits.
func (c *Client) Down(ctx context.Context) (map[string]string, error) {
	var r AgentsResult
	err := c.call(ctx, MethodDown, nil, &r)
	return r.Agents, err
}

// Stop stops one agent.
func (c *Client) Stop(ctx context.Context, agent string) error {
	return c.call(ctx, MethodStop, AgentParams{Agent: agent}, nil)
}

// Restart restarts one agent.
func (c *Client) Restart(ctx context.Context, agent string) error {
	return c.call(ctx, MethodRestart, AgentParams{Agent: agent}, nil)
}

// Open makes the project's Rex session: the agent (started if stopped)
// and the spec's windows.
func (c *Client) Open(ctx context.Context, agent string) (OpenResult, error) {
	var r OpenResult
	err := c.call(ctx, MethodOpen, AgentParams{Agent: agent}, &r)
	return r, err
}

// OpenRunning is Open that starts nothing (OpenResult.NotRunning).
func (c *Client) OpenRunning(ctx context.Context, agent string) (OpenResult, error) {
	var r OpenResult
	err := c.call(ctx, MethodOpen, AgentParams{Agent: agent, Running: true}, &r)
	return r, err
}

// SignIn looks at, starts, follows or ends a harness's sign-in. An older
// daemon says "unknown method signin".
func (c *Client) SignIn(ctx context.Context, p SignInParams) (SignInResult, error) {
	var r SignInResult
	err := c.call(ctx, MethodSignIn, p, &r)
	return r, err
}

// RepoSpec is what agent's repo spec asks for beyond what you approved. An
// older daemon says "unknown method repo_spec".
func (c *Client) RepoSpec(ctx context.Context, agent string) (spec.RepoReview, error) {
	var r spec.RepoReview
	err := c.call(ctx, MethodRepoSpec, AgentParams{Agent: agent}, &r)
	return r, err
}

// RepoAnswer is your yes or no to it.
func (c *Client) RepoAnswer(ctx context.Context, p RepoAnswerParams) (spec.RepoReview, error) {
	var r spec.RepoReview
	err := c.call(ctx, MethodRepoAnswer, p, &r)
	return r, err
}

// Shell opens a shell (or p.Command) in the project's session.
// Machine says what a machine offers agents. An older daemon says
// "unknown method machine".
// Models asks the harness on host (empty: this machine) which models it
// can use.
func (c *Client) Models(ctx context.Context, host, harness string) (ModelsResult, error) {
	var r ModelsResult
	err := c.call(ctx, MethodModels, ModelsParams{Host: host, Harness: harness}, &r)
	return r, err
}

// InstallVersion has the daemon on host install version of harness ("": the
// newest that works) before any agent needs it, and waits until it's there.
func (c *Client) InstallVersion(ctx context.Context, host, harness, version string) error {
	return c.call(ctx, MethodInstallVersion, VersionsParams{Host: host, Harness: harness, Version: version}, nil)
}

// RemoveVersion has the daemon on host remove harness, which no agent uses.
func (c *Client) RemoveVersion(ctx context.Context, host, harness string) error {
	return c.call(ctx, MethodRemoveVersion, VersionsParams{Host: host, Harness: harness}, nil)
}

// CheckVersions has the daemon on host (empty: this machine) look for newer
// versions of harness (empty: all its agents have) now.
func (c *Client) CheckVersions(ctx context.Context, host, harness string) error {
	return c.call(ctx, MethodVersions, VersionsParams{Host: host, Harness: harness}, nil)
}

// UseVersion has the agents of host (empty: this machine) stay on version of
// harness ("": follow the newest that works).
func (c *Client) UseVersion(ctx context.Context, host, harness, version string) error {
	return c.call(ctx, MethodUseVersion, VersionsParams{Host: host, Harness: harness, Version: version}, nil)
}

// InstallBrowser has the daemon install the browser pane's engine on this
// machine; on gets each step. An older daemon says "unknown method
// install_browser".
func (c *Client) InstallBrowser(ctx context.Context, on func(progress.Event)) error {
	return c.follow(ctx, MethodInstallBrowser, nil, nil, on)
}

func (c *Client) Machine(ctx context.Context, host string) (MachineInfo, error) {
	var r MachineInfo
	err := c.call(ctx, MethodMachine, MachineParams{Host: host}, &r)
	return r, err
}

// MacPerms is what macOS lets agents without isolation on the daemon's
// machine do, judged by the app that started the daemon. nil: an older
// daemon.
func (c *Client) MacPerms(ctx context.Context) (*macperm.Status, error) {
	var r MachineInfo
	err := c.call(ctx, MethodMachine, MachineParams{MacPerms: true}, &r)
	return r.MacPerms, err
}

// SSH asks host's daemon ("" this one's) for its SSH agent's keys, and
// whether hosts have known host keys. nil: that daemon predates it.
func (c *Client) SSH(ctx context.Context, host string, hosts []string) (*sshagent.Status, error) {
	var r MachineInfo
	err := c.call(ctx, MethodMachine, MachineParams{Host: host, SSH: true, SSHHosts: hosts}, &r)
	return r.SSH, err
}

// Tabs runs a tab action; out is a *wire.TabsResult (read) or *wire.Tab.
// An older daemon says "unknown method tabs".
func (c *Client) Tabs(ctx context.Context, p TabsParams, out any) error {
	return c.call(ctx, MethodTabs, p, out)
}

// Terminals are what an agent has open besides its harness, closed too with
// p.Close. An older daemon says "unknown method terminals".
func (c *Client) Terminals(ctx context.Context, p TerminalsParams) (wire.Terminals, error) {
	var r wire.Terminals
	err := c.call(ctx, MethodTerminals, p, &r)
	return r, err
}

func (c *Client) Shell(ctx context.Context, p ShellParams) (ShellResult, error) {
	var r ShellResult
	err := c.call(ctx, MethodShell, p, &r)
	return r, err
}

// Reset forgets the agent's tasks before its state is wiped: its open
// tasks fail or are cancelled, and replies held for it are dropped. The
// agent must be stopped. An older daemon says "unknown method reset".
func (c *Client) Reset(ctx context.Context, agent string) (ResetResult, error) {
	var r ResetResult
	err := c.call(ctx, MethodReset, AgentParams{Agent: agent}, &r)
	return r, err
}

// Shutdown stops the daemon; agents keep running.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.call(ctx, MethodShutdown, nil, nil)
}

// Watch streams changed cards until ctx ends or fn fails. Agents not in
// cards (filtered out, or remote) are skipped.
func (c *Client) Watch(ctx context.Context, cards []registry.Card, fn func(registry.Card) error) error {
	byAddr := map[string]registry.Card{}
	for _, card := range cards {
		byAddr[card.Address] = card
	}
	conn, err := c.conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	req, _ := wire.NewRequest(1, MethodWatch, nil)
	if err := wire.NewWriter(conn).Send(req); err != nil {
		return err
	}
	r := wire.NewReader(conn)
	for {
		m, err := r.Next()
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, io.EOF):
			return errors.New("the agentyard daemon went away")
		case err != nil:
			return err
		}
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		if m.Method != MethodChanged {
			continue
		}
		var ch Change
		if err := json.Unmarshal(m.Params, &ch); err != nil {
			continue
		}
		if card, ok := byAddr[ch.Agent]; ok {
			if err := fn(card.WithLive(ch.Live)); err != nil {
				return err
			}
		}
	}
}

// EventStream is a subscription to the daemon's progress events.
type EventStream struct {
	// C has the events, in the order the daemon emitted them. It is
	// closed when the stream ends (Close, ctx, or the daemon went away).
	C     <-chan progress.Event
	conn  net.Conn
	stop  func() bool
	mu    sync.Mutex
	err   error
	close sync.Once
}

// Err is why the stream ended, once C is closed (nil after Close or ctx).
func (s *EventStream) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Close ends the stream.
func (s *EventStream) Close() {
	s.close.Do(func() {
		s.stop()
		s.conn.Close()
	})
}

// Events subscribes to the agents' progress events (none: every agent's).
// It returns once the daemon has subscribed, so a request made after it
// can't race its own events. A daemon that can't stream them returns
// progress.ErrUnsupported.
func (c *Client) Events(ctx context.Context, agents []string) (*EventStream, error) {
	return c.EventsReplay(ctx, agents, 0, 0)
}

// EventsReplay is Events, starting with the daemon's remembered events
// from the last since and/or the last n of them (`agentyard events --since
// 10m`, `--last 50`). A daemon that doesn't remember events streams live
// ones only.
func (c *Client) EventsReplay(ctx context.Context, agents []string, since time.Duration, n int) (*EventStream, error) {
	conn, err := c.conn(ctx)
	if err != nil {
		return nil, err
	}
	req, err := wire.NewRequest(1, MethodEvents, EventsParams{Agents: agents, SinceMS: since.Milliseconds(), Last: n})
	if err != nil {
		conn.Close()
		return nil, err
	}
	if err := wire.NewWriter(conn).Send(req); err != nil {
		conn.Close()
		return nil, err
	}
	events := make(chan progress.Event, progress.SubscriberBuffer)
	s := &EventStream{C: events, conn: conn}
	ended := make(chan struct{})
	s.stop = context.AfterFunc(ctx, func() { conn.Close() })
	acked := make(chan error, 1)
	crash.Go(func() {
		defer close(events)
		defer close(ended)
		defer s.Close() // the daemon went away: nobody else may
		subscribed := false
		defer func() {
			if !subscribed {
				select {
				case acked <- errors.New("control: events: they broke off"):
				default: // it said why
				}
			}
		}()
		r := wire.NewReader(conn)
		for {
			m, err := r.Next()
			if err != nil {
				if _, ok := errors.AsType[*wire.LineError](err); ok {
					continue
				}
				if !subscribed {
					acked <- fmt.Errorf("control: events: %w", err)
					return
				}
				s.mu.Lock()
				if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
					s.err = errors.New("the agentyard daemon went away")
				}
				s.mu.Unlock()
				return
			}
			switch {
			case m.IsResponse():
				if m.Error != nil {
					if strings.HasPrefix(m.Error.Message, "unknown method") {
						acked <- progress.ErrUnsupported
					} else {
						acked <- errors.New(m.Error.Message)
					}
					return
				}
				subscribed = true
				acked <- nil
			case m.Method == MethodEvent:
				var e progress.Event
				if json.Unmarshal(m.Params, &e) != nil {
					continue
				}
				select {
				case events <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	})
	select {
	case err := <-acked:
		if err != nil {
			s.Close()
			<-ended
			return nil, err
		}
		return s, nil
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
}
