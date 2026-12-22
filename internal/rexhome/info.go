package rexhome

import "time"

// Info is what agentyard knows about the Rex server it uses (agentyard
// status).
type Info struct {
	Addr string `json:"addr"`
	// Own: the home's own server, which the daemon starts and keeps
	// running; false for one named by -S or $AGENTYARD_REX_SERVER.
	Own      bool      `json:"own"`
	Up       bool      `json:"up"`
	PID      int       `json:"pid,omitempty"`
	Instance string    `json:"instance,omitempty"`
	Version  string    `json:"version,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Sessions int       `json:"sessions"`
	StateDir string    `json:"state_dir,omitempty"`
	Config   string    `json:"config,omitempty"`
	Log      string    `json:"log,omitempty"` // Rex's own log of it
	// Restarts is how many times this daemon started it again after it
	// stopped answering.
	Restarts int    `json:"restarts,omitempty"`
	Error    string `json:"error,omitempty"` // why it's down
	// Elsewhere are the agents still running on another Rex server
	// (started there by an older agentyard): agent → server, "" for your
	// default one. Each one's next start is on this server.
	Elsewhere map[string]string `json:"elsewhere,omitempty"`
}
