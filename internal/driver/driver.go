// Package driver is the broker's seam to the outside world: smolvm (VMs and
// templates), Rex (sessions, panes and events) and the harness adapter that
// renders config. The broker uses only these interfaces; package fake has
// in-memory implementations for tests, and the real ones shell out to the
// smolvm and rex CLIs (a later slice).
//
// Every method that starts something takes the exact argv from spec.Plan,
// so `agentyard spec` shows what a spawn really runs.
package driver

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/spec"
)

// ErrNoBlock is returned for a Rex block or session that no longer exists.
// It is not an exit: a block a person closed is gone too, and only the
// events (block_closed, and whether child_exited came first) tell the two
// apart.
var ErrNoBlock = errors.New("rex: no such block or session")

// ErrWindowGone is NewWindow's for a program that ended at once, and its
// window with it.
var ErrWindowGone = errors.New("its window is gone")

// Machine is what smolvm reports about one VM.
type Machine struct {
	Name    string
	Exists  bool
	Running bool
	Labels  map[string]string
	// Mounts are its shared folders (-v), when smolvm lists them; nil if
	// it didn't say.
	Mounts []Mount
}

// Mount is one shared folder of a VM: a host path and where it's mounted.
type Mount struct {
	Host  string
	Guest string
}

// ErrStuck is a machine that didn't come up in time, and may the next time.
var ErrStuck = errors.New("the microVM is stuck")

// VM drives smolvm machines.
type VM interface {
	// Machine looks a VM up by name. A missing VM is Exists=false, not an
	// error.
	Machine(ctx context.Context, name string) (Machine, error)
	// Create runs a `smolvm machine create …` argv from spec.InstancePlan.
	Create(ctx context.Context, argv []string) error
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	// Exec runs a non-interactive command in a running VM, as the agent
	// user. The broker uses it only to write badges (OSC 7501) to the
	// harness's pty.
	Exec(ctx context.Context, name string, argv []string) error
}

// SandboxPorts is a VM driver that sees and reaches a running sandbox's
// TCP ports without changing the sandbox: its relay (package relay)
// watches what listens inside, and dials a port there for a forward the
// user opens. Nothing listens on the host for it.
type SandboxPorts interface {
	// OnPorts sets fn, called with a sandbox's listening ports whenever
	// they change, and with none once its relay ends (the sandbox
	// stopped).
	OnPorts(fn func(vm string, ports []ListenPort))
	// DialPort connects to 127.0.0.1:port inside the running sandbox.
	DialPort(ctx context.Context, vm string, port int) (net.Conn, error)
}

// RelayWaiter is a VM driver whose relay a harness may need from its first
// request (harness.Auth.GuestAnswers).
type RelayWaiter interface {
	// WaitRelay returns once the running sandbox's relay is up, at once if
	// its harness doesn't need it.
	WaitRelay(ctx context.Context, name string) error
}

// RootExec is a VM that runs the broker's own commands as root
// (smolvm's): a staged worker workspace's chown.
type RootExec interface {
	ExecRoot(ctx context.Context, name string, argv []string) error
}

// Templates builds and caches packed templates (§2.1).
type Templates interface {
	Have(ctx context.Context, t spec.TemplatePlan) (bool, error)
	// Build writes t.Files and runs t.Build. It takes about a minute.
	Build(ctx context.Context, t spec.TemplatePlan) error
}

// Harness is the harness adapter's render step (§2.1 step 4).
type Harness interface {
	// Render writes the agent's harness config into its state dir from the
	// host, before the harness starts and never into a live session.
	// created says the instance was just (re)created, so its credential
	// placeholders are new and must be re-rendered.
	Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error
}

// Relogger is a Harness that can give an agent that runs the host logins as
// they are now, where its harness looks at them by itself
// (harness.HostLogin.Relogin). p's credentials are only those the running
// instance was made for.
type Relogger interface {
	Relogin(ctx context.Context, s *spec.Spec, p *spec.Plan) error
}

