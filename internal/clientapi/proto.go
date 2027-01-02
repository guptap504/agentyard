// Package clientapi is the interface for apps that show and drive the
// agents of the computer they connect to: a phone app, a web app, a script.
// It is what `agentyard client --stdio` speaks, usually over ssh:
// newline-delimited JSON-RPC 2.0, one message a line (docs/client-protocol.md).
//
// Unlike the daemon's own socket (internal/control), it's stable. An app
// written for a version keeps working with every later agentyard that speaks
// that version, so within one:
//
//   - a method, a field or a notification is never removed, renamed or
//     given another type, and a param never becomes required;
//   - new ones may be added: both sides ignore what they don't know;
//   - what a string may be (a state, a task's status, an error's kind) may
//     grow: an app shows one it doesn't know as it is.
//
// testdata/v1.txt holds what's promised, and a test keeps this to it. The
// types are this package's own for that reason: the daemon's change freely.
package clientapi

import "time"

// The protocol versions this agentyard speaks.
const (
	MinVersion = 1
	MaxVersion = 1
)

// Methods, app → agentyard. Each is a request with an answer. hello is the
// first.
const (
	MethodHello = "hello" // HelloParams → Hello

	MethodWatch   = "state.watch"   // → State, then a state notification each time it changes
	MethodState   = "state.get"     // → State
	MethodEvents  = "events.watch"  // → {}, then an event notification for each step
	MethodStart   = "agent.start"   // AgentParams → {}
	MethodStop    = "agent.stop"    // AgentParams → {}
	MethodRestart = "agent.restart" // AgentParams → {}
	MethodAdd     = "agent.add"     // AddParams → Added
	MethodRemove  = "agent.remove"  // RemoveParams → {}
	MethodFolders = "folders.list"  // FoldersParams → Folders
	MethodOptions = "agent.options" // OptionsParams → Options

	MethodTaskSend    = "task.send"     // SendParams → Task
	MethodTaskGet     = "task.get"      // TaskParams → Task
	MethodTaskAccept  = "task.accept"   // TaskParams → {}
	MethodTaskDefer   = "task.defer"    // TaskParams → {}
	MethodTaskSendNow = "task.send_now" // TaskParams → Sent
	MethodTaskApprove = "task.approve"  // TaskParams → {}
	MethodTaskDeny    = "task.deny"     // TaskParams → {}

	MethodTabs     = "tab.list"        // AgentParams → Tabs
	MethodTabOpen  = "tab.open"        // OpenTabParams → Tab
	MethodTabClose = "tab.close"       // TabParams → {}
	MethodAttach   = "terminal.attach" // AttachParams → Attached, then output and the rest
	MethodInput    = "terminal.input"  // InputParams → {}
	MethodAck      = "terminal.ack"    // AckParams → {}
	MethodResize   = "terminal.resize" // ResizeParams → {}
	MethodFocus    = "terminal.focus"  // FocusParams → {}
	MethodDetach   = "terminal.detach" // DetachParams → {}
)

// Notifications, agentyard → app.
const (
	NoteState   = "state"            // State
	NoteEvent   = "event"            // Event
	NoteOutput  = "terminal.output"  // Output
	NoteResized = "terminal.resized" // Resized
	NoteEnded   = "terminal.ended"   // Ended
)

// CodeFailed is the JSON-RPC code of an error that isn't about the message
// itself. The error's data is an ErrorData, whose kind says which.
const CodeFailed = -32000

// The kinds of error an app may want to tell apart. The message is for
// people, whatever the kind.
const (
	KindFailed     = "failed"      // it didn't work: the message says why
	KindVersion    = "version"     // no protocol version in common: ErrorData.Min and Max
	KindHello      = "hello_first" // the first message has to be hello
	KindNotRunning = "not_running" // the agent isn't running
	KindNoTerminal = "no_terminal" // no such terminal: it ended, or was detached
	KindBusy       = "busy"        // too much at once: wait for some answers
)

