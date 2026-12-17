// Package driver is the broker's seam to the outside world: smolvm (VMs and
// templates), Rex (sessions, panes and events) and the harness adapter that
// renders config. The broker uses only these interfaces; package fake has
// in-memory implementations for tests, and the real ones shell out to the
// smolvm and rex CLIs (a later slice).
//
// Every method that starts something takes the exact argv from spec.Plan,
// so `smolmesh spec` shows what a spawn really runs.
package driver

import (
	"context"
	"errors"

	"github.com/smolmesh/smolmesh/internal/spec"
)

// ErrNoBlock is returned for a Rex block or session that no longer exists.
// It is not an exit: a block a person closed is gone too, and only the
// events (block_closed, and whether child_exited came first) tell the two
// apart.
var ErrNoBlock = errors.New("rex: no such block or session")

// Machine is what smolvm reports about one VM.
type Machine struct {
	Name    string
	Exists  bool
	Running bool
	Labels  map[string]string
}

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

// Block is a Rex block (pane): the agent's harness runs in one.
type Block struct {
	SessionID string
	ID        string
	// Instance is the Rex server's instance_id when the block was launched.
	// After a server restart the block comes back as a plain shell, under
	// a new instance, so a block from an older instance is stale.
	Instance string
}

// Capture is a block's screen (`rex capture --format vt` with the cursor).
type Capture struct {
	VT        string // may hold scrollback above the screen
	Rows      int    // screen height: only the last Rows lines are the screen
	CursorRow int    // 1-based; 0 if unknown
	CursorCol int
	Exited    bool // the block's process has exited: a send would still "succeed"
}

// View is what Rex says about who is looking at a session. Rex 1.0.1 has no
// per-client focus, so this is per session (§3 "Human active").
type View struct {
	AppAttached  bool   // a Rex app client is attached to the session
	FocusedBlock string // the focused block of the session's active window
}

// EventKind names the Rex events the broker follows.
type EventKind string

const (
	EventProgramStatus   EventKind = "program_status_changed" // a block's OSC 7501 record changed
	EventChildExited     EventKind = "child_exited"           // a block's process exited
	EventSessionCreated  EventKind = "session_created"        // server-level
	EventSessionRemoved  EventKind = "session_removed"        // server-level
	EventServerRestarted EventKind = "server_restarted"       // the Rex server restarted: every exec client died
	// EventBlockClosed: a block is gone for good. ByUser says no
	// child_exited came before it: a person closed the window, the pane or
	// the session (smolmesh stop), rather than the program exiting. A
	// window an attached Rex app closes stays undoable for about a minute
	// with the program still running; block_closed comes only after that.
	EventBlockClosed EventKind = "block_closed"
)

// Event is one Rex event.
type Event struct {
	Kind      EventKind
	SessionID string
	Label     string // session label, for session events
	Block     string
	Status    ProgramStatus // for EventProgramStatus
	ExitCode  int           // for EventChildExited (-1 for a signal)
	ByUser    bool          // for EventBlockClosed: closed by a person, not by its program exiting
}

// ProgramStatus is one OSC 7501 record. ID "" is the root record, which
// Claude Code writes itself (App "claude-code"); smolmesh's badges use the
// child record ID "smolmesh".
type ProgramStatus struct {
	ID    string
	App   string
	State string // working | blocked | idle | done | error | clear
	Kind  string // permission | question | auth, for blocked
	Msg   string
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
}