// Block is a Rex block (pane): the agent's harness runs in one.
type Block struct {
	SessionID string
	ID        string
	// Instance is the Rex server's instance_id when the block was launched.
	// After a server restart the block comes back as a plain shell, under
	// a new instance, so a block from an older instance is stale.
	Instance string
	// Window is the block's window, when the call that made it says.
	Window string `json:",omitempty"`
}

// Proc is what runs in a block (the terminal's process method).
type Proc struct {
	Started bool   // its program is known; false while it is still starting
	Program string // the block's own program: login (a plain tab on macOS), smolvm, nvim, …
	PID     int    // that program's; 0 if not known
	// Foreground is the program in front, labelled as ListenPort.Process
	// is ("" if none or unknown); ForegroundSelf says it's the block's
	// own program (Program), so nothing else runs in front.
	Foreground     string
	ForegroundSelf bool
	// Shell says the block runs the account's login shell with no command
	// of its own: a plain new tab or split, as Rex's "new tab" opens.
	Shell  bool
	Exited bool
	Code   int // its exit code, once Exited (-1 for a signal)
	// Dir is the folder on this machine of the program in front ("" unknown).
	Dir string
}

// Window is one window of a session, with its blocks.
type Window struct {
	ID     string
	Label  string
	Blocks []string
}

// Capture is a block's screen (`rex capture --format vt` with the cursor).
type Capture struct {
	VT        string // may hold scrollback above the screen
	Rows      int    // screen height: only the last Rows lines are the screen
	CursorRow int    // 1-based; 0 if unknown
	CursorCol int
	Exited    bool // the block's process has exited: a send would still "succeed"
	Code      int  // its exit code, once Exited (-1 for a signal)
}

// View is what Rex says about who is looking at a session. Rex 1.0.1 has no
// per-client focus, so this is per session (§3 "Human active").
type View struct {
	AppAttached  bool   // a Rex app client is attached to the session
	FocusedBlock string // the focused block of the session's active window
	ActiveWindow string // the session's active window
	// Attached are the blocks a terminal attached with `agentyard attach`
	// owns: someone is at that pane, whatever Rex.app shows.
	Attached []string
}

// Watched reports whether a person is at the block's pane: Rex.app shows
// it focused, or a `agentyard attach` terminal holds it.
func (v View) Watched(block string) bool {
	return (v.AppAttached && v.FocusedBlock == block) || slices.Contains(v.Attached, block)
}

// EventKind names the Rex events the broker follows.
type EventKind string

const (
	EventProgramStatus   EventKind = "program_status_changed" // a block's OSC 7501 record changed
	EventTitle           EventKind = "title_changed"          // a block's window title changed (OSC 0/2)
	EventChildExited     EventKind = "child_exited"           // a block's process exited
	EventSessionCreated  EventKind = "session_created"        // server-level
	EventSessionRemoved  EventKind = "session_removed"        // server-level
	EventServerRestarted EventKind = "server_restarted"       // the Rex server restarted: every exec client died
	// EventBlockClosed: a block is gone for good. ByUser says no
	// child_exited came before it: a person closed the window, the pane or
	// the session (agentyard stop), rather than the program exiting. A
	// window an attached Rex app closes stays undoable for about a minute
	// with the program still running; block_closed comes only after that.
	EventBlockClosed EventKind = "block_closed"
	// EventBlockCreated: a block appeared in the session (anyone's: a new
	// tab, a split, agentyard's own windows). EventWindowCreated: a window
	// appeared, new or brought back by an undo, which sends no
	// block_created for its blocks. EventWindowClosed: a window went from
	// the session's tabs, for good or held by an undoable close (so it's
	// never a stop: only block_closed is final).
	EventBlockCreated  EventKind = "block_created"
	EventWindowCreated EventKind = "window_created"
	EventWindowClosed  EventKind = "window_closed"
	// EventServerGone (server-level): the server stopped answering, e.g.
	// its VM stopped (rex: vm). Sent once per outage; a server that comes
	// back with a new instance then sends EventServerRestarted.
	EventServerGone EventKind = "server_gone"

	// A tab's state, which the app shows on its tab (never a
	// notification):
	//   - EventPorts (ports_changed): the TCP ports its programs listen
	//     on changed (Ports). Rex sees only the processes
	//     under the block's own pty, so a sandbox's are the sandbox
	//     relay's (SandboxPorts), never these.
	//   - EventProcess (process_changed): the program in front changed
	//     (Foreground), say from the shell to nvim.
	//   - EventProgress (progress_report): a program's OSC 9;4 progress
	//     (Progress).
	//   - EventBell (bell): a program rang the bell (a burst is one).
	EventPorts    EventKind = "ports_changed"
	EventProcess  EventKind = "process_changed"
	EventProgress EventKind = "progress_report"
	EventBell     EventKind = "bell"
	// EventPwd: a block's program said where it is (OSC 7): Dir has it.
	EventPwd EventKind = "pwd_changed"
)

