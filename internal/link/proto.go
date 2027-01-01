// Package link is the daemon-to-daemon link between agentyard hosts (PLAN.md
// §7 "the link protocol", spike P7): newline-delimited JSON-RPC
// 2.0 (internal/wire framing) over `ssh <host> agentyard link --stdio`,
// which is a stateless byte pump into that host's daemon.
//
// The link is symmetric: both daemons run this package, and either may
// send any method. The only difference is who dialled.
//
//   - hello is the dialer's first request: proto, host_id (stable per
//     agentyard home), incarnation (random per daemon start) and the name
//     the dialer goes by in the mesh. The newest hello from a host replaces
//     its older session.
//   - cards is a snapshot of the agent cards each side shares, sent after
//     every hello; card notifications carry versioned changes, and a gap
//     asks for a new snapshot (cards.get).
//   - task, cancel, reply and kill are durable: requests with idempotency
//     keys whose response is the ack. They go through a journaled, ordered
//     outbox per peer (in the daemon's SQLite database), at most Window in
//     flight, and everything unacked is resent on each new session. The
//     receiver journals the key with its answer before acking, and answers
//     a duplicate from the journal.
//   - progress and card are best effort: sent on the current session,
//     dropped while the link is down.
//   - ping runs both ways; a session is dead when no byte has arrived for
//     Keepalive × Misses (bytes, not whole messages: a big line that takes
//     seconds to arrive must not look like a dead link).
package link

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

// Proto is the link protocol version; MinProto the oldest one this side
// still speaks.
const (
	Proto    = 1
	MinProto = 1
)

// Methods.
const (
	MethodHello     = "hello"      // request, dialer → dialee, first on every connection
	MethodPing      = "ping"       // request, both ways
	MethodCards     = "cards"      // request (acked), both ways: the full set of shared cards
	MethodCardsGet  = "cards.get"  // request → Cards: ask for a snapshot (after a version gap)
	MethodCard      = "card"       // notification: one card changed
	MethodTask      = "task"       // durable request
	MethodCancel    = "cancel"     // durable request
	MethodReply     = "reply"      // durable request, owner → sender
	MethodKill      = "kill"       // durable request: agentyard kill of a trace that crossed the link
	MethodProgress  = "progress"   // notification, owner → sender: best effort
	MethodSteps     = "steps"      // notification, to the dialer only: one of our agents' start steps, best effort
	MethodControl   = "control"    // request, from the dialer only: open or shell an agent's session here
	MethodLinkError = "link_error" // notification from `link --stdio` itself: no daemon on this host
	MethodLogin     = "login"      // request, to the dialer only: a login of its, or an agent's API key kept there (forward_login)
	MethodBrowse    = "browse"     // request, to the dialer only: its app does an agent's browser tool
	MethodForwards  = "forwards"   // request, from the dialer only: whether it forwards its logins here
)

// Error codes. Busy and HelloFirst are retryable: an outbox never drops a
// message for them. Every other error is permanent: the item leaves the
// outbox and its sender is told.
const (
	CodeBusy        = -32001
	CodeHelloFirst  = -32002
	CodeUnknownHost = -32003 // hello refused: the dialer isn't under hosts: here
	CodeRefused     = -32004 // ACL, guardrail, unknown agent
	CodeTooLarge    = -32005
	CodeNoApp       = -32006 // browse: no app that could is open there
)

// Retryable reports whether an error answer leaves the message queued.
func Retryable(e *wire.Error) bool {
	return e != nil && (e.Code == CodeBusy || e.Code == CodeHelloFirst)
}

// Refused builds a permanent refusal.
func Refused(format string, args ...any) *wire.Error {
	return &wire.Error{Code: CodeRefused, Message: sprintf(format, args...)}
}

// Hello opens a session.
type Hello struct {
	Proto       int    `json:"proto"`
	MinProto    int    `json:"min_proto"`
	HostID      string `json:"host_id"`
	Incarnation string `json:"incarnation"`
	Name        string `json:"name"`         // the dialer's name in the mesh (its self:)
	As          string `json:"as,omitempty"` // what the dialer calls the dialee (diagnostic)
	// Computer is the dialer's id (config.ID), which tells it from another
	// computer of the same name; HostID is its database's.
	Computer string `json:"computer,omitempty"`
	Build
}

// Build is the agentyard a daemon runs, as its hello says (empty from one
// older than this): the other side shows it, and says when it isn't the
// build its app would install there.
type Build struct {
	ID       string `json:"build,omitempty"`    // update.BuildID: its binary's hash
	Version  string `json:"version,omitempty"`  // its version stamp (a build date)
	Platform string `json:"platform,omitempty"` // GOOS/GOARCH
}

// HelloResult answers it.
type HelloResult struct {
	Proto       int    `json:"proto"`
	HostID      string `json:"host_id"`
	Incarnation string `json:"incarnation"`
	Name        string `json:"name"`
	Superseded  bool   `json:"superseded"` // an older session from the same host was closed
	Build
}