// ErrorData is an error's data.
type ErrorData struct {
	Kind string `json:"kind"`
	Min  int    `json:"min,omitempty"`
	Max  int    `json:"max,omitempty"`
}

// HelloParams opens a connection. Min and Max are the versions the app
// speaks; the highest that both do is used.
type HelloParams struct {
	Min     int    `json:"min"`
	Max     int    `json:"max"`
	Name    string `json:"name,omitempty"`    // the app's
	Version string `json:"version,omitempty"` // the app's
}

// Hello answers it.
type Hello struct {
	Protocol  int      `json:"protocol"`  // the version this connection speaks
	Agentyard string   `json:"agentyard"` // its version
	Computer  string   `json:"computer"`  // the computer's name
	Platform  string   `json:"platform"`  // such as linux/arm64
	ID        string   `json:"id"`        // of this agentyard: the same at each connection, by whatever address
	Methods   []string `json:"methods"`   // what it can be asked: an app hides what a server hasn't got
}

// State is everything an app's main screen shows, whole each time.
type State struct {
	Agents   []Agent   `json:"agents"` // in the user's order
	Tasks    []Task    `json:"tasks"`  // open and recent; a long message is cut (task.get has it whole)
	Machines []Machine `json:"machines"`
	Paused   bool      `json:"paused"` // delivery of every task is held
	// Running: agentyard runs there. If not, the user stopped it or it's
	// starting: the agents are listed, and starting one starts it too.
	Running bool `json:"running"`
	// Problem is why some of this couldn't be read, in words.
	Problem string `json:"problem,omitempty"`
}

// Agent is one agent. Address names it in every call.
type Agent struct {
	Address     string `json:"address"`
	Name        string `json:"name"`
	Machine     string `json:"machine,omitempty"` // "": the computer connected to
	Parent      string `json:"parent,omitempty"`  // a subagent's: the address of the agent it's one of
	Kind        string `json:"kind"`              // project, scratch, orchestrator or worker
	Path        string `json:"path,omitempty"`    // its folder there
	Description string `json:"description,omitempty"`
	Harness     string `json:"harness"`
	Model       string `json:"model,omitempty"`

	State   string `json:"state"`            // stopped, building, starting, idle, waiting, working, blocked, error, unknown
	Reason  string `json:"reason,omitempty"` // why, as a word
	Error   string `json:"error,omitempty"`  // what went wrong, in words
	Running bool   `json:"running"`          // it has terminals to attach to
	// NeedsYou: it waits for a person, at a prompt or with a task to accept
	// or approve.
	NeedsYou bool `json:"needs_you"`
	// Changed: its settings changed since it started; a restart applies them.
	Changed bool     `json:"changed,omitempty"`
	Changes []string `json:"changes,omitempty"`
	Task    string   `json:"task,omitempty"` // the task it works on
	Queued  int      `json:"queued,omitempty"`
	// Awaits: it's waiting for this many of its subagents.
	Awaits int `json:"awaits,omitempty"`
	// Silent: it's at work, and has said nothing since then for so long that
	// it may be stuck.
	Silent *Silent `json:"silent,omitempty"`
	// Reserved are the files it's changing, which the others in its folder
	// leave alone.
	Reserved []Reserved `json:"reserved,omitempty"`
	// Instances is how many tasks a subagent works on at once, if more than one,
	// and Working how many it does. Each further one that runs is an agent of
	// its own, whose InstanceOf is the subagent: tasks are sent to that.
	Instances  int      `json:"instances,omitempty"`
	Working    int      `json:"instances_working,omitempty"`
	InstanceOf string   `json:"instance_of,omitempty"`
	Peers      []string `json:"peers,omitempty"` // whom it may send tasks to
}

// Silent is since when an agent has said nothing, and the tool it was in then,
// if that's known.
type Silent struct {
	Since time.Time `json:"since"`
	Tool  string    `json:"tool,omitempty"`
}