// ListenPort is one TCP port a program listens on: in a tab (Rex's
// ports_changed), or in a sandbox (its relay's watch).
type ListenPort struct {
	Port    int    `json:"port"`
	Address string `json:"address"` // the bound address: 127.0.0.1, 0.0.0.0, ::, ::1, …
	PID     int    `json:"pid,omitempty"`
	// Process labels the program that holds it (Rex's rule: the first of
	// its script, argv0 and name, as a base name), "" if unknown.
	Process string `json:"process,omitempty"`
}

// TabPorts is what a tab's programs listen on (none: nothing), and Rex's
// status of the scan: ok, partial (some processes couldn't be looked at,
// so a port may be missing) or unsupported.
type TabPorts struct {
	Status string
	Ports  []ListenPort
}

// Progress is a program's OSC 9;4 report: State set (Percent known),
// indeterminate, pause, error or remove (stop showing it).
type Progress struct {
	State   string `json:"state"`
	Percent int    `json:"percent"` // -1: not given
}

// Event is one Rex event.
type Event struct {
	Kind      EventKind
	SessionID string
	Label     string // session label, for session events
	Block     string
	Window    string        // for EventWindowCreated and EventWindowClosed
	Status    ProgramStatus // for EventProgramStatus
	Title     string        // for EventTitle
	ExitCode  int           // for EventChildExited (-1 for a signal)
	ByUser    bool          // for EventBlockClosed: closed by a person, not by its program exiting
	Ports     *TabPorts     // for EventPorts (a pointer, so Event stays comparable)
	// For EventProcess: the program in front, labelled as Process is,
	// and whether it's the block's own program (its shell, or a sandbox's
	// exec client), so nothing of its own runs in front.
	Foreground     string
	ForegroundSelf bool
	Progress       Progress // for EventProgress
}

// ProgramStatus is one OSC 7501 record. ID "" is the root record, which
// the harness writes itself (App is Status.OSCApp); agentyard's badges use the
// child record ID "agentyard".
type ProgramStatus struct {
	ID    string
	App   string
	State string // working | blocked | idle | done | error | clear
	Kind  string // permission | question | auth, for blocked
	Msg   string
}

// ServerStarter is a Rex that can start its own server when none runs
// (the real driver; fakes needn't).
type ServerStarter interface {
	// StartServer starts the server if none answers, and says whether it
	// did.
	StartServer(ctx context.Context) (started bool, err error)
}

// ServerProcess is a Rex that can tell whether the server it last talked
// to still runs, once it stops answering (the real driver).
type ServerProcess interface {
	// ServerDead says the server's process, as last seen, is gone: every
	// program in its terminals went with it.
	ServerDead() bool
}

// StartRex starts r's server if r can and none answers.
func StartRex(ctx context.Context, r Rex) (bool, error) {
	if s, ok := r.(ServerStarter); ok {
		return s.StartServer(ctx)
	}
	return false, nil
}

