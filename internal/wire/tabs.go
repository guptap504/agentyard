package wire

// What the app shows on an agent's tabs, besides their labels: what Rex
// says about each (the program in front, its OSC 9;4 progress, its
// bells, the ports its programs listen on) and the agent's sandbox's own
// listening ports. The agent's daemon keeps it (broker.TabState); the
// daemon the app talks to adds its forwards (Port.Forward), for an agent
// of another machine too.

// TabState is an agent's tabs' state and its listening ports.
type TabState struct {
	Agent   string `json:"agent"`
	Running bool   `json:"running"`
	// Isolation is where the agent runs: none (on its machine, as the
	// user), vm, gvisor or devcontainer.
	Isolation string `json:"isolation"`
	// Host is the machine it runs on ("" this one), for an agent of
	// another.
	Host  string    `json:"host,omitempty"`
	Tabs  []TabInfo `json:"tabs"`
	Ports []Port    `json:"ports"`
	// AutoForward is this machine's defaults.forward_ports: auto (true)
	// forwards the ports an agent of another machine's own machine can
	// reach by itself; ask (false) waits for you. Set by the daemon the
	// app talks to.
	AutoForward bool `json:"auto_forward"`
}

// TabInfo is one tab (a Rex window) of the agent's session.
type TabInfo struct {
	Window string `json:"window"`
	// Program is what runs in front of it, when that isn't the tab's own
	// program (its shell): "vim", "vite". "" otherwise.
	Program string `json:"program,omitempty"`
	// Progress is a program's OSC 9;4 report, nil when none shows.
	Progress *TabProgress `json:"progress,omitempty"`
	// Bells counts the bells its programs rang since the daemon started:
	// the app shows a dot until you look at the tab.
	Bells int `json:"bells"`
	// Ports are the ports its programs listen on.
	Ports []int `json:"ports,omitempty"`
}

// TabProgress is a progress bar: state set (Percent), indeterminate,
// pause or error (Percent -1 when the program gave none).
type TabProgress struct {
	State   string `json:"state"`
	Percent int    `json:"percent"`
}

// Terminals are the terminals open in an agent's session besides the one
// its harness runs in: the shells and commands people and agents opened.
// Removing the agent closes them.
type Terminals struct {
	Open int `json:"open"`
	// ByAgents counts those an agent opened (agentyard_open_tab).
	ByAgents int `json:"by_agents,omitempty"`
	// Programs are what runs in them besides their shells, where that's
	// known, each once: a sandbox's own programs aren't told from outside.
	Programs []string `json:"programs,omitempty"`
}

// Port is one TCP port the agent's programs listen on.
type Port struct {
	Port    int    `json:"port"`
	Address string `json:"address"` // what it's bound to: 127.0.0.1, 0.0.0.0, ::
	Process string `json:"process,omitempty"`
	// Window is the tab whose program listens on it ("" when it's only
	// known to listen in the sandbox).
	Window string `json:"window,omitempty"`
	// Sandbox says it listens inside the agent's sandbox (its VM or
	// container), not on its machine.
	Sandbox bool `json:"sandbox,omitempty"`
	// Other says that another agent in the same session is the one to have
	// its news and its forward: a main agent and its subagents see each
	// other's ports.
	Other bool `json:"other,omitempty"`
	// Published is where the agent's own ports setting already publishes
	// it, on its machine's loopback (a sandbox's only; 0: it doesn't).
	Published int `json:"published,omitempty"`

	// Filled in by the daemon the app talks to:

	// URL is where it opens on this machine, when it can: on localhost
	// already, or through a forward.
	URL string `json:"url,omitempty"`
	// Forward is this machine's forward to it, if one is open or wanted.
	Forward *Forward `json:"forward,omitempty"`
	// Reach says how this machine reaches it: "local" (on localhost
	// already), "forward" (a forward can make it so) or "" (it can't:
	// the address isn't one a forward can dial).
	Reach string `json:"reach,omitempty"`
}

// Forward is a port forwarded to this machine's 127.0.0.1.
type Forward struct {
	Local int `json:"local"` // the port here (0 while it opens)
	// Auto says the daemon opened it by itself (forward_ports: auto),
	// rather than you.
	Auto bool `json:"auto,omitempty"`
	// Via is how it reaches the port: "relay" (into the sandbox, through
	// its relay), "ssh" (to the agent's machine).
	Via   string `json:"via"`
	Error string `json:"error,omitempty"` // why it isn't open, while it retries
}
