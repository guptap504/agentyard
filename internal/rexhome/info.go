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
	// App is the app macOS judges the server and every agent in it by
	// (macOS only): the one the daemon that started it answered to (this
	// app, a terminal); "" if none, or it's unknown (another daemon or a
	// person started it).
	App string `json:"app,omitempty"`
	// Restarts is how many times this daemon started it again after it
	// stopped answering.
	Restarts int    `json:"restarts,omitempty"`
	Error    string `json:"error,omitempty"` // why it's down
	// Elsewhere are the agents still running on another Rex server
	// (started there by an older agentyard): agent → that server's
	// address ("" if it couldn't be found). Each one's next start is on
	// this server. DefaultServer is your default server's address, when
	// any of them is on it.
	Elsewhere     map[string]string `json:"elsewhere,omitempty"`
	DefaultServer string            `json:"default_server,omitempty"`
}
