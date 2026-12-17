// Package wire is the P3 spike's framing: newline-delimited JSON-RPC 2.0
// over a Unix stream socket (see spikes/README.md).
package wire

import "encoding/json"

// Msg is a JSON-RPC 2.0 request, notification (no ID) or response.
type Msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// HookParams is the payload of method "hook". AgentHint is informational
// only: the host identifies the agent by the socket the line arrived on.
type HookParams struct {
	AgentHint string          `json:"agent_hint,omitempty"`
	Event     string          `json:"event"`
	SentNs    int64           `json:"sent_ns,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
}

// HookResult is the reply to a hook *request* (SessionStart): Stdout is
// printed by the relay so Claude Code adds it to the session context.
type HookResult struct {
	Stdout string `json:"stdout,omitempty"`
}

type PingParams struct {
	SentNs int64 `json:"sent_ns"`
}

type PingResult struct {
	Agent      string `json:"agent"`
	HostRecvNs int64  `json:"host_recv_ns"`
}