// Reserved is a file or folder: a path in the agent's folder, or a full one.
type Reserved struct {
	Path  string    `json:"path"`
	Why   string    `json:"why,omitempty"`
	Since time.Time `json:"since"`
}

// Machine is another computer linked to the one connected to.
type Machine struct {
	Name  string `json:"name"`
	Up    bool   `json:"up"`
	Error string `json:"error,omitempty"`
}

// Task is a message to an agent, and its reply.
type Task struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	From    string `json:"from"`
	To      string `json:"to"`
	Message string `json:"message,omitempty"`
	Reply   string `json:"reply,omitempty"`
	Error   string `json:"error,omitempty"`
	// Held is why it isn't delivered yet: approval, accept, deferred or
	// paused. approval is answered with task.approve or task.deny, accept
	// with task.accept or task.defer.
	Held string `json:"held,omitempty"`
	// Queued: its "message" or its "reply" still waits to be typed into its
	// agent. task.send_now sends it whatever that agent is doing.
	Queued string `json:"queued,omitempty"`
	// ShowFirst: approving it approves what its message says of a project's
	// settings, so the app must show the whole message before.
	ShowFirst bool `json:"show_first,omitempty"`
	// Check is how the checks agentyard ran of the finished work went:
	// running, passed, fixing (failed, and being fixed), failed or not_run.
	// CheckNote has a line for each project.
	Check      string   `json:"check,omitempty"`
	CheckNote  string   `json:"check_note,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Files      []string `json:"files,omitempty"`
	Tests      string   `json:"tests,omitempty"`
	Deviations string   `json:"deviations,omitempty"`
	Breaking   string   `json:"breaking,omitempty"`
	Created    string   `json:"created,omitempty"` // RFC 3339, in State only
	Updated    string   `json:"updated,omitempty"`
}

// Event is a step of something under way: an agent's start, a download.
type Event struct {
	Time    time.Time `json:"time"`
	Agent   string    `json:"agent"`
	Step    string    `json:"step"`
	Status  string    `json:"status"` // start, ok, fail, info or skip
	Message string    `json:"message"`
	Done    int64     `json:"done,omitempty"`  // of a download, in bytes
	Total   int64     `json:"total,omitempty"` // 0: not known
}

// AgentParams names an agent.
type AgentParams struct {
	Agent string `json:"agent"`
}

// AddParams is a new agent. What's empty is agentyard's to choose.
type AddParams struct {
	Kind        string `json:"kind,omitempty"` // project (the default), or with no folder scratch or orchestrator
	Path        string `json:"path"`           // a project's folder: absolute, or from ~/
	Machine     string `json:"machine,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Harness     string `json:"harness,omitempty"`
	Model       string `json:"model,omitempty"`
	Isolation   string `json:"isolation,omitempty"`
	// Coordinates are the agents a new orchestrator manages.
	Coordinates []string `json:"coordinates,omitempty"`
}

// Added is the address it got.
type Added struct {
	Agent string `json:"agent"`
}

// RemoveParams takes an agent off the list, stopped. Purge also deletes its
// sandbox, logins and history, for good. Its folder is never touched.
type RemoveParams struct {
	Agent string `json:"agent"`
	Purge bool   `json:"purge,omitempty"`
}

// FoldersParams names a folder ("": the user's home).
type FoldersParams struct {
	Path    string `json:"path,omitempty"`
	Machine string `json:"machine,omitempty"`
}

// Folders is a folder's subfolders, to pick a project from.
type Folders struct {
	Path    string   `json:"path"`
	Parent  string   `json:"parent,omitempty"` // "" at the top
	Git     bool     `json:"git"`
	Folders []Folder `json:"folders"`
}

// Folder is one of them.
type Folder struct {
	Name string `json:"name"`
	Git  bool   `json:"git"`
}

// OptionsParams names a machine ("": the one connected to).
type OptionsParams struct {
	Machine string `json:"machine,omitempty"`
}

