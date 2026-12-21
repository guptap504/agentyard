package wire

import "encoding/json"

// The agentyard_* tools: what an agent may do to agentyard itself besides
// sending tasks. Every agent may stop and restart itself and use its own
// tabs (SelfMethods); an orchestrator gets the rest, for the projects it
// coordinates. The broker checks each call, and anything that can't be
// undone waits for the user's approval.
const (
	MethodStatus        = "agentyard_status"
	MethodStart         = "agentyard_start"
	MethodStop          = "agentyard_stop"
	MethodRestart       = "agentyard_restart"
	MethodAddProject    = "agentyard_add_project"
	MethodRemoveProject = "agentyard_remove_project"
	MethodGetSettings   = "agentyard_get_settings"
	MethodSetSettings   = "agentyard_set_settings"
	MethodLink          = "agentyard_link"
	MethodUnlink        = "agentyard_unlink"
	MethodPause         = "agentyard_pause"
	MethodResume        = "agentyard_resume"
	MethodReadTab       = "agentyard_read_tab"
	MethodOpenTab       = "agentyard_open_tab"
	MethodCloseTab      = "agentyard_close_tab"
)

// AdminMethods are the agentyard_* tools, in the order they're listed.
var AdminMethods = []string{
	MethodStatus, MethodStart, MethodStop, MethodRestart, MethodAddProject, MethodRemoveProject,
	MethodGetSettings, MethodSetSettings, MethodLink, MethodUnlink, MethodPause, MethodResume,
	MethodReadTab, MethodOpenTab, MethodCloseTab,
}

// SelfMethods are the agentyard_* tools every agent gets, for itself.
var SelfMethods = []string{MethodStop, MethodRestart, MethodReadTab, MethodOpenTab, MethodCloseTab}

// AgentParams names an agent, with why (agentyard_start, _stop, _restart,
// _get_settings).
type AgentParams struct {
	Agent  string `json:"agent"`
	Reason string `json:"reason,omitempty"`
}

// AddProjectParams is agentyard_add_project: a folder on this machine,
// or on Host, as the app's Add a project does it.
type AddProjectParams struct {
	Path        string   `json:"path"`
	Name        string   `json:"name,omitempty"`
	Host        string   `json:"host,omitempty"`
	Description string   `json:"description,omitempty"`
	Harness     string   `json:"harness,omitempty"`
	Model       string   `json:"model,omitempty"`
	Isolation   string   `json:"isolation,omitempty"`
	Toolchains  []string `json:"toolchains,omitempty"`
	// Coordinate makes it one of the caller's projects (default true).
	Coordinate *bool  `json:"coordinate,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// RemoveProjectParams is agentyard_remove_project. Purge also deletes its
// VM, logins and history, and waits for the user's approval.
type RemoveProjectParams struct {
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
	Exited   bool   `json:"exited,omitempty"` // what it ran has ended; its output stays until it's closed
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
