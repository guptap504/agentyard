package wire

import (
	"encoding/json"
	"slices"
)

// The connector tools: services the user connected to agentyard, such as mail
// or issues (internal/connectors). There are two, whatever is connected: what
// an agent has can change while it runs, and not every harness reads a
// server's list of tools again.
const (
	MethodConnectorList = "connector_list"
	MethodConnectorUse  = "connector_use"
)

// The plugin tools, for an agent that writes connectors. They're answered
// where the agent runs (internal/guest), and never reach the broker.
const (
	ToolPluginCheck = "plugin_check"
	ToolPluginTry   = "plugin_try"
)

// ConnectorMethods are the connector tools.
var ConnectorMethods = []string{MethodConnectorList, MethodConnectorUse}

// IsConnector reports whether method is one of them.
func IsConnector(method string) bool { return slices.Contains(ConnectorMethods, method) }

// ConnectorList is connector_list: all, or one tool with everything it takes.
type ConnectorList struct {
	Connector string `json:"connector,omitempty"`
	Tool      string `json:"tool,omitempty"`
}

// ConnectorUse is connector_use.
type ConnectorUse struct {
	Connector string          `json:"connector"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input,omitempty"`
}

// ConnectorAnswer is its answer: Text, or that it waits for the user's yes as
// a task, which Note explains.
type ConnectorAnswer struct {
	Text   string `json:"text,omitempty"`
	TaskID string `json:"task_id,omitempty"`
	Status string `json:"status,omitempty"`
	Note   string `json:"note,omitempty"`
}
