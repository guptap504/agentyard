package wire

import "encoding/json"

// The agentyard_* tools: what an agent may do to agentyard itself besides
// sending tasks. Every agent may stop and restart itself and use its own
// tabs (SelfMethods), and run the subagents it has (MainMethods); an
// orchestrator gets the rest, for the projects it coordinates. The broker checks each call, and anything that can't be
// undone waits for the user's approval.
const (
	MethodStatus      = "agentyard_status"
	MethodStart       = "agentyard_start"
	MethodStop        = "agentyard_stop"
	MethodRestart     = "agentyard_restart"
	MethodAddAgent    = "agentyard_add_agent"
	MethodRemoveAgent = "agentyard_remove_agent"
	// MethodAddSubagent adds one: to the caller, or to one of an
	// orchestrator's projects. It never reaches more than its agent does, so
	// it needs no approval.
	MethodAddSubagent = "agentyard_add_subagent"
	MethodGetSettings = "agentyard_get_settings"
	MethodSetSettings = "agentyard_set_settings"
	MethodLink        = "agentyard_link"
	MethodUnlink      = "agentyard_unlink"
	MethodPause       = "agentyard_pause"
	MethodResume      = "agentyard_resume"
	MethodReadTab     = "agentyard_read_tab"
	MethodOpenTab     = "agentyard_open_tab"
	MethodCloseTab    = "agentyard_close_tab"
	MethodInspect     = "agentyard_inspect"
	MethodTasks       = "agentyard_tasks"
	MethodActivity    = "agentyard_activity"
	MethodMachine     = "agentyard_machine"
	MethodSetVersion  = "agentyard_set_version"

	// What add_agent and remove_agent were called until v0.12: a guest that
	// started before an update calls them, and so does a request that waited
	// for the user meanwhile.
	MethodAddProject    = "agentyard_add_project"
	MethodRemoveProject = "agentyard_remove_project"
)

// AdminMethods are the agentyard_* tools, in the order they're listed.
var AdminMethods = []string{
	MethodStatus, MethodInspect, MethodTasks, MethodActivity, MethodStart, MethodStop, MethodRestart, MethodAddAgent, MethodAddSubagent, MethodRemoveAgent,
	MethodGetSettings, MethodSetSettings, MethodLink, MethodUnlink, MethodPause, MethodResume,
	MethodSchedules, MethodSchedule, MethodUnschedule, MethodMachine, MethodSetVersion, MethodReadTab, MethodOpenTab, MethodCloseTab,
}

// SelfMethods are the agentyard_* tools every agent gets, for itself.
var SelfMethods = []string{MethodStop, MethodRestart, MethodReadTab, MethodOpenTab, MethodCloseTab}

// MainMethods are those an agent gets beside them for its subagents. A
// subagent has none of its own.
var MainMethods = []string{
	MethodAddSubagent, MethodRemoveAgent, MethodStart, MethodGetSettings, MethodSetSettings,
	MethodInspect, MethodTasks, MethodActivity, MethodMachine, MethodSchedules, MethodSchedule, MethodUnschedule,
}

// AgentParams names an agent, with why (agentyard_start, _stop, _restart,
// _get_settings).
type AgentParams struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason,omitempty"`
}