// Rex drives the Rex server.
type Rex interface {
	// FindSession looks a session up by label.
	FindSession(ctx context.Context, label string) (id string, ok bool, err error)
	// NewSession and NewWindow run spec.RexPlan argv and return the new
	// agent block. Track it by ID: labels aren't unique.
	NewSession(ctx context.Context, argv []string) (Block, error)
	NewWindow(ctx context.Context, argv []string) (Block, error)
	// Write sends bytes to a block's pty in one write.
	Write(ctx context.Context, block, data string) error
	Capture(ctx context.Context, block string) (Capture, error)
	// Text is the end of a block's output as plain text: at most its last n
	// lines of scrollback and screen, trailing blank lines dropped, and
	// whether lines before those were left out.
	Text(ctx context.Context, sessionID, block string, n int) (lines []string, earlier bool, err error)
	// ProgramStatus is the block's OSC 7501 records as they stand (the
	// events say only what changed): how an agent adopted after a broker
	// restart is known before its next hook.
	ProgramStatus(ctx context.Context, sessionID, block string) ([]ProgramStatus, error)
	// Title is the block's window title as it stands (OSC 0/2).
	Title(ctx context.Context, sessionID, block string) (string, error)
	View(ctx context.Context, sessionID string) (View, error)
	// Watch follows one session's events by ID, never by label: a
	// subscription by label stays attached to a killed session forever.
	// fn may be called from any goroutine. The broker resubscribes when a
	// session is recreated.
	Watch(ctx context.Context, sessionID string, fn func(Event)) (stop func(), err error)
	// WatchServer follows server-level events: sessions created and
	// removed, and server restarts.
	WatchServer(ctx context.Context, fn func(Event)) (stop func(), err error)
	// CloseBlock closes a block and ends its program (not undoable). A
	// block that no longer exists is not an error.
	CloseBlock(ctx context.Context, sessionID, blockID string) error
	// Windows is how many windows a session has. Rex keeps a session whose
	// last window was closed, with none; a session that no longer exists
	// is ErrNoBlock.
	Windows(ctx context.Context, sessionID string) (int, error)
	// DestroySession ends a session and every block in it (not undoable).
	// A session that no longer exists is not an error.
	DestroySession(ctx context.Context, sessionID string) error
	// Instance is the server's current instance_id, which changes on every
	// restart.
	Instance(ctx context.Context) (string, error)
	// Adopt records a block launched by an earlier daemon (its session and
	// instance), so captures of it notice a server restart.
	Adopt(b Block)
	// Process says what runs in a block, to tell a plain tab (the login
	// shell) from one running a command.
	Process(ctx context.Context, sessionID, block string) (Proc, error)
	// Layout lists the session's windows and their blocks.
	Layout(ctx context.Context, sessionID string) ([]Window, error)
	// Ports is what the block's programs listen on now (the events say
	// only what changed), with the scan's status as for EventPorts.
	Ports(ctx context.Context, sessionID, block string) (TabPorts, error)
	// ReplaceBlock runs argv in a new block in block's place (a split
	// beside it, then block closed for good, so it takes the whole spot),
	// labelled label, and returns it. focus moves focus to it.
	ReplaceBlock(ctx context.Context, sessionID, block string, argv []string, label string, focus bool) (Block, error)
	// MoveWindow moves a window to the end of its session's window order,
	// and FocusWindow makes it the session's active window.
	MoveWindow(ctx context.Context, sessionID, window string) error
	FocusWindow(ctx context.Context, sessionID, window string) error
	// Dir is where a block's program is: the directory it last reported
	// (OSC 7; inside a sandbox, the sandbox's path), and its foreground
	// process's directory on this machine. "" for what isn't known.
	Dir(ctx context.Context, sessionID, block string) (reported, local string, err error)
}

// ProcessLabel names a process as Rex says to: the first of its script
// (an interpreter's: vite, not node), argv0 and name, as a base name,
// without a login shell's leading "-", an .exe or a script's extension.
func ProcessLabel(script, argv0, name string) string {
	for _, s := range []string{script, argv0, name} {
		s = strings.TrimSpace(s)
		if i := strings.LastIndexAny(s, `/\`); i >= 0 {
			s = s[i+1:]
		}
		s = strings.TrimPrefix(s, "-")
		for _, ext := range []string{".exe", ".js", ".mjs", ".cjs", ".ts", ".py"} {
			if len(s) > len(ext) && strings.EqualFold(s[len(s)-len(ext):], ext) {
				s = s[:len(s)-len(ext)]
				break
			}
		}
		if s != "" {
			return s
		}
	}
	return ""
}
