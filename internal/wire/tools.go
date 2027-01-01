package wire

// Params and results of the a2a_* tools (PLAN.md §4.2). The guest MCP
// server passes these through unchanged; the broker does all the work.

// CodeToolError is a tool-level failure the model should read and act on
// (an unknown peer, a guardrail, a task that isn't yours).
const CodeToolError = -32000

// SendTaskParams is a2a_send_task.
type SendTaskParams struct {
	Peer    string `json:"peer"`
	Message string `json:"message"`
	// Wait for the reply in the call (default true). False returns the
	// task id at once, and the reply is typed in later.
	Wait *bool `json:"wait,omitempty"`
	// Timeout caps the wait, in seconds (default 1800, at most 3600).
	Timeout   int    `json:"timeout,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"` // the harness's (Context.ToolUseMeta), for the audit trail
}

// TaskIDParams names a task (a2a_get_task, a2a_cancel_task).
type TaskIDParams struct {
	TaskID    string `json:"task_id,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
}

// ReplyParams is a2a_reply.
type ReplyParams struct {
	TaskID    string     `json:"task_id"`
	Summary   string     `json:"summary"`
	Artifacts *Artifacts `json:"artifacts,omitempty"`
	ToolUseID string     `json:"tool_use_id,omitempty"`
}

// Artifacts is what a reply carries besides its summary.
type Artifacts struct {
	Files  []string `json:"files,omitempty"`
	Commit string   `json:"commit,omitempty"`
	Branch string   `json:"branch,omitempty"`
	Tests  string   `json:"tests,omitempty"`
	// Deviations is what was done differently from what was asked.
	Deviations string `json:"deviations,omitempty"`
	// Breaking describes contract changes ("" = none).
	Breaking string `json:"breaking,omitempty"`
}

// CheckSender is who a task that tells of a failed check comes from. No agent
// can have the name: agent names have no spaces.
const CheckSender = "agentyard check"

// Task.Check: how the combined check went.
const (
	CheckRunning = "running"
	CheckPassed  = "passed"
	CheckFixing  = "fixing" // it failed, and the agent that asked was told
	CheckFailed  = "failed" // it still does, and it's left to the user
	CheckNotRun  = "not_run"
)

// Task statuses.
const (
	TaskSubmitted        = "submitted"         // queued for delivery to the peer
	TaskAwaitingApproval = "awaiting_approval" // the peer has approval_required: waits for agentyard approve
	TaskWorking          = "working"           // delivered: the peer is on it
	TaskCompleted        = "completed"
	TaskCanceled         = "canceled"
	TaskFailed           = "failed"
)

// Task is a task as a tool returns it.
type Task struct {
	TaskID    string     `json:"task_id"`
	Status    string     `json:"status"`
	From      string     `json:"from"`
	To        string     `json:"to"`
	Instance  int        `json:"instance,omitempty"` // which of To's instances has it, from the second on
	Message   string     `json:"message,omitempty"`
	Summary   string     `json:"summary,omitempty"`
	Artifacts *Artifacts `json:"artifacts,omitempty"`
	Error     string     `json:"error,omitempty"`
	PeerState string     `json:"peer_state,omitempty"` // the peer's live state, while open
	Trace     string     `json:"trace,omitempty"`
	Hop       int        `json:"hop,omitempty"`
	ElapsedS  int        `json:"elapsed_s,omitempty"`
	Note      string     `json:"note,omitempty"` // what happens next, for the model
	// Held is why agentyard holds an undelivered task (agentyard status):
	// approval, accept, deferred or paused.
	Held string `json:"held,omitempty"`
	// Queued, in the user's task list only: its "message" or its "reply"
	// waits to be typed in, and the user can have it sent now.
	Queued string `json:"queued,omitempty"`
	// RepoAsks: approving it approves what Message shows of a repo spec, so
	// Message must be shown before.
	RepoAsks bool `json:"repo_asks,omitempty"`
	// Check is how the checks agentyard ran itself went, once all its sender
	// asked for was done (Check… below), and CheckNote what ran where, one
	// line for each project. "": none did.
	Check     string `json:"check,omitempty"`
	CheckNote string `json:"check_note,omitempty"`
	// Created and Updated (RFC 3339, UTC): in the task list only.
	Created string `json:"created,omitempty"`
	Updated string `json:"updated,omitempty"`
}

// OpenTasks lists a caller's open tasks: a2a_get_task with no or an
// unknown id.
type OpenTasks struct {
	Note  string `json:"note,omitempty"`
	Tasks []Task `json:"tasks"`
}

// Inbox is a2a_check_inbox: full bodies of tasks for the caller, and of
// replies to its tasks it hasn't read yet.
type Inbox struct {
	Tasks   []Task `json:"tasks"`
	Replies []Task `json:"replies"`
	Open    []Task `json:"open"` // tasks the caller sent that are still open
}

// ReplyResult acks a2a_reply.
type ReplyResult struct {
	OK          bool   `json:"ok"`
	TaskID      string `json:"task_id"`
	DeliveredTo string `json:"delivered_to"`
	// Note says what happens next, when it isn't simply delivered (an
	// ephemeral worker's reply waits for its commits to land).
	Note string `json:"note,omitempty"`
}
