// Package wire is the guest ↔ host protocol: newline-delimited JSON-RPC 2.0
// over a Unix stream socket (PLAN.md §4.1).
//
// The host socket is ~/.agentyard/agents/<name>.sock, bridged into the VM at
// /run/agentyard.sock with smolvm --mount-socket. Rules every side follows:
//
//   - The agent is the socket. The broker identifies a peer only by the socket
//     a connection arrived on. Any agent_hint in a payload is diagnostic and is
//     never trusted.
//   - Every connection starts with a hello request. Inside the VM connect()
//     succeeds even when no broker is listening, so only the hello's answer
//     proves a broker is there.
//   - Hooks are acked requests, never bare notifications: a notification sent
//     while the broker is down is lost silently (P3). The guest spools a hook
//     whose ack didn't arrive and replays it, flagged Replayed, on the next
//     connection that gets a hello answer.
//   - The host timestamps every message on receipt. Guest clocks start hundreds
//     of milliseconds off and get stepped later, so SentNs is for display only.
//   - Long calls get progress notifications (host → guest) and may be
//     cancelled with a cancel notification (guest → host). The broker owns a
//     delegated task independently of the connection waiting on it: a dropped
//     connection never aborts the task.
//
// One message per line: a writer marshals the whole message and writes it in a
// single Write ending in '\n'. JSON never contains a raw newline, so a line is
// always exactly one message.
package wire

import (
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/harness"
)

// Proto is the protocol version exchanged in hello.
const Proto = 1

// Methods. The a2a_* tool names double as wire methods for now. PLAN.md §4.2
// says method names follow current A2A (SendMessage, GetTask, CancelTask) once
// an HTTP transport exists.
const (
	MethodHello    = "hello"    // request, guest → host, first on every connection
	MethodHook     = "hook"     // request, guest → host, acked with HookResult
	MethodPing     = "ping"     // request, guest → host (latency checks)
	MethodProgress = "progress" // notification, host → guest, for a pending request
	MethodCancel   = "cancel"   // notification, guest → host: the caller gave up on a request

	MethodToolFailed = "tool_failed" // notification, guest → host: a tool call of the agent's failed

	// MethodShellStart asks for the agent's own start commands (request,
	// guest → host): agentyard guest shell and launch run them.
	MethodShellStart = "shell_start"

	MethodListPeers  = "a2a_list_peers"
	MethodSendTask   = "a2a_send_task"
	MethodGetTask    = "a2a_get_task"
	MethodCheckInbox = "a2a_check_inbox"
	MethodReply      = "a2a_reply"
	MethodCancelTask = "a2a_cancel_task"
)

// Standard JSON-RPC 2.0 error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternal       = -32603
)

// Message is one JSON-RPC 2.0 message: a request (ID and Method), a
// notification (Method, no ID) or a response (ID and Result or Error).
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// IsRequest reports whether m is a request (expects a response).
func (m *Message) IsRequest() bool { return m.Method != "" && hasID(m.ID) }

// IsNotification reports whether m is a notification (no response).
func (m *Message) IsNotification() bool { return m.Method != "" && !hasID(m.ID) }

// IsResponse reports whether m answers a request.
func (m *Message) IsResponse() bool { return m.Method == "" && (m.Result != nil || m.Error != nil) }

func hasID(id json.RawMessage) bool { return len(id) > 0 && string(id) != "null" }

// DecodeParams unmarshals m.Params into v. A failure is an InvalidParams
// *Error, ready to send back.
func (m *Message) DecodeParams(v any) error {
	if len(m.Params) == 0 {
		return nil
	}
	if err := json.Unmarshal(m.Params, v); err != nil {
		return &Error{Code: CodeInvalidParams, Message: fmt.Sprintf("invalid params for %s: %v", m.Method, err)}
	}
	return nil
}

// DecodeResult returns m.Error if the response is an error, and otherwise
// unmarshals m.Result into v.
func (m *Message) DecodeResult(v any) error {
	if m.Error != nil {
		return m.Error
	}
	if len(m.Result) == 0 || v == nil {
		return nil
	}
	return json.Unmarshal(m.Result, v)
}

// Error is a JSON-RPC error object. It implements error.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message) }

// NewRequest builds a request. id is marshalled as given (a number or string).
func NewRequest(id any, method string, params any) (*Message, error) {
	rawID, err := json.Marshal(id)
	if err != nil {
		return nil, fmt.Errorf("wire: request id: %w", err)
	}
	p, err := marshalOpt(params)
	if err != nil {
		return nil, fmt.Errorf("wire: %s params: %w", method, err)
	}
	return &Message{JSONRPC: "2.0", ID: rawID, Method: method, Params: p}, nil
}

// NewNotification builds a notification.
func NewNotification(method string, params any) (*Message, error) {
	p, err := marshalOpt(params)
	if err != nil {
		return nil, fmt.Errorf("wire: %s params: %w", method, err)
	}
	return &Message{JSONRPC: "2.0", Method: method, Params: p}, nil
}