// Options are the choices for a new agent there.
type Options struct {
	Harnesses  []Choice `json:"harnesses"`
	Isolations []Choice `json:"isolations"`
}

// Choice is one of them. ID is what agent.add takes.
type Choice struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Detail    string `json:"detail,omitempty"`
	Default   bool   `json:"default,omitempty"`
	Available bool   `json:"available"`
	Why       string `json:"why,omitempty"` // why it isn't
}

// SendParams is a task from the user.
type SendParams struct {
	To      string `json:"to"`
	Message string `json:"message"`
}

// Sent is a queued message sent now. Note says what it still waits for (a
// question in its agent's window, a start), or what the agent does with it.
type Sent struct {
	Note string `json:"note,omitempty"`
}

// TaskParams names a task.
type TaskParams struct {
	Task string `json:"task"`
}

// Tabs are a running agent's, its own first.
type Tabs struct {
	Tabs []Tab `json:"tabs"`
}

// Tab is one terminal of an agent's.
type Tab struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Agent bool   `json:"agent"` // the agent's own, where its harness runs
}

// OpenTabParams opens a tab beside the agent's own, in its sandbox and
// folder: a login shell, or a command (its argv).
type OpenTabParams struct {
	Agent   string   `json:"agent"`
	Command []string `json:"command,omitempty"`
	Label   string   `json:"label,omitempty"`
}

// TabParams names a tab, by its id.
type TabParams struct {
	Agent string `json:"agent"`
	Tab   string `json:"tab"`
}

// AttachParams shows a tab's terminal. A terminal has one size, that of the
// app that took it last: with ReadOnly the app leaves it, and gets a
// terminal.resized with the size the output is laid out for.
type AttachParams struct {
	Agent string `json:"agent"`
	Tab   string `json:"tab,omitempty"` // "": the agent's own
	Cols  int    `json:"cols"`
	Rows  int    `json:"rows"`
	// ReadOnly only watches: no typing, and the size stays another's.
	ReadOnly bool `json:"read_only,omitempty"`
	// History is how many lines from before are sent first (0: agentyard's
	// own choice).
	History int `json:"history,omitempty"`
	// Window is how many bytes of output may be sent that the app hasn't
	// acknowledged (terminal.ack). 0: no limit, and no acks needed. With
	// one, output that a slow connection can't keep up with is skipped, and
	// the screen sent anew, rather than shown late.
	Window int `json:"window,omitempty"`
}

// Attached names the terminal in what follows.
type Attached struct {
	Terminal string `json:"terminal"`
	Tab      string `json:"tab"`
}

// Output is what the terminal shows next, for a VT emulator (xterm-256color).
type Output struct {
	Terminal string `json:"terminal"`
	Data     []byte `json:"data"` // base64
}

// Resized is the size of the terminal from here on.
type Resized struct {
	Terminal string `json:"terminal"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
}

// Ended is the last of a terminal.
type Ended struct {
	Terminal string `json:"terminal"`
	Reason   string `json:"reason"` // in words
	// Closed: the tab is gone. Otherwise attaching again may work.
	Closed bool `json:"closed"`
}

// InputParams is typed into the terminal: a key as a terminal sends it.
type InputParams struct {
	Terminal string `json:"terminal"`
	Data     []byte `json:"data"` // base64
}

// AckParams says that so many bytes of output more were shown.
type AckParams struct {
	Terminal string `json:"terminal"`
	Bytes    int    `json:"bytes"`
}

// ResizeParams gives the terminal the app's size.
type ResizeParams struct {
	Terminal string `json:"terminal"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
}

// FocusParams says whether the user looks at the terminal. While they do, a
// task isn't typed into an agent's own over what they're writing, and the
// terminal has this app's size. An attached terminal starts in focus.
type FocusParams struct {
	Terminal string `json:"terminal"`
	Focused  bool   `json:"focused"`
}

// DetachParams ends the attachment. What runs in the terminal goes on.
type DetachParams struct {
	Terminal string `json:"terminal"`
}