// Trace is a trace id where it was made: ID as its home host names it
// (tr-3), Origin that host's host_id. Each side turns it into its own
// form: tr-3 for its own traces, tr-3@devbox for another host's.
type Trace struct {
	ID     string `json:"id"`
	Origin string `json:"origin"`
	Local  string `json:"-"` // this side's form, filled in by the Manager
}

// TaskRef is the task a card's agent works on: ID as its owner names it,
// and, for a task that came over a link, where it came from.
type TaskRef struct {
	ID       string `json:"id"`
	Origin   string `json:"origin,omitempty"`    // host_id of the sender's host
	OriginID string `json:"origin_id,omitempty"` // the sender's id for it
	// OriginHost is, on the sending side, the host name the task came
	// from ("" for a local task); the Manager turns it into Origin.
	OriginHost string `json:"-"`
	// Local is, on the receiving side, this side's form of the task: our
	// own id when the task is ours, else id@host.
	Local string `json:"-"`
}

// Inbox counts what waits for an agent.
type Inbox struct {
	Queued           int `json:"queued"`
	AwaitingAccept   int `json:"awaiting_accept"`
	AwaitingApproval int `json:"awaiting_approval"`
}

// Card is one agent as its host shares it: name is local to the sender; the
// receiver adds @host.
type Card struct {
	Name             string     `json:"name"`
	Kind             string     `json:"kind"`
	Description      string     `json:"description,omitempty"`
	Harness          string     `json:"harness"`
	Model            string     `json:"model,omitempty"`
	Lifecycle        string     `json:"lifecycle,omitempty"`
	Inbound          string     `json:"inbound,omitempty"`
	ApprovalRequired bool       `json:"approval_required"`
	Path             string     `json:"path,omitempty"`
	RexSession       string     `json:"rex_session,omitempty"`
	State            string     `json:"state"`
	StateReason      string     `json:"state_reason,omitempty"`
	StartError       string     `json:"start_error,omitempty"`
	Held             []string   `json:"held,omitempty"`
	OwnLogin         bool       `json:"own_login,omitempty"`
	SignIn           string     `json:"sign_in,omitempty"`
	LoginEnded       string     `json:"login_ended,omitempty"`
	Update           string     `json:"update,omitempty"`
	Stale            *bool      `json:"stale,omitempty"`
	Inbox            *Inbox     `json:"inbox,omitempty"`
	Task             *TaskRef   `json:"task,omitempty"`
	Trace            *Trace     `json:"trace,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
	Peers            *CardPeers `json:"peers,omitempty"` // nil from an older agentyard
	// Subs are its subagents' cards (Name: "web/review"), in here so that an
	// older agentyard doesn't take them for agents of their own.
	Subs []Card `json:"subs,omitempty"`
	// Awaits and Instances: registry.Card's. An instance's own card has the
	// Name "web/review#2", which an older agentyard leaves out.
	Awaits    int `json:"awaits,omitempty"`
	Instances int `json:"instances,omitempty"`
}

// CardPeers is whom an agent may exchange tasks with, by its own host's
// mesh.yaml: names of the receiver's agents, and for the receiver that is
// the host's own user, of the host's (Here; Owner says it's told).
type CardPeers struct {
	From  []string `json:"from"`
	To    []string `json:"to"`
	Here  []string `json:"here,omitempty"`
	Owner bool     `json:"owner,omitempty"`
}

// Cards is a snapshot (MethodCards, and cards.get's answer).
type Cards struct {
	Incarnation string `json:"incarnation"`
	Version     int64  `json:"version"`
	Cards       []Card `json:"cards"`
	// Agents are all the host's own agents, also one whose settings don't
	// resolve and which has no card: for the host's own user only (null:
	// not said).
	Agents []string `json:"agents"`
}

// CardChange is one change (MethodCard).
type CardChange struct {
	Incarnation string `json:"incarnation"`
	Version     int64  `json:"version"`
	Card        Card   `json:"card"`
}

// TaskParams is a delegated task. Key is "task:<task_id>".
type TaskParams struct {
	Key    string `json:"key"`
	TaskID string `json:"task_id"` // the sender's id
	From   string `json:"from"`    // the sending agent, local to the sender
	To     string `json:"to"`      // the target agent, local to the receiver
	Text   string `json:"text"`
	Trace  Trace  `json:"trace"`
	Hop    int    `json:"hop"`
	// TraceTasks is how many tasks the trace has at the sender, this one
	// included: the receiver counts from at least that, so
	// max_tasks_per_trace holds across hosts.
	TraceTasks int       `json:"trace_tasks"`
	ToolUseID  string    `json:"tool_use_id,omitempty"`
	Created    time.Time `json:"created"`
}

// TaskAck accepts a task: the receiver's own id for it and its status.
type TaskAck struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Dup    bool   `json:"dup,omitempty"`
}

// CancelParams cancels a task the sender sent. Key is "cancel:<task_id>".
type CancelParams struct {
	Key    string `json:"key"`
	TaskID string `json:"task_id"` // the sender's id
	Why    string `json:"why"`
}

// ReplyParams closes a task: the owner tells its sender how it ended. Key
// is "reply:<task_id>".
type ReplyParams struct {
	Key        string          `json:"key"`
	TaskID     string          `json:"task_id"`   // the sender's id
	RemoteID   string          `json:"remote_id"` // the owner's id
	Status     string          `json:"status"`    // completed, failed or canceled
	Summary    string          `json:"summary,omitempty"`
	Artifacts  *wire.Artifacts `json:"artifacts,omitempty"`
	Error      string          `json:"error,omitempty"`
	TraceTasks int             `json:"trace_tasks"`
}

// KillParams is agentyard kill of a trace that crossed the link. Key is
// "kill:<random>".
type KillParams struct {
	Key   string `json:"key"`
	Trace Trace  `json:"trace"`
}

// ProgressParams is the owner's view of a task, for its waiting sender.
type ProgressParams struct {
	TaskID  string `json:"task_id"` // the sender's id
	Status  string `json:"status"`  // the task's status at its owner
	Message string `json:"message"`
}

// StepParams is a step in bringing one of the sender's agents up (or
// building its template): what the app shows while it starts. It goes
// to the host that dials the sender, whose user owns the agents there.
type StepParams struct {
	Agent     string    `json:"agent"` // its name on the sending host
	Time      time.Time `json:"time"`
	Op        string    `json:"op"`
	Step      string    `json:"step"`
	Status    string    `json:"status"`
	Msg       string    `json:"msg"`
	ElapsedMS int64     `json:"elapsed_ms,omitempty"`
	// Bytes is a download's progress (progress.Event.Bytes), on its
	// ticks only. Added later: an older host leaves it out, and an older
	// dialer ignores it.
	Bytes *StepBytes `json:"bytes,omitempty"`
	// Of a step that failed or warns: what to do about it, and the state's
	// reason (progress.DetailHint, "reason"). Msg has the error in the
	// user's words; the whole of it, which may be a screenful, stays in the
	// sender's log. Added later, as Bytes was.
	Hint   string `json:"hint,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// StepBytes is progress.Bytes on the wire: done of total bytes, total 0
// when not known.
type StepBytes struct {
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// ControlParams asks the dialee's daemon to act on one of its agents for
// the dialer's user: open its session, or a shell in it.
type ControlParams struct {
	Method string          `json:"method"` // open | shell
	Params json.RawMessage `json:"params,omitempty"`
}

// LoginParams asks the dialer for its login of a harness, for a host with
// none of its own (hosts.<host>.forward_login there).
type LoginParams struct {
	Harness string `json:"harness"`
	// Account is which one, for a harness that keeps one per account
	// (harness.HostLogin.Accounts); List asks for their list instead.
	Account string `json:"account,omitempty"`
	List    bool   `json:"list,omitempty"`
	// Agent asks for the API key kept there for this agent of the asking
	// host (auth: api_key: machine:<dialer>) instead of the login.
	Agent string `json:"agent,omitempty"`
	// Any: the asker reads LoginResult.Meta, so it can use a login of any
	// kind. One from before that knows a sign-in only.
	Any bool `json:"any,omitempty"`
}

// ForwardsParams say whether the dialer forwards its logins to this host.
// With no, the copies it has of them are deleted.
type ForwardsParams struct {
	On bool `json:"on"`
}

// LoginResult is an access token or key and when it expires: never a
// refresh token, which stays on the machine that has the login (two
// machines renewing one would sign the user out).
type LoginResult struct {
	AccessToken string `json:"access_token,omitempty"`
	// Meta are the login's non-secret fields (what kind it is, its account
	// and plan), for LoginParams.Any; Accounts the answer to List.
	Meta      *harness.LoginMeta  `json:"meta,omitempty"`
	Accounts  []harness.LoginMeta `json:"accounts,omitempty"`
	ExpiresAt int64               `json:"expires_at,omitempty"` // epoch ms
	// The same, for an asker that doesn't read Meta.
	Scopes           []string `json:"scopes,omitempty"`
	SubscriptionType string   `json:"subscription_type,omitempty"`
	RateLimitTier    string   `json:"rate_limit_tier,omitempty"`
}

// String never shows the token.
func (r LoginResult) String() string {
	return fmt.Sprintf("forwarded login (token redacted, %d chars)", len(r.AccessToken))
}

// LinkErrorParams is what `link --stdio` prints when it can't reach a
// daemon.
type LinkErrorParams struct {
	Message string `json:"message"`
}