// NewResult builds a success response to the request with id. A nil result
// is sent as null, since a response must carry result or error.
func NewResult(id json.RawMessage, result any) (*Message, error) {
	r, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("wire: result: %w", err)
	}
	return &Message{JSONRPC: "2.0", ID: idOrNull(id), Result: r}, nil
}

// NewError builds an error response. id may be nil (sent as null) when the
// request couldn't be read, e.g. a parse error.
func NewError(id json.RawMessage, e *Error) *Message {
	return &Message{JSONRPC: "2.0", ID: idOrNull(id), Error: e}
}

func idOrNull(id json.RawMessage) json.RawMessage {
	if len(id) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func marshalOpt(v any) (json.RawMessage, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

// Hello roles.
const (
	RoleHook = "hook" // a hook relay: one connection per hook run
	RoleMCP  = "mcp"  // the guest MCP shim: one long-lived connection, redialled on failure

	RoleShell = "shell" // a shell or harness starting
)

// ShellStartResult answers MethodShellStart: the commands as the user wrote
// them, for the shell they're run in ("" for none).
type ShellStartResult struct {
	Commands string `json:"commands,omitempty"`
}

// HelloParams opens every connection.
type HelloParams struct {
	Proto     int    `json:"proto"`
	Role      string `json:"role,omitempty"`
	AgentHint string `json:"agent_hint,omitempty"` // which of the agents in the sandbox: the socket's own, or a subagent of its
	// Tools are the names of those an MCP server offers (none from one of
	// before this was asked).
	Tools []string `json:"tools,omitempty"`
}

// ToolFailedParams say which tool, and what the agent was told.
type ToolFailedParams struct {
	Tool     string `json:"tool"`
	Error    string `json:"error"`
	Answered bool   `json:"answered,omitempty"` // the error is the broker's own
}

// HelloResult names the agent the broker attributes this socket to.
type HelloResult struct {
	Agent string `json:"agent"`
	Proto int    `json:"proto"`
}

// HookParams carries one Claude Code hook. Input is the hook's stdin JSON
// (or a JSON string when stdin wasn't JSON).
type HookParams struct {
	AgentHint string `json:"agent_hint,omitempty"` // diagnostic only, never trusted
	// Event is the hook's name as the audit log shows it.
	Event  string `json:"event"`
	SentNs int64  `json:"sent_ns,omitempty"` // guest clock, display only
	// Events are what the hook means, translated in the guest by the
	// harness's adapter. With none (a guest from before them), Event and
	// Input are the old dialect: Claude Code's event names and hook stdin
	// (harness.OldDialect).
	Events []harness.Event `json:"events,omitempty"`
	// Input is the hook's own JSON input, for the old dialect.
	Input    json.RawMessage `json:"input,omitempty"`
	Replayed bool            `json:"replayed,omitempty"` // sent from the guest spool after a failed ack
	// TTY is the hook's controlling terminal inside the guest (e.g.
	// /dev/pts/0): the harness's pty, where agentyard's badge records are
	// written (§3 "Badges"). Empty when there is none. Like everything the
	// guest says about itself, it's a hint, not identity.
	TTY string `json:"tty,omitempty"`
	// Harness is whose hook it is (the guest's --harness; "" for the
	// default harness).
	Harness string `json:"harness,omitempty"`
}

// HookResult acks a hook. For SessionStart, Stdout is the peer brief, which
// the relay prints (as its harness takes it) into the session context.
type HookResult struct {
	Stdout string `json:"stdout,omitempty"`
	// Instructions are the spec's instructions, for harnesses that take
	// them through the SessionStart hook rather than a file (agy's
	// injectSteps; Context.InstructionsByHook). Empty for the others.
	Instructions string `json:"instructions,omitempty"`
}

// ProgressParams reports on a pending request (host → guest). ID is the
// request's id. The first progress for a2a_send_task carries TaskID.
type ProgressParams struct {
	ID       json.RawMessage `json:"id"`
	Progress float64         `json:"progress"`
	Total    float64         `json:"total,omitempty"`
	Message  string          `json:"message,omitempty"`
	TaskID   string          `json:"task_id,omitempty"`
}

// CancelParams says the guest gave up waiting on request ID. Cancelling a
// wait never cancels the delegated task (that's a2a_cancel_task).
type CancelParams struct {
	ID json.RawMessage `json:"id"`
}

// PingParams and PingResult measure round trips.
type PingParams struct {
	SentNs int64 `json:"sent_ns"`
}

type PingResult struct {
	Agent      string `json:"agent"`
	HostRecvNs int64  `json:"host_recv_ns"`
}

// SpoolName is the file in an agent's state dir where its hooks wait that no
// daemon took, and SpoolLate what ends the name of the folder beside it for
// those that couldn't wait for the file.
const (
	SpoolName = "agentyard-spool.jsonl"
	SpoolLate = ".late"
)
