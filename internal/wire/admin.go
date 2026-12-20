package wire

import "encoding/json"

// The agentyard_* tools: what an orchestrator may do to agentyard itself
// besides sending tasks. Only orchestrators get them, and the broker
// checks each call: lifecycle only for the projects it coordinates, never
// itself; anything that can't be undone waits for the user's approval.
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
)

// AdminMethods are the agentyard_* tools, in the order they're listed.
var AdminMethods = []string{
	MethodStatus, MethodStart, MethodStop, MethodRestart, MethodAddProject, MethodRemoveProject,
	MethodGetSettings, MethodSetSettings, MethodLink, MethodUnlink, MethodPause, MethodResume,
}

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
