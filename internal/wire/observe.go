package wire

// WatchParams is agentyard_inspect, agentyard_tasks and agentyard_activity:
// how agents do.
type WatchParams struct {
	Agent    string `json:"agent,omitempty"`    // "": every one the caller may see (not for inspect)
	Finished bool   `json:"finished,omitempty"` // tasks: those that are over too
	Limit    int    `json:"limit,omitempty"`    // activity: how many entries
}

// What the three tools say of themselves, to an orchestrator and to a
// program outside agentyard alike.
const (
	InspectAbout = "How one agent is doing, in one look: its state and since when, whether it waits for the user, what went wrong, its open tasks, the last lines of its terminal, " +
		"its tabs and ports, what a restart would change, and its last log entries. " +
		"idle: at its prompt. waiting: at its prompt, with background work that will start a turn. working: in a turn; with silent, nothing has come from it for a long time: its terminal shows whether it is in something long, or stuck. blocked: a permission prompt or a question only the user can answer, " +
		"which the terminal's last lines show. error: its last turn or its start failed. It starts nothing, so it's fine for a stopped agent."
	TasksAbout    = "The tasks agents have, the newest first: from whom to whom, status, how long, why one is held, and the result of the checks agentyard ran. Open ones, or with finished also those that are over (the newest 50)."
	ActivityAbout = "What happened lately, from agentyard's log, the oldest first: agents that started, stopped or failed, tasks, approvals and changed settings."
)

// InspectArgs, TasksArgs and ActivityArgs are their arguments. all is
// whom they're about with no agent named.
func InspectArgs(which string) map[string]any {
	return map[string]any{"agent": strArg("The agent's address, " + which + ".")}
}

func TasksArgs(all string) map[string]any {
	return map[string]any{"agent": strArg("Only tasks to or from this agent. Default: " + all + "."), "finished": boolArg("Those that are over too.")}
}

func ActivityArgs(all string) map[string]any {
	return map[string]any{"agent": strArg("Only this agent's. Default: " + all + "."), "limit": map[string]any{"type": "integer", "description": "How many entries (default 50, at most 500)."}}
}