// AddSubagentParams is agentyard_add_subagent: one more agent in Agent's
// folder and sandbox (default: the caller), with a conversation of its own.
type AddSubagentParams struct {
	Agent        string `json:"agent,omitempty"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Harness      string `json:"harness,omitempty"`
	Model        string `json:"model,omitempty"`
	Instructions string `json:"instructions,omitempty"`
	Session      string `json:"session,omitempty"` // resume or fresh; "": its agent's
	Instances    int    `json:"instances,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

// AddSubagentAbout is what agentyard_add_subagent's description starts with.
const AddSubagentAbout = "Add a subagent: one more agent that works in the same folder and with the same isolation (the same sandbox, or none if its agent has none) and access, and has a name, a purpose and a conversation of its own that it keeps from one message to the next. " +
	"It may run another coding agent or model. It's messaged by its address, the agent's name, a slash and its own (web/review), and starts with its first message. "

// SubagentsUse is what an agent is told of when to use agentyard's subagents,
// and not its harness's own, and of taking away what it added for one job.
const SubagentsUse = "When you'd give work to a subagent, use these and not the subagents your own coding agent can start: the user sees these at work and can write to them, and they go on after your turn. " +
	"Your coding agent's own are only for a quick search whose answer you need right away. " +
	"If you added one for a single short job, remove it with agentyard_remove_agent as soon as you have its result, have checked that its work is saved and need nothing more of it: it takes memory until then. " +
	"Keep the ones the user added or wants to keep, and those for work that comes back."

// UserTypes is what an agent is told to do with a command that needs the
// user, such as one that asks for their password.
const UserTypes = "When a command needs the user (sudo or another password, a sign-in, a question only they can answer), don't give it to them to copy into a terminal: run it in a tab with agentyard_open_tab, and tell them which tab it is and what it does, so that all they do is type the password or the answer there. Then see how it went with agentyard_read_tab, and go on. Never ask for a password in the conversation, and never type one yourself."

// RemoveAgentParams is agentyard_remove_agent. Purge also deletes its
// VM, logins and history, and waits for the user's approval.
type RemoveAgentParams struct {
	Agent  string `json:"agent"`
	Purge  bool   `json:"purge,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// SetSettingsParams is agentyard_set_settings: the keys of
// agentyard_get_settings's result to change, with their new values.
type SetSettingsParams struct {
	Agent    string                     `json:"agent"`
	Settings map[string]json.RawMessage `json:"settings"`
	Reason   string                     `json:"reason,omitempty"`
}

// LinkParams is agentyard_link and agentyard_unlink: From may send tasks
// to To, and To to From unless OneWay.
type LinkParams struct {
	From   string `json:"from"`
	To     string `json:"to"`
	OneWay bool   `json:"one_way,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// PauseParams is agentyard_pause and agentyard_resume: one trace, or
// with none all delivery on this machine.
type PauseParams struct {
	Trace  string `json:"trace,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// AdminResult is what an agentyard_* change did, in words, or that it
// waits for the user's approval as task TaskID.
type AdminResult struct {
	OK     bool   `json:"ok"`
	Did    string `json:"did,omitempty"`
	TaskID string `json:"task_id,omitempty"`
	Status string `json:"status,omitempty"`
	Note   string `json:"note,omitempty"`
}

// TabParams is agentyard_read_tab, _open_tab and _close_tab: one of an
// agent's tabs (the windows of its session).
type TabParams struct {
	Agent string `json:"agent,omitempty"` // default: the caller
	// Tab is a tab's id or label. read_tab's default: the agent's own.
	Tab string `json:"tab,omitempty"`
	// Lines is how many lines read_tab reads (default 60, at most 400).
	Lines int `json:"lines,omitempty"`
	// Scroll is how many lines up from the end read_tab starts: 0, the
	// latest output; more, further back.
	Scroll int `json:"scroll,omitempty"`
	// Command is what open_tab runs (argv): empty, a login shell.
	Command []string `json:"command,omitempty"`
	Label   string   `json:"label,omitempty"` // open_tab's name for it
	// By is the agent that asks, "" for the user: an agent closes only tabs
	// agents opened. The broker sets it; a caller's own is ignored.
	By     string `json:"by,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Tab is one tab of an agent's session.
type Tab struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Agent: the agent's own tab, where its harness runs.
	Agent bool `json:"agent,omitempty"`
	// OpenedBy is the agent that opened it with agentyard_open_tab.
	OpenedBy string `json:"opened_by,omitempty"`
	// Of is the other agent whose own tab it is: a subagent's, in its main
	// agent's session, or the other way round.
	Of     string `json:"of,omitempty"`
	Exited bool   `json:"exited,omitempty"` // what it ran has ended; its output stays until it's closed
}

// TabsResult is agentyard_read_tab: the agent's tabs, and the lines read
// from one of them.
type TabsResult struct {
	Agent string   `json:"agent"`
	Tabs  []Tab    `json:"tabs"`
	Tab   string   `json:"tab"` // the tab read, by id
	Lines []string `json:"lines"`
	// Earlier: there's output above these lines (scroll further to read it).
	Earlier bool `json:"earlier"`
	Scroll  int  `json:"scroll"`
	// Total is how many lines the tab holds, when this read reached its
	// start (0: it didn't).
	Total int `json:"total,omitempty"`
}
